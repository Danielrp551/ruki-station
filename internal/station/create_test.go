package station

import (
	"encoding/json"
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

// publishedPair is configPair with the laptop's adoption published, so that
// the laptop has read the group, and the default profile's projects and
// sessions as each machine's stores of them.
func publishedPair(t *testing.T) (laptop, pc Station) {
	t.Helper()
	laptop, pc = configPair(t)
	for _, s := range []Station{laptop, pc} {
		if err := os.MkdirAll(filepath.Join(s.UserHome, ".claude", "sessions"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := laptop.AdoptConfig(ctx, AdoptOptions{}); err != nil {
		t.Fatal(err)
	}
	approvedIn(t, laptop.Config())
	if r, err := laptop.Config().WorkspaceSync(ctx, WorkspaceOptions{}); err != nil || r.Published == 0 {
		t.Fatalf("the laptop's first cycle published %d: %v", r.Published, err)
	}
	return laptop, pc
}

// rootFiles is every file below s's config root with its bytes.
func rootFiles(t *testing.T, s Station) map[string]string {
	t.Helper()
	root, err := s.Config().Root()
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	err = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(path)
		rel, _ := filepath.Rel(root, path)
		out[filepath.ToSlash(rel)] = string(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// holdsApproval tells whether s's config group holds an approval.
func holdsApproval(t *testing.T, s Station) bool {
	t.Helper()
	st, err := s.Config().WorkspaceStatus()
	if err != nil {
		t.Fatal(err)
	}
	return st.Approved != ""
}

// A create makes the folder, each link to this machine's store of it, and
// nothing else in it; declares the profile with --like's layer and enables
// it here; and takes back the approval.
func TestCreateMakesALinkedDeclaredProfile(t *testing.T) {
	t.Parallel()
	laptop, _ := publishedPair(t)
	self := configID(t, laptop)
	r, err := laptop.CreateProfile(ctx, CreateOptions{ID: "test", Like: "work"})
	if err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(laptop.UserHome, ".claude-test")
	if r.Folder != folder || r.Declared || !r.Unapproved {
		t.Errorf("the report: %+v", r)
	}
	for _, name := range []string{"projects", "sessions"} {
		to, ok := link.Read(filepath.Join(folder, name))
		store := filepath.Join(laptop.UserHome, ".claude", name)
		a, errA := os.Stat(to)
		b, errB := os.Stat(store)
		if !ok || errA != nil || errB != nil || !os.SameFile(a, b) {
			t.Errorf("%s: a link to %q (%v), not to the store %s", name, to, ok, store)
		}
	}
	entries, err := os.ReadDir(folder)
	if err != nil || len(entries) != 2 {
		t.Errorf("the folder holds %d entries (%v): only the two links", len(entries), err)
	}
	if !slices.Contains(r.Left, "skills") || slices.Contains(r.Left, "projects") {
		t.Errorf("left without a link: %v", r.Left)
	}
	var p map[string]any
	if err := json.Unmarshal([]byte(readRoot(t, laptop, "profiles/test/profile.json")), &p); err != nil ||
		p["folder"] != ".claude-test" || p["default"] != false || p["launcher"] != "claude-test" ||
		!slices.Equal(anyStrings(p["shared"]), []string{"projects", "sessions"}) {
		t.Errorf("profile.json: %v, %v", p, err)
	}
	if got, want := readRoot(t, laptop, "profiles/test/settings.json"), readRoot(t, laptop, "profiles/work/settings.json"); got != want || !strings.Contains(got, `"cleanupPeriodDays": 60`) {
		t.Errorf("the layer taken from work:\n%s\nwork's:\n%s", got, want)
	}
	var enabled map[string]string
	if err := json.Unmarshal([]byte(readRoot(t, laptop, profilesFile(self))), &enabled); err != nil || enabled["test"] != ".claude-test" || enabled["work"] != ".claude-work" {
		t.Errorf("profiles.json: %v, %v", enabled, err)
	}
	if holdsApproval(t, laptop) {
		t.Error("the approval was not taken back")
	}
	// Before its first start, the profile is what a create stopped after
	// its links leaves: the same create again finds it all made; one with
	// another layer is refused, as a person's edit would be.
	if again, err := laptop.CreateProfile(ctx, CreateOptions{ID: "test", Like: "work"}); err != nil || !again.Resumed || len(again.Wrote) != 0 {
		t.Errorf("the same create again: %+v, %v", again, err)
	}
	if _, err := laptop.CreateProfile(ctx, CreateOptions{ID: "test"}); err == nil || !strings.Contains(err.Error(), "otherwise than --create writes them") {
		t.Errorf("a second create with another layer: %v", err)
	}
	// Once Claude Code has started in it, it is a profile of its own.
	writeAt(t, filepath.Join(folder, ".claude.json"), "{}")
	if _, err := laptop.CreateProfile(ctx, CreateOptions{ID: "test", Like: "work"}); err == nil || !strings.Contains(err.Error(), "is a Claude Code profile already") {
		t.Errorf("a create over a started profile: %v", err)
	}
}

func anyStrings(v any) []string {
	list, _ := v.([]any)
	var out []string
	for _, x := range list {
		s, _ := x.(string)
		out = append(out, s)
	}
	return out
}

// --like keeps the source's removals and drops its generations.
func TestCreateLikeKeepsRemovalsDropsGenerations(t *testing.T) {
	t.Parallel()
	laptop, _ := publishedPair(t)
	root, err := laptop.Config().Root()
	if err != nil {
		t.Fatal(err)
	}
	writeAt(t, filepath.Join(root, "profiles", "work", "settings.json"),
		"{\n  \"$ruki\": {\n    \"generations\": {\n      \"/language\": 2\n    },\n    \"removed\": [\n      \"/env/X\",\n      \"/permissions/deny\"\n    ]\n  },\n  \"language\": \"es\"\n}\n")
	if _, err := laptop.CreateProfile(ctx, CreateOptions{ID: "test", Like: "work"}); err != nil {
		t.Fatal(err)
	}
	// /permissions/deny names no setting nor rule: the new file would be held
	// for it, every cycle, as one a person wrote.
	const rel = "profiles/test/settings.json"
	got := readRoot(t, laptop, rel)
	if strings.Contains(got, "generations") || !strings.Contains(got, `"/env/X"`) || strings.Contains(got, `"/permissions/deny"`) || !strings.Contains(got, `"language": "es"`) {
		t.Errorf("the layer taken:\n%s", got)
	}
	if out, err := decl.Edited(rel, nil, []byte(got)); err != nil || string(out) != got {
		t.Errorf("the next cycle would hold it: %v", err)
	}
}

// --preview says what a create would do and changes nothing: no folder, the
// root as it was, the approval kept.
func TestCreatePreviewChangesNothing(t *testing.T) {
	t.Parallel()
	laptop, _ := publishedPair(t)
	before := rootFiles(t, laptop)
	r, err := laptop.CreateProfile(ctx, CreateOptions{ID: "test", Like: "work", Preview: true})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(r.Wrote, "profiles/test/profile.json") || len(r.Links) != 2 {
		t.Errorf("the preview: %+v", r)
	}
	if _, err := os.Lstat(r.Folder); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the preview made %s: %v", r.Folder, err)
	}
	if after := rootFiles(t, laptop); !maps.Equal(after, before) {
		t.Errorf("the preview wrote in the root: %d files, %d before", len(after), len(before))
	}
	if !holdsApproval(t, laptop) {
		t.Error("the preview took back the approval")
	}
}

// What a create refuses, it refuses before it makes anything.
func TestCreateRefusals(t *testing.T) {
	t.Parallel()
	laptop, pc := publishedPair(t)
	home := laptop.UserHome
	if err := os.WriteFile(filepath.Join(home, ".claude-file"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := link.Dir(filepath.Join(home, ".claude-linked"), filepath.Join(home, ".claude")); err != nil {
		t.Fatal(err)
	}
	// A link to a folder that is gone (os.Stat would not see it) and a
	// folder of the id's in another case.
	gone := filepath.Join(t.TempDir(), "gone")
	if err := os.Mkdir(gone, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := link.Dir(filepath.Join(home, ".claude-dangling"), gone); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	writeAt(t, filepath.Join(home, ".claude-Case", "notes.md"), "mine\n")
	root, err := laptop.Config().Root()
	if err != nil {
		t.Fatal(err)
	}
	writeAt(t, filepath.Join(root, "profiles", "conflicted", "profile.json"), "{}\n")
	writeAt(t, filepath.Join(root, "profiles", "conflicted", "settings.json"),
		`{"$ruki": {"conflicts": {"/language": {"generation": 0, "values": [{"value": "en"}, {"value": "es"}]}}}}`)
	before := rootFiles(t, laptop)
	for _, c := range []struct {
		o    CreateOptions
		want string
	}{
		{CreateOptions{ID: "default"}, "default profile"},
		{CreateOptions{ID: "codex"}, "Codex's profile"},
		{CreateOptions{ID: "Test"}, "no profile id"},
		{CreateOptions{ID: "-x"}, "no profile id"},
		{CreateOptions{ID: "a/b"}, "no profile id"},
		{CreateOptions{ID: "x."}, "cannot name a folder on every machine"},
		{CreateOptions{ID: "con"}, "cannot name a folder on every machine"},
		{CreateOptions{ID: "nul"}, "cannot name a folder on every machine"},
		{CreateOptions{ID: "com1"}, "cannot name a folder on every machine"},
		{CreateOptions{ID: "x.exe"}, "launcher's name"},
		{CreateOptions{ID: "work"}, "is a Claude Code profile already: config adopt --profile work"},
		{CreateOptions{ID: "file"}, "exists, and --create touches nothing there: move it away"},
		{CreateOptions{ID: "linked"}, "exists, and --create touches nothing there: move it away"},
		{CreateOptions{ID: "dangling"}, "exists, and --create touches nothing there: move it away"},
		{CreateOptions{ID: "case"}, ".claude-Case exists, and --create touches nothing there"},
		{CreateOptions{ID: "test", Like: "nobody"}, "declares no profile nobody"},
		{CreateOptions{ID: "test", Like: "../work"}, "names no profile id"},
		{CreateOptions{ID: "test", Like: "conflicted"}, "in conflict"},
	} {
		if _, err := laptop.CreateProfile(ctx, c.o); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: %v, want %q", c.o, err, c.want)
		}
	}
	if _, err := os.Lstat(filepath.Join(home, ".claude-test")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a refused create left .claude-test: %v", err)
	}
	if b, err := os.ReadFile(filepath.Join(home, ".claude-Case", "notes.md")); err != nil || string(b) != "mine\n" {
		t.Errorf("a refused create touched .claude-Case: %q, %v", b, err)
	}
	if after := rootFiles(t, laptop); !maps.Equal(after, before) {
		t.Errorf("a refused create wrote in the root")
	}
	if !holdsApproval(t, laptop) {
		t.Error("a refused create took back the approval")
	}
	// A machine that has read nothing of the group declares nothing.
	if err := os.MkdirAll(filepath.Join(pc.UserHome, ".claude", "sessions"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := pc.CreateProfile(ctx, CreateOptions{ID: "test"}); err == nil || !strings.Contains(err.Error(), "read nothing of the config group") {
		t.Errorf("a create before reading the group: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(pc.UserHome, ".claude-test")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a create refused for the group left its folder: %v", err)
	}
}

// Without a store of sessions here, no profile is made: the new one would
// not see the others' sessions.
func TestCreateNeedsTheStores(t *testing.T) {
	t.Parallel()
	laptop, _ := publishedPair(t)
	if err := os.Remove(filepath.Join(laptop.UserHome, ".claude", "sessions")); err != nil {
		t.Fatal(err)
	}
	if _, err := laptop.CreateProfile(ctx, CreateOptions{ID: "test"}); err == nil || !strings.Contains(err.Error(), "sessions folder") {
		t.Errorf("a create without a store of sessions: %v", err)
	}
	if err := os.Remove(projects(laptop)); err != nil {
		t.Fatal(err)
	}
	if _, err := laptop.CreateProfile(ctx, CreateOptions{ID: "test"}); err == nil || !strings.Contains(err.Error(), "projects folder") {
		t.Errorf("a create without a store of projects: %v", err)
	}
}

// A link that fails midway takes away what the create made: the links as
// links (the stores keep what they hold), then the folder; nothing is
// declared, and the approval stays. Not parallel: it sets makeLink.
func TestCreateUndoesWhatItMade(t *testing.T) {
	laptop, _ := publishedPair(t)
	writeAt(t, filepath.Join(projects(laptop), "kept.md"), "kept\n")
	before := rootFiles(t, laptop)
	calls := 0
	old := makeLink
	t.Cleanup(func() { makeLink = old })
	makeLink = func(path, target string) error {
		if calls++; calls == 2 {
			return errors.New("the second link fails")
		}
		return old(path, target)
	}
	if _, err := laptop.CreateProfile(ctx, CreateOptions{ID: "test"}); err == nil || !strings.Contains(err.Error(), "the second link fails") {
		t.Fatalf("a create whose second link fails: %v", err)
	}
	if calls != 2 {
		t.Errorf("%d links tried", calls)
	}
	if _, err := os.Lstat(filepath.Join(laptop.UserHome, ".claude-test")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the folder is left: %v", err)
	}
	if b, err := os.ReadFile(filepath.Join(projects(laptop), "kept.md")); err != nil || string(b) != "kept\n" {
		t.Errorf("the store lost what it held: %q, %v", b, err)
	}
	if after := rootFiles(t, laptop); !maps.Equal(after, before) {
		t.Error("a failed create declared the profile")
	}
	if !holdsApproval(t, laptop) {
		t.Error("a create that failed before declaring took back the approval")
	}
}

// A profile the group declares already, made on the other machine, is only
// made and enabled on this one: --like has no say there.
func TestCreateEnablesAProfileDeclaredElsewhere(t *testing.T) {
	t.Parallel()
	laptop, pc := publishedPair(t)
	if _, err := laptop.CreateProfile(ctx, CreateOptions{ID: "test", Like: "work"}); err != nil {
		t.Fatal(err)
	}
	approvedIn(t, laptop.Config())
	if r, err := laptop.Config().WorkspaceSync(ctx, WorkspaceOptions{}); err != nil || r.Published == 0 {
		t.Fatalf("the laptop's cycle published %d: %v", r.Published, err)
	}
	approvedIn(t, pc.Config())
	if _, err := pc.Config().WorkspaceSync(ctx, WorkspaceOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := pc.CreateProfile(ctx, CreateOptions{ID: "test", Like: "work"}); err == nil || !strings.Contains(err.Error(), "--like has no say") {
		t.Errorf("--like on a profile declared elsewhere: %v", err)
	}
	r, err := pc.CreateProfile(ctx, CreateOptions{ID: "test"})
	if err != nil {
		t.Fatal(err)
	}
	pcID := configID(t, pc)
	if !r.Declared || !slices.Equal(r.Wrote, []string{profilesFile(pcID)}) || !r.Unapproved {
		t.Errorf("the PC's create: %+v", r)
	}
	var enabled map[string]string
	if err := json.Unmarshal([]byte(readRoot(t, pc, profilesFile(pcID))), &enabled); err != nil || enabled["test"] != ".claude-test" {
		t.Errorf("the PC's profiles.json: %v, %v", enabled, err)
	}
	if _, ok := link.Read(filepath.Join(pc.UserHome, ".claude-test", "projects")); !ok {
		t.Error("the PC's profile has no link to its store of projects")
	}
}
