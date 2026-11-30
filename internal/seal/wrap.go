package seal

import (
	"bytes"
	"errors"
	"fmt"
	"io"

	"filippo.io/age"
)

// Wrap seals the epoch key for one machine, with age to the machine's
// hybrid recipient: ML-KEM-768 with X25519, which age calls its standard key
// because what it seals stays safe against a quantum computer built later.
// Wraps are kept on the remote for as long as the epoch lasts, which is
// exactly what an attacker who records now to decrypt later would want.
//
// Anyone who knows a machine's recipient can make a wrap for it, since age
// does not say who made one (words.filippo.io/dispatches/age-authentication).
// Whoever stores a wrap must sign it, and whoever reads one must check the
// signature of an enrolled machine first.
func Wrap(key EpochKey, to *age.HybridRecipient) ([]byte, error) {
	var out bytes.Buffer
	w, err := age.Encrypt(&out, to)
	if err != nil {
		return nil, fmt.Errorf("seal: wrapping the epoch key: %w", err)
	}
	if _, err := w.Write(key[:]); err != nil {
		return nil, fmt.Errorf("seal: wrapping the epoch key: %w", err)
	}
	if err := w.Close(); err != nil {
		return nil, fmt.Errorf("seal: wrapping the epoch key: %w", err)
	}
	return out.Bytes(), nil
}

// ErrUnwrap reports a wrap that does not open with this machine's identity,
// was altered, or holds something other than an epoch key.
var ErrUnwrap = errors.New("seal: the wrap does not hold an epoch key for this machine")

// Unwrap returns the epoch key a wrap holds for the machine with identity.
func Unwrap(wrapped []byte, with *age.HybridIdentity) (EpochKey, error) {
	var key EpochKey
	r, err := age.Decrypt(bytes.NewReader(wrapped), with)
	if err != nil {
		return key, fmt.Errorf("%w: %w", ErrUnwrap, err)
	}
	// Read one byte past a key, and to the end of the stream: age checks
	// the last chunk only there, and a longer payload is not a key.
	got, err := io.ReadAll(io.LimitReader(r, int64(len(key))+1))
	if err != nil {
		return key, fmt.Errorf("%w: %w", ErrUnwrap, err)
	}
	if len(got) != len(key) {
		return key, fmt.Errorf("%w: it holds %d bytes", ErrUnwrap, len(got))
	}
	copy(key[:], got)
	return key, nil
}
