package mcpkey

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const value = "Zk4Tq9Lw2Xc7Vb1N-made-up"

func keyFor(t *testing.T, field string, place Place, v string) Key {
	t.Helper()
	k, err := New(field, place, v)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestAKeyIsKeptAndNeverChanges(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	kept, id := KeptIn(home), NewID()
	k := keyFor(t, HeaderField("x-api-key"), "v1 origin https://h:443", value)
	if _, err := kept.Load(id); !errors.Is(err, ErrNotKept) {
		t.Errorf("one that is not here: %v", err)
	}
	if ids, err := kept.IDs(); err != nil || len(ids) != 0 {
		t.Errorf("none kept: %v, %v", ids, err)
	}
	for range 2 {
		if err := kept.Save(id, k); err != nil {
			t.Fatal(err)
		}
	}
	for name, other := range map[string]Key{
		"another value": keyFor(t, HeaderField("x-api-key"), "v1 origin https://h:443", value+"2"),
		"another place": keyFor(t, HeaderField("x-api-key"), "v1 origin https://i:443", value),
		"another field": keyFor(t, HeaderField("x-key"), "v1 origin https://h:443", value),
	} {
		if err := kept.Save(id, other); !errors.Is(err, ErrKept) {
			t.Errorf("%s under the same id: %v", name, err)
		}
	}
	if got, err := kept.Load(id); err != nil || got != k {
		t.Errorf("kept as %v, %v", got, err)
	}
	if err := os.WriteFile(filepath.Join(home, "config", "kept", "notes.json"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if ids, err := kept.IDs(); err != nil || !slices.Equal(ids, []string{id}) {
		t.Errorf("kept: %v, %v", ids, err)
	}
	if err := kept.Forget(id); err != nil {
		t.Error(err)
	}
	if err := kept.Forget(id); err != nil {
		t.Errorf("forgotten again: %v", err)
	}
	if _, err := kept.Load(id); !errors.Is(err, ErrNotKept) {
		t.Errorf("once forgotten: %v", err)
	}
}

// One that does not open is said as that, and is not taken for none: a new one
// would be put in its place.
func TestAKeyThatDoesNotOpen(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	kept, id := KeptIn(home), NewID()
	k := keyFor(t, EnvField("K"), `v1 command ["p"]`, value)
	if err := kept.Save(id, k); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, "config", "kept", id+".json")
	if err := os.WriteFile(path, []byte(`{"format":1`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := kept.Load(id); err == nil || errors.Is(err, ErrNotKept) {
		t.Errorf("damaged: %v", err)
	}
	if err := kept.Save(id, k); err == nil {
		t.Error("written over one that does not open")
	}
}

func TestWhatIsNoKey(t *testing.T) {
	t.Parallel()
	const origin, command = Place("v1 origin https://h:443"), Place(`v1 command ["p"]`)
	for name, c := range map[string]struct {
		field string
		place Place
		value string
	}{
		"no value":               {HeaderField("a"), origin, ""},
		"a line's end":           {HeaderField("a"), origin, "x\r\nOther: y"},
		"a NUL":                  {EnvField("A"), command, "x\x00y"},
		"a field with no kind":   {"a", origin, value},
		"a header with no name":  {HeaderField(""), origin, value},
		"a header with a space":  {HeaderField("a b"), origin, value},
		"a header with a colon":  {HeaderField("a:b"), origin, value},
		"a variable with a sign": {EnvField("A=B"), command, value},
		"a place of no kind":     {HeaderField("a"), "https://h", value},
		"an empty origin":        {HeaderField("a"), originPrefix, value},
		"an empty command":       {EnvField("A"), commandPrefix, value},
		"a header for a program": {HeaderField("a"), command, value},
		"a variable for a host":  {EnvField("A"), origin, value},
	} {
		_, err := New(c.field, c.place, c.value)
		if !errors.Is(err, ErrKey) {
			t.Errorf("%s: %v", name, err)
		} else if c.value != "" && strings.Contains(err.Error(), c.value) {
			t.Errorf("%s: the error says the value: %v", name, err)
		}
	}
	kept, k := KeptIn(t.TempDir()), keyFor(t, HeaderField("a"), origin, value)
	for _, id := range []string{"", "x", "../../0123456789abcdef", "0123456789ABCDEF", "0123456789abcde", "0123456789abcdef0", "0123456789abcdef\n"} {
		if err := kept.Save(id, k); !errors.Is(err, ErrKey) {
			t.Errorf("saved as %q: %v", id, err)
		}
		if _, err := kept.Load(id); !errors.Is(err, ErrKey) {
			t.Errorf("loaded as %q: %v", id, err)
		}
		if err := kept.Forget(id); !errors.Is(err, ErrKey) {
			t.Errorf("forgotten as %q: %v", id, err)
		}
	}
	if _, err := Decode([]byte(`{"format":2,"field":"header a","place":"v1 origin https://h:443","value":"` + value + `"}`)); err == nil || strings.Contains(err.Error(), value) {
		t.Errorf("another format: %v", err)
	}
	if _, err := Decode([]byte(value)); !errors.Is(err, ErrKey) || strings.Contains(err.Error(), value) {
		t.Errorf("no JSON: %v", err)
	}
}

// Nothing that prints a key prints its value.
func TestAKeyIsSaidWithNoValue(t *testing.T) {
	t.Parallel()
	k := keyFor(t, HeaderField("x-api-key"), "v1 origin https://h:443", value)
	for _, f := range []string{"%v", "%+v", "%#v", "%s", "%q"} {
		for _, x := range []any{k, &k, []Key{k}, map[string]Key{"a": k}, struct{ K Key }{k}} {
			if s := fmt.Sprintf(f, x); strings.Contains(s, value) {
				t.Errorf("%s of %T says it: %s", f, x, s)
			}
		}
	}
}

func TestIDsAreDrawn(t *testing.T) {
	t.Parallel()
	seen := map[string]bool{}
	for range 1000 {
		id := NewID()
		if !ValidID(id) || seen[id] {
			t.Fatalf("drew %q", id)
		}
		seen[id] = true
	}
}

// A key is made again from its other copy only where its file does not open.
func TestMendingAKey(t *testing.T) {
	t.Parallel()
	place, err := Origin("https://h.example/mcp")
	if err != nil {
		t.Fatal(err)
	}
	k, err := New(HeaderField("x-api-key"), place, "made-up-0123456789")
	if err != nil {
		t.Fatal(err)
	}
	other, err := New(HeaderField("x-api-key"), place, "another-0123456789")
	if err != nil {
		t.Fatal(err)
	}
	kept, id := KeptIn(t.TempDir()), NewID()
	for what, before := range map[string]func() error{
		"not kept": func() error { return nil },
		"damaged":  func() error { return os.WriteFile(kept.path(id), make([]byte, 90), 0o600) },
		"the same": func() error { return nil },
	} {
		if err := before(); err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(err)
		}
		if err := kept.Mend(id, k); err != nil {
			t.Errorf("%s: %v", what, err)
		}
		if got, err := kept.Load(id); err != nil || got != k {
			t.Errorf("%s: %v, %v", what, got, err)
		}
	}
	// One look opens each a single time, whatever becomes of its file meanwhile.
	look := kept.Once()
	if got, err := look.Load(id); err != nil || got != k {
		t.Errorf("%v, %v", got, err)
	}
	if err := os.WriteFile(kept.path(id), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := look.Load(id); err != nil || got != k {
		t.Errorf("opened again: %v, %v", got, err)
	}
	if _, err := kept.Load(id); err == nil {
		t.Error("and one that is no look has what is there")
	}
	if err := kept.Mend(id, k); err != nil {
		t.Fatal(err)
	}
	if err := kept.Mend(id, other); !errors.Is(err, ErrKept) {
		t.Errorf("over one that opens: %v", err)
	}
	if err := kept.Mend("../x", k); !errors.Is(err, ErrKey) {
		t.Errorf("with an id that is none: %v", err)
	}
}
