package station

// Tests of the independent review of step 14e's first commit, taken in:
// each showed a defect, fixed since, or a guard no test pinned.

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/decl"
	"github.com/Danielrp551/ruki-station/internal/link"
)

// Defect: a failure after the approval was taken back said only the error,
// and the approval stayed gone; nothing tested that stage. A person's edit
// of what --create writes, made while the group's lock is let go, is found
// by the second plan: nothing is written over it, the folder and links go,
// and the report says the approval was taken back. Not parallel: it sets
// betweenPlans.
func TestCreateFailingAfterTheApprovalSaysIt(t *testing.T) {
	laptop, _ := publishedPair(t)
	self := configID(t, laptop)
	root, err := laptop.Config().Root()
	if err != nil {
		t.Fatal(err)
	}
	enabledBefore := readRoot(t, laptop, profilesFile(self))
	const mine = "{\n  \"folder\": \".claude-test\",\n  \"launcher\": \"mine\"\n}\n"
	old := betweenPlans
	t.Cleanup(func() { betweenPlans = old })
	betweenPlans = func() { writeAt(t, filepath.Join(root, "profiles", "test", "profile.json"), mine) }
	r, err := laptop.CreateProfile(ctx, CreateOptions{ID: "test"})
	if err == nil || !strings.Contains(err.Error(), "otherwise than --create writes them") || !r.Unapproved {
		t.Fatalf("a create whose second plan fails: %v, unapproved %v", err, r.Unapproved)
	}
	if got := readRoot(t, laptop, "profiles/test/profile.json"); got != mine {
		t.Errorf("the person's edit was written over:\n%s", got)
	}
	if got := readRoot(t, laptop, profilesFile(self)); got != enabledBefore {
		t.Errorf("profiles.json changed:\n%s", got)
	}
	if _, err := os.Lstat(r.Folder); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the folder is left: %v", err)
	}
	if holdsApproval(t, laptop) {
		t.Error("the report says the approval was taken back, and it holds one")
	}
}

// Defect: the declarations were written by name, profiles.json first, so a
// stop between them left a profile enabled and not declared. A write that
// fails after the first leaves the profile declared at most, never enabled;
// the folder and links go. Not parallel: it sets writeDeclaration.
func TestCreateWriteFailingMidway(t *testing.T) {
	laptop, _ := publishedPair(t)
	self := configID(t, laptop)
	enabledBefore := readRoot(t, laptop, profilesFile(self))
	calls := 0
	old := writeDeclaration
	t.Cleanup(func() { writeDeclaration = old })
	writeDeclaration = func(path string, data []byte) error {
		if calls++; calls == 2 {
			return errors.New("the second write fails")
		}
		return old(path, data)
	}
	r, err := laptop.CreateProfile(ctx, CreateOptions{ID: "test"})
	if err == nil || !strings.Contains(err.Error(), "the second write fails") || !r.Unapproved {
		t.Fatalf("a create whose second write fails: %v, unapproved %v", err, r.Unapproved)
	}
	if readRoot(t, laptop, "profiles/test/profile.json") == "" {
		t.Error("the first write, profile.json, is not there")
	}
	if got := readRoot(t, laptop, profilesFile(self)); got != enabledBefore {
		t.Errorf("the profile is enabled though not all declared:\n%s", got)
	}
	if _, err := os.Lstat(r.Folder); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the folder is left: %v", err)
	}
	// Run again, it finds what it wrote and finishes.
	again, err := laptop.CreateProfile(ctx, CreateOptions{ID: "test"})
	if err != nil || !slices.Contains(again.Same, "profiles/test/profile.json") || !slices.Contains(again.Wrote, profilesFile(self)) {
		t.Errorf("the create run again: %+v, %v", again, err)
	}
}

