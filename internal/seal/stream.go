package seal

import (
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"
	"io"

	"filippo.io/age"
	"golang.org/x/crypto/chacha20poly1305"
)

// A sealed stream is an age file (age-encryption.org/v1) whose file key is
// wrapped under a key derived from the epoch key and bound to a context, as
// Seal's objects are. age encrypts the payload in chunks of 64 KiB (its
// STREAM construction), each authenticated and the last marked as last: a
// stream altered, cut short, reordered or grown does not open, and neither
// sealing nor opening holds more than a chunk. Each stream has its own file
// key, drawn at random by age, so no nonce is ever used twice.
//
// age's own recipients are not used: the key is the epoch's, shared by the
// enrolled machines, and the context is what binds a stream to its name.

// streamStanza is the type of the stanza, in a stream's header, that holds
// its file key.
const streamStanza = "ruki-stream"

// fileKeySize is the size of the file key age draws for each stream.
const fileKeySize = 16

// streamKey wraps and unwraps the file keys of streams sealed with one key
// in one context. It is both an age.Recipient and an age.Identity.
type streamKey struct {
	aead    cipher.AEAD
	context []byte
}

func newStreamKey(key EpochKey, context []string) streamKey {
	aead, err := chacha20poly1305.NewX(key.derive("stream"))
	if err != nil {
		panic(fmt.Sprintf("seal: %v", err)) // only for a key of the wrong size
	}
	return streamKey{aead: aead, context: additional(context)}
}

// Wrap seals the file key under the stream key, bound to the context.
func (k streamKey) Wrap(fileKey []byte) ([]*age.Stanza, error) {
	nonce := make([]byte, chacha20poly1305.NonceSizeX, chacha20poly1305.NonceSizeX+len(fileKey)+chacha20poly1305.Overhead)
	rand.Read(nonce)
	return []*age.Stanza{{Type: streamStanza, Body: k.aead.Seal(nonce, nonce, fileKey, k.context)}}, nil
}

// Unwrap opens the file key of a header holding exactly one stanza, of this
// kind: one with others was not sealed here.
func (k streamKey) Unwrap(stanzas []*age.Stanza) ([]byte, error) {
	if len(stanzas) != 1 || stanzas[0].Type != streamStanza || len(stanzas[0].Args) != 0 {
		return nil, age.ErrIncorrectIdentity
	}
	body := stanzas[0].Body
	if len(body) != chacha20poly1305.NonceSizeX+fileKeySize+chacha20poly1305.Overhead {
		return nil, age.ErrIncorrectIdentity
	}
	fileKey, err := k.aead.Open(nil, body[:chacha20poly1305.NonceSizeX], body[chacha20poly1305.NonceSizeX:], k.context)
	if err != nil {
		return nil, age.ErrIncorrectIdentity
	}
	return fileKey, nil
}

// Stream returns a writer that seals what is written to it into dst,
// bound to context, which OpenStream must be given unchanged. Close writes
// the last chunk: a stream not closed does not open.
func Stream(key EpochKey, dst io.Writer, context ...string) (io.WriteCloser, error) {
	w, err := age.Encrypt(dst, newStreamKey(key, context))
	if err != nil {
		return nil, fmt.Errorf("seal: %w", err)
	}
	return w, nil
}

// OpenStream returns a reader of what a stream Stream made with key and
// context holds. A stream that does not open with them, or that was
// altered, is an error wrapping ErrOpen, from OpenStream for its header and
// from Read for its chunks; Read returns io.EOF only once the last chunk,
// marked as such, has been read and checked. An error reading src is
// returned as it is, never as ErrOpen: a connection that fails is not a
// stream altered (found by the review).
func OpenStream(key EpochKey, src io.Reader, context ...string) (io.Reader, error) {
	in := &source{r: src}
	r, err := age.Decrypt(in, newStreamKey(key, context))
	if err != nil {
		return nil, in.blame(err)
	}
	return openStream{r: r, in: in}, nil
}

type openStream struct {
	r  io.Reader
	in *source
}

func (s openStream) Read(p []byte) (int, error) {
	n, err := s.r.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		err = s.in.blame(err)
	}
	return n, err
}

// source keeps the first error reading a stream gave, other than its end.
type source struct {
	r   io.Reader
	err error
}

func (s *source) Read(p []byte) (int, error) {
	n, err := s.r.Read(p)
	if err != nil && !errors.Is(err, io.EOF) && s.err == nil {
		s.err = err
	}
	return n, err
}

// blame returns what err, from age, is: the error reading the stream when
// there was one, else a stream that does not open.
func (s *source) blame(err error) error {
	if s.err != nil {
		return fmt.Errorf("seal: reading the stream: %w", s.err)
	}
	return fmt.Errorf("%w: %w", ErrOpen, err)
}
