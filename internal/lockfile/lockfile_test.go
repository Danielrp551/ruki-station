package lockfile

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestALockHasOneHolder(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "lock")
	first, err := Acquire(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Acquire(path); !errors.Is(err, ErrHeld) {
		t.Fatalf("a second Acquire = %v, want ErrHeld", err)
	}
	if err := first.Release(); err != nil {
		t.Fatal(err)
	}
	second, err := Acquire(path)
	if err != nil {
		t.Fatalf("Acquire after Release = %v", err)
	}
	if err := second.Release(); err != nil {
		t.Fatal(err)
	}
	if err := second.Release(); err != nil {
		t.Errorf("releasing twice = %v", err)
	}
	if _, err := Acquire(filepath.Join(t.TempDir(), "missing", "lock")); err == nil || errors.Is(err, ErrHeld) {
		t.Errorf("Acquire in a missing folder = %v, want an error other than ErrHeld", err)
	}
}

// The reason for the package: a process that dies holding the lock, without
// releasing it, leaves nothing for a person to remove.
func TestALockDiesWithItsProcess(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "lock")
	child := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestHelperHoldsTheLockAndDies$")
	child.Env = append(os.Environ(), "RUKI_LOCK_HELPER="+path)
	out, err := child.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 3 {
		t.Fatalf("the helper did not die holding the lock: %v\n%s", err, out)
	}
	l, err := Acquire(path)
	if err != nil {
		t.Fatalf("Acquire after the holder died = %v", err)
	}
	_ = l.Release()
}

// TestHelperHoldsTheLockAndDies is run by TestALockDiesWithItsProcess in a
// process of its own: it takes the lock and exits without releasing it.
func TestHelperHoldsTheLockAndDies(t *testing.T) {
	path := os.Getenv("RUKI_LOCK_HELPER")
	if path == "" {
		t.Skip("run by TestALockDiesWithItsProcess")
	}
	if _, err := Acquire(path); err != nil {
		os.Exit(2)
	}
	if _, err := Acquire(path); !errors.Is(err, ErrHeld) {
		os.Exit(4)
	}
	os.Exit(3)
}
