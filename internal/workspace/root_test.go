package workspace

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A root is judged with every folder above it, by name and by markers:
// in a repository, made of others, a secret, a machine's own or a remote's
// folder, it is refused, and so is a root that is so itself. Found by the
// independent review of step 8's design, which had such roots taken.
func TestARootIsJudgedWithEveryFolderAboveIt(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		layout func(base string) string // makes the tree, returns the root
		want   string
	}{
		"in a repository": {func(b string) string {
			mkdir(t, b, "repo/.git")
			return mkdir(t, b, "repo/notes")
		}, "is in"},
		"in a worktree, whose .git is a file": {func(b string) string {
			put(t, b, "wt/.git", "gitdir: elsewhere\n")
			return mkdir(t, b, "wt/docs/notes")
		}, "a repository"},
		"a repository itself": {func(b string) string {
			mkdir(t, b, "repo/.git")
			return filepath.Join(b, "repo")
		}, "nothing below it would be"},
		"in node_modules": {func(b string) string { return mkdir(t, b, "app/node_modules/pkg") }, "made from other files"},
		"in a virtual environment": {func(b string) string {
			put(t, b, "env/pyvenv.cfg", "home = x\n")
			return mkdir(t, b, "env/src")
		}, "made from other files"},
		"in Claude Code's folder": {func(b string) string { return mkdir(t, b, ".claude/projects") }, "this machine's own"},
		"in a secrets folder":     {func(b string) string { return mkdir(t, b, "secrets/inner") }, "a secret"},
		"in a browser's profile": {func(b string) string {
			put(t, b, "Edge/Local State", "{}")
			return mkdir(t, b, "Edge/Default/src")
		}, "a secret"},
		"in a remote's folder": {func(b string) string {
			put(t, b, "served/w1/format", `{"format":2,"class":"w1"}`+"\n")
			mkdir(t, b, "served/w1/logs")
			return mkdir(t, b, "served/w1/notes")
		}, "a remote's folder"},
		"in another workspace root": {func(b string) string {
			put(t, b, "src/"+RootMarker, "{}")
			return mkdir(t, b, "src/inner")
		}, "another workspace root"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := c.layout(t.TempDir())
			err := CheckRoot(root)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("CheckRoot(%s) = %v, want an error saying %q", root, err, c.want)
			}
			if _, err := (Scanner{Root: root, MaxSize: 1 << 20}).Scan(ctx, Scan{}); err == nil {
				t.Errorf("a scan of %s was taken", root)
			}
		})
	}
	root := mkdir(t, t.TempDir(), "src")
	if err := CheckRoot(root); err != nil {
		t.Errorf("a plain root: %v", err)
	}
	// Its own marker is the root's: neither CheckRoot nor a scan holds it
	// for one.
	put(t, root, RootMarker, "{}")
	if err := CheckRoot(root); err != nil {
		t.Errorf("a root with its marker: %v", err)
	}
	s, err := Scanner{Root: root, MaxSize: 1 << 20}.Scan(ctx, Scan{})
	if err != nil || !slices.ContainsFunc(s.Held, func(n Note) bool { return n.Path == RootMarker && n.Why == MachineOwn }) {
		t.Errorf("a scan of a root with its marker: held %v, %v", s.Held, err)
	}
}

// A folder below the root holding a root's marker, by its fold, is another
// root copied in: held, its files never published.
func TestACopiedRootBelowTheRootIsHeld(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	put(t, root, "old/.RUKI-ROOT", "{}")
	put(t, root, "old/a.md", "a\n")
	put(t, root, "notes.md", "n\n")
	s, err := Scanner{Root: root, MaxSize: 1 << 20}.Scan(ctx, Scan{})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(paths(s.Files), []string{"notes.md"}) {
		t.Errorf("files %v", paths(s.Files))
	}
	if !slices.ContainsFunc(s.Held, func(n Note) bool { return n.Path == "old" && n.Why == CopiedRoot }) {
		t.Errorf("held %v", s.Held)
	}
}

