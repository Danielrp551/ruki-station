package apply

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/render"
)

// The faults two reviews found in the engine, each as it was shown.

func takeOf(r Result, how render.Take, ptrs ...string) map[string]render.Take {
	out := map[string]render.Take{}
	for _, h := range r.Plan.Held {
		if len(ptrs) == 0 || slices.Contains(ptrs, h.Pointer) {
			out[h.ID()] = how
		}
	}
	return out
}

func (p *place) repair(force bool) Result {
	p.t.Helper()
	r, err := p.run.Repair(p.t.Context(), false, force, false)
	if err != nil {
		p.t.Fatalf("repair: %v", err)
	}
	p.clock = p.clock.Add(time.Hour)
	return r
}

const seven = `{"a":1,"b":2,"c":3,"d":4,"e":5,"f":6,"permissions":{"allow":["Bash(rm:*)","x"],"deny":["no"]}}`

const hook = `{"type":"command","command":"%"}`

// B4 again: the only thing to write is refused, by a build that never took a file.
func TestRefusedAloneIsAnswered(t *testing.T) {
	t.Parallel()
	for _, take := range []render.Take{render.TakeKeep, render.TakeLive} {
		p := newPlace(t, "", `{"language":"es"}`, "")
		p.apply()
		p.doctor.build = "2" // Claude Code was updated
		p.doctor.says = func(s string) []string {
			if strings.Contains(s, `"z"`) {
				return []string{"<file>: z"}
			}
			return nil
		}
		p.declare(render.Profile, `{"language":"es","z":1}`)
		p.apply()
		n := len(p.doctor.files)
		p.apply()
		if len(p.doctor.files) != n {
			t.Errorf("asked %d times more of what it refused", len(p.doctor.files)-n)
		}
		v, err := p.run.Preview(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		p.run.Policy.Take = takeOf(v, take, "/z")
		if _, err := p.run.Apply(t.Context()); err != nil {
			t.Errorf("answer %d: %v", take, err)
		}
	}
}

// The file is lost and waits; the group takes a rule away; a run; the repair
// brings the rule back, and the next run publishes it again.
func TestARepairBringsNothingBackToTheGroup(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "", seven, "")
	p.apply()
	p.app(strings.Replace(seven, `"a":1`, `"a":9`, 1))
	p.apply()
	p.declare(render.Profile, strings.Replace(seven, `"a":1`, `"a":10`, 1))
	p.apply() // a copy
	p.app(`{}`)
	r := p.apply()
	p.declare(render.Profile, `{"a":10,"b":2,"c":3,"d":4,"e":5,"f":6,"permissions":{"allow":["x"],"deny":["no"]}}`)
	p.apply()
	rr := p.repair(false)
	if len(rr.Missing) > 0 {
		t.Errorf("missing %v", rr.Missing)
	}
	r = p.apply()
	if strings.Contains(read(t, p.layer(render.Profile)), "Bash(rm:*)") || strings.Contains(read(t, p.run.File), "Bash(rm:*)") {
		t.Errorf("and it is published again for every machine: captured %+v, held %v", r.Captured, whys(r))
	}
}

// A repair with no force, over a file that reads and lost nothing, while a
// layer does not read.
func TestNoRepairOverAWholeFile(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "", `{"language":"es","x":1}`, "")
	p.apply()
	p.declare(render.Profile, `{"language":"es","x":2}`)
	p.apply()
	p.app(`{"language":"es","x":2,"new":1,"env":{"MY_TOKEN":"t"}}`)
	if err := os.WriteFile(p.layer(render.Profile), []byte(`{"language":"es",`), 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := p.run.Repair(t.Context(), false, false, false)
	if err == nil || errors.Is(err, ErrWhole) {
		t.Errorf("repair without force of a whole file: missing %v, %v", r.Missing, err)
	}
	if !strings.Contains(read(t, p.run.File), "MY_TOKEN") {
		t.Errorf("what the app wrote since is gone: %s", read(t, p.run.File))
	}
}

// A stop right after the layers, and the file damaged by it.
func TestARepairAfterAStop(t *testing.T) {
	t.Parallel()
	for _, stop := range []string{"layers", "middle"} {
		p := newPlace(t, "", `{"language":"es","x":1}`, "")
		p.apply()
		p.declare(render.Profile, `{"language":"es","x":2}`)
		p.apply()
		p.app(`{"language":"fr","x":2}`)
		p.steps = func(step string) error {
			if step == stop {
				return ErrBusy
			}
			return nil
		}
		if _, err := p.run.Apply(t.Context()); !errors.Is(err, ErrBusy) {
			t.Fatal(err)
		}
		p.steps = nil
		said := strings.Contains(read(t, p.layer(render.Profile)), `"fr"`)
		p.app("\x00\x00\x00")
		r := p.repair(false)
		p.apply()
		if said && !strings.Contains(read(t, p.layer(render.Profile)), `"fr"`) {
			t.Errorf("stopped before %s: the owner's change was in the layers, and is taken out of them", stop)
		}
		if !strings.Contains(read(t, p.run.File), `"fr"`) && len(r.Missing) == 0 {
			t.Errorf("stopped before %s: the owner's change is lost, and nothing says so", stop)
		}
	}
}

