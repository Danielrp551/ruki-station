package workspace

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Found by the independent review of step 8b, fixed since: CheckRoot walks the root's ancestors by its path as
// typed: a link or a junction above the root is entered by every Lstat, but
// what lies above its target is never judged. A root in a repository reached
// through a link above it is taken, at init and at every scan, and its
// tracked files are kept to be published.
func TestARootThroughALinkIntoARepositoryIsRefused(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	mkdir(t, base, "repo/.git")
	put(t, base, "repo/docs/inbox/tracked.md", "kept by git\n")
	link := filepath.Join(base, "notes") // a convenience link to the repository's docs
	folderLink(t, link, filepath.Join(base, "repo", "docs"))
	root := filepath.Join(link, "inbox")
	if err := CheckRoot(root); err == nil {
		t.Errorf("CheckRoot(%s) = nil: the root is in the repository %s, reached through a link above it", root, filepath.Join(base, "repo"))
	}
	if s, err := (Scanner{Root: root, MaxSize: 1 << 20}).Scan(ctx, Scan{}); err == nil {
		t.Errorf("a scan of it was taken, keeping %v", paths(s.Files))
	}
}

// Found by the independent review of step 8b, fixed since: "A link or a junction marks nothing" holds for the
// browser names Windows keeps as junctions in a home folder (Cookies), not
// for .git: git follows a .git that is a link to a git folder (dotfiles kept
// so, a repository whose .git was moved to another drive and linked back),
// and the scan below a root holds such a folder as a repository. Above the
// root it marks nothing, and a root in that repository is taken.
func TestARootInARepositoryWhoseGitIsALinkIsRefused(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	gitDir := mkdir(t, base, "elsewhere/repo.git")
	put(t, gitDir, "HEAD", "ref: refs/heads/main\n")
	mkdir(t, gitDir, "objects")
	mkdir(t, gitDir, "refs/heads")
	put(t, gitDir, "config", "[core]\n\trepositoryformatversion = 0\n\tbare = false\n")
	repo := mkdir(t, base, "repo")
	put(t, repo, "docs/tracked.md", "kept by git\n")
	folderLink(t, filepath.Join(repo, ".git"), gitDir)
	// Below a root, the scan holds that folder as a repository.
	s, err := (Scanner{Root: base, MaxSize: 1 << 20}).Scan(ctx, Scan{})
	if err != nil {
		t.Fatal(err)
	}
	if got := held(s)["repo"]; got != Repository {
		t.Fatalf("below a root the folder is held as %v", got)
	}
	if out, err := exec.CommandContext(t.Context(), "git", "-C", filepath.Join(repo, "docs"), "rev-parse", "--show-toplevel").CombinedOutput(); err == nil {
		t.Logf("git says the folder's top is %s", strings.TrimSpace(string(out)))
	}
	root := filepath.Join(repo, "docs")
	if err := CheckRoot(root); err == nil {
		t.Errorf("CheckRoot(%s) = nil, in a repository whose .git is a link", root)
	}
}

// Found by the independent review of step 8b, fixed since: A volume's root is taken as a root (its name is none,
// its markers none), and what a volume's root holds of the system's own is
// in no rule: the recycle bin, with the files the person deleted, here; a
// .Trash-1000 or .Trashes on a POSIX volume. A scan keeps them to publish.
func TestAVolumesRootAndItsTrashAreLeftOut(t *testing.T) {
	t.Parallel()
	vol := filepath.VolumeName(t.TempDir()) + string(filepath.Separator)
	if vol == string(filepath.Separator) {
		vol = "/"
	}
	if err := CheckRoot(vol); err == nil {
		t.Errorf("CheckRoot(%s), a volume's root, = nil", vol)
	}
	base := t.TempDir()
	put(t, base, "$RECYCLE.BIN/S-1-5-21-1-2-3-1001/$RAB12CD.txt", "deleted by the person\n")
	put(t, base, ".Trash-1000/files/old.md", "deleted by the person\n")
	s, err := (Scanner{Root: base, MaxSize: 1 << 20}).Scan(ctx, Scan{})
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Files) > 0 {
		t.Errorf("a scan keeps what the system's trash holds: %v", paths(s.Files))
	}
}
