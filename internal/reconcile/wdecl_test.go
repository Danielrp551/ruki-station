package reconcile

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/decl"
	"github.com/Danielrp551/ruki-station/internal/ledger"
)

const workSettings = "profiles/work/settings.json"

// configStations makes a config group of two machines, each with a root of
// its own, marked as init and join mark it.
func configStations(t *testing.T) (laptop, pc wstation) {
	t.Helper()
	root := t.TempDir()
	l, p := machine(t, root), machine(t, root)
	l.Class, p.Class = ledger.Config, ledger.Config
	if err := Init(ctx, l); err != nil {
		t.Fatal(err)
	}
	enroll(t, l, p)
	return markedStation(t, l), markedStation(t, p)
}

// putDecl writes a declaration in normal form, as adopt and the scan write
// them.
func (w wstation) putDecl(t *testing.T, path, text string) {
	t.Helper()
	n, err := decl.Normal(path, []byte(text))
	if err != nil {
		t.Fatal(err)
	}
	w.put(t, path, string(n))
}

// The config class runs the stored engine with words and bytes of its own.
func TestTheConfigClassRunsTheStoredEngine(t *testing.T) {
	t.Parallel()
	c := ledger.Config
	if !c.Stored() || groupName(c) != "config" || verb(c, "leave") != "config leave" {
		t.Errorf("config: stored %v, group %q, verb %q", c.Stored(), groupName(c), verb(c, "leave"))
	}
	if markOf(c) != (formatMark{Format: workspaceFormat, Class: c}) {
		t.Errorf("config's mark %+v", markOf(c))
	}
	if recordLimit(c) != recordLimit(ledger.Workspace) || enrollmentLimit(c) != enrollmentLimit(ledger.Workspace) {
		t.Error("config's limits are not the stored engine's")
	}
	v := Version{Path: "a.json", Content: "c"}
	if newGraph(c).ID(v) != classID(c)(v) || classID(c)(v) == workspaceID(v) {
		t.Error("config's versions take another class's ids")
	}
	if kindFor(c, "profiles/work/settings.json") != kindDecl || kindFor(c, "global/files/CLAUDE.md") != kindMarkers ||
		kindFor(ledger.Workspace, "x/settings.json") != kindJSON {
		t.Error("the merge kinds by class")
	}
}

// Two machines change one declaration apart: sets merge by element, a unit
// changed both ways is a conflict kept in the file, and both machines end on
// one file, said in every cycle's report until resolved.
func TestConfigDeclarationsMergeByUnit(t *testing.T) {
	t.Parallel()
	laptop, pc := configStations(t)
	laptop.putDecl(t, workSettings, `{"language":"es","permissions":{"allow":["Bash(ls)"]}}`)
	laptop.cycle(t)
	pc.cycle(t)
	laptop.putDecl(t, workSettings, `{"language":"es","model":"opus","permissions":{"allow":["Bash(ls)","Read(a)"]}}`)
	pc.putDecl(t, workSettings, `{"language":"es","model":"sonnet","permissions":{"allow":["Bash(ls)","Edit(b)"]}}`)
	laptop.cycle(t)
	pc.cycle(t)
	r := laptop.cycle(t)
	l, p := laptop.files(t)[workSettings], pc.files(t)[workSettings]
	if l != p {
		t.Fatalf("two files:\n%s\n%s", l, p)
	}
	if strings.Contains(l, `"model":`) || !strings.Contains(l, `"/model"`) || !strings.Contains(l, `"Read(a)"`) || !strings.Contains(l, `"Edit(b)"`) {
		t.Errorf("merged:\n%s", l)
	}
	if !slices.Equal(r.KeyConflicts, []string{workSettings + " (1)"}) || !slices.ContainsFunc(r.CycleNotes, func(n string) bool {
		return strings.Contains(n, "config status lists them")
	}) {
		t.Errorf("the report: %v, %v", r.KeyConflicts, r.CycleNotes)
	}
	if len(laptop.files(t)) != 1 {
		t.Errorf("a copy was made: %v", laptop.files(t))
	}
}

