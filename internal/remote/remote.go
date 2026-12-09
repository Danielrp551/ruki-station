// Package remote stores named, immutable objects where every machine can
// reach them. A remote is the one place two machines meet, and what it
// promises is that a name, once taken, keeps the bytes it was given: Put
// stores an object only under a name nobody has taken, so of two machines
// racing for one name exactly one wins and neither overwrites the other.
//
// What the objects mean, and how their names are chosen, belongs to the
// callers. The first remote is a folder (see Folder).
package remote

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"regexp"
	"strings"
)

// Remote is storage of immutable objects addressed by name. Names follow the
// grammar CheckName describes; every method refuses any other.
type Remote interface {
	// Get returns the bytes stored under name, or an error matching
	// fs.ErrNotExist when nothing is. An object of more than limit bytes is
	// an error matching ErrTooLarge, and is never read whole: found by the
	// independent review, a huge file planted where an object belongs made
	// every reader hold all of it.
	Get(ctx context.Context, name string, limit int64) ([]byte, error)
	// Put stores data under name if the name is free. If it is taken, Put
	// returns an error matching fs.ErrExist and the object stays as it was.
	// No reader ever sees an object half written.
	Put(ctx context.Context, name string, data []byte) error
	// List returns, sorted, the names of the objects below the folder dir,
	// or of all objects when dir is "".
	List(ctx context.Context, dir string) ([]string, error)
	// Dirs returns, sorted, the names of the folders directly below dir, as
	// segments, none when dir is not there. More than limit of them is an
	// error matching ErrTooLarge, found without reading the rest: a reader
	// that needs only the first level, as of the machines with a log, is not
	// made to walk, or hold, all a remote holds below it.
	Dirs(ctx context.Context, dir string, limit int) ([]string, error)
}

// Streamer is a remote that also tells of an object without reading it, and
// moves objects through files rather than memory: the workspace class's
// blobs run to 80 MiB sealed, and its logs' last records are checked every
// cycle. It is a second interface, found by type assertion, so that a
// remote, or a test's stand-in, made before it keeps working unchanged.
type Streamer interface {
	Remote
	// Stat returns what the remote tells of the object called name, or an
	// error matching fs.ErrNotExist when nothing is there. A remote that
	// cannot tell, as an older server, answers an error matching
	// errors.ErrUnsupported, and the caller reads whole. A HEAD's answer has
	// no body to say why an object is not there, so over S3 a bucket that is
	// not there, or misnamed, reads as an object that is not: a caller that
	// takes a missing object for a remote rolled back checks the remote
	// first, as it does after a Get (reconcile's CheckRemote).
	Stat(ctx context.Context, name string) (Info, error)
	// PutFile stores the size bytes body holds from its start under name,
	// if the name is free, as Put does. sum is their SHA-256, which a
	// signed request carries before the bytes: they are read once for it
	// before the call, and again, as many times as the request is tried,
	// to send them. Bytes that do not match sum are never stored.
	PutFile(ctx context.Context, name string, body io.ReaderAt, size int64, sum [32]byte) error
	// GetTo writes the object called name, of at most limit bytes, to
	// sink, and returns what the remote told of the bytes it delivered.
	// The sink is reset before every try, so it holds exactly the object
	// once GetTo returns no error, and nothing to rely on otherwise.
	GetTo(ctx context.Context, name string, limit int64, sink Sink) (Info, error)
}

// The remotes of this package are streamers.
var (
	_ Streamer = (*Folder)(nil)
	_ Streamer = (*S3)(nil)
)

// Info is what a remote tells of an object.
type Info struct {
	// Size is how many bytes the object holds.
	Size int64
	// Tag changes when the object's bytes do: a change detector, never a
	// check of the bytes. "" when the remote gave none to rely on; the
	// caller then reads whole. Over S3 it is the ETag; on a folder, and the
	// server over one, the file's size and time of change, which a rewrite
	// keeping both, as a copy that keeps times makes, leaves as it was: on a
	// remote where an object is never replaced, only someone writing behind
	// its back does that.
	Tag string
}

// past returns n+1, the bytes to read to see that more than n are there,
// or n itself for math.MaxInt64, no limit, which has nothing past it. Found
// by the review of the streaming remote: n+1 overflowed, and a read with
// no limit read nothing.
func past(n int64) int64 {
	if n == math.MaxInt64 {
		return n
	}
	return n + 1
}

