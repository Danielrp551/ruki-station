package repos

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"
)

// AskpassEnv is the variable that, set to 1, makes this program end at once
// with a failure, saying nothing: it is the askpass git is given, so that git,
// ssh and whatever asks through them get no answer and nothing shows (84,
// B4). The environment says it, not an argument: git gives an askpass the
// prompt as its only argument.
const AskpassEnv = "RUKI_STATION_ASKPASS" //nolint:gosec // G101: a variable's name, no credential

// Git runs this machine's git with nothing able to ask the owner, nor to run
// a program a repository or another machine names (84, B4 and S4), in a
// process tree that ends whole: a time out ends git and every program it
// started (git-remote-https, the credential helper).
type Git struct {
	// Program is git, by its path or its name on the PATH ("" is "git").
	Program string
	// Hooks is an empty folder of this program's, given as core.hooksPath,
	// so that no hook runs: a global core.hooksPath, or hooks in a
	// template, would run post-checkout at the end of a clone.
	Hooks string
	// Askpass is a program that fails at once: this program, run with
	// AskpassEnv set.
	Askpass string
	// Console is set in the owner's own console: there the credential helper
	// may ask, once per account, where the owner can answer (D16-6), and git
	// may show what it does. Nothing else is set otherwise.
	Console bool
	// env is more of the environment, after what is taken out: a test's way
	// to its own server's certificate and its own configuration.
	env []string
}

// Result is what a git run said.
type Result struct {
	Out, Err []byte
	// Code is its exit code; TimedOut tells it was ended at its deadline.
	Code     int
	TimedOut bool
}

// maxOut bounds what a run's output is kept of: past it the run is a
// failure. A listing of every file of the largest repository measured (82:
// 11,903 files in all) is far below.
const maxOut = 64 << 20

// ErrGit reports a git that could not be run, or that ended in a way that
// says nothing: no exit code.
var ErrGit = errors.New("repos: git did not run")

// Run runs git in dir with args, for at most timeout, or until ctx ends.
func (g Git) Run(ctx context.Context, dir string, timeout time.Duration, args ...string) (Result, error) {
	return g.RunIn(ctx, dir, timeout, nil, args...)
}

// RunIn is Run with stdin given to git.
func (g Git) RunIn(ctx context.Context, dir string, timeout time.Duration, stdin []byte, args ...string) (Result, error) {
	ctx, stop := context.WithTimeout(ctx, timeout)
	defer stop()
	program := g.Program
	if program == "" {
		program = "git"
	}
	// Not ended by the context alone, which would end git and leave what it
	// started: the whole tree is ended below, by its job.
	cmd := exec.Command(program, slices.Concat(g.with(), args)...) //nolint:noctx // ctx ends the tree below
	cmd.Dir, cmd.Env = dir, g.environ()
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		return Result{}, fmt.Errorf("%w: %w", ErrGit, err)
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		_ = outR.Close()
		_ = outW.Close()
		return Result{}, fmt.Errorf("%w: %w", ErrGit, err)
	}
	cmd.Stdout, cmd.Stderr = outW, errW
	tree, err := startWhole(cmd, !g.Console)
	// The child has its own ends now; ours are closed, so that the readers
	// end when the last program that holds them does.
	_ = outW.Close()
	_ = errW.Close()
	if err != nil {
		_ = outR.Close()
		_ = errR.Close()
		return Result{}, fmt.Errorf("%w: %w", ErrGit, err)
	}
	out, errOut := reader(outR), reader(errR)
	waited := make(chan error, 1)
	go func() { waited <- cmd.Wait() }()
	var res Result
	select {
	case err = <-waited:
	case <-ctx.Done():
		res.TimedOut = true
		_ = tree.kill()
		err = <-waited
	}
	// What git started and left behind ends with it.
	tree.close()
	res.Out, res.Err = out.done(), errOut.done()
	var exit *exec.ExitError
	switch {
	case res.TimedOut:
		return res, fmt.Errorf("%w: it did not end within %v", ErrGit, timeout)
	case errors.As(err, &exit):
		res.Code = exit.ExitCode()
	case err != nil:
		return res, fmt.Errorf("%w: %w", ErrGit, err)
	}
	if out.over || errOut.over {
		return res, fmt.Errorf("%w: it said more than %d bytes", ErrGit, maxOut)
	}
	if res.Code < 0 {
		return res, fmt.Errorf("%w: it was ended", ErrGit)
	}
	return res, nil
}

// with is what every run is given before its own arguments: nothing that a
// repository's configuration or the machine's would have run for git.
func (g Git) with() []string {
	hooks := g.Hooks
	if hooks == "" {
		hooks = os.DevNull
	}
	return []string{
		"-c", "core.fsmonitor=false",
		"-c", "core.hooksPath=" + hooks,
		// What a clone writes reaches the disk before it is put in place:
		// a power cut must not leave a repository of zeros (84, S5).
		"-c", "core.fsync=all",
		"-c", "core.fsyncMethod=fsync",
		"-c", "submodule.recurse=false",
		"-c", "protocol.version=2",
	}
}

// environ is this process's environment, without what says something of
// another repository or of how to ask, and with what keeps git from asking,
// from fetching what is missing, and from following anything but https.
func (g Git) environ() []string {
	env := slices.DeleteFunc(os.Environ(), func(v string) bool {
		k, _, _ := strings.Cut(v, "=")
		k = strings.ToUpper(k)
		return strings.HasPrefix(k, "GIT_") || strings.HasPrefix(k, "GCM_") || k == "SSH_ASKPASS" ||
			k == "SSH_ASKPASS_REQUIRE" || k == "LC_ALL" || k == "LANGUAGE" || strings.EqualFold(k, AskpassEnv)
	})
	env = append(env,
		// git's words, read to tell one failure from another, are its own.
		"LC_ALL=C", "LANGUAGE=C",
		"GIT_ALLOW_PROTOCOL=https",
		"GIT_OPTIONAL_LOCKS=0",
		"GIT_NO_LAZY_FETCH=1",
		// Files kept by Git LFS stay pointers: their download is outside
		// any budget, with credentials asked in a way of its own (84, S4).
		"GIT_LFS_SKIP_SMUDGE=1",
	)
	if !g.Console {
		env = append(env,
			"GIT_TERMINAL_PROMPT=0",
			"GIT_ASKPASS="+g.Askpass,
			"SSH_ASKPASS="+g.Askpass,
			"SSH_ASKPASS_REQUIRE=force",
			AskpassEnv+"=1",
			"GCM_INTERACTIVE=never",
			"GCM_GUI_PROMPT=false",
		)
	}
	return append(env, g.env...)
}

// capped keeps what a reader gives, up to maxOut.
type capped struct {
	buf  bytes.Buffer
	over bool
	end  chan struct{}
	r    io.ReadCloser
}

func reader(r io.ReadCloser) *capped {
	c := &capped{end: make(chan struct{}), r: r}
	go func() {
		defer close(c.end)
		chunk := make([]byte, 32<<10)
		for {
			n, err := r.Read(chunk)
			if n > 0 {
				if c.buf.Len()+n > maxOut {
					c.over = true
				} else {
					c.buf.Write(chunk[:n])
				}
			}
			if err != nil {
				return
			}
		}
	}()
	return c
}

// done waits for the end of what is read, a moment at most once the tree
// is ended, and returns it.
func (c *capped) done() []byte {
	select {
	case <-c.end:
	case <-time.After(5 * time.Second):
		_ = c.r.Close()
		<-c.end
	}
	_ = c.r.Close()
	return c.buf.Bytes()
}
