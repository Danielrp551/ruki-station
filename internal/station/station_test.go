package station

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/claudestate"
	"github.com/Danielrp551/ruki-station/internal/link"
	"github.com/Danielrp551/ruki-station/internal/reconcile"
)

var ctx = context.Background()

// machineAt makes a station with its own program folder and its own user
// folder, holding a default Claude Code profile with a projects folder.
func machineAt(t *testing.T) Station {
	t.Helper()
	// The machine that runs the tests may run Claude Code, whose sessions are
	// registered in its own profiles, not in this one's: none is listed.
	s := Station{Home: filepath.Join(t.TempDir(), "ruki"), UserHome: t.TempDir(),
		processes: func() ([]claudestate.Process, error) { return nil, nil }}
	if err := os.MkdirAll(filepath.Join(s.UserHome, ".claude", "projects"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.UserHome, ".claude", "settings.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	return s
}

func projects(s Station) string { return filepath.Join(s.UserHome, ".claude", "projects") }

// realPath returns path as the system reports it, as the tree does: a
// temporary folder may be named with a short name on Windows (as on GitHub's
// runners) or through a link on macOS (/var for /private/var).
func realPath(t *testing.T, path string) string {
	t.Helper()
	real, err := claudestate.RealPath(path)
	if err != nil {
		t.Fatal(err)
	}
	return real
}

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
	laptopFP, err := laptop.Init(ctx, Folder(remote))
	if err != nil {
		t.Fatal(err)
	}
	id, pcFP, err := pc.Request(ctx, Folder(remote))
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
	for _, r := range []string{remote, other} {
		if _, err := machineAt(t).Init(ctx, Folder(r)); err != nil {
			t.Fatal(err)
		}
	}
	s := machineAt(t)
	id1, fp1, err := s.Request(ctx, Folder(remote))
	if err != nil {
		t.Fatal(err)
	}
	id2, fp2, err := s.Request(ctx, Folder(remote))
	if err != nil || id1 != id2 || fp1 != fp2 {
		t.Errorf("a second request is another machine: %s %s, %s %s (%v)", id1, fp1, id2, fp2, err)
	}
	if _, _, err := s.Request(ctx, Folder(other)); err == nil || !strings.Contains(err.Error(), "already synchronizes") {
		t.Errorf("a request through another remote = %v", err)
	}
	if _, _, err := s.Request(ctx, Folder("relative")); err == nil {
		t.Error("a relative remote was accepted")
	}
}

// Found by the independent review: init and request recorded the folder
// before anything checked it, so a typo, or a share out of reach, bound the
// machine to it, and the right folder was refused from then on; and request
// took any folder for a remote. A folder is now opened first, request
// requires a remote init made, and a command that fails does not keep a
// folder the machine did not have.
func TestAFolderThatFailsIsNotKept(t *testing.T) {
	t.Parallel()
	real := t.TempDir()
	if _, err := machineAt(t).Init(ctx, Folder(real)); err != nil {
		t.Fatal(err)
	}
	typo := filepath.Join(t.TempDir(), "kuov")
	empty := t.TempDir()
	newer := t.TempDir()
	if err := os.WriteFile(filepath.Join(newer, "format"), []byte(`{"format":3}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := machineAt(t)
	for name, folder := range map[string]string{"missing": typo, "not a remote": empty, "another format": newer} {
		_, _, err := s.Request(ctx, Folder(folder))
		if err == nil {
			t.Fatalf("a request through a folder %s succeeded", name)
		}
		if name == "not a remote" && !errors.Is(err, reconcile.ErrNotARemote) {
			t.Errorf("a request through an empty folder = %v, want ErrNotARemote", err)
		}
		if name == "another format" && !strings.Contains(err.Error(), "format 3") {
			t.Errorf("a request through a remote of another format = %v", err)
		}
	}
	if _, err := os.Stat(filepath.Join(s.Home, "sync", "remote.json")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a failed request left the remote recorded: %v", err)
	}
	if _, _, err := s.Request(ctx, Folder(real)); err != nil {
		t.Errorf("after failed requests, the right remote is refused: %v", err)
	}

	i := machineAt(t)
	if _, err := i.Init(ctx, Folder(typo)); err == nil {
		t.Fatal("init through a folder that does not exist succeeded")
	}
	if _, err := os.Stat(typo); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("init made the folder that did not exist: %v", err)
	}
	if _, _, err := i.Request(ctx, Folder(real)); err != nil {
		t.Errorf("after a failed init, a request through the right remote = %v", err)
	}
	// A remote already made by another machine is joined, not made again;
	// the folder of the failed init is not kept, and another may be made.
	j := machineAt(t)
	if _, err := j.Init(ctx, Folder(real)); err == nil || !strings.Contains(err.Error(), "join it instead") {
		t.Errorf("init over another machine's remote = %v", err)
	}
	if _, err := j.Init(ctx, Folder(t.TempDir())); err != nil {
		t.Errorf("after a failed init, init through another folder = %v", err)
	}
}

// The folder is recorded before the command runs, so one stopped midway is
// finished by running it again, through the same folder.
func TestTheRemoteIsRecordedBeforeTheCommandRuns(t *testing.T) {
	t.Parallel()
	s := machineAt(t)
	folder := t.TempDir()
	id, err := s.identity(true)
	if err != nil {
		t.Fatal(err)
	}
	recorded := ""
	err = s.useRemote(ctx, id, Folder(folder), "", nil, func(reconcile.Machine) error {
		c, _ := s.recorded()
		recorded = c.Folder
		return nil
	})
	if err != nil || recorded != filepath.Clean(folder) {
		t.Errorf("while the command ran, the recorded remote was %q (%v), want %s", recorded, err, folder)
	}
}

// Found by the independent review: status opened the remote first, so with
// the share out of reach it failed instead of saying what the machine knows.
func TestStatusNeedsNoRemote(t *testing.T) {
	t.Parallel()
	laptop, _, remote := joined(t)
	writeMemory(t, laptop, "C--src-a", "a.md", "- note\n")
	if _, err := laptop.Sync(ctx, DefaultPolicy(), false); err != nil {
		t.Fatal(err)
	}
	moved := remote + "-offline"
	if err := os.Rename(remote, moved); err != nil {
		t.Fatal(err)
	}
	st, err := laptop.Status()
	if err != nil || st.Remote != filepath.Clean(remote) || st.Files != 1 || len(st.Members) != 2 {
		t.Errorf("status with the remote out of reach = %+v, %v", st, err)
	}
	if _, err := os.Stat(remote); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("status made the remote's folder again: %v", err)
	}
	if err := os.Rename(moved, remote); err != nil {
		t.Fatal(err)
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
	tree := newMemoryTree(s.UserHome)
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
		"C--src-b/memory/new.md":   filepath.Join(realPath(t, filepath.Join(other, "projects")), "C--src-b", "memory", "new.md"),
		"C--src-new/memory/new.md": filepath.Join(realPath(t, projects(s)), "C--src-new", "memory", "new.md"),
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
	tree := newMemoryTree(s.UserHome)
	found, err := tree.Scan()
	if err != nil {
		t.Fatal(err)
	}
	if len(found.Files) != 1 || len(found.Unknown) != 0 {
		t.Errorf("one folder seen through two profiles gave %d files and unknowns %v", len(found.Files), found.Unknown)
	}
}

// addProfile makes a Claude Code profile ~/.claude-<name> of s and returns
// its folder.
func addProfile(t *testing.T, s Station, name string) string {
	t.Helper()
	dir := filepath.Join(s.UserHome, ".claude-"+name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func writeAt(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// Found by the independent review: a profile whose projects folder is a link
// to a place not there for one cycle dropped out of the profiles silently,
// and every memory file behind it was published as deleted. A profile folder
// that is such a link did the same. Both now stop the cycle, which changes
// nothing, and the other machine keeps its copies.
func TestAProfileOutOfReachStopsTheCycle(t *testing.T) {
	t.Parallel()
	for name, setUp := range map[string]func(t *testing.T, s Station, target string){
		"projects folder": func(t *testing.T, s Station, target string) {
			if err := link.Dir(filepath.Join(addProfile(t, s, "work"), "projects"), target); err != nil {
				t.Fatal(err)
			}
		},
		"profile folder": func(t *testing.T, s Station, target string) {
			writeAt(t, filepath.Join(target, "settings.json"), "{}")
			if err := link.Dir(filepath.Join(s.UserHome, ".claude-work"), target); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			laptop, pc, _ := joined(t)
			target := filepath.Join(t.TempDir(), "on-a-drive")
			projectsBehind := target
			if name == "profile folder" {
				projectsBehind = filepath.Join(target, "projects")
			}
			writeAt(t, filepath.Join(projectsBehind, "C--src-work", "memory", "notes.md"), "- a work note\n")
			setUp(t, laptop, target)
			writeMemory(t, laptop, "C--src-home", "notes.md", "- a home note\n")
			if r, err := laptop.Sync(ctx, DefaultPolicy(), false); err != nil || r.Published != 2 {
				t.Fatalf("laptop: %+v %v", r, err)
			}
			if _, err := pc.Sync(ctx, DefaultPolicy(), false); err != nil {
				t.Fatal(err)
			}

			moved := target + "-unmounted"
			if err := os.Rename(target, moved); err != nil {
				t.Fatal(err)
			}
			for _, preview := range []bool{true, false} {
				if r, err := laptop.Sync(ctx, DefaultPolicy(), preview); !errors.Is(err, ErrOutOfReach) || r.Published != 0 {
					t.Errorf("out of reach, preview %v: %+v, %v, want ErrOutOfReach", preview, r, err)
				}
			}
			if err := os.Rename(moved, target); err != nil {
				t.Fatal(err)
			}
			rp, err := pc.Sync(ctx, DefaultPolicy(), false)
			if err != nil || len(rp.Removed) != 0 {
				t.Errorf("the PC: %+v, %v", rp, err)
			}
			if r, err := laptop.Sync(ctx, DefaultPolicy(), false); err != nil || r.Published != 0 {
				t.Errorf("within reach again, the laptop: %+v, %v", r, err)
			}
		})
	}
}

// Found by the independent review: where profiles keep their own projects
// folders and share a project's memory folder through a link, the one folder
// was seen twice, taken for two, and never synchronized. It is one; and two
// keys whose memory is one folder are synchronized once, as the first, across
// profiles as within one: here the second key is alone in a third profile's
// folder, where the scan of that folder alone cannot tell.
func TestOneMemoryFolderSeenFromTwoProfilesIsOne(t *testing.T) {
	t.Parallel()
	s := machineAt(t)
	writeMemory(t, s, "C--src-a", "a.md", "- note\n")
	for profile, key := range map[string]string{"work": "C--src-a", "other": "C--src-b"} {
		dir := filepath.Join(addProfile(t, s, profile), "projects", key)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := link.Dir(filepath.Join(dir, "memory"), filepath.Join(projects(s), "C--src-a", "memory")); err != nil {
			t.Fatal(err)
		}
	}
	tree := newMemoryTree(s.UserHome)
	found, err := tree.Scan()
	if err != nil {
		t.Fatal(err)
	}
	if len(found.Files) != 1 || found.Files[0].Path != "C--src-a/memory/a.md" {
		t.Errorf("files = %+v", found.Files)
	}
	if !slices.Equal(found.Unknown, []string{"C--src-b/memory/"}) {
		t.Errorf("unknown = %v, want the second key's memory, the same folder as the first's", found.Unknown)
	}
	disk, err := tree.Locate("C--src-a/memory/new.md")
	if err != nil {
		t.Fatal(err)
	}
	writeAt(t, disk, "- new\n")
	if _, ok := readMemory(t, s, "C--src-a", "new.md"); !ok {
		t.Errorf("Locate gave %s, not in the one memory folder", disk)
	}
}

// Found by the independent review: memory of a project this machine has but
// with no memory yet went to the default profile's folder, where the profile
// that uses the project never looks. It goes beside the project's folder; a
// project in two profiles' folders goes to the default profile's if that is
// one of them, and otherwise is not written, since whose it is cannot be told.
func TestMemoryOfAProjectGoesWhereItsProfileLooks(t *testing.T) {
	t.Parallel()
	s := machineAt(t)
	work := filepath.Join(addProfile(t, s, "work"), "projects")
	other := filepath.Join(addProfile(t, s, "other"), "projects")
	for _, dir := range []string{
		filepath.Join(work, "C--src-w"),
		filepath.Join(work, "C--src-shared"), filepath.Join(projects(s), "C--src-shared"),
		filepath.Join(work, "C--src-two"), filepath.Join(other, "C--src-two"),
	} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	tree := newMemoryTree(s.UserHome)
	if _, err := tree.Locate("C--src-w/memory/notes.md"); err == nil {
		t.Error("Locate before a scan answered")
	}
	if _, err := tree.Scan(); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{
		"C--src-w/memory/notes.md":      filepath.Join(realPath(t, work), "C--src-w", "memory", "notes.md"),
		"C--src-shared/memory/notes.md": filepath.Join(realPath(t, projects(s)), "C--src-shared", "memory", "notes.md"),
		"C--src-new/memory/notes.md":    filepath.Join(realPath(t, projects(s)), "C--src-new", "memory", "notes.md"),
	} {
		if got, err := tree.Locate(path); err != nil || got != want {
			t.Errorf("Locate(%s) = %s, %v, want %s", path, got, err, want)
		}
	}
	if got, err := tree.Locate("C--src-two/memory/notes.md"); err == nil {
		t.Errorf("Locate of a project in two profiles, neither the default = %s, want an error", got)
	}
}

// Found by the independent review: a dry run on a machine where Claude Code
// had not made its projects folder made it. Nothing is made until memory is
// written, and then where Claude Code looks.
func TestADryRunMakesNoFolder(t *testing.T) {
	t.Parallel()
	laptop, pc, _ := joined(t)
	writeMemory(t, laptop, "C--src-a", "a.md", "- note\n")
	if _, err := laptop.Sync(ctx, DefaultPolicy(), false); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(projects(pc)); err != nil {
		t.Fatal(err)
	}
	r, err := pc.Sync(ctx, DefaultPolicy(), true)
	if err != nil || !r.Preview || !slices.Equal(r.Written, []string{"C--src-a/memory/a.md"}) {
		t.Fatalf("preview: %+v %v", r, err)
	}
	if _, err := os.Stat(projects(pc)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the dry run made %s: %v", projects(pc), err)
	}
	if _, err := pc.Sync(ctx, DefaultPolicy(), false); err != nil {
		t.Fatal(err)
	}
	if got, ok := readMemory(t, pc, "C--src-a", "a.md"); !ok || got != "- note\n" {
		t.Errorf("after the cycle, the PC holds %q, %v", got, ok)
	}
}

// Found by the independent review, with the default policy: a machine with
// up to 50 memory files whose ~/.claude was removed, to reset Claude Code,
// deleted every one of them on every other machine.
func TestResettingClaudeCodeEmptiesNoOtherMachine(t *testing.T) {
	t.Parallel()
	laptop, pc, _ := joined(t)
	for i := range 40 {
		writeMemory(t, laptop, fmt.Sprintf("C--src-p%02d", i%4), fmt.Sprintf("note-%02d.md", i), fmt.Sprintf("- note %d\n", i))
	}
	if _, err := laptop.Sync(ctx, DefaultPolicy(), false); err != nil {
		t.Fatal(err)
	}
	if r, err := pc.Sync(ctx, DefaultPolicy(), false); err != nil || len(r.Written) != 40 {
		t.Fatalf("pc: %d written, %v", len(r.Written), err)
	}
	if err := os.RemoveAll(filepath.Join(laptop.UserHome, ".claude")); err != nil {
		t.Fatal(err)
	}
	if r, err := laptop.Sync(ctx, DefaultPolicy(), false); !errors.Is(err, reconcile.ErrTooManyChanges) || r.Published != 0 {
		t.Errorf("the laptop after the reset = %+v, %v, want ErrTooManyChanges", r, err)
	}
	if r, err := pc.Sync(ctx, DefaultPolicy(), false); err != nil || len(r.Removed) != 0 {
		t.Errorf("the PC after the laptop's reset = %+v, %v", r, err)
	}
}

// Found by the second independent review: the reset as it happens in use.
// Claude Code is used again before the next cycle and writes one memory
// file; the PC wrote one of its own. Neither lets the 40 deletions through.
func TestResettingClaudeCodeThenUsingItEmptiesNoOtherMachine(t *testing.T) {
	t.Parallel()
	laptop, pc, _ := joined(t)
	for i := range 40 {
		writeMemory(t, laptop, fmt.Sprintf("C--src-p%02d", i%4), fmt.Sprintf("note-%02d.md", i), fmt.Sprintf("- note %d\n", i))
	}
	if _, err := laptop.Sync(ctx, DefaultPolicy(), false); err != nil {
		t.Fatal(err)
	}
	if r, err := pc.Sync(ctx, DefaultPolicy(), false); err != nil || len(r.Written) != 40 {
		t.Fatalf("pc: %d written, %v", len(r.Written), err)
	}
	if err := os.RemoveAll(filepath.Join(laptop.UserHome, ".claude")); err != nil {
		t.Fatal(err)
	}
	writeMemory(t, laptop, "C--src-fresh", "first.md", "- the first note after the reset\n")
	writeMemory(t, pc, "C--src-pc", "today.md", "- a note of today\n")
	if r, err := laptop.Sync(ctx, DefaultPolicy(), false); !errors.Is(err, reconcile.ErrTooManyChanges) {
		t.Errorf("the laptop after the reset and one new file = %+v, %v; want ErrTooManyChanges", r, err)
	}
	if r, err := pc.Sync(ctx, DefaultPolicy(), false); err != nil || len(r.Removed) != 0 {
		t.Errorf("the PC = %+v, %v", r, err)
	}
}

// Found by the second independent review: a profile whose settings.json is a
// link to a drive not mounted dropped out of the profiles, and the memory of
// its own projects folder was published as deleted.
func TestAProfileWhoseSettingsAreOutOfReachStopsTheCycle(t *testing.T) {
	t.Parallel()
	laptop, pc, _ := joined(t)
	work := filepath.Join(laptop.UserHome, ".claude-work")
	dotfiles := filepath.Join(t.TempDir(), "dotfiles")
	writeAt(t, filepath.Join(dotfiles, "settings.json"), "{}")
	writeAt(t, filepath.Join(work, "projects", "C--src-work", "memory", "a.md"), "- a work note\n")
	if err := os.Symlink(filepath.Join(dotfiles, "settings.json"), filepath.Join(work, "settings.json")); err != nil {
		t.Skipf("no file links here: %v", err)
	}
	writeMemory(t, laptop, "C--src-home", "notes.md", "- a home note\n")
	if r, err := laptop.Sync(ctx, DefaultPolicy(), false); err != nil || r.Published != 2 {
		t.Fatalf("laptop: %+v %v", r, err)
	}
	if _, err := pc.Sync(ctx, DefaultPolicy(), false); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(dotfiles, dotfiles+"-unmounted"); err != nil {
		t.Fatal(err)
	}
	if r, err := laptop.Sync(ctx, DefaultPolicy(), false); !errors.Is(err, ErrOutOfReach) || r.Published != 0 {
		t.Errorf("with the profile's settings out of reach, the laptop = %+v, %v, want ErrOutOfReach", r, err)
	}
	if err := os.Rename(dotfiles+"-unmounted", dotfiles); err != nil {
		t.Fatal(err)
	}
	if r, err := pc.Sync(ctx, DefaultPolicy(), false); err != nil || len(r.Removed) != 0 {
		t.Errorf("the PC = %+v, %v", r, err)
	}
}

// Found by the second independent review: a request was taken by a remote
// whose init had stored its format mark and stopped before its genesis, and
// kept that init from ever finishing. A request waits for the genesis.
func TestARequestWaitsForTheRemoteToBeMade(t *testing.T) {
	t.Parallel()
	folder := t.TempDir()
	if err := os.WriteFile(filepath.Join(folder, "format"), []byte(`{"format":1}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	other := machineAt(t)
	if _, _, err := other.Request(ctx, Folder(folder)); !errors.Is(err, reconcile.ErrNotARemote) {
		t.Fatalf("a request through a remote with no genesis = %v, want ErrNotARemote", err)
	}
	// Nor is any file where a genesis would be one.
	planted := filepath.Join(folder, "logs", strings.Repeat("ab", 16), "000000000001")
	writeAt(t, planted, "not a record")
	if _, _, err := other.Request(ctx, Folder(folder)); !errors.Is(err, reconcile.ErrNotARemote) {
		t.Fatalf("a request through a remote with a planted genesis = %v, want ErrNotARemote", err)
	}
	if err := os.RemoveAll(filepath.Join(folder, "logs")); err != nil {
		t.Fatal(err)
	}
	if _, err := machineAt(t).Init(ctx, Folder(folder)); err != nil {
		t.Fatalf("the stopped init, run again = %v", err)
	}
	if _, _, err := other.Request(ctx, Folder(folder)); err != nil {
		t.Errorf("a request through the remote made = %v", err)
	}
}

// Suspected by the second independent review: with the record of the remote
// lost and the state kept, a request through another folder recorded it, and
// one remote's state would be used with another. Only the remote the state is
// of is recorded again; and a command that fails once a state is there does
// not take the record back.
func TestAStateIsUsedOnlyWithItsRemote(t *testing.T) {
	t.Parallel()
	laptop, _, remote := joined(t)
	other := t.TempDir()
	if _, err := machineAt(t).Init(ctx, Folder(other)); err != nil {
		t.Fatal(err)
	}
	record := filepath.Join(laptop.Home, "sync", "remote.json")
	if err := os.Remove(record); err != nil {
		t.Fatal(err)
	}
	if _, _, err := laptop.Request(ctx, Folder(other)); err == nil || !strings.Contains(err.Error(), "is not that remote") {
		t.Errorf("a request through another remote with the state kept = %v", err)
	}
	// Another remote holding other bytes where the state's records are.
	entries, err := os.ReadDir(filepath.Join(remote, "logs"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		records, err := os.ReadDir(filepath.Join(remote, "logs", e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range records {
			writeAt(t, filepath.Join(other, "logs", e.Name(), r.Name()), "other bytes")
		}
	}
	if _, _, err := laptop.Request(ctx, Folder(other)); err == nil || !strings.Contains(err.Error(), "is not that remote") {
		t.Errorf("a request through a remote with other records under the same names = %v", err)
	}
	if _, err := os.Stat(record); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the other remote was recorded: %v", err)
	}
	id, err := laptop.identity(false)
	if err != nil {
		t.Fatal(err)
	}
	failed := errors.New("failed")
	if err := laptop.useRemote(ctx, id, Folder(remote), "", nil, func(reconcile.Machine) error { return failed }); !errors.Is(err, failed) {
		t.Fatalf("useRemote = %v", err)
	}
	if got, err := laptop.recorded(); err != nil || got.Folder != filepath.Clean(remote) {
		t.Errorf("after a failed command with a state there, the remote recorded is %q, %v", got.Folder, err)
	}
	writeMemory(t, laptop, "C--src-a", "a.md", "- note\n")
	if r, err := laptop.Sync(ctx, DefaultPolicy(), false); err != nil || r.Published != 1 {
		t.Errorf("sync through the remote recorded again = %+v, %v", r, err)
	}
}

// Found by the third independent review: after a reset, the first file
// Claude Code writes in a project is that project's MEMORY.md, a path held
// before, published as an edit or, when much shorter, refused by the guard.
// Either way 39 of 40 files were taken away, short of every one, and the
// floor let them through.
func TestResettingClaudeCodeThenRewritingAnIndexEmptiesNoOtherMachine(t *testing.T) {
	t.Parallel()
	for name, line := range map[string]string{
		"a big index, refused by the guard":  "- [Note %02d](%s) - what note %d says about the project\n",
		"a small index, published as edited": "- %02d %s %d\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			laptop, pc, _ := joined(t)
			var index strings.Builder
			index.WriteString("# Memory\n\n")
			for i := range 39 {
				note := fmt.Sprintf("note-%02d.md", i)
				writeMemory(t, laptop, "C--src-p00", note, fmt.Sprintf("- note %d\n", i))
				fmt.Fprintf(&index, line, i, note, i)
			}
			writeMemory(t, laptop, "C--src-p00", "MEMORY.md", index.String())
			if _, err := laptop.Sync(ctx, DefaultPolicy(), false); err != nil {
				t.Fatal(err)
			}
			if r, err := pc.Sync(ctx, DefaultPolicy(), false); err != nil || len(r.Written) != 40 {
				t.Fatalf("pc: %d written, %v", len(r.Written), err)
			}
			if err := os.RemoveAll(filepath.Join(laptop.UserHome, ".claude", "projects")); err != nil {
				t.Fatal(err)
			}
			writeMemory(t, laptop, "C--src-p00", "MEMORY.md", "# Memory\n\n- [First](first.md) - the first note after the reset\n")
			writeMemory(t, laptop, "C--src-p00", "first.md", "- the first note after the reset\n")
			if r, err := laptop.Sync(ctx, DefaultPolicy(), false); !errors.Is(err, reconcile.ErrTooManyChanges) {
				t.Errorf("the laptop after the reset = %+v, %v; want ErrTooManyChanges", r, err)
			}
			if r, err := pc.Sync(ctx, DefaultPolicy(), false); err != nil || len(r.Removed) != 0 {
				t.Errorf("the PC = %+v, %v", r, err)
			}
		})
	}
}

// Found by the third independent review: a move was no removal for the rule
// on taking every file away, but was still counted as one by the share, so a
// big project moving with its memory, as migrate moves it, stopped every
// cycle on both machines.
func TestMovingABigProjectGoesThrough(t *testing.T) {
	t.Parallel()
	laptop, pc, _ := joined(t)
	for i := range 60 {
		writeMemory(t, laptop, "C--src-old", fmt.Sprintf("note-%02d.md", i), fmt.Sprintf("- note %d\n", i))
	}
	writeMemory(t, laptop, "C--src-other", "a.md", "- another project\n")
	if _, err := laptop.Sync(ctx, DefaultPolicy(), false); err != nil {
		t.Fatal(err)
	}
	if r, err := pc.Sync(ctx, DefaultPolicy(), false); err != nil || len(r.Written) != 61 {
		t.Fatalf("pc: %d written, %v", len(r.Written), err)
	}
	if err := os.Rename(filepath.Join(projects(laptop), "C--src-old"), filepath.Join(projects(laptop), "C--src-new")); err != nil {
		t.Fatal(err)
	}
	if r, err := laptop.Sync(ctx, DefaultPolicy(), false); err != nil || r.Published != 120 {
		t.Fatalf("the laptop after the move = published %d, %v", r.Published, err)
	}
	r, err := pc.Sync(ctx, DefaultPolicy(), false)
	if err != nil || len(r.Written) != 60 || len(r.Removed) != 60 {
		t.Errorf("the PC after the move = written %d, removed %d, %v", len(r.Written), len(r.Removed), err)
	}
	if got, ok := readMemory(t, pc, "C--src-new", "note-07.md"); !ok || got != "- note 7\n" {
		t.Errorf("the PC holds %q, %v", got, ok)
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