// Sink receives an object's bytes. Reset empties it, for a try that starts
// over.
type Sink interface {
	io.Writer
	Reset() error
}

// ErrConflict reports a name that already holds other bytes.
var ErrConflict = errors.New("remote: the name already holds other content")

// ErrTooLarge reports an object of more bytes than the reader allows.
var ErrTooLarge = errors.New("remote: the object is larger than allowed")

// ErrName reports a name outside the grammar every remote accepts.
var ErrName = errors.New("remote: not a valid object name")

// ErrUnavailable reports a request the remote did not serve, after its
// tries, for a cause a later try may not meet: no answer, an answer to slow
// down (429, 503), an error of its own (a 5xx but 501), a transfer that
// stalled. A reader of many objects leaves that one for later and goes on
// with the others (step 13, 13b): R2's own incidents last from minutes to
// hours.
var ErrUnavailable = errors.New("remote: not answered now")

// Store puts data under name, and counts a name that already holds exactly
// data as stored, so a writer that stopped after a put and runs again
// carries on. A name holding anything else is an error matching ErrConflict.
func Store(ctx context.Context, r Remote, name string, data []byte) error {
	err := r.Put(ctx, name, data)
	if !errors.Is(err, fs.ErrExist) {
		return err
	}
	have, err := r.Get(ctx, name, int64(len(data)))
	if errors.Is(err, ErrTooLarge) {
		return fmt.Errorf("%w: %s", ErrConflict, name)
	}
	if err != nil {
		return fmt.Errorf("remote: %s is taken and could not be read: %w", name, err)
	}
	if !bytes.Equal(have, data) {
		return fmt.Errorf("%w: %s", ErrConflict, name)
	}
	return nil
}

// maxSegment is the longest file name NTFS, APFS and ext4 all store, in
// bytes of the ASCII the grammar allows.
const maxSegment = 255

// maxName is the longest name, in bytes: the longest key S3 and R2 store.
// Found by the independent review of the server: a name of 35 KB made
// folder after folder before the system refused it.
const maxName = 1024

var (
	segmentChars = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)
	// Device names Windows reserves, also when an extension follows them:
	// learn.microsoft.com/en-us/windows/win32/fileio/naming-a-file.
	reservedDevice = regexp.MustCompile(`^(con|prn|aux|nul|com[0-9]|lpt[0-9])$`)
)

// CheckName returns nil when name is in the grammar every remote accepts,
// and an error matching ErrName that says why otherwise.
//
// A name is one or more segments joined by "/". A segment is lower-case
// letters, digits, ".", "_" and "-", at most 255 bytes, starting with a
// letter or a digit. The grammar is the same on every system, so a name one
// machine writes is one every other machine can store:
//   - lower case only, because NTFS and APFS ignore case and would keep "A"
//     and "a" as one file;
//   - no segment ending with a dot, which Windows drops, making "a." and "a"
//     one file;
//   - no device name Windows reserves (con, nul, com1, ...), with or without
//     an extension;
//   - no leading dot, which the remote keeps for its own temporary files.
//
// Anything else found in a remote, such as the copy a file-sync tool makes
// when it sees a conflict ("x (1)"), is not an object and is never listed.
func CheckName(name string) error {
	if name == "" {
		return fmt.Errorf("%w: the name is empty", ErrName)
	}
	if len(name) > maxName {
		return fmt.Errorf("%w: the name is longer than %d bytes", ErrName, maxName)
	}
	for _, s := range strings.Split(name, "/") {
		if problem := segmentProblem(s); problem != "" {
			return fmt.Errorf("%w %q: %s", ErrName, name, problem)
		}
	}
	return nil
}

// segmentProblem says what keeps s from being a segment of a name, or ""
// when nothing does.
func segmentProblem(s string) string {
	stem, _, _ := strings.Cut(s, ".")
	switch {
	case s == "":
		return "it has an empty segment"
	case len(s) > maxSegment:
		return fmt.Sprintf("a segment is longer than %d bytes", maxSegment)
	case !segmentChars.MatchString(s):
		return "a segment does not start with a-z or 0-9, or holds a character other than a-z 0-9 . _ -"
	case strings.HasSuffix(s, "."):
		return "a segment ends with a dot, which Windows drops"
	case reservedDevice.MatchString(stem):
		return "a segment is a device name Windows reserves"
	}
	return ""
}
