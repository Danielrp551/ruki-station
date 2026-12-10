package station

import (
	"context"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"strings"

	"github.com/Danielrp551/ruki-station/internal/claudestate"
	"github.com/Danielrp551/ruki-station/internal/reconcile"
)

// Versions and restore of the workspace (design, step 11, sub-step 11c).

// WorkspaceVersions returns what this machine knows of the versions of p, a
// path below the workspace root as the group names it, or a file below it
// as the operating system does; read from its state without the lock, as
// status is.
func (s Station) WorkspaceVersions(p string) (reconcile.PathVersions, error) {
	ws := s.rooted()
	id, err := ws.identity(false)
	if err != nil {
		return reconcile.PathVersions{}, err
	}
	root, err := s.Root()
	if err != nil {
		return reconcile.PathVersions{}, err
	}
	rel, err := belowRoot(ws.groupName(), root, p)
	if err != nil {
		return reconcile.PathVersions{}, err
	}
	return reconcile.Versions(id, ws.stateDir(), rel, WorkspaceBlobLimit)
}

// RestoreWorkspace writes the version of p whose id begins with version: in
// place, or to the file to when it is set (reconcile.Restore), after the
// root's checks.
func (s Station) RestoreWorkspace(ctx context.Context, p, version, to string) (reconcile.RestoreReport, error) {
	m, policy, rel, err := s.restoring(p)
	if err != nil {
		return reconcile.RestoreReport{}, err
	}
	if to != "" {
		abs, err := filepath.Abs(to)
		if err != nil {
			return reconcile.RestoreReport{}, err
		}
		policy.To = abs
	}
	var r reconcile.RestoreReport
	err = s.asPerson(ctx, nil, func() error {
		var err error
		r, err = reconcile.Restore(ctx, m, policy, rel, version)
		return err
	})
	return r, err
}

// RestoreHeldWorkspace puts back this machine's versions over the files
// below folder ("" for the root) the caps held (reconcile.RestoreHeld).
func (s Station) RestoreHeldWorkspace(ctx context.Context, folder string) (reconcile.RestoreReport, error) {
	m, policy, rel, err := s.restoring(folder)
	if err != nil {
		return reconcile.RestoreReport{}, err
	}
	var r reconcile.RestoreReport
	err = s.asPerson(ctx, nil, func() error {
		var err error
		r, err = reconcile.RestoreHeld(ctx, m, policy, rel)
		return err
	})
	return r, err
}

// RestoreDeletedWorkspace brings back the files below folder whose versions
// end in deletions (reconcile.RestoreDeleted).
func (s Station) RestoreDeletedWorkspace(ctx context.Context, folder string) (reconcile.RestoreReport, error) {
	m, policy, rel, err := s.restoring(folder)
	if err != nil {
		return reconcile.RestoreReport{}, err
	}
	var r reconcile.RestoreReport
	err = s.asPerson(ctx, nil, func() error {
		var err error
		r, err = reconcile.RestoreDeleted(ctx, m, policy, rel)
		return err
	})
	return r, err
}

// restoring returns this machine's workspace member, the policy of a restore
// into its root once the root's checks pass, and p below the root.
func (s Station) restoring(p string) (reconcile.Machine, reconcile.RestorePolicy, string, error) {
	ws := s.rooted()
	m, err := ws.member()
	if err != nil {
		return reconcile.Machine{}, reconcile.RestorePolicy{}, "", err
	}
	root, err := s.Root()
	if err != nil {
		return reconcile.Machine{}, reconcile.RestorePolicy{}, "", err
	}
	// The root as a cycle judges it: a folder above it may have become a
	// repository, a profile may lead into it (step 8b).
	if _, err := ws.checkRoot(root, ws.recordedFolders()...); err != nil {
		return reconcile.Machine{}, reconcile.RestorePolicy{}, "", err
	}
	rel, err := belowRoot(ws.groupName(), root, p)
	if err != nil {
		return reconcile.Machine{}, reconcile.RestorePolicy{}, "", err
	}
	// Never into this program's folders, memory's or a remote's, each judged
	// by where it finally leads, through junctions (found by the independent
	// review of step 11c: only this program's was refused, and a --to
	// through a junction into the root was taken for one outside it).
	return m, reconcile.RestorePolicy{Root: root, BlobLimit: WorkspaceBlobLimit, Refused: s.ownFolders(ws.recordedFolders()...),
		RealPath: claudestate.RealPath}, rel, nil
}

// errNotBelowRoot is a path asked for that is not below the workspace root;
// below another group's, it is said in that group's words (notBelowRoot).
var errNotBelowRoot = errors.New("station: not below the workspace root")

// notBelowRoot is errNotBelowRoot for the group name names.
type notBelowRoot struct{ name string }

func (e notBelowRoot) Error() string { return "station: not below the " + e.name + " root" }

func (notBelowRoot) Is(target error) bool { return target == errNotBelowRoot }

// belowRoot returns p as the group names a path below root: p itself, with
// "/", when it is relative; an absolute p must be root or below it.
func belowRoot(name, root, p string) (string, error) {
	if filepath.IsAbs(p) {
		rel, err := filepath.Rel(root, p)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return "", fmt.Errorf("%w: %s (the root is %s)", notBelowRoot{name}, p, root)
		}
		p = rel
	}
	p = path.Clean(filepath.ToSlash(p))
	if p == "." {
		return "", nil
	}
	if p == ".." || strings.HasPrefix(p, "../") {
		return "", fmt.Errorf("%w: %s", notBelowRoot{name}, p)
	}
	return p, nil
}
