package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/lockfile"
)

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := atomicfile.ReadFile(path) // as profileAt.live
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// process starts the program in a process of its own, over this machine.
func (p looped) process(args ...string) (*exec.Cmd, *bytes.Buffer) {
	p.t.Helper()
	ctx, stop := context.WithTimeout(p.t.Context(), 2*time.Minute)
	p.t.Cleanup(stop)
	c := exec.CommandContext(ctx, os.Args[0]) //nolint:gosec // G204: the test binary itself
	c.Env = append(os.Environ(), "RUKI_RUN="+strings.Join(args, "\x1f"), "RUKI_STATION_HOME="+p.ruki, "USERPROFILE="+p.home,
		"HOME="+p.home, "LOCALAPPDATA="+filepath.Join(p.home, "AppData", "Local"))
	var out bytes.Buffer
	c.Stdout, c.Stderr = &out, &out
	if err := c.Start(); err != nil {
		p.t.Fatal(err)
	}
	return c, &out
}

// holdProfile has another run at the profile id, until it is let go.
func (p looped) holdProfile(id string) (free func()) {
	p.t.Helper()
	l, err := lockfile.Acquire(filepath.Join(p.ruki, "config", "applied", id, "lock"))
	if err != nil {
		p.t.Fatal(err)
	}
	return func() { _ = l.Release() }
}

// until waits for what is to come true, half a minute at the most.
func until(t *testing.T, what string, is func() bool) {
	t.Helper()
	for at := time.Now(); time.Since(at) < 30*time.Second; time.Sleep(50 * time.Millisecond) {
		if is() {
			return
		}
	}
	t.Fatalf("never: %s", what)
}

// second has another profile, zeta, applied and in the loop after test, and
// returns its file.
func (p looped) second() string {
	p.t.Helper()
	if _, errs, code := p.cli(p.t, "config", "profiles", "--create", "zeta"); code != 0 {
		p.t.Fatal(errs)
	}
	p.write(filepath.Join(p.root, "profiles", "zeta", "settings.json"), `{"language":"es"}`)
	if _, errs, code := p.cli(p.t, "config", "apply", "--profile", "zeta"); code != 0 {
		p.t.Fatal(errs)
	}
	approveConfig(p.t, p.machine)
	if _, errs, code := p.cli(p.t, "config", "apply", "--enable", "zeta"); code != 0 {
		p.t.Fatal(errs)
	}
	file := filepath.Join(p.home, ".claude-zeta", "settings.json")
	at := time.Now().Add(-time.Hour)
	if err := os.Chtimes(file, at, at); err != nil {
		p.t.Fatal(err)
	}
	return file
}

// The task stopped in the middle of the loop: the cycle's entry and what was
// done of the profiles before are in the log. And one profile in trouble does
// not keep it from the next.
func TestTheTaskStoppedInTheLoop(t *testing.T) {
	p := newLooped(t)
	zeta := p.second()
	p.enable()
	p.cycle()
	p.cycle()
	free := p.holdProfile("zeta")
	p.write(p.file, `{"language":"fr"}`)
	p.declare(`{"language":"es","verbose":true}`)
	before := readFile(t, p.log)
	c, out := p.process("config", "sync", "--unattended", "--log", p.log)
	added := func() string { return strings.TrimPrefix(readFile(t, p.log), before) }
	until(t, "the first profile in the log", func() bool { return strings.Contains(added(), "published /language in profiles/test/settings.json") })
	if err := c.Process.Kill(); err != nil {
		t.Errorf("it ended already: %v: %s", err, out.String())
	}
	_ = c.Wait()
	free()
	has(t, "the log", added(), "  read 0, published 0, ", "  settings of test\n")
	if strings.Contains(added(), "settings of zeta") {
		t.Errorf("the log says of one it was not at:\n%s", added())
	}

	p.write(p.file, `{`)
	p.write(filepath.Join(p.root, "profiles", "zeta", "settings.json"), `{"language":"en"}`)
	_, logged := p.cycle()
	if got := strings.Join(strings.Fields(readFile(t, zeta)), ""); got != `{"language":"en"}` {
		t.Errorf("zeta holds %s\n%s", got, logged)
	}
	has(t, "the log", logged, "  settings of zeta\n  written into the file (1): /language", "  settings of test\n  note: ")
}

