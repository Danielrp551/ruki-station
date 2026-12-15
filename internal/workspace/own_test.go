package workspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// Markdown below a root of documents is no secret for the words of its name;
// anything else that the rules know stays one there.
func TestDocumentsAreNotSecretsByName(t *testing.T) {
	r := Rules{}.Documents()
	for path, want := range map[string]Reason{
		"references/secrets.md":     Kept,
		"Passwords.MD":              Kept,
		"credenciales.md":           Kept,
		"secrets.md.bak":            Kept,
		"credenciales.pdf":          Secret,
		"passwords.docx":            Secret,
		"secrets.txt":               Secret,
		"secrets.xlsx":              Secret,
		"secrets":                   Secret,
		"token.json":                Secret,
		".env":                      Secret,
		".npmrc":                    Secret,
		"server.key":                Secret,
		"id_rsa":                    Secret,
		"id_rsa.md":                 Secret,
		"secrets/a.md":              Secret,
		".mcp.json":                 MachineOwn,
		"node_modules/a/secrets.md": Derived,
		".git/secrets.md":           Repository,
	} {
		if got := r.Path(path); got != want {
			t.Errorf("Path(%q) = %v, want %v", path, got, want)
		}
	}
	if got := (Rules{}).Path("references/secrets.md"); got != Secret {
		t.Errorf("in a root that is none, %v", got)
	}
}

// Found by the independent review of design 46 (47, 11): rules joined lost
// what was not a pattern.
func TestDocumentsSurviveAUnion(t *testing.T) {
	ignore, errs := ParseRules([]byte("*.tmpl\n"))
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	with := Rules{}.Documents()
	for name, r := range map[string]Rules{"first": with.Union(ignore), "second": ignore.Union(with)} {
		if got := r.Path("references/secrets.md"); got != Kept {
			t.Errorf("%s: the document is %v", name, got)
		}
		if got := r.Path("a.tmpl"); got != Ignored {
			t.Errorf("%s: the ignored file is %v", name, got)
		}
	}
	if got := ignore.Union(ignore).Path("references/secrets.md"); got != Secret {
		t.Errorf("with neither, %v", got)
	}
}

// In a root of documents the key that AWS publishes as its example is none;
// any other is one, beside it too, and the example is one elsewhere.
func TestAnExampleOfAKey(t *testing.T) {
	// Written apart, so that no scanner takes this file for one with a key.
	example, real := "AKIA"+"IOSFODNN7EXAMPLE", "AKIA"+"IOSFODNN7ABCDEFG"
	for text, want := range map[string][2]bool{ // in any root, in one of documents
		"use " + example:                        {true, false},
		"use " + example + " or " + real:        {true, true},
		"use " + real:                           {true, true},
		"-----BEGIN PRIVATE KEY-----" + example: {true, true},
		"x" + example:                           {false, false},
		"no key":                                {false, false},
	} {
		if got := [2]bool{Rules{}.sniff([]byte(text)), Rules{}.Documents().sniff([]byte(text))}; got != want {
			t.Errorf("%q: %v, want %v", text, got, want)
		}
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.md"), []byte(example), 0o600); err != nil {
		t.Fatal(err)
	}
	for documents, want := range map[bool]int{true: 1, false: 0} {
		r := Rules{}
		if documents {
			r = r.Documents()
		}
		got, err := Scanner{Root: dir, Rules: r, MaxSize: 1 << 20}.Scan(context.Background(), Scan{})
		if err != nil || len(got.Files) != want {
			t.Errorf("documents %v: %d files, %v", documents, len(got.Files), err)
		}
	}
}

// owned are roots that a scan and a writer refuse, but for a caller that
// answers for them: each with a file to carry and one not to.
func owned(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	for name, files := range map[string][]string{
		"a repository":         {".git/HEAD", ".git/hooks/pre-commit"},
		"a worktree":           {".git"},
		"ignores all":          {".gitignore"},
		"a tagged cache":       {"CACHEDIR.TAG"},
		"another root's":       {RootMarker},
		"in Claude's":          nil,
		"below a repository":   nil,
		"a virtual environ's":  {"pyvenv.cfg"},
		"of a name held whole": nil,
	} {
		dir := filepath.Join(t.TempDir(), "x")
		switch name {
		case "in Claude's":
			dir = filepath.Join(t.TempDir(), ".claude", "skills", "x")
		case "below a repository":
			top := t.TempDir()
			if err := os.Mkdir(filepath.Join(top, ".git"), 0o755); err != nil {
				t.Fatal(err)
			}
			dir = filepath.Join(top, "x")
		case "of a name held whole":
			dir = filepath.Join(t.TempDir(), "secrets")
		}
		for _, f := range append(files, "SKILL.md", "node_modules/a.js") {
			p := filepath.Join(dir, filepath.FromSlash(f))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			text := "x"
			switch f {
			case ".gitignore":
				text = "*\n"
			case "CACHEDIR.TAG":
				text = string(cacheDirTag)
			}
			if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		out[name] = dir
	}
	return out
}

func TestARootThatTheCallerAnswersFor(t *testing.T) {
	for name, dir := range owned(t) {
		t.Run(name, func(t *testing.T) {
			s := Scanner{Root: dir, MaxSize: 1 << 20}
			if name != "another root's" { // which a root's own marker is not
				if _, err := s.Scan(context.Background(), Scan{}); err == nil {
					t.Fatal("scanned with nobody answering for it")
				}
			}
			s.Own = true
			got, err := s.Scan(context.Background(), Scan{})
			if err != nil {
				t.Fatal(err)
			}
			var paths []string
			for _, f := range got.Files {
				paths = append(paths, f.Path)
			}
			if !slices.Contains(paths, "SKILL.md") {
				t.Errorf("the scan has %v", paths)
			}
			for _, p := range paths {
				if why := (Rules{}).Path(p); why != Kept {
					t.Errorf("it has %s, which is %v", p, why)
				}
			}
			if i := slices.IndexFunc(got.Held, func(n Note) bool { return n.Path == "node_modules" && n.Why == Derived }); i < 0 {
				t.Errorf("held: %v", got.Held)
			}

			w := writer(t, dir)
			w.Own = true
			if _, err := w.Write(Put{Path: "new/a.md", Data: data("a"), Expect: Absent}); err != nil {
				t.Errorf("a file is not written: %v", err)
			}
			for _, p := range []string{".git/hooks/post-checkout", "node_modules/b.js", ".env"} {
				if _, err := w.Write(Put{Path: p, Data: data("a"), Expect: Absent}); !errors.Is(err, ErrRefused) {
					t.Errorf("%s: %v", p, err)
				}
			}
		})
	}
}

// Below such a root a repository is one as ever.
func TestARepositoryInsideIsStillOne(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"SKILL.md", "lib/.git/HEAD", "lib/a.md"} {
		p := filepath.Join(dir, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := Scanner{Root: dir, MaxSize: 1 << 20, Own: true}.Scan(context.Background(), Scan{})
	if err != nil || len(got.Files) != 1 || len(got.Held) != 1 || got.Held[0].Why != Repository {
		t.Errorf("%v, files %v, held %v", err, got.Files, got.Held)
	}
	w := writer(t, dir)
	w.Own = true
	if _, err := w.Write(Put{Path: "lib/b.md", Data: data("a"), Expect: Absent}); !errors.Is(err, ErrRefused) {
		t.Errorf("written into it: %v", err)
	}
}