// Two deny rules go at once; the owner lets one go and puts the other back,
// in the first run that sees it; the file moves once before it is written.
func TestAnAnswerIsNotTurnedRound(t *testing.T) {
	t.Parallel()
	for _, stop := range []bool{false, true} {
		p := newPlace(t, "", `{"language":"es","permissions":{"deny":["one","two"]}}`, "")
		p.apply()
		p.app(`{"language":"es"}`)
		v, err := p.run.Preview(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		p.run.Policy.Take = takeOf(v, render.TakeLive, "/permissions/deny/one")
		for k, how := range takeOf(v, render.TakeDeclared, "/permissions/deny/two") {
			p.run.Policy.Take[k] = how
		}
		once := false
		p.steps = func(step string) error {
			if step == "file" && !once {
				once = true
				if stop {
					return ErrBusy
				}
				at := p.clock.Add(-30 * time.Minute)
				_ = os.Chtimes(p.run.File, at, at)
			}
			return nil
		}
		r, err := p.run.Apply(t.Context())
		if err != nil && !stop {
			t.Fatal(err)
		}
		if stop {
			p.run.Policy.Take = nil
			p.clock = p.clock.Add(time.Hour)
			r = p.apply()
		}
		if !strings.Contains(read(t, p.layer(render.Profile)), `"two"`) {
			t.Errorf("stop %v: the owner put it back, and it was taken from every machine: late %v, captured %+v", stop, r.Late, r.Captured)
		}
	}
}

// An event's capture with an ordinary handler and a credential one, undone.
func TestUndoOfHooks(t *testing.T) {
	t.Parallel()
	ev := func(cmds ...string) string {
		var h []string
		for _, c := range cmds {
			h = append(h, strings.Replace(hook, "%", c, 1))
		}
		return `{"language":"es","hooks":{"Stop":[{"hooks":[` + strings.Join(h, ",") + `]}]}}`
	}
	p := newPlace(t, "", ev("a.exe"), "")
	p.apply()
	p.app(ev("a.exe", "b.exe", "x --password hunter2hunter"))
	v, err := p.run.Preview(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	p.run.Policy.Take = takeOf(v, render.TakeLive)
	r := p.apply()
	if len(r.Captured) != 1 {
		t.Fatalf("captured %+v", r.Captured)
	}
	if _, err := p.run.Undo(t.Context(), r.Captured[0].ID, false); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(read(t, p.layer(render.Profile)), "b.exe") {
		t.Fatal("not undone")
	}
	r = p.apply()
	if l := read(t, p.layer(render.Profile)); strings.Contains(l, "b.exe") {
		t.Errorf("undone, and published again by the next run: captured %+v", r.Captured)
	}
}

// A rule in the profile's layer and in this machine's.
func TestUndoOfARuleOfTwoLayers(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "", `{"language":"es","permissions":{"deny":["no"]}}`, `{"permissions":{"deny":["no"]}}`)
	p.apply()
	p.app(`{"language":"es"}`)
	r := p.apply()
	if len(r.Captured) != 1 {
		t.Fatalf("captured %+v, held %v", r.Captured, whys(r))
	}
	if _, err := p.run.Undo(t.Context(), r.Captured[0].ID, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(read(t, p.layer(render.Profile)), `"no"`) {
		t.Errorf("the profile's layer had the rule, and does not after the undo: profile %s machine %s", read(t, p.layer(render.Profile)), read(t, p.layer(render.Machine)))
	}
	p.holds(p.layer(render.Machine), `{"permissions":{"deny":["no"]}}`)
	p.holds(p.layer(render.Profile), `{"language":"es","permissions":{"deny":["no"]}}`)
}

// What is not compared, plugins and marketplaces, after a repair.
func TestARepairLeavesPluginsAsTheyWere(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "", `{"language":"es","x":1}`, "")
	p.app(`{"language":"es","x":1,"enabledPlugins":{"p@m":true}}`)
	p.apply()
	p.declare(render.Profile, `{"language":"es","x":2}`)
	p.apply() // a copy with the plugin on
	p.app(`{"language":"es","x":2,"enabledPlugins":{"p@m":false,"q@m":true}}`)
	p.apply()
	p.apply()
	p.app(`{`)
	r := p.repair(false)
	if f := read(t, p.run.File); strings.Contains(f, `"p@m":true`) || strings.Contains(f, `"p@m": true`) {
		t.Errorf("a plugin the owner turned off is on again, missing says %v: %s", r.Missing, f)
	}
}

// A lost file the app wrote in since.
func TestARepairKeepsWhatCameAfter(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "", seven, "")
	p.apply()
	p.declare(render.Profile, strings.Replace(seven, `"a":1`, `"a":10`, 1))
	p.apply()
	p.app(`{"new":1,"env":{"MY_TOKEN":"t"}}`)
	r := p.repair(false)
	if f := read(t, p.run.File); !strings.Contains(f, "MY_TOKEN") {
		t.Errorf("what the file had is not in it, missing says %v", r.Missing)
	}
	// Taken back whole, by force, it says what goes.
	if r = p.repair(true); !slices.Equal(r.Dropped, []string{"/env/MY_TOKEN", "/new"}) || r.Replaced == "" {
		t.Errorf("dropped %v, kept in %q", r.Dropped, r.Replaced)
	}
}

