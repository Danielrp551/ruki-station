package repos

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/workspace"
)

// write puts files below root.
func write(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for p, content := range files {
		full := filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// repoAt makes a repository with a commit at rel below root.
func repoAt(t *testing.T, root, rel string) string {
	t.Helper()
	dir := filepath.Join(root, filepath.FromSlash(rel))
	write(t, dir, map[string]string{"README.md": "# " + rel + "\n"})
	plainGit(t, dir, "init", "-q")
	plainGit(t, dir, "add", "-A")
	plainGit(t, dir, "commit", "-q", "-m", "first")
	return dir
}

// link makes a link at from to to: a junction on Windows, which needs no
// privilege. It says whether it could.
func link(t *testing.T, to, from string) bool {
	t.Helper()
	if runtime.GOOS == "windows" {
		return exec.CommandContext(t.Context(), "cmd", "/c", "mklink", "/J", from, to).Run() == nil
	}
	return os.Symlink(to, from) == nil
}

// laptopTree is a root as the laptop's has them (82): repositories of several
// shapes, nested ones, and what a scan leaves out.
func laptopTree(t *testing.T) (root string, rules workspace.Rules, junction bool) {
	t.Helper()
	root = t.TempDir()
	write(t, root, map[string]string{".rukiignore": "ignored/\n", "work/notes/plan.md": "x\n", "work/browser/Local State": "{}"})
	api := repoAt(t, root, "work/api")
	plainGit(t, api, "remote", "add", "origin", "https://someone@github.com/example-org/api.git")
	plainGit(t, api, "config", "remote.origin.pushurl", "no_push")
	plainGit(t, api, "config", "user.name", "Some One")
	plainGit(t, api, "config", "user.email", "some.one@example.org")
	plainGit(t, api, "update-ref", "refs/remotes/origin/main", "HEAD")
	write(t, api, map[string]string{"a.txt": "a\n"})
	plainGit(t, api, "add", "a.txt")
	plainGit(t, api, "commit", "-q", "-m", "not pushed")
	plainGit(t, api, "branch", "claude/agent-work")
	plainGit(t, api, "checkout", "-q", "claude/agent-work")
	write(t, api, map[string]string{"b.txt": "b\n"})
	plainGit(t, api, "add", "b.txt")
	plainGit(t, api, "commit", "-q", "-m", "an agent's")
	plainGit(t, api, "checkout", "-q", "main")
	write(t, api, map[string]string{"a.txt": "stashed\n"})
	plainGit(t, api, "stash", "-q")
	write(t, api, map[string]string{"a.txt": "changed\n"})
	inner := repoAt(t, root, "work/api/inner")
	plainGit(t, inner, "remote", "add", "origin", "https://github.com/example-org/inner")
	repoAt(t, root, "work/api/node_modules/pkg")
	repoAt(t, root, "work/infra/.terraform/modules/m")
	repoAt(t, root, "work/.claude/worktrees/agent")
	repoAt(t, root, "ignored/r")
	repoAt(t, root, "work/norem")
	ssh := repoAt(t, root, "work/ssh")
	plainGit(t, ssh, "remote", "add", "origin", "git@github.com:example-org/ssh.git")
	fork := repoAt(t, root, "work/fork")
	plainGit(t, fork, "remote", "add", "upstream", "https://github.com/example-org/fork")
	plainGit(t, fork, "remote", "add", "mine", "https://github.com/someone/fork")
	plainGit(t, api, "worktree", "add", "-q", "-b", "named", filepath.Join(root, "work", "wt"))
	empty := filepath.Join(root, "work", "empty")
	if err := os.MkdirAll(empty, 0o700); err != nil {
		t.Fatal(err)
	}
	plainGit(t, empty, "init", "-q")
	junction = link(t, filepath.Join(root, "work"), filepath.Join(root, "link"))
	data, err := os.ReadFile(filepath.Join(root, ".rukiignore"))
	if err != nil {
		t.Fatal(err)
	}
	rules, errs := workspace.ParseRules(data)
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	return root, rules, junction
}

func scanGit(t *testing.T) Git {
	return Git{Askpass: "fails", env: isolated(testConfig(t))}
}

// A scan finds every repository below the root, the nested ones too, and
// leaves out what a tool made, the agents' worktrees, a worktree, a .git
// with no commit, what the ignore file ignores; it never follows a link;
// and it keeps what the record must: the fetch URL with no user, the push
// guard, the local user, what is not pushed but the agents' branches.
func TestScanFindsWhatTheRecordKeeps(t *testing.T) {
	root, rules, junction := laptopTree(t)
	found, err := Scanner{Root: root, Rules: rules, Git: scanGit(t)}.Scan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, r := range found.Repos {
		paths = append(paths, r.Path)
	}
	want := []string{"work/api", "work/api/inner", "work/fork", "work/norem", "work/ssh"}
	if !slices.Equal(paths, want) {
		t.Fatalf("the scan found %v, not %v (left %v, problems %v)", paths, want, found.Left, found.Problems)
	}
	if !found.Complete || len(found.Problems) > 0 {
		t.Errorf("the scan is not whole: %v %v", found.Complete, found.Problems)
	}
	if len(found.Left) != 1 || !strings.HasPrefix(found.Left[0], "work/empty") {
		t.Errorf("left out: %v", found.Left)
	}
	if junction && !slices.Contains(found.Unreached, "link") {
		t.Errorf("the link is not said unreached: %v", found.Unreached)
	}
	api := found.Repos[0]
	if api.URL != "https://github.com/example-org/api" || api.Remote != "" || !api.NoPush || api.Name != "Some One" ||
		api.Email != "some.one@example.org" || api.By != ByOwner {
		t.Errorf("the repository is kept as %+v", api)
	}
	if api.Commits != 1 || api.Stashes != 1 || !api.Changed {
		t.Errorf("what is not pushed is %d commits, %d stashes, changed %v: want 1, 1, true (the agent's branch left out)", api.Commits, api.Stashes, api.Changed)
	}
	if api.Git <= 0 || api.Tree <= 0 {
		t.Errorf("its sizes are %d and %d", api.Git, api.Tree)
	}
	byPath := map[string]Repo{}
	for _, r := range found.Repos {
		byPath[r.Path] = r
	}
	if r := byPath["work/norem"]; r.URL != "" || r.Remote != RemoteNone || r.Commits != 1 {
		t.Errorf("a repository with no remote is kept as %+v", r)
	}
	for _, p := range []string{"work/ssh", "work/fork"} {
		if r := byPath[p]; r.URL != "" || r.Remote != RemoteOther {
			t.Errorf("%s is kept as %+v", p, r)
		}
	}
	data, err := Record{Machine: machineA, At: 1, Repos: found.Repos}.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "someone@") || strings.Contains(string(data), "no_push") || strings.Contains(string(data), "claude/") {
		t.Errorf("the record holds what it must not:\n%s", data)
	}
}

// A scan stopped at its time is not whole: nothing is taken for gone.
func TestScanCutAtItsTime(t *testing.T) {
	root := t.TempDir()
	repoAt(t, root, "a")
	found, err := Scanner{Root: root, Git: scanGit(t), Until: time.Now().Add(-time.Second)}.Scan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if found.Complete {
		t.Error("a scan past its time says it is whole")
	}
}

// What is at a path of another machine's record, as the workspace's writer
// reaches it.
func TestLook(t *testing.T) {
	root, rules, junction := laptopTree(t)
	l := Looker{Root: root, Rules: rules, Git: scanGit(t)}
	api := Remote{Owner: "example-org", Name: "api"}
	cases := map[string]struct {
		path    string
		want    Here
		missing string
	}{
		"the same repository":        {"work/api", Same, ""},
		"by another case":            {"Work/api", Else, ""},
		"a folder of work":           {"work/notes", Else, ""},
		"a file":                     {"work/notes/plan.md", Else, ""},
		"a repository of no remote":  {"work/norem", Else, ""},
		"inside a repository":        {"work/api/inner2", Free, ""},
		"below a folder a tool made": {"work/api/node_modules/x", Fenced, ""},
		"below a secret folder":      {"work/secrets/x", Fenced, ""},
		"below a browser's profile":  {"work/browser/x", Fenced, ""},
		"below a worktree":           {"work/wt/x", Fenced, ""},
		"below what is ignored":      {"ignored/x", Fenced, ""},
		"below a machine's own":      {"work/.claude/x", Fenced, ""},
		"free, its folders missing":  {"new/deep/x", Free, "new"},
		"free":                       {"work/x", Free, ""},
		"a path no machine holds":    {"work/con", Fenced, ""},
	}
	t.Logf("a link was made: %v", junction)
	if junction {
		cases["through a junction"] = struct {
			path    string
			want    Here
			missing string
		}{"link/x", Fenced, ""}
	}
	for name, c := range cases {
		got := l.Look(context.Background(), c.path, api)
		if got.Here != c.want || got.Missing != c.missing {
			t.Errorf("%s: %s is %+v, not %v (missing %q)", name, c.path, got, c.want, c.missing)
		}
	}
	if got := l.Look(context.Background(), "work/api", Remote{Owner: "example-org", Name: "other"}); got.Here != Else {
		t.Errorf("a repository of another remote is %+v", got)
	}
}
