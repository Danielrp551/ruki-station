package station

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/link"
)

var ctx = context.Background()

// machineAt makes a station with its own program folder and its own user
// folder, holding a default Claude Code profile with a projects folder.
func machineAt(t *testing.T) Station {
	t.Helper()
	s := Station{Home: filepath.Join(t.TempDir(), "ruki"), UserHome: t.TempDir()}
	if err := os.MkdirAll(filepath.Join(s.UserHome, ".claude", "projects"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.UserHome, ".claude", "settings.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	return s
}

func projects(s Station) string { return filepath.Join(s.UserHome, ".claude", "projects") }

func writeMemory(t *testing.T, s Station, key, name, content string) {
	t.Helper()
	dir := filepath.Join(projects(s), key, "memory")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readMemory(t *testing.T, s Station, key, name string) (string, bool) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(projects(s), key, "memory", name))
	return string(data), err == nil
}

// joined returns two machines through one remote, the laptop first.
func joined(t *testing.T) (laptop, pc Station, remote string) {
	t.Helper()
	remote = t.TempDir()
	laptop, pc = machineAt(t), machineAt(t)
	laptopFP, err := laptop.Init(ctx, remote)
	if err != nil {
		t.Fatal(err)
	}
	id, pcFP, err := pc.Request(ctx, remote)
	if err != nil {
		t.Fatal(err)
	}
	asking, err := laptop.Requests(ctx)
	if err != nil || !slices.Equal(asking, []string{id}) {
		t.Fatalf("Requests = %v, %v, want [%s]", asking, err, id)
	}
	enrollerFP, err := laptop.Enroll(ctx, id, pcFP)
	if err != nil {
		t.Fatal(err)
	}
	if enrollerFP != laptopFP {
		t.Fatalf("Enroll returned %s, the laptop's fingerprint is %s", enrollerFP, laptopFP)
	}
	if err := pc.Join(ctx, enrollerFP); err != nil {
		t.Fatal(err)
	}
	return laptop, pc, remote
}

func TestTwoMachinesKeepTheirMemoryTheSame(t *testing.T) {
	t.Parallel()
	laptop, pc, remote := joined(t)
	writeMemory(t, laptop, "C--src-acme-billing", "MEMORY.md", "- [Notes](notes.md)\n")
	writeMemory(t, laptop, "C--src-acme-billing", "notes.md", "---\nname: notes\n---\nA note.\n")
	if r, err := laptop.Sync(ctx, DefaultPolicy(), false); err != nil || r.Published != 2 {
		t.Fatalf("the laptop's sync published %d: %v", r.Published, err)
	}
	preview, err := pc.Sync(ctx, DefaultPolicy(), true)
	if err != nil || !preview.Preview || len(preview.Written) != 2 {
		t.Fatalf("the PC's preview = %+v, %v", preview, err)
	}
	if _, ok := readMemory(t, pc, "C--src-acme-billing", "notes.md"); ok {
		t.Fatal("the preview wrote a file")
	}
	if r, err := pc.Sync(ctx, DefaultPolicy(), false); err != nil || len(r.Written) != 2 {
		t.Fatalf("the PC's sync wrote %v: %v", r.Written, err)
	}
	if got, _ := readMemory(t, pc, "C--src-acme-billing", "notes.md"); got != "---\nname: notes\n---\nA note.\n" {
		t.Errorf("the PC holds %q", got)
	}

	st, err := pc.Status()
	if err != nil {
		t.Fatal(err)
	}
	if st.Remote != filepath.Clean(remote) || len(st.Members) != 2 || st.Files != 2 {
		t.Errorf("status = %+v", st)
	}
}

// The identity is made once and kept: running request again is the same
// machine, and naming another remote is refused.
func TestAMachineKeepsItsIdentityAndItsRemote(t *testing.T) {
	t.Parallel()
	remote, other := t.TempDir(), t.TempDir()
	s := machineAt(t)
	id1, fp1, err := s.Request(ctx, remote)
	if err != nil {
		t.Fatal(err)
	}
	id2, fp2, err := s.Request(ctx, remote)
	if err != nil || id1 != id2 || fp1 != fp2 {
		t.Errorf("a second request is another machine: %s %s, %s %s (%v)", id1, fp1, id2, fp2, err)
	}
	if _, _, err := s.Request(ctx, other); err == nil || !strings.Contains(err.Error(), "already synchronizes") {
		t.Errorf("a request through another remote = %v", err)
	}
	if _, _, err := s.Request(ctx, "relative"); err == nil {
		t.Error("a relative remote was accepted")
	}
}

func TestCommandsBeforeSetUpSaySo(t *testing.T) {
	t.Parallel()
	s := machineAt(t)
	if _, err := s.Sync(ctx, DefaultPolicy(), false); !errors.Is(err, ErrNotSetUp) {
		t.Errorf("sync before set up = %v, want ErrNotSetUp", err)
	}
	if _, err := s.Status(); !errors.Is(err, ErrNotSetUp) {
		t.Errorf("status before set up = %v", err)
	}
	if err := s.Join(ctx, "AAAA-AAAA-AAAA-AAAA"); !errors.Is(err, ErrNotSetUp) {
		t.Errorf("join before request = %v", err)
	}
	if _, err := os.Stat(filepath.Join(s.Home, "identity.json")); err == nil {
		t.Error("a command that only reads made an identity")
	}
}

// Profiles that use different projects folders are all synchronized; a
// project with memory in two of them is not, and is reported; a project new
// here gets its memory in the default profile's folder.
func TestEveryProfilesMemoryIsKept(t *testing.T) {
	t.Parallel()
	s := machineAt(t)
	other := filepath.Join(s.UserHome, ".claude-work")
	if err := os.MkdirAll(filepath.Join(other, "projects"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, "settings.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	write := func(folder, key, name string) {
		dir := filepath.Join(folder, key, "memory")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte("- note\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(projects(s), "C--src-a", "a.md")
	write(filepath.Join(other, "projects"), "C--src-b", "b.md")
	write(projects(s), "C--src-both", "x.md")
	write(filepath.Join(other, "projects"), "C--src-both", "y.md")
	tree, err := newMemoryTree(s.UserHome)
	if err != nil {
		t.Fatal(err)
	}
	found, err := tree.Scan()
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, f := range found.Files {
		paths = append(paths, f.Path)
	}
	slices.Sort(paths)
	if !slices.Equal(paths, []string{"C--src-a/memory/a.md", "C--src-b/memory/b.md"}) {
		t.Errorf("paths = %v", paths)
	}
	if !slices.Contains(found.Unknown, "C--src-both/memory/") {
		t.Errorf("a project with memory in two folders is not unknown: %v", found.Unknown)
	}
	for path, want := range map[string]string{
		"C--src-b/memory/new.md":   filepath.Join(other, "projects", "C--src-b", "memory", "new.md"),
		"C--src-new/memory/new.md": filepath.Join(projects(s), "C--src-new", "memory", "new.md"),
	} {
		if got, err := tree.Locate(path); err != nil || got != want {
			t.Errorf("Locate(%s) = %s, %v, want %s", path, got, err, want)
		}
	}
}

// Profiles sharing one projects folder through a link are one folder, as on
// the machine this was written on.
func TestProfilesSharingAFolderAreOne(t *testing.T) {
	t.Parallel()
	s := machineAt(t)
	other := filepath.Join(s.UserHome, ".claude-work")
	if err := os.MkdirAll(other, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, "settings.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := link.Dir(filepath.Join(other, "projects"), projects(s)); err != nil {
		t.Fatal(err)
	}
	writeMemory(t, s, "C--src-a", "a.md", "- note\n")
	tree, err := newMemoryTree(s.UserHome)
	if err != nil {
		t.Fatal(err)
	}
	found, err := tree.Scan()
	if err != nil {
		t.Fatal(err)
	}
	if len(found.Files) != 1 || len(found.Unknown) != 0 {
		t.Errorf("one folder seen through two profiles gave %d files and unknowns %v", len(found.Files), found.Unknown)
	}
}

func TestAPolicyOutOfRangeIsRefused(t *testing.T) {
	t.Parallel()
	laptop, _, _ := joined(t)
	for name, change := range map[string]func(*Policy){
		"no shrink allowed":  func(p *Policy) { p.MaxShrink = 0 },
		"shrink over one":    func(p *Policy) { p.MaxShrink = 1.5 },
		"negative floor":     func(p *Policy) { p.ShrinkFloor = -1 },
		"no changes allowed": func(p *Policy) { p.MaxChanged = 0 },
		"no blob allowed":    func(p *Policy) { p.BlobLimit = 0 },
	} {
		p := DefaultPolicy()
		change(&p)
		if _, err := laptop.Sync(ctx, p, false); err == nil {
			t.Errorf("%s: the sync ran", name)
		}
	}
}
