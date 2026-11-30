package ledger

import (
	"bytes"
	"compress/flate"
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
	machine, _, _ := strings.Cut(strings.TrimPrefix(name, "blobs/"), "/")
	if BlobName(machine, key, content) != name {
		return nil, fmt.Errorf("ledger: blob %s does not hold the content its name says", name)
	}
	return content, nil
}

func blobContext(epoch uint64, name string) []string {
	return []string{"blob", strconv.FormatUint(epoch, 10), name}
}
