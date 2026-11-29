package migrate

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// What counts as text decides what a migration may rewrite. Each case is a
// file found in a real workspace, or the shape of one.
func TestTextIsToldByContentWhereTheExtensionSaysNothing(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := `C:\Users\me\OneDrive\ACME\BILLING\REPOS`
	utf16 := []byte{0xFF, 0xFE}
	for _, r := range "ROOT=" + path {
		utf16 = append(utf16, byte(r), 0)
	}
	nulLate := append([]byte(strings.Repeat("x", sniffBytes+10)), 0, 1, 2)

	cases := []struct {
		name     string
		data     []byte
		text     bool // isText
		readable bool // readText, when isText
	}{
		{"report.mjs", []byte("const SEC = '" + path + "';\n"), true, true},
		{"capture.cjs", []byte("require('" + path + "')"), true, true},
		{"prod_read.mts", []byte("import x from '" + path + "'"), true, true},
		{"rclone.conf", []byte("[drive]\nservice_account_file = " + path + "\n"), true, true},
		{".env", []byte("ROOT=" + path), true, true},
		{"full_run.log", []byte("2026/09/10 reading " + path), true, true},
		{"LOG", []byte("Reusing MANIFEST " + path), true, true},
		{"latin1.bat", []byte("rem caf\xe9\r\ncd " + path), true, true},
		{"empty", nil, true, true},
		// A transcript damaged by a power cut keeps a line of NUL bytes. It is
		// still a transcript, and its session still has to resume.
		{"session.jsonl", append(append([]byte(`{"cwd":"x"}`+"\n"), make([]byte, 64)...), []byte("\n{}\n")...), true, true},
		// A ruff cache entry: a path, then binary structure.
		{"14138190223952303000", append([]byte(path+`\tests`), 0, 0, 0, 0x94, 1), false, false},
		{"settings.reg", utf16, false, false},
		{"diagram.png", []byte("\x89PNG\r\n\x1a\n" + path), false, false},
		// Plain-text objects first, binary streams later: a PDF is still left
		// alone, whatever its first bytes are.
		{"manual.pdf", []byte("%PDF-1.7\n1 0 obj << /Title (" + path + ") >>\n"), false, false},
		{"late-nul.out", nulLate, true, false},
	}
	for _, tc := range cases {
		p := filepath.Join(dir, tc.name)
		if err := os.WriteFile(p, tc.data, 0o600); err != nil {
			t.Fatal(err)
		}
		if got := isText(p); got != tc.text {
			t.Errorf("isText(%s) = %v, want %v", tc.name, got, tc.text)
		}
		if !tc.text {
			continue
		}
		b, ok := readText(p)
		if ok != tc.readable {
			t.Errorf("readText(%s) = %v, want %v", tc.name, ok, tc.readable)
		}
		if ok && !bytes.Equal(b, tc.data) {
			t.Errorf("readText(%s) returned other bytes than the file holds", tc.name)
		}
	}
}

// A plan finds the references in every text file of the tree, whatever its
// extension, and leaves binary files and git's own pointers alone.
func TestPlanFindsReferencesInTextOfAnyExtension(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	scripts := filepath.Join(f.from, "scripts")
	for name, body := range map[string]string{
		"report.mjs":  "const SEC = '" + filepath.ToSlash(f.from) + "/secrets';\n",
		"capture.cjs": "const OUT = '" + filepath.ToSlash(f.from) + "/out';\n",
		"rclone.conf": "service_account_file = " + f.from + `\sa.json` + "\n",
		"run.log":     "wrote " + f.from + `\out.txt` + "\n",
	} {
		write(t, filepath.Join(scripts, name), body)
	}
	write(t, filepath.Join(scripts, "cache.bin"), f.from+"\x00\x00\x01")
	write(t, filepath.Join(scripts, "shot.png"), "\x89PNG\r\n\x1a\n"+f.from)

	p, err := Build(Options{Home: f.home, From: f.from, To: f.to})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	found := map[string]bool{}
	for _, r := range p.InsideTree {
		found[filepath.Base(r.Path)] = true
	}
	for _, want := range []string{"report.mjs", "capture.cjs", "rclone.conf", "run.log"} {
		if !found[want] {
			t.Errorf("InsideTree misses %s, a text file that mentions the folder", want)
		}
	}
	for _, never := range []string{"cache.bin", "shot.png", ".git"} {
		if found[never] {
			t.Errorf("InsideTree has %s, which must not be rewritten as text", never)
		}
	}
}
