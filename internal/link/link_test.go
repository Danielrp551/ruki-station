package link

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestADirectoryLinkReachesItsTargetAndGoesAwayAlone(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	target := filepath.Join(root, "new", "place")
	if err := os.MkdirAll(filepath.Join(target, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "sub", "f.txt"), []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(root, "old")

	if err := Dir(old, target); err != nil {
		t.Fatalf("Dir: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(old, "sub", "f.txt"))
	if err != nil || string(b) != "hello" {
		t.Fatalf("reading through the link: %q, %v", b, err)
	}
	got, ok := Target(old)
	if !ok || !strings.EqualFold(filepath.Clean(got), filepath.Clean(target)) {
		t.Errorf("Target(%s) = %q, %v; want %s", old, got, ok, target)
	}
	if _, ok := Target(target); ok {
		t.Errorf("Target reported a plain folder as a link")
	}

	if err := os.Remove(old); err != nil {
		t.Fatalf("removing the link: %v", err)
	}
	if _, err := os.Stat(filepath.Join(target, "sub", "f.txt")); err != nil {
		t.Errorf("removing the link touched its target: %v", err)
	}
}

func TestALinkIsNotMadeOverSomethingThatExists(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	target := filepath.Join(root, "target")
	taken := filepath.Join(root, "taken")
	for _, d := range []string{target, taken} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := Dir(taken, target); err == nil {
		t.Error("Dir replaced a folder that already existed")
	}
	if err := Dir(filepath.Join(root, "x"), filepath.Join(root, "missing")); err == nil {
		t.Error("Dir linked to a target that does not exist")
	}
}
