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
	"time"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/claudestate"
	"github.com/Danielrp551/ruki-station/internal/github"
	"github.com/Danielrp551/ruki-station/internal/identity"
	"github.com/Danielrp551/ruki-station/internal/lockfile"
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
	// Release is this program's version, which the workspace's changes
	// carry ("" is "dev").
	Release string
	// Waiting, when set, is called once when a person's command waits for
	// a workspace cycle it asked to stop (restore, mark, leave, sync).
	Waiting func()
	// clock, when set, is the clock of the skills' turn: a test's way to let a
	// minute go by.
	clock func() time.Time
	// github, when set, is the GitHub that the skills' updates ask: a test's.
	github *github.Client
	// processes, when set, lists the programs running that may be Claude
	// Code, for the conversations' writing to tell one with no registration
	// here: a test's, as the machine that runs it may run Claude Code.
	processes func() ([]claudestate.Process, error)
	// group is the group of files this station is for: memory, the zero
	// value, or the workspace (Workspace).
	group group
}

func (s Station) identityPath() string { return filepath.Join(s.Home, "identity.json") }
func (s Station) syncDir() string      { return filepath.Join(s.Home, s.info().dir) }
func (s Station) configPath() string   { return filepath.Join(s.syncDir(), "remote.json") }
func (s Station) secretPath() string   { return filepath.Join(s.syncDir(), "remote-secret.json") }
func (s Station) stateDir() string     { return filepath.Join(s.syncDir(), "state") }

// The versions of remote.json: a folder is written as it always was, so a
// machine can go back to a version that knows folders only; a bucket is
// written in a format such a version refuses rather than misreads. A reader
// refuses any other.
const (
	configFormat   = 1
	configFormatS3 = 2
)

// secretPurpose is what the bucket's secret is kept for (identity.SaveSecret).
const secretPurpose = "remote"

type config struct {
	Format int              `json:"format"`
	Folder string           `json:"folder,omitempty"`
	S3     *remote.S3Config `json:"s3,omitempty"`
}

// Where is a remote as the person names it: a folder every machine reaches,
// or a bucket of a service that speaks the S3 protocol, with the secret of
// the access key that reaches it.
type Where struct {
	Folder string
	S3     *remote.S3Config
	// secret is behind a pointer, and unexported, so that printing a Where
	// never shows it. It is kept apart from remote.json, sealed.
	secret *string
}

// Folder is the remote kept in the folder at path.
func Folder(path string) Where { return Where{Folder: path} }

// Bucket is the remote kept in the bucket c names, reached with secret; an
// empty secret is the one this machine keeps already.
func Bucket(c remote.S3Config, secret string) Where { return Where{S3: &c, secret: &secret} }

func (w Where) String() string {
	if w.S3 != nil {
		return w.S3.String()
	}
	return w.Folder
}

func (w Where) secretGiven() string {
	if w.secret == nil {
		return ""
	}
	return *w.secret
}

// config returns what remote.json holds for w.
func (w Where) config() (config, error) {
	switch {
	case w.S3 != nil && w.Folder == "":
		return config{Format: configFormatS3, S3: w.S3}, nil
	case w.S3 == nil && w.Folder != "":
		if !filepath.IsAbs(w.Folder) {
			return config{}, fmt.Errorf("station: the remote must be an absolute path, got %q", w.Folder)
		}
		return config{Format: configFormat, Folder: filepath.Clean(w.Folder)}, nil
	}
	return config{}, errors.New("station: a remote is a folder or a bucket")
}

func (c config) where() Where { return Where{Folder: c.Folder, S3: c.S3} }

