package station

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/carried"
	"github.com/Danielrp551/ruki-station/internal/lockfile"
	"github.com/Danielrp551/ruki-station/internal/reconcile"
)

// leftDir is the folder, in the sync folder, where each remote this machine
// left is kept: its record, its secret and this machine's state for it.
func (s Station) leftDir() string { return filepath.Join(s.syncDir(), "left") }

// leavingPath is a mark kept while a leave moves things aside: where they
// go, and what the leave took away. A leave stopped midway is finished from
// it, into the same folder.
func (s Station) leavingPath() string { return filepath.Join(s.syncDir(), "leaving.json") }

type leaving struct {
	Dir   string   `json:"dir"`
	Taken []string `json:"taken,omitempty"`
}

// ErrLeaving reports a leave stopped while it moved things aside: until it
// is run again, no remote is this machine's.
var ErrLeaving = errors.New("station: a leave stopped midway; run leave again to finish it")

// Leave leaves this machine's remote, so it can start or join another, as
// when the machines that stay start a new remote without one taken away, or
// move to another. Unless offline, it first says so in the remote, taking
// the machines in removed away: the members that stay stop synchronizing
// there and are to move too, and a machine taken away is read no further.
// Then the record of the remote, its secret and this machine's state for it
// are moved into a folder of their own under sync/left, returned; the memory
// files are left as they are. A leave stopped midway is finished by running
// it again, whatever it is given; it returns the machines the leave took
// away.
//
// offline leaves without saying so, for a remote out of reach for good, or
// one that took this machine away: the members that stay are not told, so it
// takes no machine away.
func (s Station) Leave(ctx context.Context, removed []string, note string, offline bool) (taken []string, kept string, err error) {
	if !s.class().Stored() {
		return s.leave(ctx, removed, note, offline, leavePatiently)
	}
	// The workspace engine's cycle holds the lock for minutes: a leave asks it to
	// stop and waits as a person's command does, no scheduled cycle starting
	// until the state is moved aside; offline too (design, step 12, R6).
	err = s.asPerson(ctx, nil, func() error {
		var err error
		taken, kept, err = s.leave(ctx, removed, note, offline, reconcile.Leave)
		return err
	})
	return taken, kept, err
}

// leave is Leave, reaching the remote through leaveOn.
func (s Station) leave(ctx context.Context, removed []string, note string, offline bool,
	leaveOn func(context.Context, reconcile.Machine, []string, string) ([]string, error)) (taken []string, kept string, err error) {
	if mark, ok, err := s.leaving(); err != nil || ok {
		if err != nil {
			return nil, "", err
		}
		kept, err := s.moveAsideUnmarked(mark)
		return mark.Taken, kept, err
	}
	id, err := s.identity(false)
	if err != nil {
		return nil, "", err
	}
	if s.group == talkGroup {
		// Before anything that cannot be undone: once a leave is marked, no
		// turn runs, and a conversation a note set aside would stay aside.
		// No window here is stopped any more (research 79, S11).
		_ = s.ClearTalkBehind()
		if err := s.putBackTalk(); err != nil {
			return nil, "", fmt.Errorf("station: %w; run %s, then %s again", err, s.command("sync"), s.command("leave"))
		}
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
			return nil, "", s.leaveFailed(err)
		}
		if taken, err = leaveOn(ctx, m, removed, note); err != nil {
			if errors.Is(err, lockfile.ErrHeld) {
				return nil, "", err
			}
			return nil, "", s.leaveFailed(err)
		}
	case len(removed) > 0:
		return nil, "", errors.New("station: this machine never joined its remote, so it takes no machine away there")
	}
	// Offline, no cycle may be running: the lock is taken a moment, so a
	// leave asked as a person waits for it.
	if offline && s.class().Stored() {
		l, err := lockfile.Acquire(filepath.Join(s.stateDir(), "lock"))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, "", err
		}
		if err == nil {
			_ = l.Release()
		}
	}
	mark, err := s.newLeaving(taken)
	if err != nil {
		return nil, "", err
	}
	kept, err = s.moveAsideUnmarked(mark)
	return taken, kept, err
}