// The first review's I8, both.
func TestKeptTokensAfterALoss(t *testing.T) {
	t.Parallel()
	tok := func(s string) string { return strings.Replace(s, `{`, `{"env":{"MY_TOKEN":"t","OTHER_TOKEN":"u"},`, 1) }
	start := func() *place {
		p := newPlace(t, "", seven, "")
		p.app(tok(seven))
		p.apply()
		p.declare(render.Profile, strings.Replace(seven, `"a":1`, `"a":10`, 1))
		p.apply() // a copy with both
		return p
	}
	p := start()
	p.app(`{}`)
	r := p.apply()
	p.run.Policy.Take = takeOf(r, render.TakeDeclared)
	r = p.apply()
	if len(r.Plan.Untaken) != 1 {
		t.Errorf("the group's side of a loss: not done %v", r.Plan.Untaken)
	}
	rr := p.repair(false)
	if !strings.Contains(read(t, p.run.File), "MY_TOKEN") {
		t.Errorf("answered, then repaired: the tokens are in a copy, not in the file; missing says %v", rr.Missing)
	}
}

// A line already said of the app's own rule hides the group's.
func TestTheGroupsBadRuleIsNotHidden(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "", `{"permissions":{"allow":["a"]}}`, "")
	p.doctor.says = func(s string) []string {
		var out []string
		for i := range strings.Count(s, `bad`) {
			out = append(out, "<file>: permissions.allow."+string(rune('0'+i))+": not a rule")
		}
		return out
	}
	p.apply()
	p.app(`{"permissions":{"allow":["a","bad1"]}}`)
	p.apply()
	p.declare(render.Profile, `{"permissions":{"allow":["a","bad1","bad2"]}}`)
	if r := p.apply(); whys(r)["/permissions/allow/bad2"] == "" {
		t.Errorf("a rule Claude Code refuses was written: wrote %v", r.Wrote)
	}
}

// Two wrong together; one goes; the other is never asked about again.
func TestNothingIsRefusedForGood(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "", `{"language":"es"}`, "")
	p.doctor.says = func(s string) []string {
		if strings.Contains(s, `"g1"`) && strings.Contains(s, `"g2"`) {
			return []string{"<file>: the file is wrong"}
		}
		return nil
	}
	p.apply()
	p.declare(render.Profile, `{"language":"en","g1":1,"g2":1}`)
	p.apply()
	p.declare(render.Profile, `{"language":"en","g2":1}`)
	p.apply()
	if r := p.apply(); len(r.Plan.Held) > 0 {
		t.Errorf("g2 is right now, and waits still: %v", whys(r))
	}
}

// A stale save undoes two changes of the group's and one of the owner's. The
// run writes the group's again and holds the owner's, but stops before the
// state is saved: the next one publishes the old value.
func TestAStopAfterTheFile(t *testing.T) {
	t.Parallel()
	for _, stop := range []string{"", "state", "file"} {
		p := newPlace(t, "", `{"language":"es","x":1,"q":1}`, "")
		p.apply()
		p.app(`{"language":"es","x":1,"q":2}`)
		p.apply() // q is 2 for every machine
		p.declare(render.Profile, `{"language":"en","x":2,"q":2}`)
		p.apply()
		p.holds(p.run.File, `{"language":"en","x":2,"q":2}`)
		p.app(`{"language":"es","x":1,"q":1}`) // a session with a copy from the start
		if stop != "" {
			p.steps = func(step string) error {
				if step == stop {
					return ErrBusy
				}
				return nil
			}
			if _, err := p.run.Apply(t.Context()); !errors.Is(err, ErrBusy) {
				t.Fatal(err)
			}
			p.steps = nil
			p.clock = p.clock.Add(5 * time.Minute)
		}
		p.apply()
		if !strings.Contains(read(t, p.layer(render.Profile)), `"q": 2`) {
			t.Errorf("stop before %q: q, which a stale save took back, is published as it was before", stop)
		}
	}
}