// A folder above the root that becomes a repository after a scan stops the
// next scan: nothing is taken for gone, nothing scanned.
func TestARootThatFallsInARepositoryStopsTheScan(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	root := mkdir(t, base, "work/src")
	put(t, root, "a.md", "a\n")
	sc := Scanner{Root: root, MaxSize: 1 << 20}
	first, err := sc.Scan(ctx, Scan{})
	if err != nil || len(first.Files) != 1 {
		t.Fatalf("first scan: %v, %v", first.Files, err)
	}
	mkdir(t, base, "work/.git")
	if s, err := sc.Scan(ctx, first); err == nil || len(s.Gone) != 0 {
		t.Errorf("a scan of a root fallen in a repository: %v, gone %v", err, s.Gone)
	}
}

// A remote's folder below the root is held, as a repository is: its objects
// are not published as files.
func TestARemotesFolderBelowTheRootIsHeld(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	put(t, root, "ruki/served/g1/format", `{"format":1}`+"\n")
	put(t, root, "ruki/served/g1/logs/m/000000000001", "sealed")
	put(t, root, "notes.md", "n\n")
	s, err := Scanner{Root: root, MaxSize: 1 << 20}.Scan(ctx, Scan{})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(paths(s.Files), []string{"notes.md"}) {
		t.Errorf("files %v", paths(s.Files))
	}
	if !slices.ContainsFunc(s.Held, func(n Note) bool { return n.Path == "ruki/served/g1" && n.Why == Remote }) {
		t.Errorf("held %v", s.Held)
	}
	// A file named format beside a logs folder, not a mark, is no remote.
	put(t, root, "app/format", "black\n")
	put(t, root, "app/logs/today.log", "ok\n")
	if s, err := (Scanner{Root: root, MaxSize: 1 << 20}).Scan(ctx, Scan{}); err != nil || !slices.Contains(paths(s.Files), "app/format") {
		t.Errorf("a folder with a file named format was held: %v, %v", paths(s.Files), err)
	}
}

// A link or a junction above the root named as a browser's file marks no
// browser: a Windows home folder holds junctions named Cookies, kept for old
// programs. Any other marker that is a link counts as what it leads to: a
// .git that is a link makes a repository, as git takes it (found by the
// independent review of step 8b).
func TestALinkAboveTheRootMarksOnlyWhatItLeadsTo(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	root := mkdir(t, base, "src")
	folderLink(t, filepath.Join(base, "Cookies"), t.TempDir())
	if err := CheckRoot(root); err != nil {
		t.Errorf("a root beside a link named Cookies: %v", err)
	}
	folderLink(t, filepath.Join(base, ".git"), t.TempDir())
	if err := CheckRoot(root); err == nil || !strings.Contains(err.Error(), "a repository") {
		t.Errorf("a root beside a link named .git: %v", err)
	}
}

// A root is judged where it leads as well as as named: through a link or a
// junction into a repository, it is refused; and a volume's root is refused.
func TestARootIsJudgedWhereItLeads(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	mkdir(t, base, "repo/.git")
	mkdir(t, base, "repo/docs/inbox")
	folderLink(t, filepath.Join(base, "notes"), filepath.Join(base, "repo", "docs"))
	root := filepath.Join(base, "notes", "inbox")
	if err := CheckRoot(root); err == nil || !strings.Contains(err.Error(), "a repository") {
		t.Errorf("a root through a link into a repository: %v", err)
	}
	volume := filepath.VolumeName(base) + string(filepath.Separator)
	if err := CheckRoot(volume); err == nil || !strings.Contains(err.Error(), "volume's root") {
		t.Errorf("a volume's root: %v", err)
	}
}

func mkdir(t *testing.T, base, path string) string {
	t.Helper()
	full := filepath.Join(base, filepath.FromSlash(path))
	if err := os.MkdirAll(full, 0o700); err != nil {
		t.Fatal(err)
	}
	return full
}

// A link named as a browser's file marks no browser even when it leads
// nowhere: followed, it would read as a file of that name.
func TestADanglingLinkNamedAsABrowsersFileMarksNothing(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	root := mkdir(t, base, "src")
	gone := filepath.Join(t.TempDir(), "gone")
	if err := os.Mkdir(gone, 0o700); err != nil {
		t.Fatal(err)
	}
	folderLink(t, filepath.Join(base, "Cookies"), gone)
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	if err := CheckRoot(root); err != nil {
		t.Errorf("a root beside a link named Cookies that leads nowhere: %v", err)
	}
}
