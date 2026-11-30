package main

import (
	"bufio"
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
}

func addRemoteFlags(fs *flag.FlagSet) remoteArgs {
	return remoteArgs{
		remote:   fs.String("remote", "", "the remote: a folder, or s3://<bucket>[/<prefix>/]"),
		endpoint: fs.String("endpoint", "", "for a bucket: the service's address, as https://<account>.r2.cloudflarestorage.com"),
		keyID:    fs.String("key-id", "", "for a bucket: the id of this machine's access key; its secret is asked for"),
		region:   fs.String("region", "", "for a bucket: its region, when not \"auto\""),
	}
}

const remoteUsage = `--remote <folder>
       --remote s3://<bucket>[/<prefix>/] --endpoint <https://...> --key-id <id>`

// where reads the remote the flags name; for a bucket it asks for the
// secret, on stderr.
func (a remoteArgs) where(stderr io.Writer) (station.Where, error) {
	r := *a.remote
	rest, isBucket := strings.CutPrefix(r, "s3://")
	if !isBucket {
		if *a.endpoint != "" || *a.keyID != "" || *a.region != "" {
			return station.Where{}, errors.New("--endpoint, --key-id and --region are for a bucket, named as s3://<bucket>")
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
	secret, err := readSecret(stderr, fmt.Sprintf("Secret of the access key %s (not shown): ", c.KeyID))
	if err != nil {
		return station.Where{}, err
	}
	return station.Bucket(c, secret), nil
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
