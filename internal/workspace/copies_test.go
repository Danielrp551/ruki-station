package workspace

import (
	"strings"
	"testing"
)

// A copy's name keeps the extension last, so it opens as its type; a name
// with no extension, or a dotfile with no other dot, takes the suffix at its
// end; and the name tells which file it is a copy of.
func TestCopyNames(t *testing.T) {
	t.Parallel()
	const content = "1a2b3c4d5e6f"
	for p, want := range map[string]string{
		"notes.md":            "notes.conflict-1a2b3c4d.md",
		"src/app/main.go":     "src/app/main.conflict-1a2b3c4d.go",
		"Makefile":            "Makefile.conflict-1a2b3c4d",
		".gitignore":          ".gitignore.conflict-1a2b3c4d",
		"cfg/.env.example":    "cfg/.env.conflict-1a2b3c4d.example",
		"backup.tar.gz":       "backup.tar.conflict-1a2b3c4d.gz",
		"a/b.c/readme":        "a/b.c/readme.conflict-1a2b3c4d",
		"notes.conflict-0.md": "notes.conflict-0.conflict-1a2b3c4d.md",
	} {
		got := CopyName(p, content)
		if got != want {
			t.Errorf("CopyName(%q) = %q, want %q", p, got, want)
		}
		if of, ok := CopyOf(got); !ok || of != p {
			t.Errorf("CopyOf(%q) = %q, %v, want %q", got, of, ok, p)
		}
		if err := CheckPath(got); err != nil {
			t.Errorf("CheckPath(%q) = %v", got, err)
		}
	}
	// A name whose last ".conflict-" is no copy's suffix is the copy its
	// earlier suffix makes it.
	if of, ok := CopyOf("notes.conflict-1a2b3c4d.conflict-draft.md"); !ok || of != "notes.conflict-draft.md" {
		t.Errorf("CopyOf of a name with a later word = %q, %v", of, ok)
	}
	for _, p := range []string{"notes.md", "notes.conflict-1A2B3C4D.md", "notes.conflict-1a2b3c.md", "a.conflict-1a2b3c4dx.md"} {
		if of, ok := CopyOf(p); ok {
			t.Errorf("CopyOf(%q) = %q, a copy", p, of)
		}
	}
}

// The copy of a file at the limits of a path and of a name is held, by the
// room kept for its suffix; a name or a path past the limits with no copy's
// suffix, or past them with it, is not. Found by the independent review of
// step 10's design: a 223-character path's 241-character copy was refused.
func TestACopyOfAFileAtTheLimitsIsHeld(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("d", 100) + "/" + strings.Repeat("n", MaxPath-101-3) + ".md"
	if err := CheckPath(long); err != nil {
		t.Fatalf("the file at the limit: %v", err)
	}
	if err := CheckPath(CopyName(long, "1a2b3c4d")); err != nil {
		t.Errorf("its copy: %v", err)
	}
	if err := CheckPath(long + "x"); err == nil {
		t.Error("a path past the limit with no copy's suffix was taken")
	}
	// A name's limit is in bytes: two of them a character, so the path's own
	// limit, in UTF-16 units, is not the one met.
	name := strings.Repeat("é", (maxComponent-3)/2) + ".md"
	if err := CheckPath(name); err != nil || len(name) != maxComponent {
		t.Fatalf("the name at the limit, %d bytes: %v", len(name), err)
	}
	if err := CheckPath(CopyName(name, "1a2b3c4d")); err != nil {
		t.Errorf("its copy: %v", err)
	}
	if err := CheckPath(strings.Repeat("é", (maxComponent+1)/2)); err == nil {
		t.Error("a name past the limit with no copy's suffix was taken")
	}
	if err := CheckPath(CopyName(strings.Repeat("é", 120), "1a2b3c4d")); err == nil {
		t.Error("a copy past even the room kept was taken")
	}
}