// moveAsideUnmarked removes the workspace root's marker when it names this
// machine, then moves aside as moveAside does: a machine that left leaves
// none that would stop a later group's cycle there (design, step 9).
//
// The marker goes first, a marker that cannot be removed stopping the leave
// before anything moves, so that running it again tries again; and the root
// is read where its record is, in place or moved aside by a leave stopped
// midway. Found by the independent review of step 9b1: removed after the
// moves, a stop between them, or a marker that could not be removed, left
// it for good, and a later group at that root was refused its mark.
func (s Station) moveAsideUnmarked(mark leaving) (string, error) {
	if s.info().rooted {
		root, err := s.readRoot(s.rootPath())
		if errors.Is(err, ErrNoRoot) {
			root, err = s.readRoot(filepath.Join(mark.Dir, filepath.Base(s.rootPath())))
		}
		if err == nil {
			id, err := s.identity(false)
			if err != nil {
				return "", err
			}
			if err := reconcile.UnmarkRoot(root, id.Machine); err != nil {
				return "", fmt.Errorf("%w; run %s again", err, s.command("leave"))
			}
		}
	}
	return s.moveAside(mark)
}

// lockTries and lockWait are how long a leave waits for a cycle holding the
// state's lock to end: a cycle runs every few minutes, and one that reads
// what a first synchronization published can take a while.
var (
	lockTries = 300
	lockWait  = 200 * time.Millisecond
)

func leavePatiently(ctx context.Context, m reconcile.Machine, removed []string, note string) ([]string, error) {
	for try := 1; ; try++ {
		taken, err := reconcile.Leave(ctx, m, removed, note)
		if !errors.Is(err, lockfile.ErrHeld) || try == lockTries {
			return taken, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(lockWait):
		}
	}
}

// leaveFailed says why a leave failed and, when what failed was reaching or
// reading the remote, how to leave without it. Found by the independent
// review: every failure was told to leave offline, a leave refused for a
// name typed wrong or a cycle running meanwhile too, and leaving offline
// tells the machines that stay nothing.
//
// The command named is the group's own: found by the independent review of
// step 8b, a workspace leave told the person to run memory's, which left
// memory's group.
func (s Station) leaveFailed(err error) error {
	if errors.Is(err, reconcile.ErrBadLeave) || errors.Is(err, reconcile.ErrLeft) || errors.Is(err, lockfile.ErrHeld) {
		return err
	}
	return fmt.Errorf("%w (when the remote is out of reach for good, %s --offline, which tells nobody)", err, s.command("leave"))
}

