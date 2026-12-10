package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/term"

	"github.com/Danielrp551/ruki-station/internal/remote"
	"github.com/Danielrp551/ruki-station/internal/station"
)

// How the secret of a bucket's access key is read: from the terminal, not
// shown, when there is one; from the first line of the input otherwise. It
// is never taken from a flag, which would leave it in the shell's history
// and in the list of processes. Variables, so that tests can stand in.
var (
	secretInput      io.Reader = os.Stdin
	secretIsTerminal           = func() bool { return term.IsTerminal(int(os.Stdin.Fd())) }              //nolint:gosec // G115: a file descriptor fits an int
	readHiddenSecret           = func() ([]byte, error) { return term.ReadPassword(int(os.Stdin.Fd())) } //nolint:gosec // G115: a file descriptor fits an int
)

// remoteArgs are the flags that name a remote: a folder, or a bucket.
type remoteArgs struct {
	remote, endpoint, keyID, region *string
	// askSecret asks for a bucket's secret even when another of this
	// machine's groups keeps it: how a secret rolled since is given again.
	askSecret *bool
}

func addRemoteFlags(fs *flag.FlagSet) remoteArgs {
	return remoteArgs{
		remote:   fs.String("remote", "", "the remote: a folder, or s3://<bucket>[/<prefix>/]"),
		endpoint: fs.String("endpoint", "", "for a bucket: the service's address, as https://<account>.r2.cloudflarestorage.com"),
		keyID:    fs.String("key-id", "", "for a bucket: the id of this machine's access key; its secret is asked for, unless another of this machine's groups keeps it"),
		region:   fs.String("region", "", "for a bucket: its region, when not \"auto\""),
		askSecret: fs.Bool("ask-secret", false,
			"for a bucket: ask for the secret, even when another of this machine's groups keeps it for the same access key"),
	}
}

const remoteUsage = `--remote <folder>
       --remote s3://<bucket>[/<prefix>/] --endpoint <https://...> --key-id <id> [--ask-secret]`

// where reads the remote the flags name. For a bucket it takes the secret
// of the access key that st, the station of the group being set up, finds
// kept for another of this machine's groups (design 31, C2), saying so on
// stderr; or it asks for it there, when none is kept, when --ask-secret
// says to, or when st is nil.
func (a remoteArgs) where(ctx context.Context, stderr io.Writer, st *station.Station) (station.Where, error) {
	r := *a.remote
	ask := a.askSecret != nil && *a.askSecret
	rest, isBucket := strings.CutPrefix(r, "s3://")
	if !isBucket {
		if *a.endpoint != "" || *a.keyID != "" || *a.region != "" || ask {
			return station.Where{}, errors.New("--endpoint, --key-id, --region and --ask-secret are for a bucket, named as s3://<bucket>")
		}
		return station.Folder(r), nil
	}
	if *a.endpoint == "" || *a.keyID == "" {
		return station.Where{}, errors.New("a bucket needs --endpoint and --key-id")
	}
	bucket, prefix, _ := strings.Cut(rest, "/")
	if prefix != "" && !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}
	c := remote.S3Config{Endpoint: *a.endpoint, Bucket: bucket, Prefix: prefix, Region: *a.region, KeyID: *a.keyID}
	if st != nil && !ask {
		secret, group, refused := st.KeptSecret(ctx, c)
		if len(refused) > 0 {
			// Found by the independent review of C2: a kept secret the bucket
			// refused was passed over in silence.
			fmt.Fprintf(stderr, "The bucket refuses the secret of the access key %s that this machine keeps for its %s: it was rolled, or is wrong there.\n",
				c.KeyID, groupsNamed(refused))
		}
		if secret != "" {
			fmt.Fprintf(stderr, "Using the secret of the access key %s that this machine keeps for its %s group (--ask-secret to give it again).\n", c.KeyID, group)
			return station.Bucket(c, secret), nil
		}
	}
	secret, err := readSecret(stderr, fmt.Sprintf("Secret of the access key %s (not shown): ", c.KeyID))
	if err != nil {
		return station.Where{}, err
	}
	if st != nil && ask {
		if others := st.SharingKey(c); len(others) > 0 {
			verb := "keeps"
			if len(others) > 1 {
				verb = "keep"
			}
			fmt.Fprintf(stderr, "This machine's %s also %s a secret for the access key %s; the one given now is for this group alone.\n",
				groupsNamed(others), verb, c.KeyID)
		}
	}
	return station.Bucket(c, secret), nil
}

// groupsNamed names groups for a person: "memory group", "memory and config
// groups".
func groupsNamed(names []string) string {
	if len(names) == 1 {
		return names[0] + " group"
	}
	return strings.Join(names, " and ") + " groups"
}

// readSecret reads the secret of an access key: from the terminal, not
// shown, asking with prompt; or from the first line of the input.
func readSecret(stderr io.Writer, prompt string) (string, error) {
	var raw []byte
	if secretIsTerminal() {
		fmt.Fprint(stderr, prompt)
		b, err := readHiddenSecret()
		fmt.Fprintln(stderr)
		if err != nil {
			return "", fmt.Errorf("reading the secret: %w", err)
		}
		raw = b
	} else {
		line, err := bufio.NewReader(io.LimitReader(secretInput, 4<<10)).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return "", fmt.Errorf("reading the secret: %w", err)
		}
		raw = []byte(line)
	}
	secret := strings.TrimSpace(string(raw))
	if secret == "" {
		return "", errors.New("no secret was given for the access key")
	}
	return secret, nil
}
