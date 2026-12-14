package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/apply"
	"github.com/Danielrp551/ruki-station/internal/station"
)

// hookTimes are how long the hook takes to read, waits for its input, and
// takes to remember what it said, as the program has them.
var hookTimes [3]time.Duration

// quick has the hook take no longer than the program's does, until patient.
func quick(t *testing.T) (patient func()) {
	t.Helper()
	a, b, c := noticesTime, hookWait, saidTime
	noticesTime, hookWait, saidTime = hookTimes[0], hookTimes[1], hookTimes[2]
	patient = func() { noticesTime, hookWait, saidTime = a, b, c }
	t.Cleanup(patient)
	return patient
}

// hook runs notices --hook as a session of the profile whose folder is dir
// does, its input said.
func (p profileAt) hook(dir, input string) (said, context string) {
	p.t.Helper()
	return p.hookOf("1", dir, input)
}

// hookOf is hook in a session of which Claude Code says, by attended, whether
// somebody is there.
func (p profileAt) hookOf(attended, dir, input string) (said, context string) {
	p.t.Helper()
	p.t.Setenv("CLAUDE_CODE_SESSION_ATTENDED", attended)
	p.t.Setenv("CLAUDE_CONFIG_DIR", dir)
	defer p.t.Setenv("CLAUDE_CONFIG_DIR", "")
	// What a settings file's env says is not followed.
	p.t.Setenv("RUKI_STATION_HOME", filepath.Join(p.home, "elsewhere"))
	p.t.Setenv("USERPROFILE", p.home)
	p.t.Setenv("HOME", p.home)
	var out, errs bytes.Buffer
	if code := noticesRun([]string{"notices", "--hook", "--home", p.ruki}[1:], strings.NewReader(input), &out, &errs); code != 0 || errs.Len() > 0 {
		p.t.Errorf("the hook ended with %d: %s", code, errs.String())
	}
	if out.Len() == 0 {
		return "", ""
	}
	var v struct {
		Message string `json:"systemMessage"`
		Hook    struct {
			Context string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal(out.Bytes(), &v); err != nil {
		p.t.Fatalf("%v: %s", err, out.String())
	}
	if strings.Contains(out.String(), "hunter2") || strings.Contains(out.String(), "Bash(") {
		p.t.Errorf("a value is said: %s", out.String())
	}
	return v.Message, v.Hook.Context
}

// hourLater has what a session saw, that nothing ended well, seen an hour ago.
func (p profileAt) hourLater() {
	p.t.Helper()
	seen := filepath.Join(p.ruki, "config", "notices-seen.json")
	data, err := os.ReadFile(seen)
	if err != nil {
		p.t.Fatal(err)
	}
	p.write(seen, regexp.MustCompile(`"Seen":"[^"]*"`).ReplaceAllString(string(data), `"Seen":"`+time.Now().Add(-61*time.Minute).UTC().Format(time.RFC3339)+`"`))
}

// A session of a profile is told what waits there, by how many and why, with
// what another profile has beside; what was published that widens it, once.
func TestNotices(t *testing.T) {
	p := newProfileAt(t)
	test, work := filepath.Dir(p.file), filepath.Join(p.home, ".claude-work")
	p.declare(`{"language":"es"}`)
	p.does()
	const startup = `{"session_id":"x","source":"startup"}`
	// The profile's creation took the approval back.
	if said, _ := p.hook(test, startup); !strings.Contains(said, "until a preview of it is approved (ruki-station config preview)") || strings.Contains(said, "\n") {
		t.Errorf("unapproved: %s", said)
	}
	approveConfig(t, p.machine)
	if said, _ := p.hook(test, startup); said != "" {
		t.Errorf("with nothing waiting: %s", said)
	}
	p.write(p.file, `{"language":"es",`+aToken+`}`)
	before := whole(t, p.home, p.ruki)
	said, context := p.hook(test, startup)
	if want := "a change of this profile waits for a word: 1 that may be a secret"; !strings.Contains(said, want) || !strings.Contains(context, want) {
		t.Errorf("here: %s\n%s", said, context)
	}
	if exe := programSaid(os.Executable()); !strings.Contains(context, "ruki-station may not be on the PATH: it is "+exe+".") || strings.Contains(said, exe) {
		t.Errorf("where the program is: %s", context)
	}
	if said, _ = p.hook(work, startup); !strings.Contains(said, "in other profiles: test (1)") {
		t.Errorf("elsewhere: %s", said)
	}
	if d := changed(before, whole(t, p.home, p.ruki)); len(d) > 0 {
		t.Errorf("it changed %v", d)
	}
	p.does("--take", field(t, p.does(), `([0-9a-f]{8})  /env/MY_TOKEN`)+"=keep")

	// What widens the profile, whoever published it, is said at the next
	// start, and once; a context made shorter is no start.
	p.declare(`{"language":"es","permissions":{"allow":["Bash(rm:*)","Bash(dd:*)"],"deny":["Bash(x)"]}}`)
	for _, source := range []string{"compact", "startup"} {
		if said, _ = p.hook(test, `{"source":"`+source+`"}`); !strings.Contains(said, "what the profile test may do grew since this was last said: 2 allow rules") {
			t.Errorf("at %s: %s", source, said)
		}
	}
	if said, _ = p.hook(test, startup); said != "" {
		t.Errorf("said twice: %s", said)
	}
	p.declare(`{"language":"es","permissions":{"allow":["Bash(rm:*)"]}}`)
	if said, _ = p.hook(test, startup); !strings.Contains(said, ": 1 guards taken away (") {
		t.Errorf("a deny rule gone: %s", said)
	}

	p.does()
	p.write(p.file, `{}`)
	if said, _ = p.hook(test, startup); !strings.Contains(said, "the settings file of the profile test lost most of what it held") {
		t.Errorf("lost: %s", said)
	}
	p.write(p.file, `{`)
	if said, _ = p.hook(test, startup); !strings.Contains(said, "the settings file of the profile test does not read") {
		t.Errorf("damaged: %s", said)
	}
	// A person reads the same.
	t.Setenv("CLAUDE_CONFIG_DIR", test)
	out, errs, code := p.cli(t, "notices")
	if code != 0 || errs != "" || !strings.Contains(out, "Ruki Station: the settings file of the profile test does not read") {
		t.Errorf("notices: %d %s\n%s", code, errs, out)
	}
	if _, _, code := p.cli(t, "notices", "x"); code != 2 {
		t.Errorf("notices x: %d", code)
	}
}

// Conflicts, and a group that has not synchronized for days, are said with
// why, when that is known.
func TestNoticesOfTheGroups(t *testing.T) {
	p := newProfileAt(t)
	approveConfig(t, p.machine)
	p.write(filepath.Join(p.root, "shared", "settings.json"), `{"$ruki":{"conflicts":{"/language":{"generation":0,"values":[{"value":"de"},{"value":"it"}]},"/env/sk-ant-api03-hunter2hunter2":{"generation":0,"values":[{"value":"1"},{"value":"2"}]}}}}`)
	said, _ := p.hook(filepath.Join(p.home, ".claude"), "")
	if !strings.Contains(said, "2 settings are in conflict between the machines") || !strings.Contains(said, "shared: language") || !strings.Contains(said, "shared: a setting") {
		t.Errorf("conflicts: %s", said)
	}
	p.write(filepath.Join(p.root, "shared", "settings.json"), `{}`)
	old, now := time.Now().Add(-75*time.Hour).UTC().Format(time.RFC3339), time.Now().UTC().Format(time.RFC3339)
	p.write(filepath.Join(p.ruki, "config", "state", "cycle-last"), `{"Began":"`+now+`","Ended":"`+now+`","Outcome":"failed","Error":"C:\\secret\\path hunter2","Cause":"clock","Good":"`+old+`"}`)
	seen := filepath.Join(p.ruki, "config", "notices-seen.json")
	// This machine may have been off, and its first cycle have found no
	// network: it is said once a session saw the same an hour before.
	for range 2 {
		if said, _ = p.hook(filepath.Join(p.home, ".claude"), ""); said != "" {
			t.Errorf("as the machine comes back: %s", said)
		}
	}
	p.hourLater()
	if said, _ = p.hook(filepath.Join(p.home, ".claude"), ""); !strings.Contains(said, "config has not synchronized well for 3 days: the remote refuses this machine's clock, which is off (ruki-station config status)") {
		t.Errorf("stale: %s", said)
	}
	// One that never was good is stale since it fails.
	p.write(filepath.Join(p.ruki, "config", "state", "cycle-last"), `{"Began":"`+now+`","Ended":"`+now+`","Outcome":"failed","Error":"x","Since":"`+old+`"}`)
	if said, _ = p.hook(filepath.Join(p.home, ".claude"), ""); !strings.Contains(said, "config has not synchronized well for 3 days (") {
		t.Errorf("never good: %s", said)
	}
	// A good one this machine's clock has ahead says nothing: they fail since.
	_ = os.Remove(seen)
	p.write(filepath.Join(p.ruki, "config", "state", "cycle-last"), `{"Began":"`+now+`","Ended":"`+now+`","Outcome":"failed","Error":"x","Good":"`+time.Now().Add(9000*time.Hour).UTC().Format(time.RFC3339)+`","Since":"`+old+`"}`)
	p.hook(filepath.Join(p.home, ".claude"), "")
	p.hourLater()
	if said, _ = p.hook(filepath.Join(p.home, ".claude"), ""); !strings.Contains(said, "config has not synchronized well for 3 days (") {
		t.Errorf("good by a clock that was ahead: %s", said)
	}
	// With none since, good or not, it is that nothing ran.
	if err := os.MkdirAll(filepath.Join(p.ruki, "sync", "state"), 0o700); err != nil {
		t.Fatal(err)
	}
	p.write(filepath.Join(p.ruki, "sync", "state", "cycle-last"), `{"Began":"`+old+`","Ended":"`+old+`","Outcome":"done"}`)
	for _, outcome := range []string{"done", "failed"} {
		p.write(filepath.Join(p.ruki, "config", "state", "cycle-last"), `{"Began":"`+old+`","Ended":"`+old+`","Outcome":"`+outcome+`","Good":"`+old+`"}`)
		_ = os.Remove(seen)
		for range 2 {
			if said, _ = p.hook(filepath.Join(p.home, ".claude"), ""); said != "" {
				t.Errorf("as the machine comes back, %s: %s", outcome, said)
			}
		}
		p.hourLater()
		if said, _ = p.hook(filepath.Join(p.home, ".claude"), ""); !strings.Contains(said, "config has not synchronized well for 3 days: no cycle of it ended here since (ruki-station config status)") || !strings.Contains(said, "memory has not synchronized well for 3 days: no cycle of it ended here since") {
			t.Errorf("an hour later, %s: %s", outcome, said)
		}
	}
	// One that ran since starts it over.
	p.write(filepath.Join(p.ruki, "config", "state", "cycle-last"), `{"Began":"`+now+`","Ended":"`+now+`","Outcome":"done","Good":"`+now+`"}`)
	if said, _ = p.hook(filepath.Join(p.home, ".claude"), ""); strings.Contains(said, "config has") {
		t.Errorf("once it ran: %s", said)
	}
	if data, _ := os.ReadFile(seen); strings.Contains(string(data), "config") {
		t.Errorf("what was seen of it is kept: %s", data)
	}
	p.write(filepath.Join(p.ruki, "config", "state", "cycle-last"), `{`)
	if said, _ = p.hook(filepath.Join(p.home, ".claude"), ""); !strings.Contains(said, "could not read all of its state in time: the last cycles") || !strings.Contains(said, "memory has not synchronized well for 3 days") {
		t.Errorf("a record that does not read: %s", said)
	}
	if data, err := os.ReadFile(filepath.Join(p.ruki, "config", "notices.log")); err != nil || !strings.Contains(string(data), "not read: [the last cycles]") {
		t.Errorf("the log: %s, %v", data, err)
	}
}

// A machine with memory alone, in no config group, is told of it the same.
func TestNoticesOfMemoryAlone(t *testing.T) {
	m := newMachine(t)
	p := profileAt{machine: m, t: t}
	for _, args := range [][]string{{"init", "--remote", t.TempDir()}, {"sync"}} {
		if _, errs, code := m.cli(t, args...); code != 0 {
			t.Fatalf("%v: %d %s", args, code, errs)
		}
	}
	old := time.Now().Add(-75 * time.Hour).UTC().Format(time.RFC3339)
	p.write(filepath.Join(m.ruki, "sync", "state", "cycle-last"), `{"Began":"`+old+`","Ended":"`+old+`","Outcome":"done","Good":"`+old+`"}`)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	if out, _, _ := m.cli(t, "notices"); strings.Contains(out, "memory has") {
		t.Errorf("at first: %s", out)
	}
	p.hourLater()
	if out, _, _ := m.cli(t, "notices"); !strings.Contains(out, "memory has not synchronized well for 3 days: no cycle of it ended here since") {
		t.Errorf("an hour later: %s", out)
	}
}

// A profile the scheduled cycle is over, and has not brought together for a
// day while its own cycles went well, is said; not as the machine comes back.
func TestNoticesOfTheLoop(t *testing.T) {
	p := newProfileAt(t)
	p.declare(`{"language":"es"}`)
	p.does()
	approveConfig(t, p.machine)
	if _, errs, code := p.cli(t, "config", "apply", "--enable", "test"); code != 0 {
		t.Fatalf("--enable: %d %s", code, errs)
	}
	state := filepath.Join(p.ruki, "config", "applied", "test", "state.json")
	data, err := os.ReadFile(state)
	if err != nil {
		t.Fatal(err)
	}
	p.hook(filepath.Join(p.home, ".claude-work"), "")
	if _, err := os.Stat(filepath.Join(p.ruki, "config", "notices-seen.json")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("applied just now, it is watched: %v", err)
	}
	p.write(state, regexp.MustCompile(`"applied":"[^"]*"`).ReplaceAllString(string(data), `"applied":"`+time.Now().Add(-30*time.Hour).UTC().Format(time.RFC3339)+`"`))
	const stopped = "the scheduled cycle has not brought together the settings of the profile test for a day or more (ruki-station config apply --profile test --preview)"
	work := filepath.Join(p.home, ".claude-work")
	if said, _ := p.hook(work, ""); strings.Contains(said, stopped) {
		t.Errorf("at first: %s", said)
	}
	p.hourLater()
	if said, _ := p.hook(work, ""); !strings.Contains(said, stopped) {
		t.Errorf("an hour later: %s", said)
	}
	if _, errs, code := p.cli(t, "config", "apply", "--disable", "test"); code != 0 {
		t.Fatalf("--disable: %d %s", code, errs)
	}
	if said, _ := p.hook(work, ""); strings.Contains(said, stopped) {
		t.Errorf("one not in the loop: %s", said)
	}
}

// never is an input that never ends, as of a session that says nothing.
type never struct{}

func (never) Read([]byte) (int, error) { select {} }

// Whatever is wrong, the hook ends well, soon, and silent: with no state at
// all, an input that never comes, flags of another release, a home that is
// none.
func TestTheHookIsNeverInTheWay(t *testing.T) {
	m := newMachine(t)
	t.Setenv("USERPROFILE", m.home)
	t.Setenv("HOME", m.home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	quick(t)
	if all := noticesTime + hookWait + saidTime; all > 2*time.Second {
		t.Errorf("it may take %s", all)
	}
	for name, tc := range map[string]struct {
		args []string
		in   io.Reader
	}{
		"never set up":    {[]string{"--hook", "--home", m.ruki}, strings.NewReader(`{"source":"startup"}`)},
		"no input":        {[]string{"--hook", "--home", m.ruki}, never{}},
		"an input of not": {[]string{"--hook", "--home", m.ruki}, strings.NewReader("\x00{")},
		"another flag":    {[]string{"--hook", "--later", "x", "--home", m.ruki}, strings.NewReader("")},
		"no home":         {[]string{"--hook"}, strings.NewReader("")},
		"a relative one":  {[]string{"--hook", "--home", "x"}, strings.NewReader("")},
	} {
		var out, errs bytes.Buffer
		at := time.Now()
		if code := noticesRun(tc.args, tc.in, &out, &errs); code != 0 || out.Len()+errs.Len() > 0 {
			t.Errorf("%s: %d %s%s", name, code, out.String(), errs.String())
		}
		if took := time.Since(at); took > noticesTime+hookWait+saidTime+time.Second {
			t.Errorf("%s took %s", name, took)
		}
	}
	if entries, err := os.ReadDir(filepath.Dir(m.ruki)); err != nil || len(entries) > 0 {
		t.Errorf("it made %v, %v", entries, err)
	}
}

// What was said is remembered in its time, or left: a session does not wait.
func TestWhereTheProgramIsSaidToBe(t *testing.T) {
	t.Parallel()
	for path, want := range map[string]string{filepath.Join("P", "ruki-station.exe"): "P/ruki-station.exe", filepath.Join("a b", "x"): `"a b/x"`} {
		if got := programSaid(path, nil); got != want {
			t.Errorf("%s: %s", path, got)
		}
	}
	if got := programSaid("x", errors.New("none")); got != "" {
		t.Error(got)
	}
}

func TestWithin(t *testing.T) {
	t.Parallel()
	stop := make(chan struct{})
	defer close(stop)
	at := time.Now()
	if err := within(50*time.Millisecond, func() error { <-stop; return os.ErrClosed }); err != nil || time.Since(at) > 4*time.Second {
		t.Errorf("one that does not end: %v, in %s", err, time.Since(at))
	}
	if err := within(time.Minute, func() error { return os.ErrClosed }); !errors.Is(err, os.ErrClosed) {
		t.Errorf("one that fails: %v", err)
	}
}

// installed makes a release of this program as if it were installed for the
// tests' user.
func installed(t *testing.T, base string) string {
	t.Helper()
	program := filepath.Join(base, "Programs", "ruki-station", "ruki-station.exe")
	if err := os.MkdirAll(filepath.Dir(program), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(program, []byte("MZ"), 0o700); err != nil {
		t.Fatal(err)
	}
	was := station.Installed
	station.Installed = func() string { return base }
	t.Cleanup(func() { station.Installed = was })
	return program
}

// The entry is put in a profile config apply is run over, with nothing said
// of it as a change; put back when it goes, so many times a day; and taken
// out once the notices are off.
func TestTheEntryIsApplied(t *testing.T) {
	p := newProfileAt(t)
	p.declare(`{"language":"es"}`)
	p.does()
	if strings.Contains(p.live(), "notices") {
		t.Errorf("with no release installed: %s", p.live())
	}
	installed(t, t.TempDir())
	has(t, "the preview", p.does("--preview"), "(ruki-station notices): would be put in the file.")
	if strings.Contains(p.live(), "notices") {
		t.Error("the preview put it")
	}
	out := p.does()
	has(t, "an apply", out, "(ruki-station notices): put in the file.")
	if strings.Contains(out, "Written") || strings.Contains(out, "Published") {
		t.Errorf("said as a change:\n%s", out)
	}
	const start = `"hooks":{"SessionStart":[{"hooks":[{"args":["notices","--hook","--home",`
	if got := p.live(); !strings.Contains(got, start) || !strings.HasPrefix(got, `{"language":"es",`) {
		t.Errorf("the file holds %s", got)
	}
	has(t, "again", p.does(), "They say the same: nothing to do.")
	test := filepath.Dir(p.file)
	approveConfig(t, p.machine)
	for i := range 4 {
		p.write(p.file, `{"language":"es"}`)
		if said, _ := p.hook(test, ""); !strings.Contains(said, "the profile test says nothing of this any more") {
			t.Errorf("gone: %s", said)
		}
		out = p.does()
		if want := map[bool]string{true: ": put in the file.", false: ": not put back any more today"}[i < 3]; !strings.Contains(out, want) {
			t.Errorf("gone %d times:\n%s", i+1, out)
		}
	}
	if strings.Contains(p.layer(), "hooks") {
		t.Errorf("it is declared: %s", p.layer())
	}
	// Off, for every machine; and nothing is said in its sessions.
	p.write(p.file, `{"language":"es",`+aToken+`}`)
	if out, errs, code := p.cli(t, "notices", "--off", "--profile", "test"); code != 0 || !strings.Contains(out, "are off, for every machine") {
		t.Errorf("--off: %d %s%s", code, errs, out)
	}
	if said, _ := p.hook(test, ""); said != "" {
		t.Errorf("off, it says: %s", said)
	}
	if _, errs, code := p.cli(t, "notices", "--install", "--profile", "test"); code != 1 || !strings.Contains(errs, "are off, on every machine") {
		t.Errorf("--install while off: %d %s", code, errs)
	}
	p.write(p.file, `{"language":"es",`+start+`"C:\\x"],"command":"C:\\P\\Programs\\ruki-station\\ruki-station.exe","type":"command"}]}]}}`)
	has(t, "an apply while off", p.does(), "(ruki-station notices): taken out of the file.")
	if got := p.live(); got != `{"language":"es"}` {
		t.Errorf("the file holds %s", got)
	}
	if _, errs, code := p.cli(t, "notices", "--on", "--profile", "test"); code != 0 {
		t.Errorf("--on: %d %s", code, errs)
	}
	if data, err := os.ReadFile(filepath.Join(p.root, "profiles", "test", "profile.json")); err != nil || strings.Contains(string(data), "notices") {
		t.Errorf("on again, it is declared as %s, %v", data, err)
	}
}

// --install writes the entry in a real profile, and nothing else: every other
// byte is as it was, and all of it once it is taken out; what is not whole,
// or still, is refused, with the file as it was.
func TestNoticesInstall(t *testing.T) {
	p := newProfileAt(t)
	work := filepath.Join(p.home, ".claude-work", "settings.json")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) (string, string, int) {
		return p.cli(t, append([]string{"notices"}, args...)...)
	}
	const text = "{\r\n  \"language\": \"es\",\r\n  \"hooks\": { \"Stop\": [] },\r\n  \"n\": 1.50\r\n}\r\n"
	p.write(work, text)
	if _, errs, code := run("--install", "--profile", "work", "--claude", exe); code != 1 || !strings.Contains(errs, "no release of this program is installed here") {
		t.Errorf("with none installed: %d %s", code, errs)
	}
	program := installed(t, t.TempDir())
	before := whole(t, p.home, p.ruki)
	out, errs, code := run("--install", "--profile", "work", "--preview", "--claude", exe)
	if code != 0 || !strings.Contains(out, "would be put in the file") || !strings.Contains(out, `"args":["notices","--hook","--home",`) {
		t.Errorf("--preview: %d %s%s", code, errs, out)
	}
	if d := changed(before, whole(t, p.home, p.ruki)); len(d) > 1 || len(d) == 1 && !strings.HasSuffix(d[0], "doctor.json") {
		t.Errorf("--preview changed %v", d)
	}
	out, errs, code = run("--install", "--profile", "work", "--claude", exe)
	if code != 0 || !strings.Contains(out, "the entry is put in the file") || !strings.Contains(out, "What the file held is in ") {
		t.Errorf("--install: %d %s%s", code, errs, out)
	}
	data, err := os.ReadFile(work)
	if err != nil || !strings.Contains(string(data), strings.ReplaceAll(program, `\`, `\\`)) || !strings.Contains(string(data), `"n": 1.50`) || strings.Count(string(data), "\r\n") != strings.Count(string(data), "\n") {
		t.Errorf("the file holds\n%s\n%v", data, err)
	}
	// It is no apply: the profile is met as before.
	if _, errs, code := p.of("work", "--preview"); code != 1 || !strings.Contains(errs, "--meet") {
		t.Errorf("config apply after it: %d %s", code, errs)
	}
	still := func() { at := time.Now().Add(-time.Hour); _ = os.Chtimes(work, at, at) }
	still()
	if out, _, _ := run("--install", "--profile", "work", "--claude", exe); !strings.Contains(out, "there already, as it should be") {
		t.Errorf("again: %s", out)
	}
	still()
	if out, errs, code := run("--uninstall", "--all"); code != 0 || !strings.Contains(out, "taken out of the file") {
		t.Errorf("--uninstall: %d %s%s", code, errs, out)
	}
	if data, _ := os.ReadFile(work); string(data) != text {
		t.Errorf("taken out, the file holds\n%q\nwas\n%q", data, text)
	}
	if out, _, code := run("--uninstall", "--all"); code != 0 || !strings.Contains(out, "No profile here has the entry.") {
		t.Errorf("with none left: %d %s", code, out)
	}
	// What it refuses, and leaves.
	p.write(filepath.Join(p.root, "profiles", "work", "settings.json"), `{"a":1,"b":2,"c":3,"d":4,"e":5}`)
	for name, tc := range map[string]struct{ text, want string }{
		"damaged":       {`{"a":1,`, "damaged"},
		"a comment":     {"{\n// x\n\"a\":1}", "damaged"},
		"next to empty": {`{"a":1}`, "holds next to nothing"},
		"watched":       {`{"a":1,"b":2,"c":3,"hooks":{"ConfigChange":[{"hooks":[]}]}}`, "ConfigChange"},
	} {
		p.write(work, tc.text)
		out, errs, code := run("--install", "--profile", "work", "--claude", exe)
		if data, _ := os.ReadFile(work); code != 1 || !strings.Contains(errs, tc.want) || string(data) != tc.text {
			t.Errorf("%s: %d %s%s\n%s", name, code, errs, out, data)
		}
	}
	// What Claude Code says of the file already is said, and is no fault of the
	// entry's: a profile may have lived with it for months.
	p.write(work, `{"a":1,"b":2,"c":3,"cleanupPeriodDays":"x"}`)
	for _, way := range [][]string{{"--preview"}, nil} {
		out, errs, code := run(append([]string{"--install", "--profile", "work", "--claude", exe}, way...)...)
		if code != 0 || !strings.Contains(out, "in 1 lines that are not about the entry") || strings.Contains(out, "was not asked") {
			t.Errorf("one it complains of, %v: %d %s%s", way, code, errs, out)
		}
		if want := map[bool]string{true: ": the entry would be put in the file.", false: ": the entry is put in the file."}[way != nil]; !strings.Contains(out, want) {
			t.Errorf("%v says: %s", way, out)
		}
	}
	for _, args := range [][]string{{"--install"}, {"--install", "--uninstall", "--profile", "work"}, {"--install", "--all"}, {"--off", "--profile", "work", "--preview"},
		{"--uninstall", "--all", "--profile", "work"}, {"--profile", "work"}, {"--on"},
		{"--uninstall", "--profile", "work", "--claude", "x"}} {
		if _, errs, code := run(args...); code != 2 || !strings.Contains(errs, "usage: ruki-station notices") {
			t.Errorf("%v: %d %s", args, code, errs)
		}
	}
	for _, way := range []string{"--install", "--uninstall"} {
		if _, errs, code := run(way, "--profile", "codex"); code != 1 || !strings.Contains(errs, "no Claude Code profile") {
			t.Errorf("codex, %s: %d %s", way, code, errs)
		}
	}
	// One that declares little and holds nothing lost it all; one that turns
	// its hooks off is told so; a script is no Claude Code.
	p.write(filepath.Join(p.root, "profiles", "work", "settings.json"), `{"a":1}`)
	p.write(work, `{}`)
	if _, errs, code := run("--install", "--profile", "work", "--claude", exe); code != 1 || !strings.Contains(errs, "holds next to nothing") {
		t.Errorf("an emptied one: %d %s", code, errs)
	}
	p.write(work, `{"a":1,"disableAllHooks":true}`)
	script := filepath.Join(p.home, "claude.cmd")
	p.write(script, "@node cli.js %*")
	if _, errs, code := run("--install", "--profile", "work", "--claude", script); code != 1 || !strings.Contains(errs, "is a script") {
		t.Errorf("a script: %d %s", code, errs)
	}
	if out, errs, code := run("--install", "--profile", "work", "--claude", exe); code != 0 || !strings.Contains(out, "turns every hook off") {
		t.Errorf("with its hooks off: %d %s%s", code, errs, out)
	}
}

// What an install says of the file and of Claude Code beside what it did.
func TestWhatAnInstallSays(t *testing.T) {
	t.Parallel()
	entry := "{}"
	r := apply.Run{ID: "x", File: filepath.Join(t.TempDir(), "settings.json"), Entry: &entry}
	for name, tc := range map[string]struct {
		out       apply.Result
		preview   bool
		has, lack string
	}{
		"put":         {apply.Result{Entry: apply.EntryPut}, false, ": the entry is put in the file.", "Claude Code"},
		"previewed":   {apply.Result{Entry: apply.EntryPut}, true, ": the entry would be put in the file.", "Claude Code"},
		"there":       {apply.Result{}, false, ": the entry is there already, as it should be.", "One more hook"},
		"complained":  {apply.Result{Entry: apply.EntryPut, Already: 9}, false, "wrong in this file already, in 9 lines that are not about the entry", "was not asked"},
		"not shown":   {apply.Result{Entry: apply.EntryPut, EntryUnseen: true}, false, "Claude Code was not asked about it", "already"},
		"kept a copy": {apply.Result{Entry: apply.EntryTaken, Copy: "c.json"}, false, "is taken out of the file.\n  What the file held is in c.json.", "One more hook"},
	} {
		var b strings.Builder
		sayInstalled(&b, r, tc.out, tc.preview)
		if said := b.String(); !strings.Contains(said, tc.has) || strings.Contains(said, tc.lack) {
			t.Errorf("%s: %s", name, said)
		}
	}
}

// Every entry there is is taken out, by what the files say: one a session put
// back, one of a profile no longer declared, and with no config group at all.
func TestUninstallAll(t *testing.T) {
	p := newProfileAt(t)
	work := filepath.Join(p.home, ".claude-work", "settings.json")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	installed(t, t.TempDir())
	run := func(args ...string) (string, string, int) {
		return p.cli(t, append([]string{"notices"}, args...)...)
	}
	still := func(path string) { at := time.Now().Add(-time.Hour); _ = os.Chtimes(path, at, at) }
	install := func() string {
		t.Helper()
		p.write(work, `{"language":"es","hooks":{ }}`)
		if out, errs, code := run("--install", "--profile", "work", "--claude", exe); code != 0 {
			t.Fatalf("--install: %d %s%s", code, errs, out)
		}
		data, err := os.ReadFile(work)
		if err != nil {
			t.Fatal(err)
		}
		still(work)
		return string(data)
	}
	gone := func(what string) {
		t.Helper()
		still(work)
		if out, errs, code := run("--uninstall", "--all"); code != 0 || !strings.Contains(out, "taken out of the file") {
			t.Errorf("%s: %d %s%s", what, code, errs, out)
		}
		if data, _ := os.ReadFile(work); strings.Contains(string(data), "notices") {
			t.Errorf("%s: the file holds %s", what, data)
		}
	}
	with := install()
	if out, errs, code := run("--uninstall", "--all", "--preview"); code != 0 || !strings.Contains(out, "would be taken out of the file") {
		t.Errorf("--preview: %d %s%s", code, errs, out)
	}
	if data, _ := os.ReadFile(work); string(data) != with {
		t.Errorf("a preview wrote %s", data)
	}
	gone("once")
	if data, _ := os.ReadFile(work); string(data) != `{"language":"es","hooks":{ }}` {
		t.Errorf("it is not the file it was: %s", data)
	}
	p.write(work, with) // a session had that copy
	gone("put back by a session")
	// Asked for again where it is already, it is looked after from then on.
	p.write(work, with)
	still(work)
	if out, errs, code := run("--install", "--profile", "work", "--claude", exe); code != 0 || !strings.Contains(out, "there already") {
		t.Errorf("there already: %d %s%s", code, errs, out)
	}
	p.write(work, `{"language":"es"}`)
	if said, _ := p.hook(filepath.Join(p.home, ".claude"), ""); !strings.Contains(said, "the profile work says nothing of this any more") {
		t.Errorf("gone after that: %s", said)
	}

	install()
	found, err := filepath.Glob(filepath.Join(p.root, "machines", "*", "profiles.json"))
	if err != nil || len(found) != 1 {
		t.Fatalf("%v, %v", found, err)
	}
	was, err := os.ReadFile(found[0])
	if err != nil {
		t.Fatal(err)
	}
	p.write(found[0], strings.Replace(string(was), `"work"`, `"other"`, 1))
	gone("of a profile no longer enabled")
	p.write(found[0], string(was))

	install()
	if err := os.Remove(work); err != nil {
		t.Fatal(err)
	}
	if out, errs, code := run("--uninstall", "--all"); code != 0 || !strings.Contains(out, "No profile here has the entry.") {
		t.Errorf("with the file gone: %d %s%s", code, errs, out)
	}
	install()
	if _, errs, code := p.cli(t, "config", "leave", "--offline"); code != 0 {
		t.Fatalf("leave: %d %s", code, errs)
	}
	gone("with no config group")
	if _, errs, code := p.cli(t, "config", "init", "--remote", t.TempDir()); code != 0 {
		t.Errorf("a group made after it: %d %s", code, errs)
	}
	// One that does not read is said when it may have it, and is no reason to
	// leave the others.
	p.write(filepath.Join(p.home, ".claude", "settings.json"), `{`)
	if out, errs, code := run("--uninstall", "--all"); code != 0 || !strings.Contains(out, "No profile here has the entry.") {
		t.Errorf("one that cannot have it: %d %s%s", code, errs, out)
	}
	p.write(filepath.Join(p.home, ".claude", "settings.json"), with[:len(with)-1])
	p.write(work, with)
	still(work)
	if out, errs, code := run("--uninstall", "--all"); code != 1 || !strings.Contains(errs, "cannot be told") || !strings.Contains(out, "taken out of the file") {
		t.Errorf("beside one that does not read: %d %s%s", code, errs, out)
	}
}

// Off, a profile config apply is not over loses the entry at once; its
// sessions are told nothing, and that spends nothing of the others'; a person
// who asks is answered.
func TestNoticesOff(t *testing.T) {
	p := newProfileAt(t)
	work, test := filepath.Join(p.home, ".claude-work", "settings.json"), filepath.Dir(p.file)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	p.declare(`{"language":"es"}`)
	p.does()
	installed(t, t.TempDir())
	p.does()
	approveConfig(t, p.machine)
	const startup = `{"source":"startup"}`
	p.hook(test, startup) // from now on what widens is new
	p.write(work, `{"language":"es"}`)
	if _, errs, code := p.cli(t, "notices", "--install", "--profile", "work", "--claude", exe); code != 0 {
		t.Fatalf("--install: %d %s", code, errs)
	}
	at := time.Now().Add(-time.Hour)
	if err := os.Chtimes(work, at, at); err != nil {
		t.Fatal(err)
	}
	out, errs, code := p.cli(t, "notices", "--off", "--profile", "work")
	if data, _ := os.ReadFile(work); code != 0 || !strings.Contains(out, "taken out of the file") || strings.Contains(out, "config apply") || string(data) != `{"language":"es"}` {
		t.Errorf("--off: %d %s%s\n%s", code, errs, out, data)
	}
	out, _, _ = p.cli(t, "notices", "--on", "--profile", "work")
	has(t, "--on", out, "ruki-station notices --install --profile work")
	if err := os.Chtimes(work, at, at); err != nil {
		t.Fatal(err)
	}
	if _, errs, code = p.cli(t, "notices", "--off", "--profile", "work"); code != 0 {
		t.Errorf("--off again: %d %s", code, errs)
	}
	approve := func() { approveConfig(t, p.machine) }
	approve()
	p.declare(`{"language":"es","permissions":{"allow":["Bash(rm:*)"]}}`)
	if said, _ := p.hook(filepath.Dir(work), startup); said != "" {
		t.Errorf("off, it says: %s", said)
	}
	if said, _ := p.hook(test, startup); !strings.Contains(said, "grew since this was last said: 1 allow rules") {
		t.Errorf("the other's: %s", said)
	}
	p.does()
	p.write(p.file, `{`)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Dir(work))
	if out, _, _ := p.cli(t, "notices"); !strings.Contains(out, "the settings file of the profile test does not read") {
		t.Errorf("asked by a person in it: %s", out)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	// Applied, and off with the entry lost already: nobody is told it is gone.
	p.write(p.file, `{"language":"es","permissions":{"allow":["Bash(rm:*)"]}}`)
	if out, _, _ := p.cli(t, "notices", "--off", "--profile", "test"); !strings.Contains(out, "follows with ruki-station config apply --profile test") {
		t.Errorf("--off of one applied: %s", out)
	}
	quiet := func(when string) {
		t.Helper()
		approve()
		if said, _ := p.hook(filepath.Join(p.home, ".claude"), startup); strings.Contains(said, "says nothing of this any more") {
			t.Errorf("%s: %s", when, said)
		}
	}
	quiet("of one that is off")
	p.does()
	quiet("once it was applied so")
	// On again, it has not lost what no run has put there yet.
	if _, errs, code := p.cli(t, "notices", "--on", "--profile", "test"); code != 0 {
		t.Errorf("--on: %d %s", code, errs)
	}
	quiet("of one just turned on")
	// One not enabled here any more is nobody's to hear of.
	found, err := filepath.Glob(filepath.Join(p.root, "machines", "*", "profiles.json"))
	if err != nil || len(found) != 1 {
		t.Fatalf("%v, %v", found, err)
	}
	was, err := os.ReadFile(found[0])
	if err != nil {
		t.Fatal(err)
	}
	p.write(found[0], strings.Replace(string(was), `"test"`, `"other"`, 1))
	if said, _ := p.hook(filepath.Join(p.home, ".claude"), startup); strings.Contains(said, "cannot be applied") {
		t.Errorf("of one not enabled: %s", said)
	}
}

// What widened is said once, and never spent unsaid: not by a session that
// could not read it, nor one whose output nobody took, nor by a record that
// does not read; and it is what it is said to be.
func TestWhatWidenedIsNeverLost(t *testing.T) {
	p := newProfileAt(t)
	test := filepath.Dir(p.file)
	const startup = `{"source":"startup"}`
	p.declare(`{"language":"es","env":{"ANTHROPIC_BASE_URL":"https://a"},"permissions":{"deny":["Bash(x)"],"disableBypassPermissionsMode":"disable"}}`)
	p.does()
	approveConfig(t, p.machine)
	if said, _ := p.hook(test, startup); said != "" {
		t.Errorf("what it had from the start is not new: %s", said)
	}
	grew := func(what, want string) {
		t.Helper()
		said, _ := p.hook(test, startup)
		if want == "" && strings.Contains(said, "grew") || want != "" && !strings.Contains(said, "grew since this was last said: "+want+" (ruki-station config versions profiles/test/settings.json)") {
			t.Errorf("%s: %s", what, said)
		}
	}
	grew("with nothing new", "")
	const guarded = `"permissions":{"allow":["Bash(a)"],"deny":["Bash(x)"],"disableBypassPermissionsMode":"disable"}`
	p.declare(`{"language":"es","env":{"ANTHROPIC_BASE_URL":"https://a"},` + guarded + `,`)
	if said, _ := p.hook(test, startup); !strings.Contains(said, "the settings of the profile test cannot be applied") {
		t.Errorf("a layer that does not read: %s", said)
	}
	p.declare(`{"language":"es","env":{"ANTHROPIC_BASE_URL":"https://a"},` + guarded + `}`)
	// Nobody took what it printed.
	t.Setenv("CLAUDE_CONFIG_DIR", test)
	if code := noticesRun([]string{"--hook", "--home", p.ruki}, strings.NewReader(startup), deaf{}, &bytes.Buffer{}); code != 0 {
		t.Errorf("with nobody to hear it: %d", code)
	}
	grew("once it reads", "1 allow rules")
	grew("again", "")
	p.declare(`{"language":"es","env":{"ANTHROPIC_BASE_URL":"https://b"},` + guarded + `}`)
	grew("a variable changed", "1 variables")
	p.declare(`{"language":"es",` + guarded + `}`)
	grew("a variable taken away", "")
	p.declare(`{"language":"es","$ruki":{"conflicts":{"/permissions/disableBypassPermissionsMode":{"generation":0,"values":[{"value":"disable"},{"absent":true}]}}},"permissions":{"allow":["Bash(a)"],"deny":["Bash(x)"]}}`)
	grew("a guard in conflict", "")
	p.declare(`{"language":"es","permissions":{"allow":["Bash(a)"],"deny":["Bash(x)"]}}`)
	grew("a guard gone", "1 guards taken away")
	p.declare(`{"language":"es",` + guarded + `}`)
	grew("a guard put", "")
	for _, text := range []string{"\x00\x00", "{", "null"} {
		p.write(filepath.Join(p.ruki, "config", "notices-said.json"), text)
		if said, _ := p.hook(test, startup); !strings.Contains(said, "what grew since is not known") {
			t.Errorf("with a record of %q: %s", text, said)
		}
		grew("then", "")
	}
}

// What is said once waits for its turn when there is too much to say.
func TestWhatWidenedIsNotSpentUnsaid(t *testing.T) {
	p := newProfileAt(t)
	test := filepath.Dir(p.file)
	const startup = `{"source":"startup"}`
	p.declare(`{"language":"es"}`)
	p.does()
	approveConfig(t, p.machine)
	p.hook(test, startup)
	old, now := time.Now().Add(-75*time.Hour).UTC().Format(time.RFC3339), time.Now().UTC().Format(time.RFC3339)
	var files []string
	for _, g := range []string{"sync", "workspace", "config"} {
		f := filepath.Join(p.ruki, g, "state", "cycle-last")
		if err := os.MkdirAll(filepath.Dir(f), 0o700); err != nil {
			t.Fatal(err)
		}
		p.write(f, `{"Began":"`+now+`","Ended":"`+now+`","Outcome":"failed","Error":"x","Good":"`+old+`"}`)
		files = append(files, f)
	}
	shared := filepath.Join(p.root, "shared", "settings.json")
	p.write(shared, `{"$ruki":{"conflicts":{"/model":{"generation":0,"values":[{"value":"de"},{"value":"it"}]}}}}`)
	p.write(p.file, `{"language":"es",`+aToken+`}`)
	mark := filepath.Join(p.ruki, "config", "applied", "work", "entry")
	if err := os.MkdirAll(filepath.Dir(mark), 0o700); err != nil {
		t.Fatal(err)
	}
	p.write(mark, "{}")
	p.write(filepath.Join(p.home, ".claude-work", "settings.json"), `{}`)
	p.hook(test, "")
	p.hourLater()
	p.declare(`{"language":"es","permissions":{"allow":["Bash(a)"]}}`)
	if said, _ := p.hook(test, startup); strings.Contains(said, "grew") || !strings.Contains(said, "things more") {
		t.Fatalf("there was room for all of it: %s", said)
	}
	for _, f := range append(files, mark) {
		if err := os.Remove(f); err != nil {
			t.Fatal(err)
		}
	}
	p.write(shared, `{}`)
	if said, _ := p.hook(test, startup); !strings.Contains(said, "grew since this was last said: 1 allow rules") {
		t.Errorf("once there is room: %s", said)
	}
}

// deaf is an output nobody takes.
type deaf struct{}

func (deaf) Write([]byte) (int, error) { return 0, os.ErrClosed }
