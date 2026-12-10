package station

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/decl"
)

// configPair makes a config group of laptop and pc through a folder remote,
// with Claude Code profiles in each home: laptop made the group.
func configPair(t *testing.T) (laptop, pc Station) {
	t.Helper()
	laptop, pc = machineAt(t), machineAt(t)
	for _, s := range []Station{laptop, pc} {
		writeAt(t, filepath.Join(s.UserHome, ".claude", "settings.json"), `{"language": "es", "model": "opus", "cleanupPeriodDays": 30}`)
		writeAt(t, filepath.Join(s.UserHome, ".claude-work", "settings.json"), `{"language": "es", "cleanupPeriodDays": 60}`)
		writeAt(t, filepath.Join(s.UserHome, ".claude", "agents", "x.md"), "an agent\n")
	}
	remote := t.TempDir()
	fp, err := laptop.Config().InitWorkspace(ctx, Folder(remote), "")
	if err != nil {
		t.Fatal(err)
	}
	id, pcFP, err := pc.Config().RequestWorkspace(ctx, Folder(remote), "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := laptop.Config().Enroll(ctx, id, pcFP); err != nil {
		t.Fatal(err)
	}
	st, err := laptop.Config().Status()
	if err != nil {
		t.Fatal(err)
	}
	if err := pc.Config().JoinWorkspace(ctx, fp, st.Group); err != nil {
		t.Fatal(err)
	}
	return laptop, pc
}

// configID is s's machine id, as its config group knows it.
func configID(t *testing.T, s Station) string {
	t.Helper()
	st, err := s.Config().Status()
	if err != nil {
		t.Fatal(err)
	}
	return st.Machine
}

func readRoot(t *testing.T, s Station, rel string) string {
	t.Helper()
	root, err := s.Config().Root()
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		return ""
	}
	return string(b)
}

