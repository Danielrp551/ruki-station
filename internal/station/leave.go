package station

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/Danielrp551/ruki-station/internal/reconcile"
)

// leftDir is the folder, in the sync folder, where each remote this machine
// left is kept: its record, its secret and this machine's state for it.
func (s Station) leftDir() string { return filepath.Join(s.syncDir(), "left") }

// Leave leaves this machine's remote, so it can start or join another, as
// when the machines that stay start a new remote without one taken away, or
// move to another. Unless offline, it first says so in the remote, taking
// the machines in removed away: the members that stay stop synchronizing
// there and are to move too, and a machine taken away is read no further.
// Then the record of the remote, its secret and this machine's state for it
// are moved into a folder of their own under sync/left, returned; the memory
// files are left as they are. A leave stopped midway is finished by running
// it again; it returns the machines the leave took away.
//
// offline leaves without saying so, for a remote out of reach for good: the
// members that stay are not told, so it takes no machine away.
func (s Station) Leave(ctx context.Context, removed []string, note string, offline bool) (taken []string, kept string, err error) {
	id, err := s.identity(false)
	if err != nil {
		return nil, "", err
	}
	joined := reconcile.Joined(s.stateDir())
	if _, err := s.recorded(); !joined && errors.Is(err, ErrNotSetUp) && !present(s.secretPath()) {
		return nil, "", ErrNotSetUp
	}
	switch {
	case offline && len(removed) > 0:
		return nil, "", errors.New("station: taking a machine away needs the remote, where the machines that stay learn of it; leave offline takes none")
	case !offline && joined:
		m, err := s.machine(id)
		if err != nil {
			return nil, "", err
		}
		if taken, err = reconcile.Leave(ctx, m, removed, note); err != nil {
			return nil, "", fmt.Errorf("%w (when the remote is out of reach for good, leave --offline, which tells nobody)", err)
		}
	case len(removed) > 0:
		return nil, "", errors.New("station: this machine never joined its remote, so it takes no machine away there")
	}
	kept, err = s.moveAside()
	return taken, kept, err
}

// RemoteName names the remote this machine synchronizes through, or is ""
// when it has none.
func (s Station) RemoteName() string {
	c, err := s.recorded()
	if err != nil {
		return ""
	}
	return c.where().String()
}

// moveAside moves the record of the remote, its secret and the state into a
// new folder under sync/left, the state first.
func (s Station) moveAside() (string, error) {
	var parts []string
	for _, p := range []string{s.stateDir(), s.configPath(), s.secretPath()} {
		_, err := os.Lstat(p)
		switch {
		case err == nil:
			parts = append(parts, p)
		case !errors.Is(err, fs.ErrNotExist):
			return "", fmt.Errorf("station: %w", err)
		}
	}
	if len(parts) == 0 {
		return "", ErrNotSetUp
	}
	base := filepath.Join(s.leftDir(), time.Now().UTC().Format("20060102T150405Z"))
	dir := base
	for i := 2; ; i++ {
		if _, err := os.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
			break
		}
		dir = fmt.Sprintf("%s-%d", base, i)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("station: %w", err)
	}
	for _, p := range parts {
		if err := renamePatiently(p, filepath.Join(dir, filepath.Base(p))); err != nil {
			return dir, fmt.Errorf("station: moving %s aside: %w; a cycle running meanwhile holds it a moment: run leave again", p, err)
		}
	}
	return dir, nil
}

func present(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// renameTries and renameWait are how long a rename waits out a cycle that
// holds the state's lock: a cycle on a remote this machine left stops as soon
// as it has read the logs, and Windows refuses to move a folder holding an
// open file meanwhile.
var (
	renameTries = 50
	renameWait  = 200 * time.Millisecond
)

func renamePatiently(from, to string) error {
	var err error
	for range renameTries {
		if err = os.Rename(from, to); err == nil {
			return nil
		}
		time.Sleep(renameWait)
	}
	return err
}
