package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// One layer is written and the next cannot be, as something holds it open:
// what went into the first is said, and what of it nobody was told is by the
// next run.
func TestConfigApplySaysWhatWentInBeforeAFailure(t *testing.T) {
	p := newProfileAt(t)
	p.declare(`{"language":"es"}`)
	p.does()
	p.write(p.file, `{"language":"es","model":"opus"}`)
	p.does()
	mine, err := filepath.Glob(filepath.Join(p.root, "machines", "*", "test", "settings.json"))
	if err != nil || len(mine) != 1 {
		t.Fatalf("%v, %v", mine, err)
	}
	p.write(p.file, `{"language":"fr","model":"sonnet"}`)
	f, err := os.Open(mine[0]) // an editor, an antivirus
	if err != nil {
		t.Fatal(err)
	}
	out, errs, code := p.apply()
	_ = f.Close()
	if code == 0 || errs == "" || !strings.Contains(out, "/language (every machine)") || strings.Contains(out, "/model") || !strings.Contains(p.layer(), "fr") {
		t.Errorf("%d %s\n%s\nthe layer: %s", code, errs, out, p.layer())
	}
	has(t, "the next", p.does(), "Published from here by an earlier run, which did not end (1; ", "):\n  /language\n", "/model (this machine's layer)")
}