// A person resolves a conflict by hand, the member written and the conflict
// taken away: the scan writes it as a resolution, it goes next cycle, and
// the other machine takes it.
func TestAPersonsResolutionByHandTravels(t *testing.T) {
	t.Parallel()
	laptop, pc := configStations(t)
	laptop.putDecl(t, workSettings, `{"model":"haiku"}`)
	laptop.cycle(t)
	pc.cycle(t)
	laptop.putDecl(t, workSettings, `{"model":"opus"}`)
	pc.putDecl(t, workSettings, `{"model":"sonnet"}`)
	laptop.cycle(t)
	pc.cycle(t)
	laptop.cycle(t)
	laptop.put(t, workSettings, `{"model": "opus"}`)
	r := laptop.cycle(t)
	if !slices.ContainsFunc(r.Notes, func(n string) bool { return strings.Contains(n, "written as its resolution") }) {
		t.Errorf("the hand edit was not written as a resolution: %v", r.Notes)
	}
	if g, err := decl.Generation(workSettings, []byte(laptop.files(t)[workSettings]), "/model"); err != nil || g != 1 {
		t.Errorf("generation %d, %v:\n%s", g, err, laptop.files(t)[workSettings])
	}
	laptop.cycle(t)
	pc.cycle(t)
	if l, p := laptop.files(t)[workSettings], pc.files(t)[workSettings]; l != p || strings.Contains(p, "conflicts") || !strings.Contains(p, `"opus"`) {
		t.Errorf("after the resolution:\n%s\n%s", l, p)
	}
	if r := pc.cycle(t); len(r.KeyConflicts) != 0 {
		t.Errorf("still in conflict: %v", r.KeyConflicts)
	}
}

// A file that is no declaration is held, said every cycle, and goes once
// mended.
func TestANonDeclarationIsHeld(t *testing.T) {
	t.Parallel()
	laptop, pc := configStations(t)
	laptop.put(t, workSettings, `{"permissions":{"allow":null}}`)
	for range 2 {
		r := laptop.cycle(t)
		if !slices.ContainsFunc(r.Notes, func(n string) bool { return strings.Contains(n, "it is held") }) {
			t.Errorf("not said held: %v", r.Notes)
		}
	}
	pc.cycle(t)
	if _, ok := pc.files(t)[workSettings]; ok {
		t.Error("a file that is no declaration went")
	}
	laptop.putDecl(t, workSettings, `{"permissions":{"allow":["Bash(ls)"]}}`)
	laptop.cycle(t)
	pc.cycle(t)
	if !strings.Contains(pc.files(t)[workSettings], "Bash(ls)") {
		t.Errorf("the mended file did not go: %v", pc.files(t))
	}
}

// Two machines make one declaration apart, with no version in common: it
// merges over nothing, as one file, never a copy.
func TestADeclarationMadeApartMergesOverNothing(t *testing.T) {
	t.Parallel()
	laptop, pc := configStations(t)
	laptop.putDecl(t, workSettings, `{"language":"es","permissions":{"allow":["A"]}}`)
	pc.putDecl(t, workSettings, `{"language":"en","permissions":{"allow":["B"]}}`)
	laptop.cycle(t)
	pc.cycle(t)
	laptop.cycle(t)
	l, p := laptop.files(t), pc.files(t)
	if len(l) != 1 || len(p) != 1 || l[workSettings] != p[workSettings] {
		t.Fatalf("two machines:\n%v\n%v", l, p)
	}
	if got := l[workSettings]; !strings.Contains(got, `"/language"`) || !strings.Contains(got, `"A"`) || !strings.Contains(got, `"B"`) {
		t.Errorf("merged over nothing:\n%s", got)
	}
}