// same reports whether two records name one remote.
func (c config) same(o config) bool {
	if c.Format != o.Format || c.Folder != o.Folder || (c.S3 == nil) != (o.S3 == nil) {
		return false
	}
	return c.S3 == nil || *c.S3 == *o.S3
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

// recorded returns the remote this machine uses, as remote.json records it.
// While a leave stopped midway is not finished, there is none: found by the
// independent review, a cycle went on with half a machine's remote moved
// aside, and made its state folder again, empty.
func (s Station) recorded() (config, error) {
	if present(s.leavingPath()) {
		return config{}, ErrLeaving
	}
	data, err := atomicfile.ReadFile(s.configPath())
	if errors.Is(err, fs.ErrNotExist) {
		return config{}, ErrNotSetUp
	}
	if err != nil {
		return config{}, fmt.Errorf("station: %w", err)
	}
	var c config
	err = json.Unmarshal(data, &c)
	folder := c.Format == configFormat && c.Folder != "" && c.S3 == nil
	bucket := c.Format == configFormatS3 && c.S3 != nil && c.Folder == ""
	if err != nil || (!folder && !bucket) {
		return config{}, fmt.Errorf("station: %s is not a remote this program knows how to read", s.configPath())
	}
	return c, nil
}

// open opens the remote c records; a bucket with secret, or with the secret
// this machine keeps when secret is empty.
func (s Station) open(c config, secret string) (remote.Remote, error) {
	if c.S3 == nil {
		return remote.OpenFolder(c.Folder)
	}
	if secret == "" {
		kept, err := identity.LoadSecret(s.secretPath(), secretPurpose)
		if err != nil {
			return nil, fmt.Errorf("station: the secret of the bucket's access key: %w", err)
		}
		secret = string(kept)
	}
	return remote.OpenS3(*c.S3, secret, nil)
}

// useRemote runs do with w as this machine's remote, and keeps it as the
// machine's remote. A machine keeps one remote: naming another is refused,
// not done silently.
//
// Found by the independent review: the folder was recorded before anything
// checked it, so a typo, or a share out of reach, bound the machine to it,
// and the right folder was refused from then on. The remote is now opened
// first, and checked by check when given; and if do fails, a remote that was
// not this machine's remote before is not kept. It is recorded before do
// runs, so a command stopped midway is finished by running it again. A
// bucket's secret, given again, replaces the one kept.
//
// root is the workspace root, for the workspace group alone: kept beside the
// record of the remote, and taken back with it.
func (s Station) useRemote(ctx context.Context, id *identity.Identity, w Where, root string, check func(context.Context, remote.Remote) error, do func(reconcile.Machine) error) error {
	want, err := w.config()
	if err != nil {
		return err
	}
	kept := false
	switch current, err := s.recorded(); {
	case err == nil && current.same(want):
		kept = true
	case err == nil:
		return fmt.Errorf("station: this machine already synchronizes its %s through %s", s.groupName(), current.where())
	case !errors.Is(err, ErrNotSetUp):
		return err
	}
	// Two groups never share a remote (design, step 8, item 4): the other
	// group's records would be read as this one's, or a request left where
	// nobody reads it, in a bucket that never deletes.
	// The class in the remote's mark is what refuses another group's remote
	// wherever it is reached from; this catches a remote named twice by
	// mistake before anything is asked of it (revision item 6).
	for _, o := range s.others() {
		switch other, err := o.recorded(); {
		case err == nil && want.sharesRemote(other):
			return fmt.Errorf("station: %s and the %s group's remote %s are one, or one holds the other: each group needs a remote of its own", w, o.groupName(), other.where())
		case errors.Is(err, ErrLeaving):
			return fmt.Errorf("station: the %s group's leave stopped midway; run it again to finish it first", o.groupName())
		case err != nil && !errors.Is(err, ErrNotSetUp):
			return err
		}
	}
	// A folder remote is never in another group's root; its own root keeps
	// clear of it when checked (checkRoot).
	if want.Folder != "" {
		for _, o := range s.others() {
			if !o.info().rooted {
				continue
			}
			if recorded, err := o.readRoot(o.rootPath()); err == nil && overlaps(want.Folder, recorded) {
				return fmt.Errorf("station: %s and the %s root %s hold one another: a remote is never in the files synchronized", w, o.groupName(), recorded)
			}
		}
	}
	if s.info().rooted {
		// The root may be named anew until this machine has a state for
		// the group; then it is the group's (revision item 5).
		if recorded, err := s.Root(); err == nil && recorded != root && reconcile.Joined(s.stateDir()) {
			return fmt.Errorf("station: this machine's %s root is %s, not %s; to change it, leave the %s group and set it up again", s.groupName(), recorded, root, s.groupName())
		}
	} else if root != "" {
		return fmt.Errorf("station: the %s group has no root", s.groupName())
	}
	secret := w.secretGiven()
	if want.S3 != nil && secret == "" && !kept {
		return errors.New("station: the secret of the bucket's access key is needed")
	}
	r, err := s.open(want, secret)
	if err != nil {
		return err
	}
	if check != nil {
		if err := check(ctx, r); err != nil {
			return err
		}
	} else if want.S3 != nil && secret != "" {
		// A secret given is tried before it replaces the one kept: found by
		// the independent review of the 14c5 fixes, an init run again with a
		// secret typed wrong replaced the good one, and every cycle was
		// refused from then on.
		if err := reconcile.CheckRemote(ctx, r, s.class()); remote.KeyRefused(err) {
			return err
		}
	}
	m := reconcile.Machine{Remote: r, Identity: id, State: s.stateDir(), Class: s.class()}
	// Suspected by the second independent review: with the record of the
	// remote lost and the state kept, another remote would be recorded, and
	// one remote's state used with another. Only the remote the state is of
	// may be recorded again.
	if !kept && reconcile.Joined(s.stateDir()) {
		if err := reconcile.StateMatches(ctx, m); err != nil {
			return fmt.Errorf("station: this machine keeps a state for a remote, and %s is not that remote: %w", w, err)
		}
	}
	if err := os.MkdirAll(s.syncDir(), 0o700); err != nil {
		return fmt.Errorf("station: %w", err)
	}
	err = s.record(want, secret, root, kept)
	if err == nil {
		err = do(m)
	}
	// What was recorded of a remote not this machine's before is taken
	// back whatever failed after the first of it was written: found by the
	// independent review of step 8b, a root that could not be written left
	// the remote recorded, and every other remote refused. A state made
	// meanwhile, as by another init through the same remote that won the
	// race, keeps the record: the machine is set up.
	if err != nil && !kept && !reconcile.Joined(s.stateDir()) {
		undo := []error{err}
		for _, path := range []string{s.configPath(), s.secretPath(), s.rootPath()} {
			if rmErr := os.Remove(path); rmErr != nil && !errors.Is(rmErr, fs.ErrNotExist) {
				undo = append(undo, fmt.Errorf("station: %s was not taken back: %w", path, rmErr))
			}
		}
		return errors.Join(undo...)
	}
	return err
}

// record keeps a bucket's secret when given, the record of the remote when
// it was not this machine's, and the workspace's root.
func (s Station) record(want config, secret, root string, kept bool) error {
	if want.S3 != nil && secret != "" {
		if err := identity.SaveSecret(s.secretPath(), secretPurpose, []byte(secret)); err != nil {
			return err
		}
	}
	if !kept {
		data, err := json.MarshalIndent(want, "", "  ")
		if err != nil {
			return fmt.Errorf("station: %w", err)
		}
		if err := atomicfile.Replace(s.configPath(), append(data, '\n')); err != nil {
			return err
		}
	}
	if s.info().rooted {
		data, err := json.MarshalIndent(rootRecord{Format: rootFormat, Root: root}, "", "  ")
		if err != nil {
			return fmt.Errorf("station: %w", err)
		}
		if err := atomicfile.Replace(s.rootPath(), append(data, '\n')); err != nil {
			return err
		}
	}
	return nil
}

// machine returns this machine as reconcile sees it.
func (s Station) machine(id *identity.Identity) (reconcile.Machine, error) {
	c, err := s.recorded()
	if err != nil {
		return reconcile.Machine{}, err
	}
	r, err := s.open(c, "")
	if err != nil {
		return reconcile.Machine{}, err
	}
	return reconcile.Machine{Remote: r, Identity: id, State: s.stateDir(), Class: s.class()}, nil
}

// Init makes w a remote, with this machine as its first member, and
// returns this machine's fingerprint.
func (s Station) Init(ctx context.Context, w Where) (string, error) {
	return s.initGroup(ctx, w, "")
}

func (s Station) initGroup(ctx context.Context, w Where, root string) (string, error) {
	if s.info().rooted != (root != "") {
		return "", errors.New("station: a group with a root is set up with it, and only such a group")
	}
	id, err := s.identity(true)
	if err != nil {
		return "", err
	}
	if err := s.useRemote(ctx, id, w, root, nil, func(m reconcile.Machine) error { return reconcile.Init(ctx, m) }); err != nil {
		return "", err
	}
	return id.Public().Fingerprint(), nil
}

// Request asks to let this machine into the remote w, and returns its id
// and fingerprint, for the person to read here and type on a member.
func (s Station) Request(ctx context.Context, w Where) (machine, fingerprint string, err error) {
	return s.requestGroup(ctx, w, "")
}

func (s Station) requestGroup(ctx context.Context, w Where, root string) (machine, fingerprint string, err error) {
	if s.info().rooted != (root != "") {
		return "", "", errors.New("station: a group with a root is joined with it, and only such a group")
	}
	id, err := s.identity(true)
	if err != nil {
		return "", "", err
	}
	var fp string
	check := func(ctx context.Context, r remote.Remote) error { return reconcile.CheckMade(ctx, r, s.class()) }
	err = s.useRemote(ctx, id, w, root, check, func(m reconcile.Machine) error {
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
	if s.class().Stored() {
		return fmt.Errorf("station: a %s group is joined with its group code", s.groupName())
	}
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

// Sync runs one cycle over Claude Code's memory, or only previews it. How a
// cycle went is kept, as the other groups' is, one that failed before it
// began too; but not one a person stopped, nor one that found another at it,
// which say nothing of the next.
func (s Station) Sync(ctx context.Context, p Policy, preview bool) (reconcile.Report, error) {
	if s.group != memoryGroup {
		return reconcile.Report{}, fmt.Errorf("station: this synchronizes memory, not the %s", s.groupName())
	}
	began := time.Now()
	r, err := s.syncMemory(ctx, p, preview)
	if !preview && ctx.Err() == nil && !errors.Is(err, ErrNotSetUp) && !errors.Is(err, lockfile.ErrHeld) {
		reconcile.KeepMemoryCycle(s.stateDir(), began, r, err)
	}
	return r, err
}

func (s Station) syncMemory(ctx context.Context, p Policy, preview bool) (reconcile.Report, error) {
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
	c, err := s.recorded()
	if err != nil {
		return Status{}, err
	}
	st, err := reconcile.Inspect(id, s.stateDir())
	if err != nil {
		return Status{}, err
	}
	return Status{Status: st, Remote: c.where().String()}, nil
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
