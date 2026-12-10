package main

import (
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/reconcile"
)

// A path's versions are said one a line, with what each is, who sent it,
// its size and content, what it came after and its marks; then its copies
// and what was deleted below it.
func TestVersionsAreSaid(t *testing.T) {
	t.Parallel()
	var out strings.Builder
	printVersions(&out, reconcile.PathVersions{Path: "a.md", Versions: []reconcile.VersionInfo{
		{ID: "1a2b3c4d", Kind: "edit", Machine: "m1", Change: 7, Size: 12, Content: "9f8e7d6c", Parents: []string{"0a0b0c0d"}, Here: true, Head: true, Restorable: true},
		{ID: "0a0b0c0d", Kind: "new", Size: 4, Content: "11112222"},
		{ID: "deadbeef", Kind: "deletion"},
	}, Copies: []reconcile.CopyStatus{{Path: "a.conflict-11112222.md", Of: "a.md", Machine: "m2"}}, Deleted: []string{"a.md/x"}})
	got := out.String()
	for _, want := range []string{
		"Versions of a.md, each before those it came from:",
		"1a2b3c4d  edit", "from m1, change 7", "12 bytes, content 9f8e7d6c", "after 0a0b0c0d", "(here, head)",
		"0a0b0c0d  new", "from an unknown machine", "(not restorable here)",
		"deadbeef  deletion",
		"Its conflict copies (1):", "a.conflict-11112222.md",
		"Deleted below it (1)",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the versions lack %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "deadbeef  deletion      -  from an unknown machine  0 bytes") {
		t.Errorf("a deletion is said with a size:\n%s", got)
	}
	out.Reset()
	printVersions(&out, reconcile.PathVersions{Path: "none.md"})
	if !strings.Contains(out.String(), "knows no version of none.md") {
		t.Errorf("a path never kept: %q", out.String())
	}
}

// What a restore did is said, file by file, with its notes.
func TestWhatARestoreDidIsSaid(t *testing.T) {
	t.Parallel()
	var out strings.Builder
	printRestored(&out, reconcile.RestoreReport{Wrote: []string{"a.md"}, Removed: []string{"new.md"}, Notes: []string{"a note"}})
	for _, want := range []string{"Written: a.md\n", "Removed: new.md\n", "a note\n"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the report lacks %q: %q", want, out.String())
		}
	}
	out.Reset()
	printRestored(&out, reconcile.RestoreReport{})
	if out.String() != "Nothing to bring back.\n" {
		t.Errorf("nothing done: %q", out.String())
	}
	out.Reset()
	failed := reconcile.RestoreReport{Failed: []string{"a.md"}, Notes: []string{"a.md: why"}}
	printRestored(&out, failed)
	if strings.Contains(out.String(), "Nothing to bring back") || restoreCode(failed) != 1 || restoreCode(reconcile.RestoreReport{Wrote: []string{"a.md"}}) != 0 {
		t.Errorf("a restore that failed a file: %q, ends in %d", out.String(), restoreCode(failed))
	}
}

// Flags may follow the path, as people type them.
func TestFlagsMayFollowThePath(t *testing.T) {
	t.Parallel()
	if got := reorder([]string{"a.md", "1a2b", "--to", "out.md"}); !slices.Equal(got, []string{"--to", "out.md", "a.md", "1a2b"}) {
		t.Errorf("reorder = %q", got)
	}
	if got := reorder([]string{"docs", "--deleted"}); !slices.Equal(got, []string{"--deleted", "docs"}) {
		t.Errorf("reorder = %q", got)
	}
}

// A restore asked for wrongly says how to ask, and does nothing.
func TestARestoreAskedWronglySaysHow(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{}, {"a.md"}, {"--held", "--deleted", "docs"}, {"--deleted"}, {"a.md", "1a2b", "extra"}, {"--held", "a", "b"}} {
		var errs strings.Builder
		if code := workspaceRestore(workspaceCmd, args, io.Discard, &errs); code != 2 || !strings.Contains(errs.String(), "workspace restore <path> <id>") {
			t.Errorf("restore %q: code %d, said %q", args, code, errs.String())
		}
	}
	var errs strings.Builder
	if code := workspaceVersions(workspaceCmd, nil, io.Discard, &errs); code != 2 || !strings.Contains(errs.String(), "workspace versions <path>") {
		t.Errorf("versions with no path: code %d, said %q", code, errs.String())
	}
}