// Defect: a create stopped hard (a window closed, a power cut) left the
// folder with links to the stores, and the next create told the person to
// adopt it, which cannot work. Such a leftover, only links each to this
// machine's store of its name, is taken as made; anything else there is
// refused and left as it is.
func TestCreateResumesWhatAStoppedCreateLeft(t *testing.T) {
	t.Parallel()
	laptop, _ := publishedPair(t)
	folder := filepath.Join(laptop.UserHome, ".claude-test")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := link.Dir(filepath.Join(folder, "projects"), projects(laptop)); err != nil {
		t.Fatal(err)
	}
	r, err := laptop.CreateProfile(ctx, CreateOptions{ID: "test"})
	if err != nil || !r.Resumed || !slices.Equal(r.Kept, []string{"projects"}) {
		t.Fatalf("a create over its own leftover: %+v, %v", r, err)
	}
	if _, ok := link.Read(filepath.Join(folder, "sessions")); !ok {
		t.Error("the link the stopped create had not made yet is not made")
	}
	// A leftover with anything else in it is not the command's own.
	for name, extra := range map[string]func(dir string){
		"other": func(dir string) { writeAt(t, filepath.Join(dir, "notes.md"), "mine\n") },
		"elsewhere": func(dir string) {
			if err := link.Dir(filepath.Join(dir, "projects"), t.TempDir()); err != nil {
				t.Fatal(err)
			}
		},
	} {
		dir := filepath.Join(laptop.UserHome, ".claude-"+name)
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		extra(dir)
		if _, err := laptop.CreateProfile(ctx, CreateOptions{ID: name}); err == nil || !strings.Contains(err.Error(), "move it away") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if b, err := os.ReadFile(filepath.Join(laptop.UserHome, ".claude-other", "notes.md")); err != nil || string(b) != "mine\n" {
		t.Errorf("a refused leftover was touched: %q, %v", b, err)
	}
}

// Undo takes away only what it made: a file put in the folder meanwhile
// keeps the folder; a leftover taken as made keeps its folder and links.
// Not parallel: it sets makeLink.
func TestCreateUndoKeepsWhatItDidNotMake(t *testing.T) {
	laptop, _ := publishedPair(t)
	old := makeLink
	t.Cleanup(func() { makeLink = old })
	calls := 0
	makeLink = func(path, target string) error {
		if calls++; calls == 2 {
			return errors.New("the second link fails")
		}
		writeAt(t, filepath.Join(filepath.Dir(path), "foreign.md"), "not the create's\n")
		return old(path, target)
	}
	r, err := laptop.CreateProfile(ctx, CreateOptions{ID: "test"})
	if err == nil {
		t.Fatal("a create whose second link fails succeeded")
	}
	entries, err := os.ReadDir(r.Folder)
	if err != nil || len(entries) != 1 || entries[0].Name() != "foreign.md" {
		t.Errorf("after undo the folder holds %v (%v): only the file the create did not make", entries, err)
	}
	// A leftover taken as made, its next link failing: it stays as it was.
	folder := filepath.Join(laptop.UserHome, ".claude-left")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := old(filepath.Join(folder, "projects"), projects(laptop)); err != nil {
		t.Fatal(err)
	}
	makeLink = func(string, string) error { return errors.New("no link") }
	if _, err := laptop.CreateProfile(ctx, CreateOptions{ID: "left"}); err == nil {
		t.Fatal("a create whose link fails succeeded")
	}
	if _, ok := link.Read(filepath.Join(folder, "projects")); !ok {
		t.Error("undo took away a link it did not make")
	}
}

// A profile declared on another machine is read from its declaration, as a
// person may leave it (a byte order mark first): the folder it names, its
// launcher's name, and what it shares against the links made here; one
// declared in another folder, or with its folder in conflict, is refused.
func TestCreateReadsTheDeclarationOfAProfileMadeElsewhere(t *testing.T) {
	t.Parallel()
	laptop, pc := publishedPair(t)
	if _, err := laptop.CreateProfile(ctx, CreateOptions{ID: "test", Like: "work"}); err != nil {
		t.Fatal(err)
	}
	approvedIn(t, laptop.Config())
	if _, err := laptop.Config().WorkspaceSync(ctx, WorkspaceOptions{}); err != nil {
		t.Fatal(err)
	}
	approvedIn(t, pc.Config())
	if _, err := pc.Config().WorkspaceSync(ctx, WorkspaceOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(pc.UserHome, ".claude", "skills"), 0o700); err != nil {
		t.Fatal(err)
	}
	root, err := pc.Config().Root()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "profiles", "test", "profile.json")
	declared, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		data, want string
	}{
		{strings.Replace(string(declared), ".claude-test", ".claude-other", 1), `names the folder ".claude-other"`},
		{`{"$ruki": {"conflicts": {"/folder": {"generation": 0, "values": [{"value": ".claude-test"}, {"value": ".claude-x"}]}}}, "launcher": "claude-test"}`, "in conflict"},
	} {
		writeAt(t, path, c.data)
		if _, err := pc.CreateProfile(ctx, CreateOptions{ID: "test", Preview: true}); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("declared as %s: %v, want %q", c.data, err, c.want)
		}
	}
	renamed := strings.Replace(string(declared), `"claude-test"`, `"claude-tester"`, 1)
	writeAt(t, path, "\xef\xbb\xbf"+renamed)
	r, err := pc.CreateProfile(ctx, CreateOptions{ID: "test"})
	if err != nil {
		t.Fatal(err)
	}
	if !r.Declared || r.Launcher != "claude-tester" || !slices.Equal(r.Undeclared, []string{"skills"}) || len(r.Unlinked) != 0 {
		t.Errorf("the PC's create: %+v", r)
	}
}

