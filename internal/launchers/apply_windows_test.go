package launchers

import (
	"context"
	"errors"
	"io/fs"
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