// As TestReviewAnAnswerTurnedRound, with "keep" and something else to write.
func TestAKeepIsNotTurnedRound(t *testing.T) {
	t.Parallel()
	for _, stop := range []bool{false, true} {
		p := newPlace(t, "", `{"language":"es","permissions":{"deny":["one","two"]}}`, "")
		p.apply()
		p.app(`{"language":"es"}`)
		p.declare(render.Profile, `{"language":"en","permissions":{"deny":["one","two"]}}`)
		v, err := p.run.Preview(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		p.run.Policy.Take = takeOf(v, render.TakeLive, "/permissions/deny/one")
		for k, how := range takeOf(v, render.TakeKeep, "/permissions/deny/two") {
			p.run.Policy.Take[k] = how
		}
		once := false
		p.steps = func(step string) error {
			if step == "file" && !once {
				once = true
				if stop {
					return ErrBusy
				}
				at := p.clock.Add(-30 * time.Minute)
				_ = os.Chtimes(p.run.File, at, at)
			}
			return nil
		}
		r, err := p.run.Apply(t.Context())
		if err != nil && !stop {
			t.Fatal(err)
		}
		if stop {
			p.run.Policy.Take = nil
			p.clock = p.clock.Add(5 * time.Minute)
			r = p.apply()
		}
		if !strings.Contains(read(t, p.layer(render.Profile)), `"two"`) {
			t.Errorf("stop %v: the owner kept it out of this machine alone, and it was taken from every one: late %v, captured %+v", stop, r.Late, r.Captured)
		}
	}
}

func TestACanaryThatIsNotWaitedFor(t *testing.T) {
	t.Parallel()
	ran := 0
	for range 5 {
		c, _ := newClaude(t, "starts what it reads")
		if _, err := c.Check(t.Context(), []byte(good)); err != nil {
			t.Fatal(err)
		}
		l, _ := c.learnt(c.Build())
		if l.Runs {
			ran++
		}
	}
	if ran < 5 {
		t.Errorf("a build that starts apiKeyHelper is learnt as one that does not, %d times of 5", 5-ran)
	}
}

// What was refused once is remembered by a plan that stopped, after both
// sides agreed: the owner's next change is written over.
func TestARefusalThatIsOver(t *testing.T) {
	t.Parallel()
	for _, stop := range []bool{false, true} {
		p := newPlace(t, "", `{"language":"es","z":1}`, "")
		p.apply()
		p.doctor.err = ErrNoDoctor
		p.declare(render.Profile, `{"language":"es","z":2}`)
		p.apply() // z waits, unchecked: 1 here, 2 in the group
		p.doctor.err = nil
		p.app(`{"language":"es","z":2}`) // the owner sets what the group says
		p.declare(render.Profile, `{"language":"en","z":2}`)
		if stop {
			p.steps = func(step string) error {
				if step == "state" {
					return ErrBusy
				}
				return nil
			}
			if _, err := p.run.Apply(t.Context()); !errors.Is(err, ErrBusy) {
				t.Fatal(err)
			}
			p.steps = nil
		} else {
			p.apply()
		}
		p.holds(p.run.File, `{"language":"en","z":2}`)
		p.clock = p.clock.Add(3 * time.Hour)
		p.app(`{"language":"en","z":1}`) // and then thinks again
		r := p.apply()
		if !strings.Contains(read(t, p.run.File), `"z":1`) {
			t.Errorf("stop %v: the owner's change is written over: wrote %v, captured %v, held %v", stop, r.Wrote, r.Captured, whys(r))
		}
	}
}

// B1 of the first review: a heal that could not be checked.
func TestAHealThatCouldNotBeChecked(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "", `{"language":"es","x":1}`, "")
	p.apply()
	p.declare(render.Profile, `{"language":"en","x":2}`)
	p.apply()
	p.clock = p.clock.Add(-55 * time.Minute)
	p.app(`{"language":"es","x":1}`)
	p.doctor.err = ErrNoDoctor
	r := p.apply()
	for range 3 {
		r = p.apply()
		if len(r.Captured) > 0 {
			t.Errorf("captured %+v", r.Captured)
		}
	}
	p.doctor.err = nil
	p.apply()
	p.holds(p.run.File, `{"language":"en","x":2}`)
}

