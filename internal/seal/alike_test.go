package seal

import (
	"bytes"
	"encoding/hex"
	"errors"
	"testing"
)

// referenceAlike is referenceText sealed alike for "mcp key": the bytes are a
// format, as two releases have to write the same. They were worked out apart,
// from the definitions of what it is made of.
const referenceAlike = "01265d6f357f1f8a1d22685c59f6235723cc01541a399437d9017d4d4476f8da" +
	"0b00b77033d082d99314bf2bd2880df2863f38260d8cc337ec29dfa3191b72e5" +
	"b3320bf206e90251e8c724fb"

func TestAlikeIsTheSameBytes(t *testing.T) {
	t.Parallel()
	a, b := Alike(referenceKey, "mcp key", referenceText, "one", "two"), Alike(referenceKey, "mcp key", referenceText, "one", "two")
	if !bytes.Equal(a, b) {
		t.Fatal("the same is sealed to other bytes")
	}
	if got := hex.EncodeToString(a); got != referenceAlike {
		t.Errorf("sealed to %s, want %s", got, referenceAlike)
	}
	if out, err := OpenAlike(referenceKey, "mcp key", a, "one", "two"); err != nil || !bytes.Equal(out, referenceText) {
		t.Errorf("opened to %q, %v", out, err)
	}
}

// Whatever differs has another nonce, and opens as nothing else.
func TestAlikeIsBoundToAllOfIt(t *testing.T) {
	t.Parallel()
	nonce := func(sealed []byte) string { return hex.EncodeToString(sealed[1:25]) }
	first := Alike(referenceKey, "mcp key", referenceText, "one", "two")
	seen := map[string]string{nonce(first): "the first"}
	for name, c := range map[string]struct {
		key     EpochKey
		use     string
		text    []byte
		context []string
	}{
		"another key":              {EpochKey{1}, "mcp key", referenceText, []string{"one", "two"}},
		"another use":              {referenceKey, "mcp keys", referenceText, []string{"one", "two"}},
		"another text":             {referenceKey, "mcp key", append(bytes.Clone(referenceText), 0), []string{"one", "two"}},
		"another context":          {referenceKey, "mcp key", referenceText, []string{"one", "2"}},
		"the context joined":       {referenceKey, "mcp key", referenceText, []string{"onetwo"}},
		"the context in the text":  {referenceKey, "mcp key", append([]byte("two"), referenceText...), []string{"one"}},
		"no context, and the rest": {referenceKey, "mcp key", referenceText, nil},
	} {
		sealed := Alike(c.key, c.use, c.text, c.context...)
		if other, ok := seen[nonce(sealed)]; ok {
			t.Errorf("%s has the nonce of %s", name, other)
		}
		seen[nonce(sealed)] = name
		if name != "another text" && name != "the context in the text" {
			if _, err := OpenAlike(c.key, c.use, first, c.context...); !errors.Is(err, ErrOpen) {
				t.Errorf("the first opens with %s: %v", name, err)
			}
		}
	}
	if _, err := Open(referenceKey, first, "one", "two"); !errors.Is(err, ErrOpen) {
		t.Errorf("it opens as what Seal makes: %v", err)
	}
	if _, err := OpenAlike(referenceKey, "mcp key", Seal(referenceKey, referenceText, "one", "two"), "one", "two"); !errors.Is(err, ErrOpen) {
		t.Errorf("what Seal makes opens as alike: %v", err)
	}
	for i := range first {
		altered := bytes.Clone(first)
		altered[i] ^= 1
		if _, err := OpenAlike(referenceKey, "mcp key", altered, "one", "two"); err == nil {
			t.Errorf("opens with byte %d altered", i)
		}
	}
	for n := range overhead {
		if _, err := OpenAlike(referenceKey, "mcp key", first[:n], "one", "two"); !errors.Is(err, ErrOpen) {
			t.Errorf("%d bytes of it: %v", n, err)
		}
	}
}
