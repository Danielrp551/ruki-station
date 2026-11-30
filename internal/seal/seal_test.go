package seal

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"testing"
)

// The vectors below were computed by testdata/reference.py, a second
// implementation built on the Python "cryptography" package and an HChaCha20
// written from its specification and checked against the test vector of
// draft-irtf-cfrg-xchacha-03. They pin the construction: a change that would
// make objects already on a remote unreadable fails here.
var (
	referenceKey     = EpochKey(sequence(0x00, 32))
	referenceNonce   = [24]byte(sequence(0x40, 24))
	referenceContext = []string{"blob", "1", "m1", "blobs/m1/0a"}
	referenceText    = []byte("---\nname: notes\n---\nA memory line.\n")
)

const (
	referenceSealed = "01404142434445464748494a4b4c4d4e4f5051525354555657" +
		"09c79c6035250e621aa9b29b753cd667476725de7c4cef86640ffb979f5cc47cc90843ba874b11f73feff06d2f74e3eac377a2"
	referenceName      = "588e92e981655864c522f71f41dea1ec17249eba137781e827c5103070588855"
	referenceDigest    = "d672b495125d956dbda8ccb40242e09dbbbf35565aab49a884138ac46a440b78"
	referenceSignature = "e6dbab262cb31cc7548e7f62e6400ba0855dd213a36791f419ffd5f7c3ef8309" +
		"572c794ae38e6a9140bc48e76265742056ea230abfe6b000f7999df2de4df80b"
)

func sequence(from byte, n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = from + byte(i)
	}
	return b
}

func mustHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestSealMatchesTheReferenceImplementation(t *testing.T) {
	t.Parallel()
	got := sealWithNonce(referenceKey, referenceNonce, referenceText, referenceContext)
	if hex.EncodeToString(got) != referenceSealed {
		t.Errorf("sealed\n got %x\nwant %s", got, referenceSealed)
	}
	if got := Name(referenceKey, referenceText); got != referenceName {
		t.Errorf("Name = %s, want %s", got, referenceName)
	}
	if got := Digest("log record", []byte("previous"), []byte("record")); hex.EncodeToString(got[:]) != referenceDigest {
		t.Errorf("Digest = %x, want %s", got, referenceDigest)
	}
	signer := ed25519.NewKeyFromSeed(sequence(0xA0, 32))
	if got := Sign(signer, "log record", []byte("record bytes")); hex.EncodeToString(got) != referenceSignature {
		t.Errorf("signature\n got %x\nwant %s", got, referenceSignature)
	}
}

// What version 1 sealed opens, whatever later versions of this program do.
func TestWhatVersionOneSealedStillOpens(t *testing.T) {
	t.Parallel()
	got, err := Open(referenceKey, mustHex(t, referenceSealed), referenceContext...)
	if err != nil || !bytes.Equal(got, referenceText) {
		t.Errorf("Open = %q, %v", got, err)
	}
	signer := ed25519.NewKeyFromSeed(sequence(0xA0, 32))
	if !Verify(signer.Public().(ed25519.PublicKey), "log record", []byte("record bytes"), mustHex(t, referenceSignature)) {
		t.Error("the reference signature does not verify")
	}
}

func TestSealsDifferAndOpen(t *testing.T) {
	t.Parallel()
	key := NewEpochKey()
	if key == (EpochKey{}) || key == NewEpochKey() {
		t.Fatal("epoch keys are not random")
	}
	a, b := Seal(key, referenceText, "blob"), Seal(key, referenceText, "blob")
	if bytes.Equal(a, b) {
		t.Error("two seals of the same plaintext are equal: the nonce is not random")
	}
	if len(a) != len(referenceText)+overhead {
		t.Errorf("a seal is %d bytes, want %d", len(a), len(referenceText)+overhead)
	}
	for _, s := range [][]byte{a, b} {
		if got, err := Open(key, s, "blob"); err != nil || !bytes.Equal(got, referenceText) {
			t.Errorf("Open = %q, %v", got, err)
		}
	}
	empty := Seal(key, nil)
	if got, err := Open(key, empty); err != nil || len(got) != 0 {
		t.Errorf("an empty plaintext opened as %q, %v", got, err)
	}
}

// Any change to a sealed object, the key or the context makes it not open.
func TestAnythingChangedDoesNotOpen(t *testing.T) {
	t.Parallel()
	sealed := mustHex(t, referenceSealed)
	for i := range sealed {
		for _, bit := range []byte{0x01, 0x80} {
			altered := slices.Clone(sealed)
			altered[i] ^= bit
			if _, err := Open(referenceKey, altered, referenceContext...); err == nil {
				t.Fatalf("flipping bit %#x of byte %d still opens", bit, i)
			}
		}
	}
	for n := range len(sealed) {
		if _, err := Open(referenceKey, sealed[:n], referenceContext...); err == nil {
			t.Fatalf("the first %d bytes open", n)
		}
	}
	if _, err := Open(referenceKey, append(slices.Clone(sealed), 0), referenceContext...); err == nil {
		t.Error("a byte appended still opens")
	}
	other := referenceKey
	other[31] ^= 1
	if _, err := Open(other, sealed, referenceContext...); !errors.Is(err, ErrOpen) {
		t.Errorf("another key = %v, want ErrOpen", err)
	}
	fresh := Seal(referenceKey, referenceText, referenceContext...)
	if got, err := Open(referenceKey, fresh, referenceContext...); err != nil || !bytes.Equal(got, referenceText) {
		t.Fatalf("a fresh seal does not open in its own context: %q, %v", got, err)
	}
	for _, context := range [][]string{
		nil,
		{"blob", "1", "m1"},
		{"blob", "1", "m1", "blobs/m1/0a", ""},
		{"blob", "2", "m1", "blobs/m1/0a"},
		{"blob", "1", "m2", "blobs/m1/0a"},
		{"blob", "1", "m1", "blobs/m1/0b"},
		{"record", "1", "m1", "blobs/m1/0a"},
		// The same characters split differently.
		{"blob1", "m1", "blobs/m1/0a"},
		{"blob", "1m1", "blobs/m1/0a"},
		{"blob", "1", "m1blobs/m1/0a"},
		{strings.Join(referenceContext, "")},
	} {
		for _, s := range [][]byte{sealed, fresh} {
			if _, err := Open(referenceKey, s, context...); !errors.Is(err, ErrOpen) {
				t.Errorf("context %q = %v, want ErrOpen", context, err)
			}
		}
	}
}