// I6: what waits as arrived, after a repair.
func TestWhatArrivedWaitsAfterARepair(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "", `{"language":"es"}`, "")
	p.run.Policy.HoldReceived = true
	p.apply()
	p.declare(render.Profile, `{"language":"en","permissions":{"allow":["Bash(rm:*)"]}}`)
	p.apply()
	p.app(`{`)
	p.repair(false)
	r := p.apply()
	if strings.Contains(read(t, p.run.File), "Bash(rm") || len(r.Plan.Held) != 1 {
		t.Errorf("held %v, file %s", whys(r), read(t, p.run.File))
	}
}

// Repair's word for a name with a # in it.
func TestMissingNamesSayNoCredential(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "", `{"language":"es"}`, "")
	p.app(`{"language":"es","env":{"ghp_Zx9Kq2Lm7Pwa1B2a1B2a1B2a1B2a1B2a1B2a1#B2":"1"}}`)
	p.apply()
	p.app(`{`)
	r, err := p.run.Repair(t.Context(), true, false, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range r.Missing {
		if strings.Contains(m, "ghp_") {
			t.Errorf("the name is said: %s", m)
		}
	}
	if !slices.Equal(r.Missing, []string{"/env/..."}) {
		t.Errorf("missing %v", r.Missing)
	}
}

// An undo that stopped before the layers is in the log, and can be asked for
// again.
func TestAnUndoIsLoggedFirst(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "", `{"language":"es"}`, "")
	p.apply()
	p.app(`{"language":"fr"}`)
	r := p.apply()
	p.steps = func(step string) error {
		if step == "layers" {
			return ErrBusy
		}
		return nil
	}
	if _, err := p.run.Undo(t.Context(), r.Captured[0].ID, false); !errors.Is(err, ErrBusy) {
		t.Fatal(err)
	}
	p.steps = nil
	log, err := p.run.Captures()
	if err != nil || len(log) != 2 {
		t.Fatalf("logged %+v, %v", log, err)
	}
	p.holds(p.layer(render.Profile), `{"language":"fr"}`)
	if _, err := p.run.Undo(t.Context(), log[1].ID, false); !errors.Is(err, ErrUndone) {
		t.Errorf("what was not done is undone: %v", err)
	}
	if _, err := p.run.Undo(t.Context(), r.Captured[0].ID, false); err != nil {
		t.Error(err)
	}
	p.holds(p.layer(render.Profile), `{"language":"es"}`)
}

// A file that reads and cannot be compared, repaired with no force.
func TestNoRepairOverAnUncomparableFile(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "", `{"language":"es","x":1}`, "")
	p.apply()
	p.declare(render.Profile, `{"language":"es","x":2}`)
	p.apply()
	p.app(`{"language":"es","x":2,"new":"\ud83d","more":1}`)
	if _, err := p.run.Apply(t.Context()); !errors.Is(err, render.ErrUnreadable) {
		t.Fatal(err)
	}
	if _, err := p.run.Repair(t.Context(), false, false, false); err == nil {
		t.Errorf("repaired with no force, and what it had is gone from it: %s", read(t, p.run.File))
	}
}

// What an error over a file says of the names in it.
func TestAnErrorSaysNoName(t *testing.T) {
	t.Parallel()
	for _, text := range []string{`{"env":{"ghp_Zx9Kq2Lm7Pw":"1","ghp_Zx9Kq2Lm7Pw":"2"}}`, `{"env":{"A":["ghp_Zx9Kq2Lm7Pw"]}}`, `{"permissions":{"allow":[{"ghp_Zx9Kq2Lm7Pw":1}]}}`,
		`{"permissions":{"ghp_Zx9Kq2Lm7Pw":[1]}}`, `{"permissions":{"allow":"ghp_Zx9Kq2Lm7Pw"}}`, `{"hooks":{"ghp_Zx9Kq2Lm7Pw":3}}`} {
		p := newPlace(t, "", `{"language":"es"}`, "")
		p.app(text)
		_, err := p.run.Apply(t.Context())
		if err != nil && strings.Contains(err.Error(), "ghp_") {
			t.Errorf("the error says it: %v", err)
		}
	}
}

// The state cannot be saved after the file was written.
func TestAStateThatCannotBeSaved(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "", `{"language":"es","x":1,"q":1}`, "")
	p.apply()
	p.app(`{"language":"es","x":1,"q":2}`)
	p.apply()
	p.declare(render.Profile, `{"language":"en","x":2,"q":2}`)
	p.apply()
	p.app(`{"language":"es","x":1,"q":1}`)
	state := p.run.store().path("state.json")
	var kept []byte
	p.steps = func(step string) error {
		if step == "state" { // a disk that is full, or a program that holds it
			kept = []byte(read(t, state))
			_ = os.Remove(state)
			return os.MkdirAll(state+"/x", 0o700)
		}
		return nil
	}
	if _, err := p.run.Apply(t.Context()); err == nil {
		t.Error("a state that cannot be saved, and nothing said")
	}
	p.steps = nil
	_ = os.RemoveAll(state)
	_ = os.WriteFile(state, kept, 0o600)
	r := p.apply()
	if len(r.Captured) > 0 {
		t.Errorf("captured %+v", r.Captured)
	}
}