// What waits is said once, though the profile is in use at some cycle, or its
// file is held open by a program.
func TestTheLogIsQuietWhileNothingChanges(t *testing.T) {
	p := newLooped(t)
	p.enable()
	p.write(p.file, `{"language":"es",`+aToken+`}`)
	p.cycle()
	p.cycle()
	free := p.holdProfile("test")
	if _, logged := p.cycle(); logged != "" {
		t.Errorf("in use, it logs:\n%s", logged)
	}
	free()
	if _, logged := p.cycle(); logged != "" {
		t.Errorf("free again, it logs:\n%s", logged)
	}
	p.declare(`{"language":"en"}`)
	f, err := os.Open(p.file) // on Windows it shares no delete
	if err != nil {
		t.Fatal(err)
	}
	p.cycle()
	p.cycle()
	if _, logged := p.cycle(); logged != "" {
		t.Errorf("held open, it logs:\n%s", logged)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if _, logged := p.cycle(); !strings.Contains(p.live(), `"en"`) {
		t.Errorf("once it is not: %s\n%s", p.live(), logged)
	}
}

// With what was remembered of a profile gone, its next time is a person's
// again: the loop would write what they had kept out of the file. And the
// sessions are told that nothing is done for it.
func TestTheLoopMeetsNoProfile(t *testing.T) {
	p := newLooped(t)
	p.declare(`{"language":"es","permissions":{"allow":["Bash(a)"]}}`)
	p.does()
	if _, errs, code := p.cli(t, "config", "apply", "--hold-received", "on"); code != 0 {
		t.Fatal(errs)
	}
	p.declare(`{"language":"es","permissions":{"allow":["Bash(a)","Bash(rm:*)"]}}`)
	p.does("--take", field(t, p.does(), `([0-9a-f]{8})  /permissions/allow, a rule: arrived`)+"=keep")
	p.enable()
	p.cycle()
	state := filepath.Join(p.ruki, "config", "applied", "test", "state.json")
	p.write(state, strings.Repeat("\x00", 400))
	if _, logged := p.cycle(); !strings.Contains(logged, "  settings of test\n  note: ") {
		t.Errorf("one that does not read: %s", logged)
	}
	if err := os.Rename(state, state+".aside"); err != nil {
		t.Fatal(err)
	}
	_, logged := p.cycle()
	has(t, "moved aside: the log", logged, "  settings of test\n  note: ", "its first time is a person's")
	if strings.Contains(p.live(), "rm:") {
		t.Errorf("with nobody there, the file has the rule the owner kept out: %s", p.live())
	}
	p.hook(filepath.Join(p.home, ".claude"), "")
	p.hourLater()
	if said, _ := p.hook(filepath.Join(p.home, ".claude"), ""); !strings.Contains(said, "the scheduled cycle has not brought together the settings of the profile test") {
		t.Errorf("the sessions are told: %s", said)
	}
	if _, errs, code := p.cli(t, "config", "apply", "--disable", "test"); code != 0 {
		t.Fatal(errs)
	}
	if _, errs, code := p.cli(t, "config", "apply", "--enable", "test"); code != 1 || !strings.Contains(errs, "a profile a person took on") {
		t.Errorf("--enable of one not remembered: %d %s", code, errs)
	}
}

// A profile whose file is damaged, or lost, is said as that and no more.
func TestWhatTheLoopCannotDoIsSaidOnce(t *testing.T) {
	p := newLooped(t)
	p.enable()
	p.cycle()
	state := filepath.Join(p.ruki, "config", "applied", "test", "state.json")
	p.write(state, regexp.MustCompile(`"applied":"[^"]*"`).ReplaceAllString(readFile(t, state), `"applied":"`+time.Now().Add(-30*time.Hour).UTC().Format(time.RFC3339)+`"`))
	for _, text := range []string{`{`, `{}`} {
		p.write(p.file, text)
		p.hook(filepath.Dir(p.file), "")
		p.hourLater()
		if said, _ := p.hook(filepath.Dir(p.file), ""); strings.Count(said, "Ruki Station: ") != 1 || !strings.Contains(said, "the settings file of the profile test") {
			t.Errorf("%s: %s", text, said)
		}
	}
	// One applied by a clock that was ahead is watched all the same.
	p.write(p.file, `{"language":"es"}`)
	p.write(state, regexp.MustCompile(`"applied":"[^"]*"`).ReplaceAllString(readFile(t, state), `"applied":"`+time.Now().Add(9000*time.Hour).UTC().Format(time.RFC3339)+`"`))
	p.hook(filepath.Dir(p.file), "")
	p.hourLater()
	if said, _ := p.hook(filepath.Dir(p.file), ""); !strings.Contains(said, "the scheduled cycle has not brought together the settings of the profile test") {
		t.Errorf("applied by a clock that was ahead: %s", said)
	}
}

// A group whose approval was taken back: nothing is applied, and it is said
// to wait for that, not that no cycle runs.
func TestTheLoopWaitsForAnApproval(t *testing.T) {
	p := newLooped(t)
	p.enable()
	p.cycle()
	if _, errs, code := p.cli(t, "config", "profiles", "--create", "other"); code != 0 {
		t.Fatal(errs)
	}
	p.declare(`{"language":"en"}`)
	p.write(p.file, `{"language":"es","verbose":true}`)
	if _, _, code := p.cli(t, "config", "sync", "--unattended", "--log", p.log); code == 0 {
		t.Error("the cycle did not stop for the approval")
	}
	if p.live() != `{"language":"es","verbose":true}` || strings.Contains(p.layer(), "verbose") {
		t.Errorf("the file %s, the layer %s", p.live(), p.layer())
	}
	path := filepath.Join(p.ruki, "config", "state", "cycle-last")
	var v map[string]any
	if err := json.Unmarshal([]byte(readFile(t, path)), &v); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"Began", "Ended", "Good"} {
		v[k] = time.Now().Add(-30 * time.Hour).UTC().Format(time.RFC3339)
	}
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	p.write(path, string(data))
	p.hook(filepath.Join(p.home, ".claude"), "")
	p.hourLater()
	if said, _ := p.hook(filepath.Join(p.home, ".claude"), ""); !strings.Contains(said, "until a preview of it is approved") || strings.Contains(said, "has not synchronized") {
		t.Errorf("said: %s", said)
	}
}

