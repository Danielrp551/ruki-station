package station

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/apply"
	"github.com/Danielrp551/ruki-station/internal/reconcile"
	"github.com/Danielrp551/ruki-station/internal/render"
)

// The base of a profile's first look: what its adoption published, and nothing
// for one that this machine joined or made (design 58, B1).

// sentFrom has s publish what its root holds.
func sentFrom(t *testing.T, s Station) {
	t.Helper()
	approvedIn(t, s.Config())
	if _, err := s.Config().WorkspaceSync(ctx, WorkspaceOptions{}); err != nil {
		t.Fatal(err)
	}
}

// takesAll is a Claude Code that takes any settings.
type takesAll struct{}

func (takesAll) Check(context.Context, []byte) ([]string, error) { return nil, nil }
func (takesAll) Build() string                                   { return "a build" }

// firstRun is the profile's run with a Claude Code that takes any settings.
func firstRun(t *testing.T, s Station, id string) apply.Run {
	t.Helper()
	r, err := s.ProfileRun(id, "")
	if err != nil {
		t.Fatal(err)
	}
	r.Doctor, r.Quiet = takesAll{}, 0
	return r
}

// firstLook says what a first look would write, publish and ask of, in short.
func firstLook(t *testing.T, r apply.Run) string {
	t.Helper()
	v, err := r.Preview(ctx)
	if err != nil {
		return "error"
	}
	var out []string
	for _, p := range v.Plan.Wrote {
		out = append(out, "writes "+p)
	}
	for _, c := range v.Plan.Captures {
		gone := ""
		if c.New == "" {
			gone = " gone"
		}
		out = append(out, "publishes "+c.Pointer+gone)
	}
	for _, h := range v.Plan.Held {
		out = append(out, "waits "+h.Pointer)
	}
	slices.Sort(out)
	return strings.Join(out, ", ")
}

