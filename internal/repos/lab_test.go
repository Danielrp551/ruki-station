package repos

import (
	"encoding/pem"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// lab is a git server of the test's own, over https on this machine (design
// 83, "How it is proved"; 84, S10: never file://): git http-backend behind
// Go's CGI handler and a certificate of its own, which git is told by
// GIT_SSL_CAINFO. Owners stand for what GitHub answers: private-org asks
// for a password (401), gone-org has nothing (404), slow-org never answers;
// any other is served.
type lab struct {
	base     string
	projects string
	cert     string
	closed   chan struct{}
	// pushes counts the requests of a push that reached the lab.
	pushes atomic.Int32
}

// labOwners are the made-up owners of the lab.
const (
	privateOwner = "private-org"
	goneOwner    = "gone-org"
	slowOwner    = "slow-org"
)

// labTime is what a lab clone that must end well is given: the lab's git
// over CGI is slow on a loaded runner, where one took more than a minute
// (the CI of 3d96ce1). The clones that must run out of time are given less.
const labTime = 5 * time.Minute

func newLab(t *testing.T) *lab {
	t.Helper()
	gitExe, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git here")
	}
	out, err := exec.CommandContext(t.Context(), gitExe, "--exec-path").Output()
	if err != nil {
		t.Skip("git says no exec path")
	}
	backend := filepath.Join(strings.TrimSpace(string(out)), "git-http-backend")
	if runtime.GOOS == "windows" {
		backend += ".exe"
	}
	if _, err := os.Stat(backend); err != nil {
		t.Skip("this git has no http-backend")
	}
	l := &lab{projects: t.TempDir(), closed: make(chan struct{})}
	cgiHandler := &cgi.Handler{Path: gitExe, Args: []string{"http-backend"},
		Env: []string{"GIT_PROJECT_ROOT=" + l.projects, "GIT_HTTP_EXPORT_ALL=1", "GIT_CONFIG_NOSYSTEM=1"}}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.RawQuery, "git-receive-pack") || strings.HasSuffix(r.URL.Path, "/git-receive-pack") {
			l.pushes.Add(1)
		}
		switch {
		case strings.HasPrefix(r.URL.Path, "/"+privateOwner+"/"):
			if user, pass, ok := r.BasicAuth(); !ok || user != "reader" || pass != "lab-only" {
				w.Header().Set("WWW-Authenticate", `Basic realm="lab"`)
				http.Error(w, "Authentication required", http.StatusUnauthorized)
				return
			}
		case strings.HasPrefix(r.URL.Path, "/"+goneOwner+"/"):
			http.NotFound(w, r)
			return
		case strings.HasPrefix(r.URL.Path, "/"+slowOwner+"/"):
			select {
			case <-r.Context().Done():
			case <-l.closed:
			}
			return
		}
		cgiHandler.ServeHTTP(w, r)
	}))
	t.Cleanup(func() {
		close(l.closed)
		srv.Close()
	})
	l.base = srv.URL
	l.cert = filepath.Join(t.TempDir(), "lab.pem")
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	if err := os.WriteFile(l.cert, pemBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	return l
}

// gitConfig is a configuration of git's of the test's own: nothing of this
// machine's (no credential helper of the owner's, no hooks), with more lines.
func gitConfig(t *testing.T, lines ...string) string {
	t.Helper()
	text := "[user]\n\tname = Lab\n\temail = lab@example.org\n[init]\n\tdefaultBranch = main\n[commit]\n\tgpgsign = false\n[core]\n\tautocrlf = false\n"
	if runtime.GOOS == "windows" {
		text += "[http]\n\tsslBackend = openssl\n"
	}
	text += strings.Join(lines, "\n") + "\n"
	file := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return file
}

// isolated is the environment of a git of the test's: its own configuration,
// none of the system's.
func isolated(global string) []string {
	return []string{"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + global, "GIT_AUTHOR_DATE=2026-12-24T10:00:00Z",
		"GIT_COMMITTER_DATE=2026-12-24T10:00:00Z"}
}

// git is the hardened git the lab's clones run, with configuration lines
// of the test's (a credential helper), and asked written to a file.
func (l *lab) git(t *testing.T, asked string, lines ...string) Git {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	env := append(isolated(gitConfig(t, lines...)), "GIT_SSL_CAINFO="+l.cert, askedEnv+"="+asked)
	return Git{Askpass: exe, env: env}
}

// plainGit runs a git of the test's own, to make what the lab serves and the
// trees a scan reads.
func plainGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	cmd.Env = append(cleanEnv(), isolated(testConfig(t))...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
	}
	return string(out)
}

var labConfigs sync.Map

// testConfig is one configuration file for a test's plain git.
func testConfig(t *testing.T) string {
	if f, ok := labConfigs.Load(t); ok {
		return f.(string)
	}
	f := gitConfig(t)
	labConfigs.Store(t, f)
	t.Cleanup(func() { labConfigs.Delete(t) })
	return f
}

func cleanEnv() []string {
	var out []string
	for _, v := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(v), "GIT_") {
			out = append(out, v)
		}
	}
	return out
}

// serve makes a repository the lab serves as owner/name, with files.
func (l *lab) serve(t *testing.T, owner, name string, files map[string]string) {
	t.Helper()
	work := t.TempDir()
	plainGit(t, work, "init", "-q")
	for p, content := range files {
		full := filepath.Join(work, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	plainGit(t, work, "add", "-A")
	plainGit(t, work, "commit", "-q", "-m", "first")
	dir := filepath.Join(l.projects, owner)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	plainGit(t, dir, "clone", "-q", "--bare", work, name+".git")
}