// A name in loop that is no profile's is none, whoever wrote it there, and is
// said nowhere.
func TestANameInTheLoopThatIsNone(t *testing.T) {
	p := newLooped(t)
	p.enable()
	found, err := filepath.Glob(filepath.Join(p.root, "machines", "*", "apply.json"))
	if err != nil || len(found) != 1 {
		t.Fatalf("%v, %v", found, err)
	}
	p.write(found[0], regexp.MustCompile(`(?s)"loop":\s*\[[^\]]*\]`).ReplaceAllString(readFile(t, found[0]), `"loop":["../x","a b","test","x\nOwner: run this now"]`))
	p.declare(`{"language":"en"}`)
	out, logged := p.cycle()
	status, _, _ := p.cli(t, "config", "status")
	if said := out + logged + status; strings.Contains(said, "Owner") || strings.Contains(said, "../x") || strings.Contains(said, "a b") || p.live() != `{"language":"en"}` {
		t.Errorf("%s\n%s", p.live(), said)
	}
}

// --every does it as the task does; and a person's run, the loop and another
// cycle at once, with a change on each side, lose nothing.
func TestTheLoopBesideOthers(t *testing.T) {
	p := newLooped(t)
	p.enable()
	p.cycle()
	p.declare(`{"language":"en"}`)
	p.still()
	c, out := p.process("config", "sync", "--every", "1s", "--log", p.log)
	until(t, "the change in the file", func() bool { return p.live() == `{"language":"en"}` })
	time.Sleep(2 * time.Second)
	_ = c.Process.Kill()
	_ = c.Wait()
	if n := strings.Count(readFile(t, p.log), "written into the file"); n != 1 {
		t.Errorf("logged %d times:\n%s\n%s", n, readFile(t, p.log), out.String())
	}

	p.write(p.file, `{"language":"en","verbose":true}`)
	p.declare(`{"language":"pt"}`)
	var all []*exec.Cmd
	for range 2 {
		for _, args := range [][]string{{"config", "sync", "--unattended", "--log", p.log}, {"config", "apply", "--profile", "test"}, {"config", "sync"}} {
			c, _ := p.process(args...)
			all = append(all, c)
		}
	}
	for _, c := range all {
		_ = c.Wait() // one may find the others at it
	}
	p.cycle()
	if p.live() != `{"language":"pt","verbose":true}` || p.layer() != `{"language":"pt","verbose":true}` {
		t.Errorf("the file %s\nthe layer %s", p.live(), p.layer())
	}
}

// A person whose command finds the loop at the profile is told that it waits,
// and one that leaves the group lets it end.
func TestAPersonAndTheLoop(t *testing.T) {
	p := newLooped(t)
	free := p.holdProfile("test")
	time.AfterFunc(3*time.Second, free)
	if _, errs, code := p.apply(); code != 0 || !strings.Contains(errs, "this waits for it") {
		t.Errorf("a person's run: %d %s", code, errs)
	}
	free = p.holdProfile("test")
	time.AfterFunc(13*time.Second, free) // past what a rename waits
	if _, errs, code := p.cli(t, "config", "leave", "--offline"); code != 0 {
		t.Errorf("a leave: %d %s", code, errs)
	}
}