// command names a command of this station's group as a person types it:
// ruki-station leave, or ruki-station workspace leave.
func (s Station) command(v string) string {
	return s.info().prefix + v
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

// leaving returns the mark of a leave stopped midway, if there is one.
func (s Station) leaving() (leaving, bool, error) {
	data, err := atomicfile.ReadFile(s.leavingPath())
	if errors.Is(err, fs.ErrNotExist) {
		return leaving{}, false, nil
	}
	if err != nil {
		return leaving{}, false, fmt.Errorf("station: %w", err)
	}
	var mark leaving
	if err := json.Unmarshal(data, &mark); err != nil || filepath.Dir(mark.Dir) != s.leftDir() {
		return leaving{}, false, fmt.Errorf("station: %s does not read as a leave's mark; look at it, and remove it once nothing is left to move", s.leavingPath())
	}
	return mark, true, nil
}

// newLeaving chooses the folder a leave moves things into, and marks it.
func (s Station) newLeaving(taken []string) (leaving, error) {
	var parts int
	for _, p := range s.leftParts() {
		if present(p) {
			parts++
		}
	}
	if parts == 0 {
		return leaving{}, ErrNotSetUp
	}
	base := filepath.Join(s.leftDir(), time.Now().UTC().Format("20060102T150405Z"))
	dir := base
	for i := 2; present(dir); i++ {
		dir = fmt.Sprintf("%s-%d", base, i)
	}
	mark := leaving{Dir: dir, Taken: taken}
	data, err := json.Marshal(mark)
	if err != nil {
		return leaving{}, fmt.Errorf("station: %w", err)
	}
	if err := atomicfile.Replace(s.leavingPath(), append(data, '\n')); err != nil {
		return leaving{}, err
	}
	return mark, nil
}

// leftParts are what a leave moves aside, the state first; for a group
// with a root, the root's record too, and a root fixed in the group's own
// folder last, whole: its files are this program's (design 28), and a later
// group there starts from none.
func (s Station) leftParts() []string {
	parts := []string{s.stateDir(), s.configPath(), s.secretPath()}
	if s.info().rooted {
		manifest, text := s.PreviewPaths()
		parts = append(parts, s.rootPath(), manifest, text)
	}
	if s.info().fixed {
		parts = append(parts, s.appliedPath(), s.fixedRoot())
	}
	if s.group == talkGroup {
		parts = append(parts, s.talkParts()...)
	}
	return parts
}

// moveAside moves what is left of the record of the remote, its secret and
// the state into the folder the mark names, then takes the mark away.
func (s Station) moveAside(mark leaving) (string, error) {
	if s.group == talkGroup {
		// Settled before the leave was marked; a leave stopped midway, or
		// marked by an earlier release, settles here.
		if err := s.putBackTalk(); err != nil {
			return mark.Dir, fmt.Errorf("station: %w; nothing was moved aside", err)
		}
	}
	if err := os.MkdirAll(mark.Dir, 0o700); err != nil {
		return "", fmt.Errorf("station: %w", err)
	}
	// What previews left beside the state is nothing of the group's, gone
	// as far as it may: a preview running holds its copy open, and swept
	// it once a day old (found by the independent review of step 12c: a
	// failure here stopped the leave).
	for _, c := range s.previewCopies() {
		_ = os.RemoveAll(c)
	}
	for _, p := range s.leftParts() {
		to := filepath.Join(mark.Dir, filepath.Base(p))
		switch {
		case !present(p):
			continue
		case present(to):
			return mark.Dir, fmt.Errorf("station: both %s and %s are there; look at them before leaving again", p, to)
		}
		if p == s.appliedPath() {
			s.letRunsEnd()
		}
		if err := renamePatiently(p, to); err != nil {
			return mark.Dir, fmt.Errorf("station: moving %s aside: %w; run %s again", p, err, s.command("leave"))
		}
	}
	if err := os.Remove(s.leavingPath()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return mark.Dir, fmt.Errorf("station: %w", err)
	}
	return mark.Dir, nil
}

// letRunsEnd waits for a run of config apply, the scheduled cycle's too, that
// is at a profile: Windows does not move a folder with its lock open. It
// begins no other once this command asked for the group.
func (s Station) letRunsEnd() {
	locks, _ := filepath.Glob(filepath.Join(s.appliedPath(), "*", "lock"))
	servers, _ := filepath.Glob(filepath.Join(s.appliedPath(), "*", "servers.lock"))
	files, _ := filepath.Glob(filepath.Join(s.appliedPath(), "*", carried.LockFile))
	locks = slices.Concat(locks, servers, files)
	until := time.Now().Add(applyPatience + doctorTimeout)
	for _, lock := range locks {
		l, err := lockfile.Acquire(lock)
		for errors.Is(err, lockfile.ErrHeld) && time.Now().Before(until) {
			time.Sleep(renameWait)
			l, err = lockfile.Acquire(lock)
		}
		if err == nil {
			_ = l.Release()
		}
	}
}

func present(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// renameTries and renameWait are how long a rename waits out a process that
// holds a file in the state open a moment: Windows refuses to move a folder
// holding an open file.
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