// A config machine's store keys its versions by its class's ids: read
// again, every version with a parent is in the graph, none waiting.
func TestAConfigStoreKeepsItsClasssIDs(t *testing.T) {
	t.Parallel()
	laptop, _ := configStations(t)
	laptop.putDecl(t, workSettings, `{"language":"es"}`)
	laptop.cycle(t)
	laptop.putDecl(t, workSettings, `{"language":"en"}`)
	laptop.cycle(t)
	s, err := open(laptop.Machine)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.graph.waiting) != 0 {
		t.Errorf("%d versions wait for a parent", len(s.graph.waiting))
	}
	id := s.state.Local[workSettings]
	v, ok := s.graph.Version(id)
	if !ok || len(v.Parents) != 1 || id != classID(ledger.Config)(v) {
		t.Errorf("the local version %s: %+v, %v", id, v, ok)
	}
	s.close()
	if _, err := open(Machine{Remote: laptop.Remote, Identity: laptop.Identity, State: laptop.State, Class: ledger.Workspace}); err == nil ||
		!strings.Contains(err.Error(), `"c1" class`) {
		t.Errorf("a config store opened as the workspace's: %v", err)
	}
}

// A memory operation given a config machine's state names the state's
// class, not the workspace's (found by the independent review of step 14c1).
func TestAMemoryOperationNamesAConfigStatesClass(t *testing.T) {
	t.Parallel()
	laptop, _ := configStations(t)
	asMemory := laptop.Machine
	asMemory.Class = ledger.Memory
	if _, err := open(asMemory); err == nil || !strings.Contains(err.Error(), `is of the "c1" class`) {
		t.Errorf("a memory session over a config state: %v", err)
	}
}