// The machine that made the group adopts its profiles into the root, once:
// run again it finds them written; a file there that adoption would not
// write is refused; the other machine adopts its own layers only.
func TestAdoptionIsTheFirstPublication(t *testing.T) {
	t.Parallel()
	laptop, pc := configPair(t)
	r, err := laptop.AdoptConfig(ctx, AdoptOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"profiles/default/settings.json", "profiles/work/profile.json", "profiles/default/files/agents/x.md",
		"shared/settings.json"} {
		if !slices.Contains(r.Wrote, want) {
			t.Errorf("adoption did not write %s: %v", want, r.Wrote)
		}
	}
	if got := readRoot(t, laptop, "profiles/default/settings.json"); !strings.Contains(got, `"language"`) || strings.Contains(got, `"model"`) {
		t.Errorf("the default profile's layer: %s", got)
	}
	again, err := laptop.AdoptConfig(ctx, AdoptOptions{})
	if err != nil || len(again.Wrote) != 0 || len(again.Same) != len(r.Wrote) {
		t.Errorf("adoption again: wrote %v, same %d of %d, %v", again.Wrote, len(again.Same), len(r.Wrote), err)
	}
	root, _ := laptop.Config().Root()
	writeAt(t, filepath.Join(root, "profiles", "work", "settings.json"), "{\n  \"language\": \"en\"\n}\n")
	if _, err := laptop.AdoptConfig(ctx, AdoptOptions{}); err == nil || !strings.Contains(err.Error(), "profiles/work/settings.json") {
		t.Errorf("adoption over a person's edit: %v", err)
	}
	if _, err := pc.AdoptConfig(ctx, AdoptOptions{}); err == nil || !strings.Contains(err.Error(), "made the config group") {
		t.Errorf("the whole adoption on a machine that joined: %v", err)
	}
	mine, err := pc.AdoptConfig(ctx, AdoptOptions{MachineOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	pcID := configID(t, pc)
	for _, rel := range mine.Wrote {
		if !strings.HasPrefix(rel, "machines/"+pcID+"/") {
			t.Errorf("--machine-only wrote %s", rel)
		}
	}
	if got := readRoot(t, pc, "machines/"+pcID+"/default/settings.json"); !strings.Contains(got, `"model"`) {
		t.Errorf("the PC's machine layer: %s", got)
	}
}

// Once the group has published, the whole adoption is refused; a profile
// it lacks is added with --profile, and one it has is refused.
func TestAdoptionAfterThePublication(t *testing.T) {
	t.Parallel()
	laptop, _ := configPair(t)
	if _, err := laptop.AdoptConfig(ctx, AdoptOptions{}); err != nil {
		t.Fatal(err)
	}
	approvedIn(t, laptop.Config())
	if r, err := laptop.Config().WorkspaceSync(ctx, WorkspaceOptions{}); err != nil || r.Published == 0 {
		t.Fatalf("the first cycle published %d: %v", r.Published, err)
	}
	if _, err := laptop.AdoptConfig(ctx, AdoptOptions{}); err == nil || !strings.Contains(err.Error(), "has published") {
		t.Errorf("the whole adoption after the publication: %v", err)
	}
	// A profile the group has published is not adopted again.
	if _, err := laptop.AdoptConfig(ctx, AdoptOptions{Profile: "work"}); err == nil || !strings.Contains(err.Error(), "declares the profile work already") {
		t.Errorf("a profile declared, adopted again: %v", err)
	}
	writeAt(t, filepath.Join(laptop.UserHome, ".claude-mini", "settings.json"), `{"language": "es"}`)
	r, err := laptop.AdoptConfig(ctx, AdoptOptions{Profile: "mini"})
	if err != nil {
		t.Fatal(err)
	}
	self := configID(t, laptop)
	for _, rel := range r.Wrote {
		if !strings.HasPrefix(rel, "profiles/mini/") && !strings.HasPrefix(rel, "machines/"+self+"/mini/") && rel != profilesFile(self) {
			t.Errorf("--profile mini wrote %s", rel)
		}
	}
	// The machine enables it beside the others, and its approval is taken
	// back: what adoption wrote goes in a preview first (found by the
	// independent review of step 14c4).
	var enabled map[string]string
	if err := json.Unmarshal([]byte(readRoot(t, laptop, profilesFile(self))), &enabled); err != nil || enabled["mini"] != ".claude-mini" ||
		enabled["default"] != ".claude" || enabled["work"] != ".claude-work" {
		t.Errorf("profiles.json after --profile: %v, %v", enabled, err)
	}
	if st, err := laptop.Config().WorkspaceStatus(); err != nil || !r.Unapproved || st.Approved != "" {
		t.Errorf("the approval after --profile: %v, %q, %v", r.Unapproved, st.Approved, err)
	}
	if mine, err := laptop.AdoptConfig(ctx, AdoptOptions{MachineOnly: true}); err != nil || len(mine.Wrote) != 0 {
		t.Errorf("--machine-only after --profile: wrote %v, %v", mine.Wrote, err)
	}
}

// The whole adoption stands while the group has published nothing but
// machines' own layers, though a preview was approved here (found by the
// independent review of step 14c4: an empty first preview approved made
// the shared layer unwritable for good).
func TestAdoptionAfterAnEmptyApproval(t *testing.T) {
	t.Parallel()
	laptop, pc := configPair(t)
	approvedIn(t, laptop.Config())
	if _, err := laptop.Config().WorkspaceSync(ctx, WorkspaceOptions{}); err != nil {
		t.Fatal(err)
	}
	r, err := laptop.AdoptConfig(ctx, AdoptOptions{})
	if err != nil || !slices.Contains(r.Wrote, "shared/settings.json") || !r.Unapproved {
		t.Fatalf("the whole adoption after an empty approval: %v, unapproved %v, %v", r.Wrote, r.Unapproved, err)
	}
	// Before it has read the group, a machine adds no profile.
	if _, err := pc.AdoptConfig(ctx, AdoptOptions{Profile: "work"}); err == nil || !strings.Contains(err.Error(), "read nothing of the config group") {
		t.Errorf("a profile added before reading the group: %v", err)
	}
	// A machine that joined, with records of its own on the remote, is not
	// the one that made the group.
	if _, err := pc.AdoptConfig(ctx, AdoptOptions{MachineOnly: true}); err != nil {
		t.Fatal(err)
	}
	approvedIn(t, pc.Config())
	if r, err := pc.Config().WorkspaceSync(ctx, WorkspaceOptions{}); err != nil || r.Published == 0 {
		t.Fatalf("the PC's cycle published %d: %v", r.Published, err)
	}
	if _, err := pc.AdoptConfig(ctx, AdoptOptions{}); err == nil || !strings.Contains(err.Error(), "made the config group") {
		t.Errorf("the whole adoption on a machine that joined and published: %v", err)
	}
}

// What blocks an adoption keeps it from writing anything.
func TestAdoptionBlocked(t *testing.T) {
	t.Parallel()
	laptop, _ := configPair(t)
	writeAt(t, filepath.Join(laptop.UserHome, ".claude-default", "settings.json"), `{}`)
	r, err := laptop.AdoptConfig(ctx, AdoptOptions{})
	if !errors.Is(err, ErrBlocking) || len(r.Wrote) != 0 {
		t.Errorf("a blocked adoption: wrote %v, %v", r.Wrote, err)
	}
	if got := readRoot(t, laptop, "shared/settings.json"); got != "" {
		t.Errorf("a blocked adoption wrote the shared layer: %s", got)
	}
}

// A key one value in every profile moves to the shared layer; one that
// differs, or that a profile lacks, is refused.
func TestPromotion(t *testing.T) {
	t.Parallel()
	laptop, _ := configPair(t)
	if _, err := laptop.AdoptConfig(ctx, AdoptOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := laptop.PromoteConfig(ctx, []string{"language"}); err != nil {
		t.Fatal(err)
	}
	var shared map[string]json.RawMessage
	if err := json.Unmarshal([]byte(readRoot(t, laptop, "shared/settings.json")), &shared); err != nil || string(shared["language"]) != `"es"` {
		t.Errorf("the shared layer: %v, %v", shared, err)
	}
	for _, rel := range []string{"profiles/default/settings.json", "profiles/work/settings.json"} {
		if got := readRoot(t, laptop, rel); strings.Contains(got, "language") {
			t.Errorf("%s keeps the promoted key: %s", rel, got)
		}
	}
	if err := laptop.PromoteConfig(ctx, []string{"cleanupPeriodDays"}); err == nil || !strings.Contains(err.Error(), "differs") {
		t.Errorf("a key that differs, promoted: %v", err)
	}
	if err := laptop.PromoteConfig(ctx, []string{"nothing"}); err == nil || !strings.Contains(err.Error(), "is not in") {
		t.Errorf("a key no profile holds, promoted: %v", err)
	}
	// Keys are judged before any is moved: one refused moves none.
	before := readRoot(t, laptop, "shared/settings.json")
	if err := laptop.PromoteConfig(ctx, []string{"language", "cleanupPeriodDays"}); err == nil || readRoot(t, laptop, "shared/settings.json") != before {
		t.Errorf("a promotion refused partway wrote: %v", err)
	}
	// A key adoption never offers is refused.
	if err := laptop.PromoteConfig(ctx, []string{"apiKeyHelper"}); err == nil || !strings.Contains(err.Error(), "never promoted") {
		t.Errorf("a key never offered, promoted: %v", err)
	}
	// A promotion a stop left midway is finished: in the shared layer, and
	// still in one profile.
	root, _ := laptop.Config().Root()
	work := filepath.Join(root, "profiles", "work", "settings.json")
	data, err := os.ReadFile(work)
	if err != nil {
		t.Fatal(err)
	}
	back, err := decl.Set("profiles/work/settings.json", data, "/language", json.RawMessage(`"es"`))
	if err != nil {
		t.Fatal(err)
	}
	writeAt(t, work, string(back))
	if err := laptop.PromoteConfig(ctx, []string{"language"}); err != nil {
		t.Fatalf("a promotion finished: %v", err)
	}
	if got := readRoot(t, laptop, "profiles/work/settings.json"); strings.Contains(got, "language") {
		t.Errorf("the promotion was not finished: %s", got)
	}
}

func TestPointerEscapes(t *testing.T) {
	t.Parallel()
	if got := Pointer("a/b~c"); got != "/a~1b~0c" {
		t.Errorf("Pointer: %s", got)
	}
}

// A setting in conflict is said by status with its values' digests, shown,
// and resolved by a digest: written as a resolution, at the next
// generation.
func TestResolution(t *testing.T) {
	t.Parallel()
	laptop, _ := configPair(t)
	root, _ := laptop.Config().Root()
	rel := "profiles/work/settings.json"
	base := []byte(`{"model":"haiku"}`)
	merged, err := decl.Merge(rel, base, []byte(`{"model":"opus"}`), []byte(`{"model":"sonnet"}`))
	if err != nil {
		t.Fatal(err)
	}
	writeAt(t, filepath.Join(root, filepath.FromSlash(rel)), string(merged))
	st, err := laptop.Config().WorkspaceStatus()
	if err != nil || len(st.KeyConflicts) != 1 || st.KeyConflicts[0].File != rel || st.KeyConflicts[0].Pointer != "/model" {
		t.Fatalf("the status's conflicts: %+v, %v", st.KeyConflicts, err)
	}
	if _, err := laptop.ConflictValues(rel, "/theme"); err == nil {
		t.Error("values of a setting not in conflict, beside one in conflict")
	}
	values, err := laptop.ConflictValues(rel, "/model")
	if err != nil || len(values) != 2 {
		t.Fatalf("values: %v, %v", values, err)
	}
	var opus string
	for _, v := range values {
		if v.JSON == `"opus"` {
			opus = v.Digest
		}
	}
	if err := laptop.ResolveConfig(ctx, rel, "/model", opus[:4]); err != nil {
		t.Fatal(err)
	}
	got := readRoot(t, laptop, rel)
	if g, err := decl.Generation(rel, []byte(got), "/model"); err != nil || g != 1 || !strings.Contains(got, `"opus"`) || strings.Contains(got, "sonnet") {
		t.Errorf("resolved: generation %d, %v:\n%s", g, err, got)
	}
	if err := laptop.ResolveConfig(ctx, rel, "/model", "absent"); err == nil {
		t.Error("a setting no longer in conflict was resolved")
	}
	if _, err := laptop.ConflictValues(rel, "/theme"); err == nil {
		t.Error("values of a setting not in conflict")
	}
	for _, bad := range []string{"profiles/work/files/x.json", "../outside.json"} {
		if _, err := laptop.ConflictValues(bad, "/model"); err == nil || !strings.Contains(err.Error(), "no declaration") {
			t.Errorf("values of %s: %v", bad, err)
		}
	}
}

// A key is promoted from two profiles or more, never one in conflict.
func TestPromotionNeedsAgreedValues(t *testing.T) {
	t.Parallel()
	laptop, _ := configPair(t)
	if _, err := laptop.AdoptConfig(ctx, AdoptOptions{}); err != nil {
		t.Fatal(err)
	}
	root, _ := laptop.Config().Root()
	rel := "profiles/work/settings.json"
	base, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	en, _ := decl.Set(rel, base, "/language", json.RawMessage(`"en"`))
	pt, _ := decl.Set(rel, base, "/language", json.RawMessage(`"pt"`))
	merged, err := decl.Merge(rel, base, en, pt)
	if err != nil {
		t.Fatal(err)
	}
	writeAt(t, filepath.Join(root, filepath.FromSlash(rel)), string(merged))
	if err := laptop.PromoteConfig(ctx, []string{"language"}); err == nil || !strings.Contains(err.Error(), "in conflict") {
		t.Errorf("a key in conflict, promoted: %v", err)
	}
	if err := os.RemoveAll(filepath.Join(root, "profiles", "work")); err != nil {
		t.Fatal(err)
	}
	if err := laptop.PromoteConfig(ctx, []string{"language"}); err == nil || !strings.Contains(err.Error(), "fewer than two") {
		t.Errorf("a key of one profile, promoted: %v", err)
	}
}