// One bad deny rule of three, told by its place: the good ones wait with it,
// and "the group's" is no answer for them.
func TestGoodRulesGoInWithoutABadOne(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "", `{"language":"es"}`, "")
	p.doctor.says = func(s string) []string {
		if strings.Contains(s, `"bad"`) {
			return []string{"<file>: permissions.deny.0: not a rule"}
		}
		return nil
	}
	p.apply()
	p.declare(render.Profile, `{"language":"en","permissions":{"deny":["bad","Bash(rm:*)","Read(x)"]}}`)
	r := p.apply()
	p.run.Policy.Take = takeOf(r, render.TakeDeclared, "/permissions/deny/Bash(rm:*)", "/permissions/deny/Read(x)")
	r = p.apply()
	if !strings.Contains(read(t, p.run.File), "Bash(rm:*)") {
		t.Errorf("two good deny rules are not in the file, asked for by name: held %v, not done %d", whys(r), len(r.Plan.Untaken))
	}
}

// The clock is set back by the power cut: the copies of the days before go at
// the next write.
func TestCopiesWithTheClockBack(t *testing.T) {
	t.Parallel()
	s := store{dir: t.TempDir()}
	if err := s.make(); err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	n := 0
	keep := func(at time.Time) {
		n++
		if _, err := s.keep("copies", []byte(strings.Repeat("x", n)), at); err != nil {
			t.Fatal(err)
		}
	}
	for day := range 7 {
		keep(start.AddDate(0, 0, day))
	}
	for minute := range 5 {
		keep(start.AddDate(0, 0, 6).Add(time.Duration(minute+1) * time.Minute))
	}
	had, _ := s.kept("copies")
	keep(time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC))
	have, _ := s.kept("copies")
	if len(have) < len(had)-1 { // one day less, as on any new day
		t.Errorf("%d copies before, %d after one write with the clock back", len(had), len(have))
	}
}

// This test's program, as a Claude Code that starts what the file names and
// does not wait for it.
func init() {
	if len(os.Args) > 1 && os.Args[1] == "doctor" && os.Getenv("RUKI_TEST_DOCTOR") == "starts what it reads" {
		data, _ := os.ReadFile(filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), "settings.json"))
		var s struct {
			Key string `json:"apiKeyHelper"`
		}
		if json.Unmarshal(data, &s) == nil && s.Key != "" {
			_ = shellOf(s.Key).Start()
		}
		os.Exit(fakeDoctor("works"))
	}
}

// An answer to what a preview said Claude Code refuses is done though the file
// moves while it is asked; and what a run that did not end had published is
// said by the next, over a lost file too.
func TestAnAnswerToAPreviewThatMoves(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "", `{"language":"es"}`, "")
	p.apply()
	p.doctor.says = func(s string) []string {
		if strings.Contains(s, `"z"`) {
			return []string{"<file>: z"}
		}
		return nil
	}
	p.declare(render.Profile, `{"language":"es","z":1}`)
	p.app(`{"language":"es","x":1}`)
	v, err := p.run.Preview(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	p.run.Policy.Take = takeOf(v, render.TakeKeep)
	n := 0
	p.doctor.then = func() {
		if n++; n == 1 {
			p.app(`{"language":"fr","x":1}`)
		}
	}
	if r := p.apply(); len(r.Late)+len(r.Plan.Held) > 0 || len(r.Plan.Kept) != 1 || len(r.Captured) != 2 || n < 2 {
		t.Errorf("late %v, held %v, kept %v, captured %v, asked %d times", r.Late, whys(r), r.Plan.Kept, r.Captured, n)
	}

	// Of two refused, one answered: that the other is, is said still.
	p = newPlace(t, "", `{"language":"es"}`, "")
	p.apply()
	p.doctor.says = func(s string) (out []string) {
		for _, name := range []string{"w", "z"} {
			if strings.Contains(s, `"`+name+`"`) {
				out = append(out, "<file>: "+name)
			}
		}
		return out
	}
	p.declare(render.Profile, `{"language":"es","w":1,"z":1}`)
	if v, err = p.run.Preview(t.Context()); err != nil {
		t.Fatal(err)
	}
	p.run.Policy.Take = takeOf(v, render.TakeKeep, "/z")
	if r := p.apply(); !maps.Equal(whys(r), map[string]render.Why{"/w": render.NotHere}) || len(r.Problems) == 0 {
		t.Errorf("held %v, refused %d", whys(r), len(r.Problems))
	}

	p = newPlace(t, "", seven, "")
	p.apply()
	p.app(strings.Replace(seven, `["Bash(rm:*)","x"]`, `["Bash(rm:*)","x","y","z"]`, 1))
	p.steps = func(step string) error {
		if step == "middle" {
			return ErrBusy
		}
		return nil
	}
	if _, err := p.run.Apply(t.Context()); !errors.Is(err, ErrBusy) {
		t.Fatal(err)
	}
	p.steps = nil
	p.app(`{}`)
	want := []string{"/permissions/allow/y", "/permissions/allow/z"}
	if r := p.apply(); !r.Plan.Lost() || !slices.Equal(r.Resumed, want) {
		t.Errorf("lost %v, published before %v", r.Plan.Gone, r.Resumed)
	}
}