func TestAnUnknownVersionIsNamed(t *testing.T) {
	t.Parallel()
	sealed := mustHex(t, referenceSealed)
	sealed[0] = 2
	_, err := Open(referenceKey, sealed, referenceContext...)
	if err == nil || !strings.Contains(err.Error(), "construction 2") {
		t.Errorf("Open of version 2 = %v, want an error naming it", err)
	}
}

// Every use of the epoch key has a key of its own.
func TestUsesNeverShareAKey(t *testing.T) {
	t.Parallel()
	seen := map[string]string{}
	for _, use := range []string{"seal", "name", "record", "Seal", "seal "} {
		k := hex.EncodeToString(referenceKey.derive(use))
		if other, ok := seen[k]; ok {
			t.Errorf("%q and %q derive the same key", use, other)
		}
		seen[k] = use
	}
	if Name(referenceKey, referenceText) == Name(EpochKey{}, referenceText) {
		t.Error("a name does not depend on the key")
	}
	if Name(referenceKey, referenceText) == Name(referenceKey, append(slices.Clone(referenceText), ' ')) {
		t.Error("a name does not depend on the content")
	}
}

func TestSignaturesAreBoundToKeyPurposeAndMessage(t *testing.T) {
	t.Parallel()
	priv := ed25519.NewKeyFromSeed(sequence(0xA0, 32))
	pub := priv.Public().(ed25519.PublicKey)
	otherPub := ed25519.NewKeyFromSeed(sequence(0x10, 32)).Public().(ed25519.PublicKey)
	msg := []byte("record bytes")
	sig := Sign(priv, "log record", msg)
	if !Verify(pub, "log record", msg, sig) {
		t.Fatal("a signature does not verify")
	}
	altered := slices.Clone(sig)
	altered[10] ^= 1
	for name, ok := range map[string]bool{
		"other purpose":   Verify(pub, "membership", msg, sig),
		"purpose prefix":  Verify(pub, "log recor", msg, sig),
		"other message":   Verify(pub, "log record", []byte("record bytez"), sig),
		"other key":       Verify(otherPub, "log record", msg, sig),
		"altered":         Verify(pub, "log record", msg, altered),
		"short signature": Verify(pub, "log record", msg, sig[:63]),
		"short key":       Verify(pub[:31], "log record", msg, sig),
		"no key":          Verify(nil, "log record", msg, sig),
		// The purpose and the message cannot trade characters.
		"moved boundary": Verify(pub, "log recordr", []byte("ecord bytes"), sig),
	} {
		if ok {
			t.Errorf("%s verifies", name)
		}
	}
	// A plain Ed25519 signature of the message is not one of these.
	if Verify(pub, "log record", msg, ed25519.Sign(priv, msg)) {
		t.Error("a signature made without a purpose verifies")
	}
}

func TestBindNeverJoinsTwoListsTheSame(t *testing.T) {
	t.Parallel()
	lists := [][][]byte{
		{}, {{}}, {{}, {}}, {[]byte("a")}, {[]byte("a"), {}}, {{}, []byte("a")},
		{[]byte("ab")}, {[]byte("a"), []byte("b")}, {bytes.Repeat([]byte("x"), 200)},
		{bytes.Repeat([]byte("x"), 127), []byte("x")}, {bytes.Repeat([]byte("x"), 128)},
	}
	seen := map[string]int{}
	for i, l := range lists {
		k := string(bind(l...))
		if j, ok := seen[k]; ok {
			t.Errorf("lists %d and %d bind the same", i, j)
		}
		seen[k] = i
	}
}

func TestDigestsAreBoundToPurposeAndParts(t *testing.T) {
	t.Parallel()
	seen := map[[32]byte]string{}
	for name, d := range map[string][32]byte{
		"reference":      Digest("log record", []byte("previous"), []byte("record")),
		"other purpose":  Digest("fingerprint", []byte("previous"), []byte("record")),
		"joined":         Digest("log record", []byte("previousrecord")),
		"moved boundary": Digest("log record", []byte("previou"), []byte("srecord")),
		"into purpose":   Digest("log recordprevious", []byte("record")),
		"no parts":       Digest("log record"),
		"empty part":     Digest("log record", nil),
	} {
		if other, ok := seen[d]; ok {
			t.Errorf("%s and %s have the same digest", name, other)
		}
		seen[d] = name
	}
}
