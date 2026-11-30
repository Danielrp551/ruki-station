// Package station is a machine's place in synchronization as the command
// line uses it: where its identity, its remote and its state are kept, which
// of Claude Code's folders are kept the same, and the policy a cycle runs by.
package station

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/identity"
	"github.com/Danielrp551/ruki-station/internal/memory"
	"github.com/Danielrp551/ruki-station/internal/reconcile"
	"github.com/Danielrp551/ruki-station/internal/remote"
)

// Station is this machine as the program keeps it.
type Station struct {
	// Home is the program's folder on this machine.
	Home string
	// UserHome is the folder Claude Code's profiles are in.
	UserHome string
}

func (s Station) identityPath() string { return filepath.Join(s.Home, "identity.json") }
func (s Station) syncDir() string      { return filepath.Join(s.Home, "sync") }
func (s Station) configPath() string   { return filepath.Join(s.syncDir(), "remote.json") }
func (s Station) stateDir() string     { return filepath.Join(s.syncDir(), "state") }

// configFormat is the version of remote.json. A reader refuses any other.
const configFormat = 1

type config struct {
	Format int    `json:"format"`
	Folder string `json:"folder"`
}

// ErrNotSetUp reports a machine that has not run init or request.
var ErrNotSetUp = errors.New("station: this machine is not set up for synchronization: run init on the first machine, request on any other")

// identity loads this machine's identity, or makes one when create is set
// and there is none.
func (s Station) identity(create bool) (*identity.Identity, error) {
	id, err := identity.Load(s.identityPath())
	if err == nil || !errors.Is(err, fs.ErrNotExist) || !create {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, ErrNotSetUp
		}
		return id, err
	}
	if err := os.MkdirAll(s.Home, 0o700); err != nil {
		return nil, fmt.Errorf("station: %w", err)
	}
	return identity.Create(s.identityPath())
}

// remoteFolder returns the folder of the remote this machine uses.
func (s Station) remoteFolder() (string, error) {
	data, err := atomicfile.ReadFile(s.configPath())
	if errors.Is(err, fs.ErrNotExist) {
		return "", ErrNotSetUp
	}
	if err != nil {
		return "", fmt.Errorf("station: %w", err)
	}
	var c config
	if err := json.Unmarshal(data, &c); err != nil || c.Format != configFormat || c.Folder == "" {
		return "", fmt.Errorf("station: %s is not a remote this program knows how to read", s.configPath())
	}
	return c.Folder, nil
}

// useRemote runs do with folder as this machine's remote, and keeps it as
// the machine's remote. A machine keeps one remote: naming another is
// refused, not done silently.
//
// Found by the independent review: the folder was recorded before anything
// checked it, so a typo, or a share out of reach, bound the machine to it,
// and the right folder was refused from then on. The folder is now opened
// first, and checked by check when given; and if do fails, a folder that was
// not this machine's remote before is not kept. It is recorded before do
// runs, so a command stopped midway is finished by running it again.
func (s Station) useRemote(ctx context.Context, id *identity.Identity, folder string, check func(context.Context, remote.Remote) error, do func(reconcile.Machine) error) error {
	if !filepath.IsAbs(folder) {
		return fmt.Errorf("station: the remote must be an absolute path, got %q", folder)
	}
	folder = filepath.Clean(folder)
	kept := false
	switch current, err := s.remoteFolder(); {
	case err == nil && current == folder:
		kept = true
	case err == nil:
		return fmt.Errorf("station: this machine already synchronizes through %s", current)
	case !errors.Is(err, ErrNotSetUp):
		return err
	}
	r, err := remote.OpenFolder(folder)
	if err != nil {
		return err
	}
	if check != nil {
		if err := check(ctx, r); err != nil {
			return err
		}
	}
	m := reconcile.Machine{Remote: r, Identity: id, State: s.stateDir()}
	// Suspected by the second independent review: with the record of the
	// remote lost and the state kept, another folder would be recorded, and
	// one remote's state used with another. Only the remote the state is of
	// may be recorded again.
	if !kept && reconcile.Joined(s.stateDir()) {
		if err := reconcile.StateMatches(ctx, m); err != nil {
			return fmt.Errorf("station: this machine keeps a state for a remote, and %s is not that remote: %w", folder, err)
		}
	}
	if !kept {
		if err := os.MkdirAll(s.syncDir(), 0o700); err != nil {
			return fmt.Errorf("station: %w", err)
		}
		data, err := json.MarshalIndent(config{Format: configFormat, Folder: folder}, "", "  ")
		if err != nil {
			return fmt.Errorf("station: %w", err)
		}
		if err := atomicfile.Replace(s.configPath(), append(data, '\n')); err != nil {
			return err
		}
	}
	err = do(m)
	// A state made meanwhile, as by another init through the same folder
	// that won the race, keeps the record: the machine is set up.
	if err != nil && !kept && !reconcile.Joined(s.stateDir()) {
		if rmErr := os.Remove(s.configPath()); rmErr != nil {
			return errors.Join(err, fmt.Errorf("station: %s was not taken back: %w", s.configPath(), rmErr))
		}
	}
	return err
}

// machine returns this machine as reconcile sees it.
func (s Station) machine(id *identity.Identity) (reconcile.Machine, error) {
	folder, err := s.remoteFolder()
	if err != nil {
		return reconcile.Machine{}, err
	}
	r, err := remote.OpenFolder(folder)
	if err != nil {
		return reconcile.Machine{}, err
	}
	return reconcile.Machine{Remote: r, Identity: id, State: s.stateDir()}, nil
}