func baseOf(t *testing.T, s Station, id string) *render.Sources {
	t.Helper()
	b, err := firstRun(t, s, id).Adopted(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func writeRoot(t *testing.T, s Station, rel, text string) {
	t.Helper()
	root, err := s.Config().Root()
	if err != nil {
		t.Fatal(err)
	}
	writeAt(t, filepath.Join(root, filepath.FromSlash(rel)), text)
}

func TestTheBaseIsWhatTheAdoptionPublished(t *testing.T) {
	laptop, pc := publishedPair(t)
	self := configID(t, laptop)
	for _, id := range []string{"default", "work"} {
		b := baseOf(t, laptop, id)
		if b == nil {
			t.Fatalf("%s was adopted, and has no base", id)
		}
		for l, rel := range []string{"shared/settings.json", "profiles/" + id + "/settings.json", "machines/" + self + "/" + id + "/settings.json"} {
			if b[l].Path != rel || string(b[l].Data) != readRoot(t, laptop, rel) || len(b[l].Data) == 0 {
				t.Errorf("%s: %s is %q", id, b[l].Path, b[l].Data)
			}
		}
		if on, ok, err := laptop.AdoptedOn(id); err != nil || !ok || on.IsZero() {
			t.Errorf("%s was adopted on %v, %v, %v", id, on, ok, err)
		}
	}
	if b := baseOf(t, laptop, "default"); !strings.Contains(string(b[2].Data), "opus") || strings.Contains(string(b[1].Data), "opus") {
		t.Errorf("the machine's own is in another layer: %s", b[1].Data)
	}

	// What the group changed since is written, and nothing is asked: with no base
	// the one that both have would be. What changed in the file is published.
	writeRoot(t, laptop, "shared/settings.json", `{"verbose": true}`)
	writeRoot(t, laptop, "profiles/work/settings.json", `{"cleanupPeriodDays": 90, "language": "es"}`)
	sentFrom(t, laptop)
	sentFrom(t, laptop)
	if got := firstLook(t, firstRun(t, laptop, "work")); got != "writes /cleanupPeriodDays, writes /verbose" {
		t.Errorf("work: %s", got)
	}
	r := firstRun(t, laptop, "work")
	r.Adopted = func(context.Context) (*render.Sources, error) { return nil, nil }
	if got := firstLook(t, r); got != "waits /cleanupPeriodDays, writes /verbose" {
		t.Errorf("work with no base: %s", got)
	}
	writeAt(t, filepath.Join(laptop.UserHome, ".claude", "settings.json"), `{"language": "fr", "model": "opus", "cleanupPeriodDays": 30}`)
	if got := firstLook(t, firstRun(t, laptop, "default")); got != "waits /language, writes /verbose" {
		t.Errorf("default: %s", got)
	}

	// The shared layer of one adopted later is none of its file's.
	writeAt(t, filepath.Join(laptop.UserHome, ".claude-mini", "settings.json"), `{"language": "fr", "theme": "dark"}`)
	if _, err := laptop.AdoptConfig(ctx, AdoptOptions{Profile: "mini"}); err != nil {
		t.Fatal(err)
	}
	sentFrom(t, laptop)
	if b := baseOf(t, laptop, "mini"); b == nil || b[0].Data != nil || !strings.Contains(string(b[1].Data), "fr") {
		t.Errorf("mini: %+v", b)
	}
	if got := firstLook(t, firstRun(t, laptop, "mini")); got != "writes /verbose" {
		t.Errorf("mini: %s", got)
	}

	// One that was made and not adopted held nothing of what it says.
	for id, like := range map[string]string{"one": "", "two": "work"} {
		if _, err := laptop.CreateProfile(ctx, CreateOptions{ID: id, Like: like}); err != nil {
			t.Fatal(err)
		}
		sentFrom(t, laptop)
		if b := baseOf(t, laptop, id); b != nil {
			t.Errorf("%s was made, and has the base %+v", id, b)
		}
		if _, ok, err := laptop.AdoptedOn(id); ok || err != nil {
			t.Errorf("%s was adopted: %v, %v", id, ok, err)
		}
		want := "writes /verbose"
		if like != "" {
			want = "writes /cleanupPeriodDays, writes /language, writes /verbose"
		}
		if got := firstLook(t, firstRun(t, laptop, id)); got != want {
			t.Errorf("%s: %s", id, got)
		}
	}

	// Nor one whose machine layer was written before anything of it was sent, so
	// that both go in one cycle: an adoption writes a local.json, and nothing else.
	if _, err := laptop.CreateProfile(ctx, CreateOptions{ID: "three", Like: "work"}); err != nil {
		t.Fatal(err)
	}
	writeRoot(t, laptop, "machines/"+self+"/three/settings.json", "{\n  \"theme\": \"dark\"\n}\n")
	sentFrom(t, laptop)
	if b := baseOf(t, laptop, "three"); b != nil {
		t.Errorf("three was made, and has the base %+v", b)
	}

	// Nor one that was made, and whose machine layer came in a later cycle, as a
	// theme chosen in it does.
	writeRoot(t, laptop, "machines/"+self+"/one/settings.json", `{"theme": "dark"}`)
	sentFrom(t, laptop)
	sentFrom(t, laptop)
	if b := baseOf(t, laptop, "one"); b != nil {
		t.Errorf("one was made, and has the base %+v", b)
	}

	// The other machine adopted none of the laptop's, and has one of its own.
	approvedIn(t, pc.Config())
	sentFrom(t, pc)
	if _, err := pc.AdoptConfig(ctx, AdoptOptions{MachineOnly: true}); err != nil {
		t.Fatal(err)
	}
	writeAt(t, filepath.Join(pc.UserHome, ".claude-own", "settings.json"), `{"language": "de", "theme": "dark"}`)
	if _, err := pc.AdoptConfig(ctx, AdoptOptions{Profile: "own"}); err != nil {
		t.Fatal(err)
	}
	sentFrom(t, pc)
	if b := baseOf(t, pc, "default"); b != nil {
		t.Errorf("the other machine's default has the base %+v", b)
	}
	self2, err := pc.Config().identity(false)
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]bool{"profiles/default/settings.json": false, "profiles/own/settings.json": true, "profiles/none/settings.json": false} {
		if _, ok, err := reconcile.FirstTogether(self2, pc.Config().stateDir(), []string{path}, nil); err != nil || ok != want {
			t.Errorf("%s was first given by the other machine: %v, %v", path, ok, err)
		}
	}
	if b := baseOf(t, pc, "own"); b == nil || !strings.Contains(string(b[1].Data), "de") {
		t.Errorf("the other machine's own: %+v", b)
	}

	// Two that adopted one of the same name before either heard of the other: what
	// each gave is merged, and is neither's file.
	writeAt(t, filepath.Join(laptop.UserHome, ".claude-own", "settings.json"), `{"language": "it", "theme": "light"}`)
	if _, err := laptop.AdoptConfig(ctx, AdoptOptions{Profile: "own"}); err != nil {
		t.Fatal(err)
	}
	for _, s := range []Station{laptop, pc, laptop} {
		sentFrom(t, s)
	}
	for _, s := range []Station{laptop, pc} {
		if b := baseOf(t, s, "own"); b != nil {
			t.Errorf("two were first, and one of them has the base %+v", b)
		}
	}
}

// Keys moved into the shared layer before anything was sent are of the adoption:
// the files had them.
func TestTheBaseOfAnAdoptionWithAPromotion(t *testing.T) {
	laptop, _ := configPair(t)
	if _, err := laptop.AdoptConfig(ctx, AdoptOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := laptop.PromoteConfig(ctx, []string{"language"}); err != nil {
		t.Fatal(err)
	}
	sentFrom(t, laptop)
	if b := baseOf(t, laptop, "work"); b == nil || !strings.Contains(string(b[0].Data), "language") {
		t.Fatalf("%+v", b)
	}
	if got := firstLook(t, firstRun(t, laptop, "work")); got != "" {
		t.Errorf("nothing changed, and it %s", got)
	}
}

// With the remote out of reach a first look ends there, with nothing written and
// nothing remembered, and the next is a first one still. How a profile stands is
// told without it.
func TestAFirstLookWithNoRemote(t *testing.T) {
	laptop, _ := publishedPair(t)
	rec, err := laptop.Config().recorded()
	if err != nil {
		t.Fatal(err)
	}
	r := firstRun(t, laptop, "work")
	// What they held is out of reach, and not the folder itself: a command tells
	// that before anything else.
	blobs := filepath.Join(rec.Folder, "blobs")
	if err := os.Rename(blobs, blobs+"-away"); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(r.File)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Apply(ctx); err == nil || !strings.Contains(err.Error(), "what this machine adopted of work") {
		t.Errorf("%v", err)
	}
	if after, err := os.ReadFile(r.File); err != nil || !bytes.Equal(after, before) || r.Known() {
		t.Errorf("%s, %v; known %v", after, err, r.Known())
	}
	if _, err := r.Stand(); err != nil {
		t.Errorf("how it stands: %v", err)
	}
	if _, err := r.Repair(ctx, true, true, true); !errors.Is(err, apply.ErrNever) {
		t.Errorf("a repair over one never applied: %v", err)
	}
	if err := os.Rename(blobs+"-away", blobs); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Apply(ctx); err != nil || !r.Known() {
		t.Errorf("once it is back: %v; known %v", err, r.Known())
	}
	if kept, err := os.ReadFile(r.Before()); err != nil || !bytes.Equal(kept, before) {
		t.Errorf("the file from before is %q, %v", kept, err)
	}
}
