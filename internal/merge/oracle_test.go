package merge

import (
	"bytes"
	"errors"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
)

// gitMerge runs `git merge-file --diff3` on the three versions with the
// user's and the system's git configuration shut out, and returns its output
// and how many conflicts it reported.
func gitMerge(t *testing.T, git, dir string, base, ours, theirs []byte) ([]byte, int) {
	t.Helper()
	files := map[string][]byte{"base": base, "ours": ours, "theirs": theirs}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.CommandContext(t.Context(), git, "merge-file", "-p", "--diff3",
		"-L", "ours", "-L", "base", "-L", "theirs", "ours", "base", "theirs")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull,
		"HOME="+dir, "XDG_CONFIG_HOME="+dir)
	out, err := cmd.Output()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return out, 0
	case errors.As(err, &exit) && exit.ExitCode() > 0 && exit.ExitCode() < 128:
		return out, exit.ExitCode()
	default:
		t.Fatalf("git merge-file: %v", err)
		return nil, 0
	}
}

// The promise this package makes, checked against git itself: where this
// merge is clean, git's is clean too and byte for byte the same. Where this
// merge reports a conflict and git does not, it is only more careful, which
// is allowed; how often is logged. RUKI_MERGE_ORACLE sets how many cases run.
func TestMergeNeverMergesWhereGitWouldNot(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is not installed; the oracle test needs it")
	}
	t.Parallel()
	n := 400
	if v, err := strconv.Atoi(os.Getenv("RUKI_MERGE_ORACLE")); err == nil && v > 0 {
		n = v
	}
	dir := t.TempDir()
	rng := rand.New(rand.NewPCG(1, 9))
	careful := 0
	for round := range n {
		base, ours, theirs := triple(rng)
		r, err := Merge(base, ours, theirs, Labels{Ours: "ours", Base: "base", Theirs: "theirs"})
		if err != nil {
			t.Fatal(err)
		}
		out, conflicts := gitMerge(t, git, dir, base, ours, theirs)
		switch {
		case r.Conflicts == 0 && conflicts > 0:
			t.Fatalf("round %d: merged where git conflicts\nbase   %q\nours   %q\ntheirs %q\nours merged %q\ngit         %q", round, base, ours, theirs, r.Content, out)
		case r.Conflicts == 0 && !bytes.Equal(r.Content, out):
			t.Fatalf("round %d: both clean, different output\nbase   %q\nours   %q\ntheirs %q\nmerged %q\ngit    %q", round, base, ours, theirs, r.Content, out)
		case r.Conflicts > 0 && conflicts == 0:
			careful++
		}
	}
	t.Logf("%d cases: %d where this merge conflicts and git merges", n, careful)
}
