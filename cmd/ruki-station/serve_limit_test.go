package main

import (
	"crypto/sha256"
	"io"
	mrand "math/rand/v2"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/ledger"
	"github.com/Danielrp551/ruki-station/internal/seal"
)

// countingWriter counts what is written to it and keeps nothing.
type countingWriter struct{ n int64 }

func (c *countingWriter) Write(b []byte) (int, error) {
	c.n += int64(len(b))
	return len(b), nil
}

// The server takes, by default, the largest blob a machine writes: a file of
// the largest size synchronized that does not compress, sealed as the
// workspace class seals it, padded past 64 MiB. Found by the review of the
// workspace engine: the default took memory's blobs only, and such a file
// was refused for good.
func TestTheServerTakesTheLargestBlob(t *testing.T) {
	t.Parallel()
	size := blobLimit
	// Random bytes, the same at every read whatever its size, as no codec
	// can shrink.
	content := func() io.Reader {
		return io.LimitReader(mrand.NewChaCha8([32]byte{7}), size)
	}
	h := sha256.New()
	if _, err := io.Copy(h, content()); err != nil {
		t.Fatal(err)
	}
	var sum [sha256.Size]byte
	h.Sum(sum[:0])
	var key seal.EpochKey
	name := ledger.BlobNameV2("0123456789abcdef0123456789abcdef", key, sum, "")
	var out countingWriter
	if _, err := ledger.SealBlobV2(key, 1, name, &out, content(), size, sum); err != nil {
		t.Fatal(err)
	}
	if out.n <= ledger.SealedLimit(size) {
		t.Errorf("the blob holds %d bytes, no more than memory's limit %d: the case is not tested", out.n, ledger.SealedLimit(size))
	}
	if out.n > defaultMaxObject {
		t.Errorf("the largest blob holds %d bytes, more than the %d a server takes by default", out.n, defaultMaxObject)
	}
	t.Logf("the largest blob holds %d bytes; a server takes %d", out.n, defaultMaxObject)
}