// Init makes folder a remote, with this machine as its first member, and
// returns this machine's fingerprint.
func (s Station) Init(ctx context.Context, folder string) (string, error) {
	id, err := s.identity(true)
	if err != nil {
		return "", err
	}
	if err := s.useRemote(ctx, id, folder, nil, func(m reconcile.Machine) error { return reconcile.Init(ctx, m) }); err != nil {
		return "", err
	}
	return id.Public().Fingerprint(), nil
}

// Request asks to let this machine into the remote in folder, and returns
// its id and fingerprint, for the person to read here and type on a member.
func (s Station) Request(ctx context.Context, folder string) (machine, fingerprint string, err error) {
	id, err := s.identity(true)
	if err != nil {
		return "", "", err
	}
	var fp string
	err = s.useRemote(ctx, id, folder, reconcile.CheckMade, func(m reconcile.Machine) error {
		fp, err = reconcile.Request(ctx, m)
		return err
	})
	if err != nil {
		return "", "", err
	}
	return id.Machine, fp, nil
}

// Requests returns the machines asking to be let in. Only their ids: a
// fingerprint is to be read on the asking machine's own screen.
func (s Station) Requests(ctx context.Context) ([]string, error) {
	m, err := s.member()
	if err != nil {
		return nil, err
	}
	return reconcile.Requests(ctx, m)
}

// Enroll lets machine in, if its keys have exactly fingerprint, and returns
// this machine's fingerprint, for the new machine's join.
func (s Station) Enroll(ctx context.Context, machine, fingerprint string) (string, error) {
	m, err := s.member()
	if err != nil {
		return "", err
	}
	if err := reconcile.Enroll(ctx, m, machine, fingerprint); err != nil {
		return "", err
	}
	return m.Identity.Public().Fingerprint(), nil
}

// Join finishes letting this machine in, once enrolled by the machine whose
// fingerprint is given.
func (s Station) Join(ctx context.Context, fingerprint string) error {
	id, err := s.identity(false)
	if err != nil {
		return err
	}
	m, err := s.machine(id)
	if err != nil {
		return err
	}
	return reconcile.Join(ctx, m, fingerprint)
}

// member returns this machine, which must have its identity and remote.
func (s Station) member() (reconcile.Machine, error) {
	id, err := s.identity(false)
	if err != nil {
		return reconcile.Machine{}, err
	}
	return s.machine(id)
}

// Sync runs one cycle over Claude Code's memory, or only previews it.
func (s Station) Sync(ctx context.Context, p Policy, preview bool) (reconcile.Report, error) {
	m, err := s.member()
	if err != nil {
		return reconcile.Report{}, err
	}
	if err := p.check(); err != nil {
		return reconcile.Report{}, err
	}
	tree := newMemoryTree(s.UserHome)
	if preview {
		return reconcile.Preview(ctx, m, tree, p.reconcile())
	}
	return reconcile.Cycle(ctx, m, tree, p.reconcile())
}

// Status is what this machine knows of its synchronization.
type Status struct {
	reconcile.Status
	Remote string
}

// Status returns what this machine knows, from its own state: the remote is
// not reached, so it answers with the remote out of reach too.
func (s Station) Status() (Status, error) {
	id, err := s.identity(false)
	if err != nil {
		return Status{}, err
	}
	folder, err := s.remoteFolder()
	if err != nil {
		return Status{}, err
	}
	st, err := reconcile.Inspect(id, s.stateDir())
	if err != nil {
		return Status{}, err
	}
	return Status{Status: st, Remote: folder}, nil
}

// Policy is what a cycle may do unattended, as the person sets it.
type Policy struct {
	// MaxChanged and ChangedFloor stop a cycle that would overwrite or
	// delete more of the files here than the larger of the two; one that
	// would delete more than MaxChanged of them (one may always go), or every
	// one, stops whatever the floor. A MaxChanged of 1 lets any change
	// through.
	MaxChanged   float64
	ChangedFloor int
	// BlobLimit is the largest file synchronized, in bytes.
	BlobLimit int64
	// MaxShrink and ShrinkFloor refuse to publish a file of ShrinkFloor
	// bytes or more that lost more than MaxShrink of itself.
	MaxShrink   float64
	ShrinkFloor int
}

// DefaultPolicy is the policy used where the person sets none: a cycle stops
// before it deletes more than half the files here, or overwrites and deletes
// more than half and at least 50; files up to 64 MiB are synchronized (the
// largest memory file measured was 433 KB); a file of a kilobyte or more that
// lost more than half of itself is not published.
func DefaultPolicy() Policy {
	g := memory.DefaultGuards()
	return Policy{MaxChanged: 0.5, ChangedFloor: 50, BlobLimit: 64 << 20, MaxShrink: g.MaxShrink, ShrinkFloor: g.ShrinkFloor}
}

func (p Policy) check() error {
	switch {
	case p.MaxShrink <= 0 || p.MaxShrink > 1:
		return fmt.Errorf("station: the largest share a file may shrink is %v, not in (0, 1]", p.MaxShrink)
	case p.ShrinkFloor < 0:
		return errors.New("station: the size below which shrinking is not checked is negative")
	}
	return nil
}

func (p Policy) reconcile() reconcile.Policy {
	g := memory.Guards{MaxShrink: p.MaxShrink, ShrinkFloor: p.ShrinkFloor}
	return reconcile.Policy{
		Rules:        memory.Rules(),
		Guard:        g.Check,
		MaxChanged:   p.MaxChanged,
		ChangedFloor: p.ChangedFloor,
		BlobLimit:    p.BlobLimit,
	}
}
