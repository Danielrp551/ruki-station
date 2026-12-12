package render

import (
	"errors"
	"slices"
	"testing"
)

// What each side has of a thing that waits is shown as this machine writes
// it; what looks like a credential on either side is not, whatever it waits
// for.
func TestSides(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "", `{"language":"es","x":1,"env":{"A":"1"},"permissions":{"deny":["r"]},"hooks":{"Stop":[{"hooks":[{"command":"a.exe","type":"command"}]}]}}`, "")
	w.look()
	w.app(func(m map[string]any) {
		m["language"], m["x"] = `C:\Users\Person\x`, "https://u:hunter2hunter@h/d"
		m["env"] = map[string]any{"A": "2"}
		m["hooks"] = parsed(t, `{"h":{"Stop":[{"hooks":[{"command":"b.exe","type":"command"}]}]}}`)["h"]
	})
	w.declare(Profile, `{"language":"Z:\\RUKI-HOME\\y","x":2,"permissions":{"deny":["r"]},"hooks":{"Stop":[{"hooks":[{"command":"c --password hunter","type":"command"}]}]}}`)
	p := w.look()
	shown := map[string][2]string{}
	var secret []string
	for _, h := range p.Held {
		s, err := SidesOf(w.input(), h)
		if errors.Is(err, ErrSecret) {
			secret = append(secret, h.Pointer)
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		shown[h.Pointer] = [2]string{s.Live, s.Declared}
	}
	if want := []string{"/hooks/Stop", "/x"}; !slices.Equal(secret, want) {
		t.Errorf("not shown %v, want %v", secret, want)
	}
	if shown["/language"] != [2]string{`"C:\\Users\\Person\\x"`, `"C:\\Users\\Person\\y"`} || shown["/env/A"] != [2]string{`"2"`, ""} || len(shown) != 2 {
		t.Errorf("shown %v", shown)
	}
	// A rule is shown whole, where it is.
	w = newWorld(t, "", `{"permissions":{"allow":["a","b"],"deny":["r","s"]}}`, "")
	w.look()
	w.app(func(m map[string]any) { rules(m, "permissions", "deny", []string{}...) })
	for _, h := range w.look().Held {
		if s, err := SidesOf(w.input(), h); err != nil || s.Live != "" || s.Declared != `"r"` && s.Declared != `"s"` {
			t.Errorf("a rule gone: %+v, %v", s, err)
		}
	}
	// Nor is one of the file's own that was let stay: it says why.
	w = newWorld(t, "", `{"x":1}`, "")
	w.live = []byte(`{"x":1,"env":{"MY_TOKEN":"t"}}`)
	w.take(w.look(), TakeKeep)
	for _, h := range w.look().Kept {
		if _, err := SidesOf(w.input(), h); !errors.Is(err, ErrSecret) {
			t.Errorf("%s: %v", h.Pointer, err)
		}
	}
	// Nor is a handler, though the rest of its event could be.
	w = newWorld(t, "", `{"x":1}`, "")
	w.look()
	w.app(func(m map[string]any) {
		m["hooks"] = parsed(t, `{"h":{"Stop":[{"hooks":[{"command":"a.exe","type":"command"},{"command":"x --password hunter","type":"command"}]}]}}`)["h"]
	})
	p = w.look()
	if len(p.Held) != 1 || p.Held[0].Part == "" {
		t.Fatalf("held %v", whys(p))
	}
	if s, err := SidesOf(w.input(), p.Held[0]); !errors.Is(err, ErrSecret) || s != (Sides{}) {
		t.Errorf("a handler: %+v, %v", s, err)
	}
	// One in conflict is said to be, and where.
	w = newWorld(t, "", `{"language":"es"}`, "")
	w.look()
	w.app(func(m map[string]any) { m["language"] = "fr" })
	w.declare(Profile, `{"$ruki":{"conflicts":{"/language":{"generation":0,"values":[{"value":"en"},{"value":"de"}]}}}}`)
	for _, h := range w.look().Held {
		if s, err := SidesOf(w.input(), h); err != nil || s != (Sides{Live: `"fr"`, Conflict: profilePath}) {
			t.Errorf("in conflict: %+v, %v", s, err)
		}
	}
}
