// Package seal is the cryptography of a remote. An epoch key, shared by
// every enrolled machine, is stored on the remote only wrapped for each of
// them; what a machine publishes is sealed with it and bound to where it
// belongs; objects get keyed names that reveal nothing of their content; and
// signatures say which machine wrote what.
//
// The epoch key never seals anything itself. Each use gets its own key,
// derived with HKDF-SHA256 under a label that names the use.
package seal

import (
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"

	"golang.org/x/crypto/chacha20poly1305"
)

// EpochKey is the secret the enrolled machines share during one epoch. A new
// epoch, with a new key, starts whenever a machine leaves.
type EpochKey [32]byte

// NewEpochKey returns a key drawn from the system's secure random source.
func NewEpochKey() EpochKey {
	var k EpochKey
	rand.Read(k[:])
	return k
}

// labelPrefix starts every label: keys derived for one use, and signatures
// made for one purpose, never serve another, nor another program's.
const labelPrefix = "ruki-station/v1/"

// derive returns the key for one use of k.
func (k EpochKey) derive(use string) []byte {
	key, err := hkdf.Key(sha256.New, k[:], nil, labelPrefix+use, chacha20poly1305.KeySize)
	if err != nil {
		// HKDF refuses only keys longer than 255 hashes.
		panic(fmt.Sprintf("seal: deriving a %d-byte key: %v", chacha20poly1305.KeySize, err))
	}
	return key
}

// version is the first byte of everything Seal returns. A reader refuses
// any other, so a remote written by a newer construction is never misread.
const version = 1

// overhead is what Seal adds to a plaintext: the version, the nonce and the
// authentication tag.
const overhead = 1 + chacha20poly1305.NonceSizeX + chacha20poly1305.Overhead

// ErrOpen reports a sealed object that does not open: altered, sealed with
// another key, or opened in another context than it was sealed for.
var ErrOpen = errors.New("seal: the object does not open with this key in this context")

// Seal encrypts and authenticates plaintext with XChaCha20-Poly1305 and
// binds it to context, which Open must be given unchanged: what kind of
// object it is, the epoch, the machine, its name. An object copied to
// another name, machine or epoch then does not open there.
//
// The 24-byte nonce is drawn at random, which is safe at any number of
// objects; no counter is kept, since a machine restored from a backup would
// reuse it.
func Seal(key EpochKey, plaintext []byte, context ...string) []byte {
	var nonce [chacha20poly1305.NonceSizeX]byte
	rand.Read(nonce[:])
	return sealWithNonce(key, nonce, plaintext, context)
}

func sealWithNonce(key EpochKey, nonce [chacha20poly1305.NonceSizeX]byte, plaintext []byte, context []string) []byte {
	aead := newAEAD(key)
	out := make([]byte, 0, overhead+len(plaintext))
	out = append(out, version)
	out = append(out, nonce[:]...)
	return aead.Seal(out, nonce[:], plaintext, additional(context))
}

// Open returns the plaintext of an object Seal made with key and context.
func Open(key EpochKey, sealed []byte, context ...string) ([]byte, error) {
	if len(sealed) < overhead {
		return nil, fmt.Errorf("%w: it is %d bytes, shorter than any sealed object", ErrOpen, len(sealed))
	}
	if sealed[0] != version {
		return nil, fmt.Errorf("seal: the object was sealed by construction %d, and this program knows only %d", sealed[0], version)
	}
	nonce := sealed[1 : 1+chacha20poly1305.NonceSizeX]
	plaintext, err := newAEAD(key).Open(nil, nonce, sealed[1+chacha20poly1305.NonceSizeX:], additional(context))
	if err != nil {
		return nil, ErrOpen
	}
	return plaintext, nil
}

func newAEAD(key EpochKey) cipher.AEAD {
	aead, err := chacha20poly1305.NewX(key.derive("seal"))
	if err != nil {
		panic(fmt.Sprintf("seal: %v", err)) // only for a key of the wrong size
	}
	return aead
}

// additional is the data authenticated along with a sealed object: the
// version, then the context.
func additional(context []string) []byte {
	parts := make([][]byte, len(context))
	for i, c := range context {
		parts[i] = []byte(c)
	}
	return append([]byte{version}, bind(parts...)...)
}

// NameOf returns a name for parts, taken as what use says they are, that is
// the same for the same parts under the same epoch key and reveals nothing
// of them to whoever lacks the key: HMAC-SHA256 under a key derived for use,
// of the parts length-prefixed, in lower-case hex. Names for one use are
// never names for another, nor Name's.
func NameOf(key EpochKey, use string, parts ...[]byte) string {
	mac := hmac.New(sha256.New, key.derive("name/"+use))
	mac.Write(bind(parts...))
	return hex.EncodeToString(mac.Sum(nil))
}

// Name returns a name for content that is the same for the same content
// under the same epoch key and reveals nothing of it to whoever lacks the
// key: HMAC-SHA256 under a key of its own, in lower-case hex.
func Name(key EpochKey, content []byte) string {
	mac := hmac.New(sha256.New, key.derive("name"))
	mac.Write(content)
	return hex.EncodeToString(mac.Sum(nil))
}

// Digest returns the SHA-256 of parts taken as what purpose says they are,
// for naming things by content where no key is involved: the fingerprint of
// a machine's public keys, the chain of a log. Parts are length-prefixed, so
// no two lists of parts have the same digest by being joined the same.
func Digest(purpose string, parts ...[]byte) [sha256.Size]byte {
	all := append([][]byte{[]byte(labelPrefix + "digest"), []byte(purpose)}, parts...)
	return sha256.Sum256(bind(all...))
}

// Sign signs msg with Ed25519 as what purpose says it is, so a signature made
// for one kind of object is never valid for another.
func Sign(key ed25519.PrivateKey, purpose string, msg []byte) []byte {
	return ed25519.Sign(key, signed(purpose, msg))
}

// Verify tells whether sig is key's signature of msg made for purpose. A key
// or a signature of the wrong length is not valid; it is never a panic.
func Verify(key ed25519.PublicKey, purpose string, msg, sig []byte) bool {
	if len(key) != ed25519.PublicKeySize || len(sig) != ed25519.SignatureSize {
		return false
	}
	return ed25519.Verify(key, signed(purpose, msg), sig)
}

func signed(purpose string, msg []byte) []byte {
	return bind([]byte(labelPrefix+"sign"), []byte(purpose), msg)
}

// bind joins parts so that no two different lists of parts join the same:
// each is preceded by its length as a uvarint.
func bind(parts ...[]byte) []byte {
	var out []byte
	for _, p := range parts {
		out = binary.AppendUvarint(out, uint64(len(p)))
		out = append(out, p...)
	}
	return out
}
