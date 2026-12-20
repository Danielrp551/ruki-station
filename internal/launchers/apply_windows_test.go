package launchers

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// runningWorld is a world whose real program is the test binary, which a
// launcher starts and which runs until the file stop appears.
func runningWorld(t *testing.T) (world, string) {
	t.Helper()
	w := newWorld(t)
	write(t, w.program, read(t, os.Args[0]))
	return w, filepath.Join(t.TempDir(), "stop")
}

func startLauncher(t *testing.T, exe, stop string) *exec.Cmd {
	t.Helper()
	c := exec.CommandContext(context.Background(), exe) //nolint:gosec // G204: a launcher the test made
	c.Env = append(os.Environ(), "RUKI_LAUNCHERS_TEST_STOP="+stop)
	return c
}

// A launcher running while Apply replaces it is moved aside, never
// overwritten: the new one is in place, the running one ends as it would
// have, and the next Apply removes it (design 33, L10). Windows refuses to
// overwrite or remove a running program.
func TestApplyMovesARunningLauncherAside(t *testing.T) {
	w, stop := runningWorld(t)
	apply(t, preview(t, twoProfiles(), w.options()))
	running := startLauncher(t, filepath.Join(w.dir, "claude.exe"), stop)
	if err := running.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- running.Wait() }()
	waited := false
	defer func() {
		if !waited {
			write(t, stop, "")
			<-ended
		}
	}()
	// Windows refuses to remove it while it runs: what Apply works around.
	deadline := time.Now().Add(10 * time.Second)
	for {
		err := os.Remove(filepath.Join(w.dir, "claude.exe"))
		if err != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("a running launcher was removed: the test does not hold it")
		}
	}

	write(t, w.source, read(t, launcherB))
	p := preview(t, twoProfiles(), w.options())
	if got := states(p); got != "claude:changed/same claude-work:changed/same" {
		t.Fatalf("states %s", got)
	}
	d := apply(t, p)
	if !slices.Equal(d.Exes, []string{"claude", "claude-work"}) || len(d.Running) != 1 || !strings.Contains(filepath.Base(d.Running[0]), "claude.exe.old-") || len(d.Removed) != 1 {
		t.Fatalf("done %+v", d)
	}
	if read(t, filepath.Join(w.dir, "claude.exe")) != read(t, launcherB) {
		t.Error("the new launcher is not in place")
	}
	select {
	case err := <-ended:
		t.Fatalf("the running launcher ended: %v", err)
	default:
	}

	write(t, stop, "")
	waited = true
	if err := <-ended; err != nil {
		t.Fatalf("the running launcher: %v", err)
	}
	// It may hold the file a moment after it ends.
	deadline = time.Now().Add(10 * time.Second)
	for {
		p = preview(t, twoProfiles(), w.options())
		if len(p.Leftovers) != 1 {
			t.Fatalf("leftovers %v", p.Leftovers)
		}
		d = apply(t, p)
		if len(d.Running) == 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if len(d.Removed) != 1 || len(d.Running) != 0 || len(d.Exes) != 0 {
		t.Errorf("done %+v", d)
	}
}

// A launcher started again and again while Apply replaces it, release
// after release, either runs, whole, or is not found for the moment between
// the two renames: never anything else (design 33, L14). The moment is made
// longer than it is, as when Windows holds the new file a while: a launcher
// started just before it waits for its own file, and runs (found in step
// 14d's third commit: it refused, its own file gone).
func TestALauncherStartedWhileApplyReplacesIt(t *testing.T) {
	w, stop := runningWorld(t)
	write(t, stop, "")
	one := twoProfiles()[:1]
	apply(t, preview(t, one, w.options()))
	exe := filepath.Join(w.dir, "claude.exe")
	old := rename
	t.Cleanup(func() { rename = old })
	rename = func(from, to string) error {
		err := old(from, to)
		if strings.Contains(to, ".old-") {
			time.Sleep(300 * time.Millisecond)
		}
		return err
	}
	done := make(chan struct{})
	var mu sync.Mutex
	ran, missing := 0, 0
	var other []string
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for {
				select {
				case <-done:
					return
				default:
				}
				out, err := startLauncher(t, exe, stop).CombinedOutput()
				mu.Lock()
				switch {
				case err == nil:
					ran++
				case errors.Is(err, fs.ErrNotExist):
					missing++
				default:
					other = append(other, err.Error()+": "+string(out))
				}
				mu.Unlock()
			}
		})
	}
	for i := range 6 {
		write(t, w.source, read(t, []string{launcherB, launcherA}[i%2]))
		apply(t, preview(t, one, w.options()))
		time.Sleep(50 * time.Millisecond)
	}
	close(done)
	wg.Wait()
	if len(other) > 0 || ran == 0 {
		t.Errorf("ran %d, not found %d, otherwise %d: %v", ran, missing, len(other), other)
	}
	t.Logf("ran %d, not found %d", ran, missing)
}