// --like takes a layer as a person may leave it, a byte order mark first;
// one the config cycle would hold (what looks like a credential) is refused
// before anything is made.
func TestCreateLikeLayerAsAPersonLeavesIt(t *testing.T) {
	t.Parallel()
	laptop, _ := publishedPair(t)
	root, err := laptop.Config().Root()
	if err != nil {
		t.Fatal(err)
	}
	work := filepath.Join(root, "profiles", "work", "settings.json")
	layer, err := os.ReadFile(work)
	if err != nil {
		t.Fatal(err)
	}
	writeAt(t, work, "\xef\xbb\xbf"+string(layer))
	if _, err := laptop.CreateProfile(ctx, CreateOptions{ID: "test", Like: "work"}); err != nil {
		t.Fatal(err)
	}
	if got := readRoot(t, laptop, "profiles/test/settings.json"); got != string(layer) {
		t.Errorf("the layer taken through a byte order mark:\n%s\nwant:\n%s", got, layer)
	}
	// Built here, so that no credential's shape is written in this file.
	key := "AKIA" + strings.Repeat("Q", 16)
	writeAt(t, work, "{\n  \"env\": {\n    \"K\": \""+key+"\"\n  }\n}\n")
	before := rootFiles(t, laptop)
	if _, err := laptop.CreateProfile(ctx, CreateOptions{ID: "held", Like: "work"}); err == nil || !strings.Contains(err.Error(), "the config cycle would hold") {
		t.Errorf("a layer the cycle would hold: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(laptop.UserHome, ".claude-held")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a held create made its folder: %v", err)
	}
	if after := rootFiles(t, laptop); !maps.Equal(after, before) {
		t.Error("a held create wrote in the root")
	}
}

// A plain create, no --like: an empty layer, published by the next cycle,
// received by the other machine as written.
func TestCreatePlainEndToEnd(t *testing.T) {
	t.Parallel()
	laptop, pc := publishedPair(t)
	r, err := laptop.CreateProfile(ctx, CreateOptions{ID: "plain"})
	if err != nil {
		t.Fatal(err)
	}
	empty, err := decl.Normal("profiles/plain/settings.json", []byte("{}"))
	if err != nil {
		t.Fatal(err)
	}
	if got := readRoot(t, laptop, "profiles/plain/settings.json"); got != string(empty) || r.Declared || r.Launcher != "claude-plain" {
		t.Errorf("the plain create: %q, %+v", got, r)
	}
	approvedIn(t, laptop.Config())
	if s, err := laptop.Config().WorkspaceSync(ctx, WorkspaceOptions{}); err != nil || s.Published == 0 {
		t.Fatalf("the laptop's cycle published %d: %v", s.Published, err)
	}
	approvedIn(t, pc.Config())
	if _, err := pc.Config().WorkspaceSync(ctx, WorkspaceOptions{}); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"profiles/plain/profile.json", "profiles/plain/settings.json"} {
		if got, want := readRoot(t, pc, rel), readRoot(t, laptop, rel); got != want || got == "" {
			t.Errorf("%s on the PC: %q, the laptop's %q", rel, got, want)
		}
	}
}

// Adoption writes this machine's profiles.json last too: a write that fails
// before it leaves the profile declared at most, never enabled and not
// declared (found by the independent review of step 14e's first commit).
// Not parallel: it sets writeDeclaration.
func TestAdoptionEnablesLast(t *testing.T) {
	laptop, _ := publishedPair(t)
	self := configID(t, laptop)
	enabledBefore := readRoot(t, laptop, profilesFile(self))
	writeAt(t, filepath.Join(laptop.UserHome, ".claude-mini", "settings.json"), `{"language": "es"}`)
	// The fourth write: by name alone, profiles.json (machines/<m>/ after
	// the profile's own two machine layers) would be the third.
	calls := 0
	old := writeDeclaration
	t.Cleanup(func() { writeDeclaration = old })
	writeDeclaration = func(path string, data []byte) error {
		if calls++; calls == 4 {
			return errors.New("the fourth write fails")
		}
		return old(path, data)
	}
	r, err := laptop.AdoptConfig(ctx, AdoptOptions{Profile: "mini"})
	if err == nil || !r.Unapproved || len(r.Wrote) != 3 || slices.Contains(r.Wrote, profilesFile(self)) {
		t.Fatalf("an adoption whose fourth write fails: wrote %v, unapproved %v, %v", r.Wrote, r.Unapproved, err)
	}
	if got := readRoot(t, laptop, profilesFile(self)); got != enabledBefore {
		t.Errorf("the profile is enabled though not all declared:\n%s", got)
	}
}