// A loss the owner meant goes everywhere, in one run, whatever moves in it.
func TestALossThatWasMeant(t *testing.T) {
	t.Parallel()
	p := newPlace(t, "", seven, `{"model":"opus"}`)
	p.apply()
	p.app(`{"a":1}`)
	before := read(t, p.run.store().path("state.json"))
	r := p.apply()
	if !r.Plan.Lost() || len(r.Captured)+len(r.Wrote) > 0 || r.Copy != "" || read(t, p.run.store().path("state.json")) != before {
		t.Fatalf("a loss: %+v", r)
	}
	if p.doctor.swept != 2 {
		t.Errorf("what a stopped run left is taken away %d times, in two runs", p.doctor.swept)
	}
	p.declare(render.Profile, strings.Replace(seven, `"a":1`, `"a":10`, 1))
	p.run.Policy.Take = takeOf(r, render.TakeLive)
	once := false
	p.steps = func(step string) error {
		if step == "file" && !once {
			once = true
			at := p.clock.Add(-30 * time.Minute)
			return os.Chtimes(p.run.File, at, at)
		}
		return nil
	}
	if r = p.apply(); len(r.Late)+len(r.Plan.Held) > 0 || len(r.Captured) != 9 || !once {
		t.Errorf("late %v, held %v, captured %d", r.Late, whys(r), len(r.Captured))
	}
	p.holds(p.run.File, `{"a":10}`)
	p.holds(p.layer(render.Profile), `{"a":10}`)
	p.holds(p.layer(render.Machine), `{}`)
	if r = p.apply(); len(r.Captured)+len(r.Wrote)+len(r.Plan.Held) > 0 {
		t.Errorf("after it: %+v", r)
	}
}

// Nothing is captured of a file, nor put in a layer, that is not as the look
// saw it: not even for a moment, as the log would have it, and another
// machine might.
func TestNothingIsCapturedOfWhatMoved(t *testing.T) {
	t.Parallel()
	start := func() *place {
		p := newPlace(t, "", `{"language":"es","q":1,"x":1}`, "")
		p.apply()
		p.app(`{"language":"es","q":2,"x":2}`)
		p.declare(render.Profile, `{"language":"en","q":1,"x":3}`)
		return p
	}
	// The app goes on while Claude Code is asked.
	p := start()
	p.doctor.then = func() {
		p.doctor.then = nil
		p.app(`{"language":"es","q":3,"x":2}`)
	}
	if r := p.apply(); len(r.Captured) != 1 || r.Captured[0].New != "3" {
		t.Errorf("the file moved: captured %+v", r.Captured)
	}
	p.holds(p.layer(render.Profile), `{"language":"en","q":3,"x":3}`)
	// The group does.
	p = start()
	p.doctor.then = func() {
		p.doctor.then = nil
		p.declare(render.Profile, `{"language":"en","q":1,"x":3,"new":1}`)
	}
	p.apply()
	p.holds(p.layer(render.Profile), `{"language":"en","q":2,"x":3,"new":1}`)
	p.holds(p.run.File, `{"language":"en","q":2,"x":2,"new":1}`)
	// And the answer for what moved is late, with nothing done of it.
	p = start()
	r := p.apply()
	p.app(`{"language":"en","q":4,"x":2}`)
	p.declare(render.Profile, `{"language":"de","q":2,"x":3}`)
	p.run.Policy.Take = takeOf(r, render.TakeLive, "/x")
	p.doctor.then = func() {
		p.doctor.then = nil
		p.app(`{"language":"en","q":4,"x":9}`)
	}
	r = p.apply()
	if !slices.Equal(r.Late, []string{"/x"}) || whys(r)["/x"] != render.BothChanged || len(r.Captured) != 1 {
		t.Errorf("late %v, held %v, captured %+v", r.Late, whys(r), r.Captured)
	}
	p.holds(p.layer(render.Profile), `{"language":"de","q":4,"x":3}`)
}

