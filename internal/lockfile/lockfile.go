// Package lockfile holds an exclusive lock on a file for as long as the
// process holds it open. The system releases the lock when the process
// ends, however it ends, so a crash never leaves behind a lock that a person
// would have to find and remove; unattended runs depend on that.
package lockfile

import (
	"errors"
	"fmt"
	"os"
)

// ErrHeld reports a lock another process, or another holder in this one,
// already has.
var ErrHeld = errors.New("lockfile: another process holds the lock")

// Lock is a held lock.
type Lock struct {
	f *os.File
}

// Acquire takes the lock on path, making the file if it is missing, without
// waiting: if another holds it, Acquire returns an error matching ErrHeld.
func Acquire(path string) (*Lock, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600) //nolint:gosec // G703: the path is the caller's own state folder, never input
	if err != nil {
		return nil, fmt.Errorf("lockfile: %w", err)
	}
	if err := lock(f); err != nil {
		_ = f.Close()
		if errors.Is(err, ErrHeld) {
			return nil, fmt.Errorf("%w: %s", ErrHeld, path)
		}
		return nil, fmt.Errorf("lockfile: locking %s: %w", path, err)
	}
	return &Lock{f: f}, nil
}

// Release gives the lock up. The file stays, so the next holder does not
// race to make it.
func (l *Lock) Release() error {
	if l == nil || l.f == nil {
		return nil
	}
	err := errors.Join(unlock(l.f), l.f.Close())
	l.f = nil
	return err
}