// The launchers that are there follow the release: their programs alone, one
// that runs among them, which goes on. None is made, no .launch is changed, and
// one that this release would not read keeps the program that does.
func TestRenewBringsTheProgramsOfThoseThatAreThere(t *testing.T) {
	w, stop := runningWorld(t)
	if r, err := Renew(w.dir, w.source, time.Now()); err != nil || r.There != 0 {
		t.Errorf("with no folder: %+v, %v", r, err)
	}
	apply(t, preview(t, twoProfiles(), w.options()))
	if r, err := Renew(w.dir, w.source, time.Now()); err != nil || r.There != 2 || len(r.Exes)+len(r.Left)+len(r.Removed) != 0 {
		t.Errorf("of this release already: %+v, %v", r, err)
	}
	at := func(name string) string { return filepath.Join(w.dir, name) }
	later := strings.Replace(read(t, at("claude-work.launch")), `"format": 1`, `"format": 2`, 1)
	if !strings.Contains(later, `"format": 2`) {
		t.Fatalf("no format in %s", later)
	}
	write(t, at("later.launch"), later)
	write(t, at("later.exe"), read(t, w.source))
	write(t, at("alone.exe"), read(t, w.source))
	write(t, at("half.launch"), read(t, at("claude.launch")))
	write(t, at("theirs.exe"), "MZ of somebody else")
	before := map[string]string{}
	for _, name := range []string{"claude.launch", "claude-work.launch", "later.launch", "later.exe", "alone.exe", "half.launch", "theirs.exe"} {
		before[name] = read(t, at(name))
	}
	running := startLauncher(t, at("claude.exe"), stop)
	if err := running.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- running.Wait() }()
	for until := time.Now().Add(10 * time.Second); os.Remove(at("claude.exe")) == nil; {
		write(t, at("claude.exe"), read(t, w.source))
		if time.Now().After(until) {
			t.Fatal("a running launcher was removed: the test does not hold it")
		}
	}

	write(t, w.source, read(t, launcherB))
	r, err := Renew(w.dir, w.source, time.Now())
	if err != nil || !slices.Equal(r.Exes, []string{"claude", "claude-work"}) || len(r.Running) != 1 || r.There != 5 {
		t.Errorf("%+v, %v", r, err)
	}
	if got := slices.Sorted(maps.Keys(r.Left)); !slices.Equal(got, []string{"alone", "half", "later"}) || !strings.Contains(r.Left["later"], "format is 2") {
		t.Errorf("left %v", r.Left)
	}
	for _, name := range []string{"claude.exe", "claude-work.exe"} {
		if read(t, at(name)) != read(t, launcherB) {
			t.Errorf("%s is not the new one", name)
		}
	}
	for name, was := range before {
		if read(t, at(name)) != was {
			t.Errorf("%s changed", name)
		}
	}
	if _, err := os.Stat(at("half.exe")); err == nil {
		t.Error("it made a launcher")
	}
	select {
	case err := <-ended:
		t.Errorf("the running launcher ended: %v", err)
	default:
	}
	write(t, stop, "")
	if err := <-ended; err != nil {
		t.Errorf("the running launcher: %v", err)
	}
	write(t, w.source, "no program")
	if _, err := Renew(w.dir, w.source, time.Now()); err == nil {
		t.Error("a source that is no launcher was taken")
	}
}

// One cut between its two renames has no program at its name, and the only one
// there is aside: the next renewal gives it the new one, and only then is what is
// aside swept.
func TestRenewMendsOneThatWasCut(t *testing.T) {
	w := newWorld(t)
	apply(t, preview(t, twoProfiles(), w.options()))
	exe := filepath.Join(w.dir, "claude.exe")
	if err := os.Rename(exe, exe+".old-20261219T000000.000000000Z"); err != nil {
		t.Fatal(err)
	}
	r, err := Renew(w.dir, w.source, time.Now())
	if err != nil || !slices.Equal(r.Exes, []string{"claude"}) || len(r.Left) != 0 || len(r.Removed) != 1 {
		t.Errorf("%+v, %v", r, err)
	}
	if read(t, exe) != read(t, w.source) {
		t.Error("claude has no program")
	}
}

// With a program that could be put neither in its place nor back, what is aside
// is the only one there is, and stays.
func TestRenewSweepsNothingAfterAFault(t *testing.T) {
	w := newWorld(t)
	apply(t, preview(t, twoProfiles(), w.options()))
	write(t, w.source, read(t, launcherB))
	was := rename
	t.Cleanup(func() { rename = was })
	exe := filepath.Join(w.dir, "claude.exe")
	rename = func(from, to string) error {
		if to == exe {
			return errors.New("refused")
		}
		return was(from, to)
	}
	r, err := Renew(w.dir, w.source, time.Now())
	if err == nil || len(r.Removed) != 0 || !slices.Equal(r.Exes, []string{"claude-work"}) {
		t.Errorf("%+v, %v", r, err)
	}
	aside, gerr := filepath.Glob(exe + ".old-*")
	if gerr != nil || len(aside) != 1 {
		t.Fatalf("the only one there is went: %v, %v", aside, gerr)
	}
	rename = was
	if r, err = Renew(w.dir, w.source, time.Now()); err != nil || !slices.Equal(r.Exes, []string{"claude"}) || read(t, exe) != read(t, launcherB) {
		t.Errorf("the next one: %+v, %v", r, err)
	}
}