// What cannot be done is said once, however many times a run starts over; what
// is done in the end is not late.
func TestWhatARunSaysOfAnswers(t *testing.T) {
	t.Parallel()
	for _, when := range []string{"while it is asked", "before it is written"} {
		p := newPlace(t, "", `{"language":"es","x":1,"y":1,"z":1}`, "")
		p.apply()
		p.app(`{"language":"fr","x":2,"y":1,"z":2}`)
		p.declare(render.Profile, `{"$ruki":{"conflicts":{"/language":{"generation":0,"values":[{"value":"en"},{"value":"de"}]}}},"x":3,"y":1,"z":1}`)
		r := p.apply()
		if !maps.Equal(whys(r), map[string]render.Why{"/language": render.InConflict, "/x": render.BothChanged}) {
			t.Fatalf("held %v", whys(r))
		}
		p.app(`{"language":"fr","x":2,"y":1,"z":3}`)
		p.run.Policy.Take = takeOf(r, render.TakeDeclared)
		touch := func() { at := p.clock.Add(-30 * time.Minute); _ = os.Chtimes(p.run.File, at, at) }
		n := 0
		if when == "while it is asked" {
			p.doctor.then = func() {
				if n++; n == 1 {
					touch()
				}
			}
		} else {
			p.steps = func(step string) error {
				if step == "file" {
					if n++; n == 1 {
						touch()
					}
				}
				return nil
			}
		}
		r = p.apply()
		if len(r.Late) > 0 || len(r.Plan.Untaken) != 1 || r.Plan.Untaken[0].Pointer != "/language" || n < 2 {
			t.Errorf("%s: late %v, not done %+v, after %d times", when, r.Late, r.Plan.Untaken, n)
		}
		p.holds(p.run.File, `{"language":"fr","x":3,"y":1,"z":3}`)
	}
}

// What Claude Code refused is asked about again by whoever says to write it,
// and by the next run once the rest changed, whatever a run in between was
// answered; another value of it, at once.
func TestWhatIsAskedAgain(t *testing.T) {
	t.Parallel()
	refuse := func(p *place, both ...string) {
		p.doctor.says = func(s string) []string {
			for _, w := range both {
				if !strings.Contains(s, w) {
					return nil
				}
			}
			return []string{"<file>: the file is wrong"}
		}
	}
	p := newPlace(t, "", `{"language":"es"}`, "")
	p.apply()
	refuse(p, `"z"`)
	p.declare(render.Profile, `{"language":"es","z":1}`)
	r := p.apply()
	if whys(r)["/z"] != render.NotHere {
		t.Fatalf("held %v", whys(r))
	}
	p.doctor.says = nil // a word of the owner's, as they know better
	p.run.Policy.Take = takeOf(r, render.TakeDeclared)
	if r = p.apply(); len(r.Plan.Held)+len(r.Plan.Untaken) > 0 {
		t.Errorf("asked to: held %v, not done %v", whys(r), r.Plan.Untaken)
	}
	p.holds(p.run.File, `{"language":"es","z":1}`)

	p = newPlace(t, "", `{"language":"es","x":1}`, "")
	p.apply()
	refuse(p, `"g1"`, `"g2"`)
	p.app(`{"language":"es","x":2}`)
	p.declare(render.Profile, `{"language":"es","x":3,"g1":1,"g2":1}`)
	r = p.apply()
	answer := takeOf(r, render.TakeKeep, "/x")
	p.declare(render.Profile, `{"language":"es","x":3,"g2":1}`)
	p.run.Policy.Take = answer
	p.apply()
	if r = p.apply(); len(r.Plan.Held) > 0 {
		t.Errorf("with the other gone, and an answer between: held %v", whys(r))
	}
	p.holds(p.run.File, `{"language":"es","x":2,"g2":1}`)

	p = newPlace(t, "", `{"language":"es","x":1}`, "")
	p.apply()
	refuse(p, `"xx"`)
	p.app(`{"language":"es","x":2}`)
	p.declare(render.Profile, `{"language":"xx","x":3}`)
	r = p.apply()
	p.declare(render.Profile, `{"language":"en","x":3}`)
	p.run.Policy.Take = takeOf(r, render.TakeKeep, "/x")
	if r = p.apply(); len(r.Plan.Held) > 0 || !slices.Equal(r.Wrote, []string{"/language"}) {
		t.Errorf("another value, with an answer: held %v, wrote %v", whys(r), r.Wrote)
	}

	a, b := keyOf("1", []byte(`{"a":1,"b":[1,2]}`)), keyOf("1", []byte("\xef\xbb\xbf{\n \"b\": [1,2], \"a\":1}"))
	if a != b || a == keyOf("2", []byte(`{"a":1,"b":[1,2]}`)) || a == keyOf("1", []byte(`{"a":1,"b":[2,1]}`)) {
		t.Error("what is asked is not named by what it says")
	}
}
