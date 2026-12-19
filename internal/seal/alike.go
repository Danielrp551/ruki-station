package seal

import (
	"crypto/hmac"
	"crypto/sha256"
	"fmt"

	"golang.org/x/crypto/chacha20poly1305"
)

// Alike seals plaintext for use, bound to context, as Seal does but that
// the same plaintext, for the same use and context and under the same key, is
// sealed to the same bytes: two machines that seal it apart write one object.
// The nonce is a MAC of the context and the plaintext under a key of its own,
// so two that differ never share one; what it tells to whoever lacks the key
// is that two objects hold the same, which their names told already.
func Alike(key EpochKey, use string, plaintext []byte, context ...string) []byte {
	mac := hmac.New(sha256.New, key.derive("alike-nonce/"+use))
	mac.Write(additional(context))
	mac.Write(bind(plaintext))
	nonce := mac.Sum(nil)[:chacha20poly1305.NonceSizeX]
	aead, err := chacha20poly1305.NewX(key.derive("alike/" + use))
	if err != nil {
		panic(fmt.Sprintf("seal: %v", err)) // only for a key of the wrong size
	}
	out := append(make([]byte, 0, overhead+len(plaintext)), version)
	out = append(out, nonce...)
	return aead.Seal(out, nonce, plaintext, additional(context))
}

// OpenAlike returns the plaintext of an object Alike made with key, use
// and context.
func OpenAlike(key EpochKey, use string, sealed []byte, context ...string) ([]byte, error) {
	if len(sealed) < overhead {
		return nil, fmt.Errorf("%w: it is %d bytes, shorter than any sealed object", ErrOpen, len(sealed))
	}
	if sealed[0] != version {
		return nil, fmt.Errorf("seal: the object was sealed by construction %d, and this program knows only %d", sealed[0], version)
	}
	aead, err := chacha20poly1305.NewX(key.derive("alike/" + use))
	if err != nil {
		panic(fmt.Sprintf("seal: %v", err)) // only for a key of the wrong size
	}
	plaintext, err := aead.Open(nil, sealed[1:1+chacha20poly1305.NonceSizeX], sealed[1+chacha20poly1305.NonceSizeX:], additional(context))
	if err != nil {
		return nil, ErrOpen
	}
	return plaintext, nil
}
