package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/apply"
	"github.com/Danielrp551/ruki-station/internal/lockfile"
	core "github.com/Danielrp551/ruki-station/internal/render"
)

// The faults a review found in config apply, each as it was shown, and the
// words a program acts on.

const aToken = `"env":{"MY_TOKEN":"sk-ant-api03-hunter2hunter2"}`

// whole is every file below roots with its bytes.
func whole(t *testing.T, roots ...string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, root := range roots {
		err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
			if err != nil || !d.Type().IsRegular() {
				return err // a link to a store, which is below the home too
			}
			data, err := os.ReadFile(path)
			out[path] = string(data)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return out
}

func changed(before, after map[string]string) []string {
	var out []string
	for path, text := range after {
		if was, ok := before[path]; !ok || was != text {
			out = append(out, path)
		}
	}
	for path := range before {
		if _, ok := after[path]; !ok {
			out = append(out, path+" (gone)")
		}
	}
	slices.Sort(out)
	return out
}

func (p profileAt) of(id string, args ...string) (out, errs string, code int) {
	p.t.Helper()
	return p.cli(p.t, append([]string{"config", "apply", "--profile", id}, args...)...)
}

// A preview, --show, --log and config status change nothing, byte by byte, of
// the home nor of the program's folder.
func TestConfigApplyPreviewsChangeNothing(t *testing.T) {
	p := newProfileAt(t)
	p.declare(`{"language":"es"}`)
	p.does()
	p.write(p.file, `{"language":"fr","x":1,`+aToken+`}`)
	p.declare(`{"language":"de"}`)
	id := field(t, p.does("--preview"), `([0-9a-f]{8})  /language`)
	before := whole(t, p.home, p.ruki)
	for _, args := range [][]string{{"--preview"}, {"--preview", "--json"}, {"--preview", "--take", id + "=live"}, {"--show", id}, {"--log"}, {"--log", "--json"}} {
		if _, errs, code := p.apply(args...); code != 0 {
			t.Errorf("%v: %d %s", args, code, errs)
		}
		if d := changed(before, whole(t, p.home, p.ruki)); len(d) > 0 {
			t.Errorf("%v changed %v", args, d)
		}
	}
	p.cli(t, "config", "status")
	if d := changed(before, whole(t, p.home, p.ruki)); len(d) > 0 {
		t.Errorf("config status changed %v", d)
	}
	p.write(p.file, `{`)
	before = whole(t, p.home, p.ruki)
	p.apply("--repair", "--preview")
	if d := changed(before, whole(t, p.home, p.ruki)); len(d) > 0 {
		t.Errorf("--repair --preview changed %v", d)
	}
}

// A flag given empty, or as false, is no apply.
func TestConfigApplyTakesNothingEmpty(t *testing.T) {
	p := newProfileAt(t)
	p.declare(`{"language":"es"}`)
	p.does()
	p.write(p.file, `{"language":"es","mine":1}`)
	before := whole(t, p.home, p.ruki)
	for _, args := range [][]string{{"--show", ""}, {"--show="}, {"--undo", ""}, {"--log=false"}, {"--repair=false"}, {"--show", "x", "--undo", "y"},
		{"--log", "--repair"}, {"--undo", "x", "--json"}, {"--repair", "--meet"}, {"--preview", "--force"},
		{"--enable", "x"}, {"--disable", "x"}} {
		if _, errs, code := p.of("test", args...); code != 2 || !strings.Contains(errs, "usage: ruki-station config apply") {
			t.Errorf("%q: %d %s", args, code, errs)
		}
	}
	for _, args := range [][]string{{"--enable", ""}, {"--disable="}, {"--enable", "test", "--disable", "test"}, {"--enable", "test", "--preview"}} {
		if _, errs, code := p.cli(t, append([]string{"config", "apply"}, args...)...); code != 2 || !strings.Contains(errs, "usage: ruki-station config apply") {
			t.Errorf("%q: %d %s", args, code, errs)
		}
	}
	if d := changed(before, whole(t, p.home, p.ruki)); len(d) > 0 {
		t.Errorf("changed %v", d)
	}
}

// A profile no run was ever over is not repaired, whatever is asked: its file
// is all there is of it. Nor does that make the next apply go without --meet.
func TestConfigApplyRepairNeedsARun(t *testing.T) {
	p := newProfileAt(t)
	work := filepath.Join(p.home, ".claude-work", "settings.json")
	for _, text := range []string{`{"language":"es","mine":{"a":1}}`, "{\n  // my settings\n  \"language\": \"es\",\n}\n"} {
		p.write(work, text)
		before := whole(t, p.home, p.ruki)
		for _, args := range [][]string{{"--repair"}, {"--repair", "--preview"}, {"--repair", "--alone"}, {"--repair", "--force", "--alone"}} {
			if _, errs, code := p.of("work", args...); code != 1 || !strings.Contains(errs, "there is nothing to make it again from") {
				t.Errorf("%v: %d %s", args, code, errs)
			}
		}
		if d := changed(before, whole(t, p.home, p.ruki)); len(d) > 0 {
			t.Errorf("changed %v", d)
		}
		if _, errs, code := p.of("work"); code != 1 || !strings.Contains(errs, "--meet") {
			t.Errorf("then an apply: %d %s", code, errs)
		}
	}
	// Damaged, it is said how it is mended, and not by a repair.
	if _, errs, code := p.of("work", "--meet", "--preview"); code != 1 || !strings.Contains(errs, "mended by hand") || strings.Contains(errs, "--repair") {
		t.Errorf("a damaged one: %d %s", code, errs)
	}
}

// What a preview says Claude Code refuses can be shown and answered, though
// the preview remembers nothing, beside what else it says.
func TestConfigApplyAnswersAPreview(t *testing.T) {
	p := newProfileAt(t)
	p.declare(`{"language":"es"}`)
	p.does()
	p.write(p.file, `{"language":"es",`+aToken+`}`)
	p.declare(`{"language":"es","refused":1}`)
	out := p.does("--preview")
	refused, token := field(t, out, `([0-9a-f]{8})  /refused`), field(t, out, `([0-9a-f]{8})  /env/MY_TOKEN`)
	has(t, "--show after a preview", p.does("--show", refused), "in the file: nothing", "in the group: 1")
	has(t, "both answered", p.does("--take", refused+"=keep", "--take", token+"=keep"), "Kept as it is on this machine (2):", "/refused: is kept out of this machine")
	// The same after an apply, with whatever Claude Code --show finds.
	p.declare(`{"language":"es","refused":2}`)
	out = p.does()
	id := field(t, out, `([0-9a-f]{8})  /refused`)
	if out, errs, code := p.of("test", "--show", id); code != 0 || !strings.Contains(out, "in the group: 2") {
		t.Errorf("--show after an apply: %d %s%s", code, errs, out)
	}
	// And of what could not be checked: the one at its usual place is none.
	p.declare(`{"language":"de","refused":2}`)
	out, errs, code := p.of("test")
	if code != 0 || !strings.Contains(out, "\nClaude Code could not check the file, so nothing is written into it: ") {
		t.Errorf("with one that does not run: %d %s\n%s", code, errs, out)
	}
	id = field(t, out, `([0-9a-f]{8})  /language: waits until Claude Code can check`)
	if out, errs, code := p.of("test", "--show", id); code != 0 || !strings.Contains(out, `in the group: "de"`) {
		t.Errorf("--show of what was not checked: %d %s%s", code, errs, out)
	}
	// Why the rest waits is said beside an answer; and the commands it says
	// are of the same Claude Code.
	p.write(p.file, `{"language":"es","x":1,`+aToken+`}`)
	p.declare(`{"language":"de","refused":2,"verbose":true}`)
	out, _, _ = p.of("test", "--preview")
	if strings.Contains(out, "--claude") {
		t.Errorf("a Claude Code nobody named:\n%s", out)
	}
	out, errs, code = p.of("test", "--take", field(t, out, `([0-9a-f]{8})  /verbose`)+"=keep")
	if code != 0 || !strings.Contains(out, "\nClaude Code could not check the file, so nothing is written into it: ") {
		t.Errorf("one answered, with one that does not run: %d %s\n%s", code, errs, out)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	has(t, "with one named", p.does("--preview"), `ruki-station config apply --profile test --claude "`+exe+`" --show <name>`)
	// A script is not taken for Claude Code.
	script := filepath.Join(p.home, "claude.cmd")
	p.write(script, "@node cli.js %*")
	if out, errs, code := p.of("test", "--claude", script); code != 0 || !strings.Contains(errs, "is a script: name the program it starts: nothing is written into the settings file (--claude names it)") ||
		!strings.Contains(out, "there is no Claude Code here to check the file") { // it is not run
		t.Errorf("a script: %d %s\n%s", code, errs, out)
	}
	// What was refused is known by its name whatever Claude Code --show
	// finds; and that some is refused is said beside an answer too.
	p = newProfileAt(t)
	p.declare(`{"language":"es","refused":1}`)
	id = field(t, p.does(), `([0-9a-f]{8})  /refused: cannot be written`)
	if out, errs, code := p.of("test", "--show", id); code != 0 || !strings.Contains(out, "in the group: 1") {
		t.Errorf("--show of what was refused: %d %s%s", code, errs, out)
	}
	p.write(p.file, `{"language":"es",`+aToken+`}`)
	p.declare(`{"language":"es","refused":3}`)
	out = p.does("--preview")
	has(t, "one of two refused answered", p.does("--take", field(t, out, `([0-9a-f]{8})  /env/MY_TOKEN`)+"=keep", "--take", field(t, out, `([0-9a-f]{8})  /refused`)+"=declared"),
		"Claude Code would refuse some of it, which waits")
}

// A setting the group holds in conflict has values there, and a command that
// says them; the group's side is no answer for it.
func TestConfigApplyShowsAConflict(t *testing.T) {
	p := newProfileAt(t)
	p.declare(`{"language":"es"}`)
	p.does()
	p.write(p.file, `{"language":"fr"}`)
	p.declare(`{"$ruki":{"conflicts":{"/language":{"generation":0,"values":[{"value":"de"},{"value":"it"}]}}}}`)
	out := p.does("--preview")
	has(t, "the preview", out, "One in conflict in the group has no single value there")
	id := field(t, out, `([0-9a-f]{8})  /language`)
	shown := p.does("--show", id)
	has(t, "--show", shown, `in the file: "fr"`, "in the group: in conflict; its values: ruki-station config resolve profiles/test/settings.json language --show\n")
	resolve := strings.Fields(field(t, shown, `ruki-station (config resolve .*)`))
	if out, errs, code := p.cli(t, resolve...); code != 0 || !strings.Contains(out, `"de"`) {
		t.Errorf("the command it says: %d %s%s", code, errs, out)
	}
	has(t, "the group's side", p.does("--take", id+"=declared"), "Answered, and not done (1):\n  ", "/language: in conflict in the group")
	// One a layer above settles has a value, and that is what is shown.
	p.declare(`{"language":"de"}`)
	p.write(filepath.Join(p.root, "shared", "settings.json"), `{"$ruki":{"conflicts":{"/language":{"generation":0,"values":[{"value":"en"},{"value":"it"}]}}}}`)
	p.does("--take", field(t, p.does("--preview"), `([0-9a-f]{8})  /language`)+"=declared")
	p.write(p.file, `{"language":"fr"}`)
	p.declare(`{"language":"pt"}`)
	has(t, "over one in conflict below", p.does("--show", field(t, p.does("--preview"), `([0-9a-f]{8})  /language`)), `in the file: "fr"`, `in the group: "pt"`)
	// A name a shell would change is in no command.
	p.write(filepath.Join(p.root, "shared", "settings.json"), `{}`)
	p.declare(`{"$ruki":{"conflicts":{"/$schema":{"generation":0,"values":[{"value":"en"},{"value":"it"}]}}}}`)
	p.write(p.file, `{"$schema":"x","language":"pt"}`)
	for line := range strings.Lines(p.does("--preview")) {
		if f := strings.Fields(line); strings.Contains(line, "in conflict in the group") && len(f[0]) == 8 {
			if out := p.does("--show", f[0]); strings.Contains(out, "config resolve") || !strings.Contains(out, "in conflict, in profiles/test/settings.json") {
				t.Errorf("a name with a $: %s", out)
			}
		}
	}
}

// What goes out of the file is not said as written.
func TestConfigApplySaysWhatItTakesOut(t *testing.T) {
	p := newProfileAt(t)
	p.declare(`{"language":"es","permissions":{"deny":["Bash(rm:*)","Bash(dd:*)"]}}`)
	p.does()
	p.declare(`{"language":"de"}`)
	const want = "  /language\n  /permissions/deny, a rule, taken out (2)\n"
	has(t, "the preview", p.does("--preview"), "Would be written into the file (3):\n"+want)
	has(t, "as JSON", strings.Join(strings.Fields(p.does("--preview", "--json")), ""), `{"of":"/language"},{"of":"/permissions/deny,arule","gone":true}`)
	has(t, "the apply", p.does(), "Written into the file (3):\n"+want)
}

// A profile is applied over its own folder alone, whatever profiles.json says.
func TestConfigApplyKeepsToItsFolder(t *testing.T) {
	p := newProfileAt(t)
	p.declare(`{"language":"es"}`)
	p.does()
	work, elsewhere := filepath.Join(p.home, ".claude-work", "settings.json"), filepath.Join(filepath.Dir(p.home), "elsewhere")
	p.write(work, `{"language":"es","onlyWork":1}`)
	if err := os.MkdirAll(elsewhere, 0o700); err != nil {
		t.Fatal(err)
	}
	found, err := filepath.Glob(filepath.Join(p.root, "machines", "*", "profiles.json"))
	if err != nil || len(found) != 1 {
		t.Fatalf("%v, %v", found, err)
	}
	was, err := os.ReadFile(found[0])
	if err != nil {
		t.Fatal(err)
	}
	p.declare(`{"language":"es","fromTest":1}`)
	before := whole(t, filepath.Dir(work), elsewhere)
	for _, folder := range []string{".claude-work", "../elsewhere"} {
		p.write(found[0], strings.Replace(string(was), `".claude-test"`, `"`+folder+`"`, 1))
		if _, errs, code := p.apply(); code != 1 || !strings.Contains(errs, "a folder that is another profile's, or none's") {
			t.Errorf("over %s: %d %s", folder, code, errs)
		}
	}
	if d := changed(before, whole(t, filepath.Dir(work), elsewhere)); len(d) > 0 || strings.Contains(p.layer(), "onlyWork") {
		t.Errorf("changed %v, the layer holds %s", d, p.layer())
	}
}

// What is remembered is of one group: in another, the profile is met again.
func TestConfigApplyInAnotherGroup(t *testing.T) {
	p := newProfileAt(t)
	p.declare(`{"language":"es"}`)
	p.does()
	p.write(p.file, `{"language":"es",`+aToken+`}`)
	p.does("--take", field(t, p.does(), `([0-9a-f]{8})  /env/MY_TOKEN`)+"=live")
	for _, args := range [][]string{{"leave", "--offline"}, {"init", "--remote", t.TempDir()}, {"adopt"}} {
		if out, errs, code := p.cli(t, append([]string{"config"}, args...)...); code != 0 {
			t.Fatalf("config %v: %d %s%s", args, code, errs, out)
		}
	}
	approveConfig(t, p.machine)
	if _, errs, code := p.apply(); code != 1 || !strings.Contains(errs, "--meet") {
		t.Errorf("with no --meet: %d %s", code, errs)
	}
	p.does("--meet")
	if !strings.Contains(p.live(), "MY_TOKEN") {
		t.Errorf("met, the file holds %s", p.live())
	}
}

// The cycle that is approved sends what its preview said, and no more; what
// this machine keeps is in the next one's.
func TestAnApprovedCycleSendsWhatWasSeen(t *testing.T) {
	m, _, _ := adoptedMachine(t)
	out, _, _ := m.cli(t, "config", "preview", "--verbose")
	if strings.Contains(out, "apply.json") {
		t.Error("the first preview names it")
	}
	sent, errs, code := m.cli(t, "config", "sync", "--approve", field(t, out, `config sync --approve (\S+)`), "--verbose")
	if code != 0 {
		t.Fatalf("%d %s", code, errs)
	}
	found, err := filepath.Glob(filepath.Join(m.ruki, "config", "root", "machines", "*", "apply.json"))
	if err != nil || len(found) != 1 {
		t.Errorf("after it: %v, %v\n%s", found, err, sent)
	}
	if next, _, _ := m.cli(t, "config", "preview", "--verbose"); !strings.Contains(next, "apply.json") {
		t.Errorf("sent unseen, or not to be:\n%s", next)
	}
}

// An error over a layer that does not read says which, and nothing in it.
func TestConfigApplyErrorsSayNoRule(t *testing.T) {
	p := newProfileAt(t)
	p.declare(`{"language":"es"}`)
	p.does()
	for _, text := range []string{
		`{"language":"es","$ruki":{"removed":["permissions/allow/Bash(curl -u me:hunter2hunter2 x)"]}}`,
		`{"env":{"sk-ant-api03-hunter2hunter2":"1","sk-ant-api03-hunter2hunter2":"2"}}`,
		`{"language":"es","$ruki":{"generations":{"/permissions/allow/Bash(curl -u me:hunter2hunter2 x)":1}}}`,
	} {
		p.declare(text)
		_, errs, code := p.apply()
		status, _, _ := p.cli(t, "config", "status")
		if code != 1 || !strings.Contains(errs, "profiles/test/settings.json") || !strings.Contains(status, "Settings of test: ") || strings.Contains(errs+status, "hunter2") {
			t.Errorf("%d %s\nstatus: %s", code, errs, status)
		}
	}
}

// Undone: what is not there, what is so already, and what the group has
// otherwise are told apart, and only the last is a matter of --force; what
// looks like a secret stays in the file, which is said.
func TestConfigApplyUndoWords(t *testing.T) {
	p := newProfileAt(t)
	p.declare(`{"language":"es"}`)
	p.does()
	for _, args := range [][]string{{"--undo", "00000000"}, {"--undo", "00000000", "--force"}} {
		if _, errs, code := p.apply(args...); code != 1 || !strings.Contains(errs, "by that name: see ruki-station config apply --profile test --log") || strings.Contains(errs, "--force") {
			t.Errorf("%v: %d %s", args, code, errs)
		}
	}
	p.write(p.file, `{"language":"fr"}`)
	id := field(t, p.does(), `([0-9a-f]{8})  /language`)
	p.declare(`{"language":"de"}`)
	if _, errs, code := p.apply("--undo", id); code != 1 || !strings.Contains(errs, "With --force it is taken back over that") {
		t.Errorf("over another value: %d %s", code, errs)
	}
	has(t, "--undo --force", p.does("--undo", id, "--force"), "/language is as it was before "+id, "Into this machine's file it goes with ruki-station config apply --profile test.")
	if _, errs, code := p.apply("--undo", id, "--force"); code != 1 || !strings.Contains(errs, "already") || strings.Contains(errs, "With --force") {
		t.Errorf("again: %d %s", code, errs)
	}
	p.does()
	p.write(p.file, `{"language":"es",`+aToken+`}`)
	out := p.does("--take", field(t, p.does(), `([0-9a-f]{8})  /env/MY_TOKEN`)+"=live")
	out = p.does("--undo", field(t, out, `([0-9a-f]{8})  /env/MY_TOKEN`))
	has(t, "a secret's", out, "It looks like a secret, so this machine's file keeps it as its own.")
	p.does()
	if !strings.Contains(p.live(), "MY_TOKEN") || strings.Contains(p.layer(), "MY_TOKEN") || strings.Contains(out, "Into this machine's file") {
		t.Errorf("the file holds %s, the layer %s", p.live(), p.layer())
	}
	var log []struct{ Capture string }
	if err := json.Unmarshal([]byte(p.does("--log", "--json")), &log); err != nil || len(log) != 4 || log[3].Capture != id {
		t.Errorf("the log, the newest first: %+v, %v", log, err)
	}
}

// config status says the profiles applied here, and what keeps them from it.
func TestConfigStatusOfProfiles(t *testing.T) {
	p := newProfileAt(t)
	status := func() string { out, _, _ := p.cli(t, "config", "status"); return out }
	p.write(filepath.Join(p.home, ".claude-work", "settings.json"), `{"a":`)
	if out := status(); strings.Contains(out, "Settings of") {
		t.Errorf("profiles never applied are said:\n%s", out)
	}
	p.declare(`{"language":"es"}`)
	p.does()
	if out := status(); !strings.Contains(out, "Settings of test: applied ") || strings.Contains(out, "Settings of work") {
		t.Errorf("status:\n%s", out)
	}
	found, err := filepath.Glob(filepath.Join(p.root, "machines", "*", "apply.json"))
	if err != nil || len(found) != 1 {
		t.Fatalf("%v, %v", found, err)
	}
	p.write(found[0], `{`)
	if out := status(); !strings.Contains(out, "Settings of test: ") || !strings.Contains(out, "apply.json") {
		t.Errorf("with a declaration of this machine's that does not read:\n%s", out)
	}
	p.write(found[0], `{}`)
	list := filepath.Join(filepath.Dir(found[0]), "profiles.json")
	was, err := os.ReadFile(list)
	if err != nil {
		t.Fatal(err)
	}
	for text, want := range map[string]string{"{": "profiles.json", strings.Replace(string(was), `".claude-test"`, `".claude-work"`, 1): "another profile's"} {
		p.write(list, text)
		if out := status(); !strings.Contains(out, "Settings of test: ") || !strings.Contains(out, want) {
			t.Errorf("with %s:\n%s", text, out)
		}
	}
	p.write(list, string(was))
	// A first run that did not end is no date.
	state := filepath.Join(p.ruki, "config", "applied", "test", "state.json")
	data, err := os.ReadFile(state)
	if err != nil {
		t.Fatal(err)
	}
	var f map[string]any
	if err := json.Unmarshal(data, &f); err != nil {
		t.Fatal(err)
	}
	delete(f, "applied")
	if data, err = json.Marshal(f); err != nil {
		t.Fatal(err)
	}
	p.write(state, string(data))
	has(t, "config status", status(), "Settings of test: not applied whole yet; ")
	p.write(state, "\x00\x00")
	has(t, "config status", status(), "does not read (moved aside, the next run meets the profile again")
}

// What was published before the file lost the rest, and by a run that
// stopped, is said; a name is said once it is plainly one.
func TestConfigApplySaysWhatWentIn(t *testing.T) {
	const key = "sk-ant-api03-hunter2hunter2"
	h := core.Held{Hold: core.Hold{Why: core.Lost, Live: "x"}}
	res := apply.Result{Plan: core.Plan{Held: []core.Held{h}, Gone: []string{"/a"}}, Resumed: []string{"/permissions/allow/x", "/permissions/allow/y", "/b"},
		Captured: []apply.Captured{{ID: "01234567", Layer: "profiles/test/settings.json", Pointer: "/language", New: `"fr"`}}}
	var b bytes.Buffer
	sayApplied(&b, apply.Run{ID: "test", File: "settings.json"}, res, false, "again")
	has(t, "lost after a capture", b.String(), "01234567  /language (every machine)",
		"Published from here by an earlier run, which did not end (3; ruki-station config apply --profile test --log has the names):\n  /b\n  /permissions/allow, a rule (2)\n",
		"nor published of it, until it is settled")
	if strings.Contains(b.String(), "Waiting for a word") {
		t.Errorf("it goes on after the loss:\n%s", b.String())
	}
	v := applied(apply.Run{}, apply.Result{Plan: core.Plan{Captures: []core.Capture{{Pointer: "/env/" + key, New: "1"}}, Wrote: []string{"/env/" + key}, Apart: []string{"/env/" + key}}}, true)
	data, err := json.Marshal(v)
	if err != nil || strings.Contains(string(data), "hunter2") || len(v.Publishes) != 1 || len(v.Writes) != 1 || len(v.Apart) != 1 {
		t.Errorf("%s, %v", data, err)
	}
}

// What an answer did is no "nothing to do"; with JSON asked for, what went in
// before a failure is JSON too.
func TestConfigApplySaysWhatAnAnswerDid(t *testing.T) {
	p := newProfileAt(t)
	p.declare(`{"language":"es"}`)
	p.does()
	p.write(p.file, `{"language":"es",`+aToken+`}`)
	if out := p.does("--take", field(t, p.does(), `([0-9a-f]{8})  /env/MY_TOKEN`)+"=keep"); strings.Contains(out, "They say the same") {
		t.Errorf("said:\n%s", out)
	}
	p.write(p.file, strings.Replace(p.live(), "{", `{"mine":1,`, 1))
	p.declare(`{"language":"de"}`)
	f, err := os.Open(p.file) // on Windows, nothing is renamed over it meanwhile
	if err != nil {
		t.Fatal(err)
	}
	out, errs, code := p.apply("--json")
	_ = f.Close()
	if !json.Valid([]byte(out)) || !strings.Contains(out, `"/mine"`) || (code != 0) != (errs != "") {
		t.Errorf("%d %s\n%s", code, errs, out)
	}
}

// Neither side of a secret is shown, nor where it is: it may be the group's.
func TestConfigApplyShowsNoSecretOfTheGroup(t *testing.T) {
	p := newProfileAt(t)
	p.declare(`{"x":"a"}`)
	p.does()
	p.write(p.file, `{"x":"b"}`)
	p.declare(`{"x":"https://u:hunter2hunter@h/d"}`)
	out := p.does("--show", field(t, p.does("--preview"), `([0-9a-f]{8})  /x`))
	if !strings.Contains(out, "is not shown: it looks like a secret") || strings.Contains(out, "hunter2") || strings.Contains(out, p.file) {
		t.Errorf("said: %s", out)
	}
	// A loss is shown as what is gone.
	p.declare(`{"a":1,"b":2}`)
	p.write(p.file, `{"a":1,"b":2}`)
	p.does()
	p.write(p.file, `{}`)
	has(t, "--show of a loss", p.does("--show", field(t, p.does("--preview"), `--take ([0-9a-f]{8})=live`)), "the settings file: lost most of what it held.", "it has not any more (2): /a, /b")
}

// With the group's lock held a moment, as by a cycle, it waits and goes on;
// with the profile's, another run is at it.
func TestConfigApplyWaitsForTheGroup(t *testing.T) {
	p := newProfileAt(t)
	p.declare(`{"language":"es"}`)
	p.does()
	for _, args := range [][]string{{"--preview"}, nil} {
		l, err := lockfile.Acquire(filepath.Join(p.ruki, "config", "state", "lock"))
		if err != nil {
			t.Fatal(err)
		}
		time.AfterFunc(time.Second, func() { _ = l.Release() })
		if _, errs, code := p.apply(args...); code != 0 {
			t.Errorf("%v: %d %s", args, code, errs)
		}
	}
	l, err := lockfile.Acquire(filepath.Join(p.ruki, "config", "applied", "test", "lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Release() }()
	if _, errs, code := p.apply(); code != 1 || !strings.Contains(errs, "another run is at test") {
		t.Errorf("another run: %d %s", code, errs)
	}
}

// What is not plainly a name is nowhere in what is said.
func TestConfigApplySaysNoName(t *testing.T) {
	p := newProfileAt(t)
	p.declare(`{"language":"es"}`)
	p.does()
	const key = "sk-ant-api03-hunter2hunter2"
	p.write(p.file, `{"language":"es","`+key+`":1,"env":{"`+key+`":"1"},"permissions":{"allow":["Bash(curl -u me:hunter2hunter2 x)","Bash(hunter2:*)"]},"hooks":{"`+key+`":[],"Stop":[{"hooks":[{"type":"command","command":"c --password hunter2hunter2"}]}]}}`)
	var all strings.Builder
	say := func(args ...string) string {
		out, errs, _ := p.apply(args...)
		all.WriteString(out + errs)
		return out
	}
	say("--preview")
	say("--preview", "--json")
	out := say()
	shown := 0
	for line := range strings.Lines(out) {
		if f := strings.Fields(line); len(f) > 1 && len(f[0]) == 8 && strings.Contains(line, ": ") {
			say("--show", f[0])
			say("--take", f[0]+"=keep", "--json")
			shown++
		}
	}
	say("--log")
	say("--log", "--json")
	status, _, _ := p.cli(t, "config", "status")
	if all.WriteString(status); strings.Contains(all.String(), "hunter2") || shown < 3 {
		t.Errorf("shown %d:\n%s", shown, all.String())
	}
}

// This program's own hook is the machine's: it is not said, published nor
// taken out, beside another of its event that is.
func TestConfigApplyLeavesItsOwnHook(t *testing.T) {
	p := newProfileAt(t)
	p.declare(`{"language":"es"}`)
	p.does()
	const ours = `{"args":["notices","--hook","--home","C:\\x"],"command":"C:\\P\\Programs\\ruki-station\\ruki-station.exe","timeout":10,"type":"command"}`
	p.write(p.file, `{"language":"es","hooks":{"SessionStart":[{"hooks":[`+ours+`]}]}}`)
	has(t, "alone", p.does(), "They say the same: nothing to do.")
	p.write(p.file, `{"language":"es","hooks":{"SessionStart":[{"hooks":[`+ours+`,{"command":"a.exe","type":"command"}]}]}}`)
	has(t, "beside another", p.does(), "Published from here (1)", "/hooks/SessionStart (every machine)")
	if got := p.layer(); strings.Contains(got, "ruki-station") || !strings.Contains(got, "a.exe") {
		t.Errorf("the layer holds %s", got)
	}
	p.declare(`{"language":"es"}`)
	p.does()
	if got := p.live(); !strings.Contains(got, "ruki-station") || strings.Contains(got, "a.exe") {
		t.Errorf("the file holds %s", got)
	}
}

// Repairs: what no copy has, what goes, and without any copy.
func TestConfigApplyRepairWords(t *testing.T) {
	p := newProfileAt(t)
	p.declare(`{"a":1,"b":2}`)
	p.does()
	p.write(p.file, `{"a":1,"b":2,`+aToken+`}`)
	p.does("--take", field(t, p.does(), `([0-9a-f]{8})  /env/MY_TOKEN`)+"=keep")
	p.write(p.file, `{"a":1,"b":2,`+aToken+`,"more":1}`)
	if _, errs, code := p.apply("--repair"); code != 1 || !strings.Contains(errs, "--force takes it back") {
		t.Errorf("a whole file: %d %s", code, errs)
	}
	p.write(p.file, `{`)
	if _, errs, code := p.apply("--repair"); code != 1 || !strings.Contains(errs, "With --alone it is made from what was last applied") {
		t.Errorf("with no copy: %d %s", code, errs)
	}
	has(t, "--alone", p.does("--repair", "--alone"), "No copy has (1): /env/MY_TOKEN.")
	// With nothing remembered either, it is left.
	state := filepath.Join(p.ruki, "config", "applied", "test", "state.json")
	kept, err := os.ReadFile(state)
	if err != nil || os.Remove(state) != nil {
		t.Fatal(err)
	}
	p.write(p.file, `{`)
	if _, errs, code := p.apply("--repair", "--alone"); code != 1 || !strings.Contains(errs, "there is nothing to make it again from") || p.live() != "{" {
		t.Errorf("with nothing remembered: %d %s", code, errs)
	}
	p.write(state, string(kept))
	p.write(p.file, `{"a":1,"b":2,"more":1}`)
	out := p.does("--repair", "--force")
	has(t, "--force", out, "There now, and not in it (1): /more.", "What was there is in ")
	if got := p.live(); got != `{"a":1,"b":2}` {
		t.Errorf("the file holds %s", got)
	}
	var said struct{ Missing, Dropped []string }
	p.write(p.file, `{"a":1,"b":2,"more":1}`)
	if err := json.Unmarshal([]byte(p.does("--repair", "--force", "--preview", "--json")), &said); err != nil || len(said.Missing) != 0 || !slices.Equal(said.Dropped, []string{"/more"}) {
		t.Errorf("as JSON: %+v, %v", said, err)
	}
}