// A declaration a person saved out of normal form is written in it, said
// as such and not as a resolution, and goes next cycle as written.
func TestADeclarationOutOfNormalFormIsWrittenInIt(t *testing.T) {
	t.Parallel()
	laptop, pc := configStations(t)
	laptop.put(t, workSettings, "{ \"model\" : \"opus\" }")
	r := laptop.cycle(t)
	if !slices.ContainsFunc(r.Notes, func(n string) bool { return strings.Contains(n, "written in the form the group publishes") }) {
		t.Errorf("the rewrite was not said: %v", r.Notes)
	}
	want, err := decl.Normal(workSettings, []byte(`{"model":"opus"}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := laptop.files(t)[workSettings]; got != string(want) {
		t.Errorf("written %q, want %q", got, want)
	}
	laptop.cycle(t)
	pc.cycle(t)
	if got := pc.files(t)[workSettings]; got != string(want) {
		t.Errorf("the other machine took %q", got)
	}
}

// configGroupOf makes a config group of n machines, each with a root of its
// own, marked.
func configGroupOf(t *testing.T, n int) []wstation {
	t.Helper()
	root := t.TempDir()
	first := machine(t, root)
	first.Class = ledger.Config
	if err := Init(ctx, first); err != nil {
		t.Fatal(err)
	}
	out := []wstation{markedStation(t, first)}
	for range n - 1 {
		m := machine(t, root)
		m.Class = ledger.Config
		enroll(t, first, m)
		out = append(out, markedStation(t, m))
	}
	return out
}

// The base is what each side is merged over: a unit one machine changed and
// the other kept takes the change, and a set element one removed goes, with
// no conflict (found by the independent review of step 14c3: merged over
// nothing, every test still passed).
func TestADeclarationMergesOverItsBase(t *testing.T) {
	t.Parallel()
	laptop, pc := configStations(t)
	laptop.putDecl(t, workSettings, `{"language":"es","model":"haiku","permissions":{"allow":["A","B"]}}`)
	laptop.cycle(t)
	pc.cycle(t)
	laptop.putDecl(t, workSettings, `{"language":"en","model":"haiku","permissions":{"allow":["B"]}}`)
	pc.putDecl(t, workSettings, `{"language":"es","model":"opus","permissions":{"allow":["A","B"]}}`)
	laptop.cycle(t)
	pc.cycle(t)
	r := laptop.cycle(t)
	want, err := decl.Normal(workSettings, []byte(`{"language":"en","model":"opus","permissions":{"allow":["B"]}}`))
	if err != nil {
		t.Fatal(err)
	}
	if l, p := laptop.files(t)[workSettings], pc.files(t)[workSettings]; l != string(want) || p != string(want) || len(r.KeyConflicts) != 0 {
		t.Errorf("merged over the base:\n%s\n%s\nwant\n%s\n%v", l, p, want, r.KeyConflicts)
	}
}

// A preview writes nothing in the root: a declaration out of normal form is
// said, left as it is, and sent by no plan (found by the independent review
// of step 14c3).
func TestAPreviewWritesNoDeclaration(t *testing.T) {
	t.Parallel()
	laptop, _ := configStations(t)
	laptop.cycle(t)
	text := "{ \"model\" : \"opus\" }"
	laptop.put(t, workSettings, text)
	plan := laptop.preview(t, laptop.policy())
	if got := laptop.files(t)[workSettings]; got != text {
		t.Errorf("the preview wrote %q", got)
	}
	if !slices.ContainsFunc(plan.Report.Notes, func(n string) bool { return strings.Contains(n, "a cycle writes it so") }) {
		t.Errorf("the preview did not say it: %v", plan.Report.Notes)
	}
	for _, v := range plan.Send {
		if v.Path == workSettings {
			t.Errorf("the preview plans to send %+v", v)
		}
	}
}

// A file carried as a file, under files/, is no declaration: it travels as
// it is, an array too, and nothing is rewritten.
func TestACarriedFileTravelsAsItIs(t *testing.T) {
	t.Parallel()
	laptop, pc := configStations(t)
	keys, theme := "profiles/work/files/keybindings.json", "profiles/work/files/themes/dark.json"
	laptop.put(t, keys, "{\"context\":\"Global\",\"bindings\":{}}\n")
	laptop.put(t, theme, "[1, 2]\n")
	r := laptop.cycle(t)
	pc.cycle(t)
	for _, p := range []string{keys, theme} {
		if l, q := laptop.files(t)[p], pc.files(t)[p]; l == "" || l != q {
			t.Errorf("%s: %q here, %q there; notes %v", p, l, q, r.Notes)
		}
	}
	if got := laptop.files(t)[keys]; got != "{\"context\":\"Global\",\"bindings\":{}}\n" {
		t.Errorf("a carried file was rewritten: %q", got)
	}
}

// A machine joining with a stale declaration in its root, the group's
// version in conflict, takes it as that version and writes the newer
// resolution over it: it is never held (found by the independent review of
// step 14c3).
func TestAStaleConflictIsTheGroupsVersion(t *testing.T) {
	t.Parallel()
	ms := configGroupOf(t, 3)
	laptop, pc, third := ms[0], ms[1], ms[2]
	laptop.putDecl(t, workSettings, `{"model":"haiku"}`)
	laptop.cycle(t)
	pc.cycle(t)
	laptop.putDecl(t, workSettings, `{"model":"opus"}`)
	pc.putDecl(t, workSettings, `{"model":"sonnet"}`)
	laptop.cycle(t)
	pc.cycle(t)
	laptop.cycle(t)
	conflicted := laptop.files(t)[workSettings]
	if !strings.Contains(conflicted, "conflicts") {
		t.Fatalf("no conflict made:\n%s", conflicted)
	}
	laptop.put(t, workSettings, `{"model":"opus"}`)
	laptop.cycle(t)
	laptop.cycle(t)
	resolved := laptop.files(t)[workSettings]
	third.put(t, workSettings, conflicted)
	for range 3 {
		if r := third.cycle(t); slices.Contains(r.Held, workSettings) {
			t.Fatalf("held: %v", r.Notes)
		}
	}
	if got := third.files(t)[workSettings]; got != resolved {
		t.Errorf("the third machine holds:\n%s\nwant\n%s", got, resolved)
	}
}

// A version holding settings in conflict is not restored in place: the
// next cycle would hold it for good (found by the independent review of
// step 14c3). Elsewhere, with --to, it is.
func TestAConflictIsNotRestoredInPlace(t *testing.T) {
	t.Parallel()
	laptop, pc := configStations(t)
	laptop.putDecl(t, workSettings, `{"model":"haiku"}`)
	laptop.cycle(t)
	pc.cycle(t)
	laptop.putDecl(t, workSettings, `{"model":"opus"}`)
	pc.putDecl(t, workSettings, `{"model":"sonnet"}`)
	laptop.cycle(t)
	pc.cycle(t)
	laptop.cycle(t)
	s, err := open(laptop.Machine)
	if err != nil {
		t.Fatal(err)
	}
	conflicted := s.state.Local[workSettings]
	s.close()
	laptop.put(t, workSettings, `{"model":"opus"}`)
	laptop.cycle(t)
	laptop.cycle(t)
	p := RestorePolicy{Root: laptop.root, BlobLimit: 64 << 20}
	if _, err := Restore(ctx, laptop.Machine, p, workSettings, conflicted[:12]); !errors.Is(err, ErrRestore) ||
		!strings.Contains(err.Error(), "holds settings in conflict") {
		t.Errorf("a conflict restored in place: %v", err)
	}
	p.To = filepath.Join(t.TempDir(), "settings.json")
	if _, err := Restore(ctx, laptop.Machine, p, workSettings, conflicted[:12]); err != nil {
		t.Errorf("a conflict restored elsewhere: %v", err)
	}
}

// The engine's words name the config group's commands for it.
func TestTheEngineSaysTheConfigGroupsCommands(t *testing.T) {
	t.Parallel()
	laptop, _ := configStations(t)
	laptop.putDecl(t, workSettings, `{"model":"opus"}`)
	laptop.cycle(t)
	plan := laptop.preview(t, laptop.policy())
	if err := Approve(laptop.Machine, laptop.root, plan.Manifest, "AAAA-BBBB"); err == nil || !strings.Contains(err.Error(), "run config preview again") {
		t.Errorf("a wrong code: %v", err)
	}
	if _, err := Restore(ctx, laptop.Machine, RestorePolicy{Root: laptop.root, BlobLimit: 64 << 20}, workSettings, "ffff"); err == nil ||
		!strings.Contains(err.Error(), "config versions lists them") {
		t.Errorf("no such version: %v", err)
	}
}

// A version that is no declaration, which no machine publishes but one could
// (a release with a bug, a remote written by hand), makes the merge whole,
// said, never a declaration made of it (found by the mutations of step
// 14c3: no test reached it).
func TestAVersionNoDeclarationMergesWhole(t *testing.T) {
	t.Parallel()
	good := []byte("{\n  \"model\": \"opus\"\n}\n")
	bad := []byte("[1, 2]")
	a := wside{Content: "aa", Size: int64(len(good)), Bytes: good}
	b := wside{Content: "bb", Size: int64(len(bad)), Bytes: bad}
	m := mergeDecl(workSettings, wside{}, a, b)
	if m.Lines || m.Keep.Content != "aa" || len(m.Copies) != 1 || m.Copies[0].Content != "bb" || !strings.Contains(m.Note, "no declaration") {
		t.Errorf("merged: %+v", m)
	}
	m = mergeDecl(workSettings, wside{}, a, wside{Content: "cc", Size: 7, Bytes: []byte(`{"model":"sonnet"}`)})
	if !m.Lines || !strings.Contains(string(m.Keep.Bytes), "conflicts") {
		t.Errorf("two declarations: %+v", m)
	}
}

// Published names the paths the group keeps as files, not one it deleted.
func TestPublishedLeavesDeletionsOut(t *testing.T) {
	t.Parallel()
	laptop, _ := configStations(t)
	laptop.putDecl(t, workSettings, `{"model":"opus"}`)
	laptop.putDecl(t, "shared/settings.json", `{"language":"es"}`)
	laptop.cycle(t)
	laptop.remove(t, workSettings)
	laptop.cycle(t)
	got, err := Published(laptop.Identity, laptop.State)
	if err != nil || !slices.Equal(got, []string{"shared/settings.json"}) {
		t.Errorf("published %v, %v", got, err)
	}
}
