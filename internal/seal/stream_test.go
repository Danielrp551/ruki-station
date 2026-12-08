package seal

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"

	"filippo.io/age"
	"golang.org/x/crypto/chacha20poly1305"
)

func sealStream(t *testing.T, key EpochKey, content []byte, context ...string) []byte {
	t.Helper()
	var out bytes.Buffer
	w, err := Stream(key, &out, context...)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func openStreamAll(key EpochKey, sealed []byte, context ...string) ([]byte, error) {
	r, err := OpenStream(key, bytes.NewReader(sealed), context...)
	if err != nil {
		return nil, err
	}
	return io.ReadAll(r)
}

func TestStreamsOpenAtEverySize(t *testing.T) {
	t.Parallel()
	for _, n := range []int{0, 1, 64<<10 - 1, 64 << 10, 64<<10 + 1, 3<<20 + 7} {
		content := sequence(byte(n), n)
		sealed := sealStream(t, referenceKey, content, referenceContext...)
		if !bytes.HasPrefix(sealed, []byte("age-encryption.org/v1\n")) {
			t.Errorf("%d bytes: not an age file: %q", n, sealed[:min(len(sealed), 30)])
		}
		got, err := openStreamAll(referenceKey, sealed, referenceContext...)
		if err != nil || !bytes.Equal(got, content) {
			t.Errorf("%d bytes: opened %d bytes, %v", n, len(got), err)
		}
		if again := sealStream(t, referenceKey, content, referenceContext...); bytes.Equal(again, sealed) {
			t.Errorf("%d bytes: two seals are the same: the file key is not drawn anew", n)
		}
	}
}

func TestAStreamOpensOnlyWithItsKeyAndContext(t *testing.T) {
	t.Parallel()
	sealed := sealStream(t, referenceKey, referenceText, referenceContext...)
	other := append([]string{}, referenceContext...)
	other[3] = "blobs/m1/0b"
	for name, open := range map[string]func() ([]byte, error){
		"another key":     func() ([]byte, error) { return openStreamAll(EpochKey{}, sealed, referenceContext...) },
		"another name":    func() ([]byte, error) { return openStreamAll(referenceKey, sealed, other...) },
		"no context":      func() ([]byte, error) { return openStreamAll(referenceKey, sealed) },
		"a context split": func() ([]byte, error) { return openStreamAll(referenceKey, sealed, "blob", "1", "m1blobs/m1/0a") },
	} {
		if got, err := open(); !errors.Is(err, ErrOpen) {
			t.Errorf("%s: opened %q, %v", name, got, err)
		}
	}
	// What Seal made does not open as a stream, nor a stream with Open.
	if _, err := openStreamAll(referenceKey, Seal(referenceKey, referenceText, referenceContext...), referenceContext...); !errors.Is(err, ErrOpen) {
		t.Errorf("a sealed object opened as a stream: %v", err)
	}
	if _, err := Open(referenceKey, sealed, referenceContext...); err == nil {
		t.Error("a stream opened as a sealed object")
	}
}

// Any byte changed, any cut, anything added: the stream does not open, and
// what Read gave before the error is never all of it.
func TestAStreamAlteredDoesNotOpen(t *testing.T) {
	t.Parallel()
	content := sequence(0x10, 200<<10) // four chunks
	sealed := sealStream(t, referenceKey, content, referenceContext...)
	header := bytes.Index(sealed, []byte("\n--- ")) + 1
	for _, at := range []int{0, 25, header - 2, header + 5, len(sealed) / 2, len(sealed) - 1} {
		changed := bytes.Clone(sealed)
		changed[at] ^= 0x01
		if got, err := openStreamAll(referenceKey, changed, referenceContext...); !errors.Is(err, ErrOpen) || bytes.Equal(got, content) {
			t.Errorf("byte %d changed: opened %d bytes, %v", at, len(got), err)
		}
	}
	chunk := 64<<10 + 16
	payload := len(sealed) - (4*16 + len(content)) // where the payload's nonce starts
	for _, cut := range []int{len(sealed) - 1, len(sealed) - 17, payload + 16 + chunk, payload + 16 + 2*chunk, payload + 16, header} {
		got, err := openStreamAll(referenceKey, sealed[:cut], referenceContext...)
		if err == nil || bytes.Equal(got, content) {
			t.Errorf("cut at %d of %d: opened %d bytes, %v", cut, len(sealed), len(got), err)
		}
	}
	if got, err := openStreamAll(referenceKey, append(bytes.Clone(sealed), 0), referenceContext...); err == nil {
		t.Errorf("a byte added: opened %d bytes", len(got))
	}
	// Two chunks swapped.
	swapped := bytes.Clone(sealed)
	first := payload + 16
	copy(swapped[first:], sealed[first+chunk:first+2*chunk])
	copy(swapped[first+chunk:], sealed[first:first+chunk])
	if got, err := openStreamAll(referenceKey, swapped, referenceContext...); err == nil || bytes.Equal(got, content) {
		t.Errorf("chunks swapped: opened %d bytes, %v", len(got), err)
	}
}

// A stream not closed has no last chunk, and does not open.
func TestAStreamNotClosedDoesNotOpen(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	w, err := Stream(referenceKey, &out, referenceContext...)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(sequence(1, 100<<10)); err != nil {
		t.Fatal(err)
	}
	if _, err := openStreamAll(referenceKey, out.Bytes(), referenceContext...); err == nil {
		t.Error("a stream not closed opened")
	}
}

// anotherRecipient writes a stanza of a kind of its own, as another sender's
// recipient would beside ours. Since age 1.4.0 a legacy X25519 key is
// generated only by a deprecated function, and a hybrid one cannot stand
// beside a recipient with no labels, as ours.
type anotherRecipient struct{}

func (anotherRecipient) Wrap([]byte) ([]*age.Stanza, error) {
	return []*age.Stanza{{Type: "another", Args: []string{"x"}, Body: make([]byte, 32)}}, nil
}

// A header with another stanza beside ours was not sealed here.
func TestAStreamWithAnotherRecipientIsRefused(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	w, err := age.Encrypt(&out, newStreamKey(referenceKey, referenceContext), anotherRecipient{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(referenceText); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if got, err := openStreamAll(referenceKey, out.Bytes(), referenceContext...); !errors.Is(err, ErrOpen) {
		t.Errorf("opened %q, %v", got, err)
	}
}

// referenceStream is testdata/stream.age: a stream this version sealed, with
// referenceKey and referenceContext, of streamContent. testdata/
// stream_reference.py, a second implementation of age's format and of the
// stanza, opens it and prints the SHA-256 of what it holds: the value below.
// A change that would make streams already on a remote unreadable fails here.
const referenceStreamSum = "b532f981983844a454648d804ee4d05547709b15bf728b7b7a441e94aedbc2e0"

func streamContent() []byte { return sequence(0x21, 70<<10) }

func TestWhatThisVersionStreamedStillOpens(t *testing.T) {
	t.Parallel()
	sealed, err := os.ReadFile("testdata/stream.age")
	if os.IsNotExist(err) && os.Getenv("RUKI_WRITE_TESTDATA") != "" {
		sealed = sealStream(t, referenceKey, streamContent(), referenceContext...)
		if err := os.WriteFile("testdata/stream.age", sealed, 0o600); err != nil {
			t.Fatal(err)
		}
		err = nil
	}
	if err != nil {
		t.Fatal(err)
	}
	got, err := openStreamAll(referenceKey, sealed, referenceContext...)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(got)
	if !bytes.Equal(got, streamContent()) || hex.EncodeToString(sum[:]) != referenceStreamSum {
		t.Errorf("opened %d bytes, SHA-256 %x", len(got), sum)
	}
	if !strings.Contains(string(sealed[:200]), "-> "+streamStanza+"\n") {
		t.Errorf("no %s stanza in the header", streamStanza)
	}
}

func TestStreamsAndNamesUseKeysOfTheirOwn(t *testing.T) {
	t.Parallel()
	seen := map[string]string{}
	for _, use := range []string{"seal", "name", "record", "stream", "name/blob", "name/blob-v2"} {
		k := hex.EncodeToString(referenceKey.derive(use))
		if other, ok := seen[k]; ok {
			t.Errorf("%q and %q derive the same key", use, other)
		}
		seen[k] = use
	}
	hash := sha256.Sum256(referenceText)
	if NameOf(referenceKey, "blob-v2", hash[:]) == Name(referenceKey, hash[:]) {
		t.Error("NameOf and Name name the same parts alike")
	}
	if NameOf(referenceKey, "blob-v2", hash[:]) == NameOf(referenceKey, "other", hash[:]) {
		t.Error("NameOf does not depend on the use")
	}
	if NameOf(referenceKey, "blob-v2", []byte("ab"), []byte("c")) == NameOf(referenceKey, "blob-v2", []byte("a"), []byte("bc")) {
		t.Error("NameOf joins two lists of parts the same")
	}
}

// stanzaOf returns the body of a stream's stanza.
func stanzaOf(t *testing.T, sealed []byte) []byte {
	t.Helper()
	lines := strings.Split(string(sealed[:min(len(sealed), 300)]), "\n")
	if lines[1] != "-> "+streamStanza {
		t.Fatalf("no stanza: %q", lines[1])
	}
	// The body comes in lines of 64 characters, the last shorter.
	var text string
	for _, line := range lines[2:] {
		text += line
		if len(line) < 64 {
			break
		}
	}
	body, err := base64.RawStdEncoding.DecodeString(text)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

// The file key is wrapped under the stream's own key, bound to the context,
// with a nonce drawn anew each time: a nonce used twice under one key would
// give away the file keys.
func TestTheFileKeyIsWrappedUnderAKeyOfItsOwn(t *testing.T) {
	t.Parallel()
	a := stanzaOf(t, sealStream(t, referenceKey, referenceText, referenceContext...))
	b := stanzaOf(t, sealStream(t, referenceKey, referenceText, referenceContext...))
	if bytes.Equal(a[:24], b[:24]) {
		t.Error("two wraps share a nonce")
	}
	open := func(use string) error {
		aead, err := chacha20poly1305.NewX(referenceKey.derive(use))
		if err != nil {
			t.Fatal(err)
		}
		_, err = aead.Open(nil, a[:24], a[24:], additional(referenceContext))
		return err
	}
	if err := open("stream"); err != nil {
		t.Errorf("the stanza does not open with the stream key: %v", err)
	}
	if err := open("seal"); err == nil {
		t.Error("the stanza opens with Seal's key")
	}
}

// A header the remote made, with a stanza of ours of any body, is refused,
// and never makes the reader panic: age asks the identity for the file key
// before it checks the header's MAC.
func TestAHeaderTheRemoteMadeIsRefused(t *testing.T) {
	t.Parallel()
	for _, body := range [][]byte{nil, {1}, bytes.Repeat([]byte{7}, 23), bytes.Repeat([]byte{7}, 24), bytes.Repeat([]byte{7}, 56), bytes.Repeat([]byte{7}, 200)} {
		header := "age-encryption.org/v1\n-> " + streamStanza + "\n" + base64.RawStdEncoding.EncodeToString(body) + "\n--- " +
			base64.RawStdEncoding.EncodeToString(make([]byte, 32)) + "\n"
		forged := append([]byte(header), make([]byte, 16+32)...)
		if got, err := openStreamAll(referenceKey, forged, referenceContext...); !errors.Is(err, ErrOpen) {
			t.Errorf("a body of %d bytes: opened %q, %v", len(body), got, err)
		}
	}
}

// The second implementation opens testdata/stream.age, as the sum pinned
// above says, when a Python with "cryptography" is here.
func TestTheReferenceOpensTheStream(t *testing.T) {
	t.Parallel()
	var py string
	for _, name := range []string{"python3", "python"} {
		if path, err := exec.LookPath(name); err == nil && exec.CommandContext(t.Context(), path, "-I", "-c", "import cryptography").Run() == nil {
			py = path
			break
		}
	}
	if py == "" {
		t.Skip("no Python with cryptography")
	}
	out, err := exec.CommandContext(t.Context(), py, "-I", "testdata/stream_reference.py").CombinedOutput()
	if err != nil || !strings.Contains(string(out), "sha256: "+referenceStreamSum) {
		t.Errorf("%v: %s", err, out)
	}
}

// brokenAfter fails once n bytes have been read from it.
type brokenAfter struct {
	r    io.Reader
	n    int
	err  error
	past int
}

func (b *brokenAfter) Read(p []byte) (int, error) {
	if b.past >= b.n {
		return 0, b.err
	}
	k, err := b.r.Read(p[:min(len(p), b.n-b.past)])
	b.past += k
	return k, err
}

// An error reading the stream, wherever it falls, is returned as it is and
// is never taken for a stream altered (found by the review: a connection
// reset read as ErrOpen).
func TestAStreamThatCannotBeReadIsNotAltered(t *testing.T) {
	t.Parallel()
	sealed := sealStream(t, referenceKey, sequence(3, 200<<10), referenceContext...)
	reset := errors.New("connection reset")
	for _, at := range []int{0, 30, 150, 1000, 70 << 10, len(sealed) - 1} {
		r, err := OpenStream(referenceKey, &brokenAfter{r: bytes.NewReader(sealed), n: at, err: reset}, referenceContext...)
		if err == nil {
			_, err = io.ReadAll(r)
		}
		if !errors.Is(err, reset) || errors.Is(err, ErrOpen) {
			t.Errorf("failing at %d: %v", at, err)
		}
	}
}
