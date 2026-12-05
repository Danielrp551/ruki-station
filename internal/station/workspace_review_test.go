package station

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/claudestate"
	"github.com/Danielrp551/ruki-station/internal/lockfile"
	"github.com/Danielrp551/ruki-station/internal/remote/s3fake"
	"github.com/Danielrp551/ruki-station/internal/workspace"
)

// Found by the independent review of step 8b, fixed since: A profile's projects folder is often a junction to one
// folder all profiles share (claudestate.RealPath: "every Claude Code profile
// on the machine this was written for shares its projects folder through
// one"); memory's group keeps the files where it leads. checkRoot keeps the
// root clear of ~/.claude and ~/.claude-* by name only, so a root holding the
// folder the projects lead to is taken, and memory's files are kept by the
// workspace group's scan too.
func TestARootHoldingAProfilesRealProjectsIsRefused(t *testing.T) {
	t.Parallel()
	s := machineAt(t)
	shared := filepath.Join(t.TempDir(), "claude-data")
	real := filepath.Join(shared, "projects")
	note := filepath.Join(real, "C--src-app", "memory", "MEMORY.md")
	if err := os.MkdirAll(filepath.Dir(note), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(note, []byte("memory's own\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	profile := filepath.Join(s.UserHome, ".claude-work")
	if err := os.MkdirAll(profile, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(profile, "settings.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	folderLink(t, filepath.Join(profile, "projects"), real)
	// Memory's tree reads the profile's projects where the link leads.
	profiles, err := claudestate.Profiles(s.UserHome)
	if err != nil {
		t.Fatal(err)
	}
	if dirs := claudestate.ProjectsDirs(profiles); !slices.ContainsFunc(dirs, func(d string) bool { return holds(d, real) && holds(real, d) }) {
		t.Fatalf("memory's projects folders are %v, not %s", dirs, real)
	}
	if _, err := s.InitWorkspace(ctx, Folder(t.TempDir()), shared); err == nil {
		t.Errorf("a workspace root at %s, holding the projects folder memory keeps (%s), was taken", shared, real)
		if scan, err := (workspace.Scanner{Root: shared, MaxSize: 1 << 20}).Scan(ctx, workspace.Scan{}); err == nil {
			t.Logf("  and its scan keeps %v", scan.Files)
		}
	}
}

// Found by the independent review of step 8b, fixed since: On Windows, filepath.EvalSymlinks no longer follows a
// junction (Go 1.23), and holds compares identities only along the lexical
// path's ancestors: a root reached through a junction that leads inside a
// Claude Code profile is neither the profile nor below it by either test,
// and workspace.CheckRoot judges only the lexical ancestors. It is taken.
func TestARootThroughAJunctionIntoClaudeCodeIsRefused(t *testing.T) {
	t.Parallel()
	s := machineAt(t)
	key := filepath.Join(projects(s), "C--src-app")
	if err := os.MkdirAll(filepath.Join(key, "memory"), 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "notes")
	folderLink(t, link, projects(s))
	root := filepath.Join(link, "C--src-app")
	if _, err := s.InitWorkspace(ctx, Folder(t.TempDir()), root); err == nil {
		t.Errorf("a workspace root at %s, which is %s, inside Claude Code's folder, was taken", root, key)
	}
}

// Found by the independent review of step 8b, fixed since: useRemote writes remote.json, then root.json, and takes
// both back only when do fails: a root.json that cannot be written leaves
// the record of the remote behind, with no root and no state. The machine
// then "already synchronizes its workspace through" a remote whose init
// failed, and status says its root is not recorded.
func TestARootNotWrittenLeavesNothingRecorded(t *testing.T) {
	t.Parallel()
	s := machineAt(t)
	ws := s.Workspace()
	// Something keeps root.json from being written: here a folder in its
	// place; a full disk or a scanner holding the folder does as well.
	if err := os.MkdirAll(filepath.Join(ws.rootPath(), "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := s.InitWorkspace(ctx, Folder(t.TempDir()), workspaceRoot(t)); err == nil {
		t.Fatal("init wrote its root where it could not")
	}
	if _, err := os.Stat(ws.configPath()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a failed init left the record of its remote: %v", err)
		if _, err := s.InitWorkspace(ctx, Folder(t.TempDir()), workspaceRoot(t)); err != nil {
			t.Logf("  and another remote is now refused: %v", err)
		}
	}
}

// From the independent review of step 8b, a check that holds: memory's remote named again by
// another spelling of the same endpoint (localhost for 127.0.0.1, as the PC
// reaches its own server) passes the overlap check, which compares
// spellings; the class in the mark refuses it, and nothing is put there.
func TestTheMarkRefusesMemorysRemoteByAnotherSpelling(t *testing.T) {
	t.Parallel()
	f, c := fakeBucket(t)
	laptop, pc := machineAt(t), machineAt(t)
	if _, err := laptop.Init(ctx, Bucket(prefixed(c, "g1/"), s3fake.Secret)); err != nil {
		t.Fatal(err)
	}
	alias := prefixed(c, "g1/")
	alias.Endpoint = strings.Replace(c.Endpoint, "127.0.0.1", "localhost", 1)
	if endpoint(alias.Endpoint) == endpoint(c.Endpoint) {
		t.Fatal("the spellings compare equal")
	}
	var puts atomic.Int64
	f.Fault = func(_ http.ResponseWriter, r *http.Request, _ []byte) bool {
		if r.Method == http.MethodPut {
			puts.Add(1)
		}
		return false
	}
	if _, err := laptop.InitWorkspace(ctx, Bucket(alias, s3fake.Secret), workspaceRoot(t)); err == nil {
		t.Error("a workspace group made at memory's remote by another spelling")
	} else {
		t.Logf("init: %v", err)
	}
	if _, _, err := pc.RequestWorkspace(ctx, Bucket(alias, s3fake.Secret), workspaceRoot(t)); err == nil {
		t.Error("a workspace request at memory's remote by another spelling")
	} else {
		t.Logf("request: %v", err)
	}
	if n := puts.Load(); n != 0 {
		t.Errorf("%d objects put at memory's remote", n)
	}
	for _, s := range []Station{laptop, pc} {
		for _, p := range []string{s.Workspace().configPath(), s.Workspace().secretPath(), s.Workspace().rootPath()} {
			if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("%s kept: %v", p, err)
			}
		}
	}
}

// From the independent review of step 8b, a check that holds: a workspace leave stopped midway
// (its mark left in the workspace folder) leaves memory's cycle going, and
// memory's status as it was.
func TestAHalfLeftWorkspaceLeavesMemoryGoing(t *testing.T) {
	t.Parallel()
	laptop, pc := machineAt(t), machineAt(t)
	bothGroups(t, laptop, pc)
	ws := pc.Workspace()
	mark, err := json.Marshal(leaving{Dir: filepath.Join(ws.leftDir(), "20261205T120000Z")})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ws.leavingPath(), mark, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := pc.Sync(ctx, DefaultPolicy(), false); err != nil {
		t.Errorf("memory's cycle beside a half-left workspace group: %v", err)
	}
	if _, err := pc.Status(); err != nil {
		t.Errorf("memory's status beside a half-left workspace group: %v", err)
	}
}

// Whether memory's group still has a machine is told while memory's cycle
// holds its lock a moment, waited for: found by the independent review of
// step 8b, a held lock read as a no, and a workspace leave that took a
// machine away said nothing of memory still having it.
func TestListsWaitsForMemorysCycle(t *testing.T) {
	t.Parallel()
	laptop, pc := machineAt(t), machineAt(t)
	bothGroups(t, laptop, pc)
	id, err := pc.identity(false)
	if err != nil {
		t.Fatal(err)
	}
	if has, err := laptop.Lists(id.Machine); err != nil || !has {
		t.Fatalf("memory's group lists %s: %v, %v", id.Machine, has, err)
	}
	l, err := lockfile.Acquire(filepath.Join(laptop.stateDir(), "lock")) // as a memory cycle holds it
	if err != nil {
		t.Fatal(err)
	}
	released := make(chan error, 1)
	go func() {
		time.Sleep(time.Second)
		released <- l.Release()
	}()
	has, err := laptop.Lists(id.Machine)
	if rerr := <-released; rerr != nil {
		t.Fatal(rerr)
	}
	if err != nil || !has {
		t.Errorf("while memory's cycle held its lock, memory's group lists %s: %v, %v", id.Machine, has, err)
	}
}
