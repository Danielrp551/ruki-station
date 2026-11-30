package ledger

import (
	"bytes"
	"compress/flate"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/Danielrp551/ruki-station/internal/seal"
)

// codecDeflate marks a blob whose content is compressed with DEFLATE. A
// reader refuses codecs it does not know.
const codecDeflate = 1

// BlobName returns where machine stores content in an epoch: under the
// machine, so no two machines ever write one name, and by the content's keyed
// name, so the remote learns nothing of the content from it.
func BlobName(machine string, key seal.EpochKey, content []byte) string {
	return "blobs/" + machine + "/" + seal.Name(key, content)
}

// BlobTries is how many names a machine may try for one content.
const BlobTries = 16

// BlobNameTry returns the name of the try-th place machine may store content
// at: BlobName for the first, and for each other a keyed name of its own with
// the try as a suffix.
//
// Found by the independent review: content put back to what a machine had
// published before needs the blob it stored then, under the same name; if the
// remote had damaged that blob, the name could never be stored again, and
// every cycle stopped. The other names are keyed like the first, so the
// remote cannot tell them, nor take them beforehand: a damaged blob is passed
// by, never a cause to stop.
func BlobNameTry(machine string, key seal.EpochKey, content []byte, try int) string {
	if try == 0 {
		return BlobName(machine, key, content)
	}
	return blobName(machine, key, content, strconv.Itoa(try))
}

// BlobNameAfterTries returns a name machine may store content at once every
// try is taken: keyed like the others, with a random part no one can tell
// beforehand. Found by the second independent review: a remote that damages
// each blob of one content as it is stored could use up the tries, and then
// every cycle stopped. A name of this kind is never needed again: a cycle
// stopped after storing it draws another.
func BlobNameAfterTries(machine string, key seal.EpochKey, content []byte) string {
	var nonce [8]byte
	_, _ = rand.Read(nonce[:])
	return blobName(machine, key, content, "r"+hex.EncodeToString(nonce[:]))
}

// blobName is the name of content under the try suffix.
func blobName(machine string, key seal.EpochKey, content []byte, suffix string) string {
	tag := []byte(blobTryLabel + suffix + "\x00")
	return "blobs/" + machine + "/" + seal.Name(key, append(tag, content...)) + "." + suffix
}

// blobTryLabel sets the content of the other tries apart from any content.
const blobTryLabel = "ruki-station/v1/blob-try/"

// SealedLimit is the most bytes a sealed blob of content of at most limit
// bytes can hold: DEFLATE adds at most 5 bytes for each 65,535 it cannot
// compress and a few to end, sealing adds its overhead, and this allows more
// than all of it.
func SealedLimit(limit int64) int64 { return limit + limit/1024 + 4096 }

// SealBlob compresses content and seals it to be stored at name.
func SealBlob(key seal.EpochKey, epoch uint64, name string, content []byte) ([]byte, error) {
	var plain bytes.Buffer
	plain.WriteByte(codecDeflate)
	w, err := flate.NewWriter(&plain, flate.BestCompression)
	if err != nil {
		return nil, fmt.Errorf("ledger: %w", err)
	}
	if _, err := w.Write(content); err != nil {
		return nil, fmt.Errorf("ledger: %w", err)
	}
	if err := w.Close(); err != nil {
		return nil, fmt.Errorf("ledger: %w", err)
	}
	return seal.Seal(key, plain.Bytes(), blobContext(epoch, name)...), nil
}

// ErrTooLarge reports a blob whose content is larger than the reader allows,
// which keeps a hostile or broken blob from filling memory as it expands.
var ErrTooLarge = errors.New("ledger: the blob's content is larger than allowed")

// OpenBlob opens the blob stored at name and returns its content, at most
// limit bytes of it. It checks that the content is the one the name says, so
// a blob stored under another content's name is refused.
func OpenBlob(key seal.EpochKey, epoch uint64, name string, sealed []byte, limit int64) ([]byte, error) {
	plain, err := seal.Open(key, sealed, blobContext(epoch, name)...)
	if err != nil {
		return nil, fmt.Errorf("ledger: blob %s: %w", name, err)
	}
	if len(plain) == 0 || plain[0] != codecDeflate {
		return nil, fmt.Errorf("ledger: blob %s uses a codec this program does not know", name)
	}
	r := flate.NewReader(bytes.NewReader(plain[1:]))
	defer func() { _ = r.Close() }()
	content, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, fmt.Errorf("ledger: blob %s does not decompress: %w", name, err)
	}
	if int64(len(content)) > limit {
		return nil, fmt.Errorf("%w: %s holds more than %d bytes", ErrTooLarge, name, limit)
	}
	// The name is computed again from the content and the try it says, and
	// must be the very name: nothing else about it needs checking.
	machine, last, _ := strings.Cut(strings.TrimPrefix(name, "blobs/"), "/")
	want := BlobName(machine, key, content)
	if _, suffix, ok := strings.Cut(last, "."); ok {
		want = blobName(machine, key, content, suffix)
	}
	if want != name {
		return nil, fmt.Errorf("ledger: blob %s does not hold the content its name says", name)
	}
	return content, nil
}

func blobContext(epoch uint64, name string) []string {
	return []string{"blob", strconv.FormatUint(epoch, 10), name}
}
