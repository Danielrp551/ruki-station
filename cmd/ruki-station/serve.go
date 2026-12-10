package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"

	"golang.org/x/term"

	"github.com/Danielrp551/ruki-station/internal/ledger"
	"github.com/Danielrp551/ruki-station/internal/serve"
	"github.com/Danielrp551/ruki-station/internal/station"
)

const serveUsage = `
Serving keeps a remote in a folder of this machine for the other machines,
reached over Tailscale: the server listens on this machine's loopback only,
and Tailscale Serve brings the machines of the tailnet to it, over HTTPS.

  ruki-station serve --dir <folder> --host <name:port> [--listen <127.0.0.1:port>] [--min-free <bytes>] [--log <file>]
  ruki-station serve key add <machine>     in a terminal: makes a key and shows its secret, once
  ruki-station serve key list
  ruki-station serve key remove <key id>

--host is the name and port the other machines reach the server by, as
Tailscale Serve gives it, such as <machine>.<tailnet>.ts.net:8443 after
  tailscale serve --bg --https=8443 http://127.0.0.1:47390
A machine is given a key of its own, and uses the remote as a bucket:
  --remote s3://ruki/<prefix>/ --endpoint https://<host> --key-id <its key id>
with its secret typed at the prompt. A key removed is refused from the
server's next request on. This machine itself uses the folder as its
remote, --remote <folder>/<prefix>, which works with Tailscale down.
`

// keyShownOnTerminal tells whether a secret printed now is seen by a person
// at a terminal, and caught by no pipe or program: stdin and stdout both a
// terminal. Tests stand in for it.
var keyShownOnTerminal = func() bool {
	return term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd())) //nolint:gosec // G115: a file descriptor fits an int
}

// defaultMaxObject is the most an object written by this program holds: a
// log record, or a file of the largest size synchronized once sealed, as
// memory seals it or as the workspace class does. Found by the review of the
// workspace engine: a file of nearly 64 MiB that does not compress, padded,
// is past what memory's blobs need, and a server refusing it would leave it
// unsynchronized for good.
var defaultMaxObject = max(ledger.MaxRecord, ledger.SealedLimit(blobLimit), ledger.SealedLimitV2(blobLimit))

var blobLimit = station.DefaultPolicy().BlobLimit

// defaultBucket is the bucket a served remote is, when none is named: the
// other machines' remotes name it, and the scheduled task's script names
// none.
const defaultBucket = "ruki"

func keysOf() (*serve.Keys, error) {
	st, err := newStation()
	if err != nil {
		return nil, err
	}
	return serve.OpenKeys(filepath.Join(st.Home, "serve", "keys")), nil
}

func serveRun(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 && args[0] == "key" {
		return serveKey(args[1:], stdout, stderr)
	}
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("dir", "", "the folder the remote is kept in")
	host := fs.String("host", "", "the name and port the other machines reach the server by")
	listen := fs.String("listen", "127.0.0.1:47390", "the loopback address and port to listen on")
	bucket := fs.String("bucket", defaultBucket, "the bucket's name, as the other machines give it")
	minFree := fs.Uint64("min-free", 1<<30, "bytes the folder's disk keeps free")
	maxObject := fs.Int64("max-object", defaultMaxObject, "the most bytes an object may hold")
	logPath := fs.String("log", "", "append the server's start, stop and faults to this file")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 || *dir == "" || *host == "" {
		fmt.Fprint(stderr, "usage: ruki-station serve --dir <folder> --host <name:port> [--listen <127.0.0.1:port>] [--min-free <bytes>] [--log <file>]\n")
		return 2
	}
	keys, err := keysOf()
	if err != nil {
		return fail(stderr, err)
	}
	logTo := stderr
	if *logPath != "" {
		f, err := os.OpenFile(*logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			return fail(stderr, err)
		}
		defer func() { _ = f.Close() }()
		logTo = f
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	err = serve.Run(ctx, serve.Config{
		Dir: *dir, Keys: keys, Listen: *listen, Host: *host, Bucket: *bucket,
		MaxObject: *maxObject, MinFree: *minFree, Log: logTo,
	})
	if err != nil {
		return fail(stderr, err)
	}
	return 0
}

func serveKey(args []string, stdout, stderr io.Writer) int {
	usage := func() int {
		fmt.Fprint(stderr, "usage: ruki-station serve key add <machine> | list | remove <key id>\n")
		return 2
	}
	if len(args) == 0 {
		return usage()
	}
	keys, err := keysOf()
	if err != nil {
		return fail(stderr, err)
	}
	switch {
	case args[0] == "add" && len(args) == 2:
		// Checked before the key is made, so a refusal leaves none behind.
		if !keyShownOnTerminal() {
			return fail(stderr, errors.New("a key's secret is shown only on a terminal, to the person at it: run this in PowerShell or Windows Terminal, with nothing piped in or out"))
		}
		id, secret, err := keys.Add(args[1])
		if err != nil {
			return fail(stderr, err)
		}
		fmt.Fprintf(stdout, "Key %s, for %s.\nIts secret, shown this once and kept nowhere you can read it again:\n\n  %s\n\n"+
			"On %s, give --key-id %s and type the secret at the prompt.\nTo take the key away: ruki-station serve key remove %s\n",
			id, args[1], secret, args[1], id, id)
		return 0
	case args[0] == "list" && len(args) == 1:
		list, err := keys.List()
		if err != nil {
			return fail(stderr, err)
		}
		if len(list) == 0 {
			fmt.Fprintln(stdout, "No keys.")
		}
		for _, k := range list {
			fmt.Fprintf(stdout, "%s  %s\n", k.ID, k.Name)
		}
		return 0
	case args[0] == "remove" && len(args) == 2:
		if err := keys.Remove(args[1]); err != nil {
			return fail(stderr, err)
		}
		fmt.Fprintf(stdout, "Key %s removed: nothing signed with it is taken from now on.\n", args[1])
		return 0
	}
	return usage()
}
