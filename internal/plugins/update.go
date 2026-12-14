package plugins

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/claudestate"
)

// Claude is Claude Code, as it is asked for what only it does with a plugin.
type Claude struct {
	// Exe is the program, by its absolute path.
	Exe string
	// Dir is a folder of this program's own, for what a call needs.
	Dir string
	// Env is what it runs with beside the environment, and Most how long one
	// call is waited for; ten minutes for none.
	Env  []string
	Most time.Duration
	// Clone is how long it may take to fetch one repository; its own two
	// minutes for none.
	Clone time.Duration
}

// over is what a call works over: the profile whose folder is dir, "" for the
// default one's; or, with settings of the call's own, that profile's plugins
// folder alone.
type over struct {
	dir      string
	settings []byte
}

// Least is the first build whose plugin commands this rests on: before it one
// could lose a login it was renewing, lose another's record, leave a part of
// a plugin as the whole, or wait for git without end (design 38, "Leveling").
const Least = "2.1.341"

// Enough tells whether version, as the program says it, is that one or later.
func Enough(version string) bool {
	v, ok := numbers(version)
	least, _ := numbers(Least)
	if !ok {
		return false
	}
	for i := range v {
		if v[i] != least[i] {
			return v[i] > least[i]
		}
	}
	return true
}

func numbers(version string) (out [3]int, ok bool) {
	parts := strings.Split(version, ".")
	if len(parts) != len(out) {
		return out, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return out, false
		}
		out[i] = n
	}
	return out, true
}

// ID is a plugin's id as it may be said, and given to a command: the names of
// the plugin and of its marketplace are others'.
var ID = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,63}@[A-Za-z0-9_][A-Za-z0-9._-]{0,63}$`)

var (
	// ErrID reports an id that is none.
	ErrID = errors.New("plugins: it is no plugin's id: name@marketplace")
	// ErrUnderWay reports a call that was not waited for to its end. It goes
	// on by itself, and the next one finds what it did.
	ErrUnderWay = errors.New("plugins: Claude Code is still at it, and is let finish by itself")
	// ErrNotBegun reports a call that did not begin: nothing is known of what
	// it was for.
	ErrNotBegun = errors.New("plugins: Claude Code could not be run")
)

// NoAnswer and NoReason are the codes of a call that said nothing this knows,
// and of one that did not say why it failed.
const (
	NoAnswer = "no_answer"
	NoReason = "no_reason"
)

// Failed is a call that Claude Code says it could not do: which, and the kind
// of reason, by its own name for it. What else it says may hold an address
// with a credential, and is not kept.
type Failed struct{ Command, Code string }

func (f Failed) Error() string {
	return fmt.Sprintf("claude plugin %s did not end well (%s)", f.Command, f.Code)
}

// Update brings the plugin id of the profile whose folder is dir, the default
// one's when it is the empty string, to what its author has now: its
// marketplace is fetched again, then the plugin updated at user scope. Only
// the owner's word asks it: never the scheduled cycle.
func (c Claude) Update(ctx context.Context, dir, id string) error {
	if !ID.MatchString(id) {
		return ErrID
	}
	_, market, _ := strings.Cut(id, "@")
	if err := c.call(ctx, over{dir: dir}, "marketplace update", "marketplace", "update", market); err != nil {
		return err
	}
	return c.call(ctx, over{dir: dir}, "update", "update", id, "--scope", UserScope)
}

// environment is what a call runs with: nothing that names a profile but what
// it is over, nobody to answer a question, and no login to find. A short
// command that finds one expired renews it, and one that ended before it was
// saved has left a profile signed out: these need none. config is the folder of
// a call apart. A marketplace that cannot be fetched again keeps its copy.
func (c Claude) environment(o over, config, login string) []string {
	env := append(claudestate.Cleared(os.Environ()), "CLAUDE_SECURESTORAGE_CONFIG_DIR="+login, "DISABLE_AUTOUPDATER=1",
		"CLAUDE_CODE_PLUGIN_PREFER_HTTPS=1", "CLAUDE_CODE_PLUGIN_KEEP_MARKETPLACE_ON_FAILURE=1", "GIT_TERMINAL_PROMPT=0", "GCM_INTERACTIVE=never")
	if c.Clone > 0 {
		env = append(env, fmt.Sprintf("CLAUDE_CODE_PLUGIN_GIT_TIMEOUT_MS=%d", c.Clone.Milliseconds()))
	}
	switch {
	case o.settings != nil:
		env = append(env, "CLAUDE_CONFIG_DIR="+config, "CLAUDE_CODE_PLUGIN_CACHE_DIR="+filepath.Join(o.dir, "plugins"))
	case o.dir != "":
		env = append(env, "CLAUDE_CONFIG_DIR="+o.dir)
	}
	return append(env, c.Env...)
}

// call runs one command, said as what, and waits for it.
func (c Claude) call(ctx context.Context, o over, what string, args ...string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.MkdirAll(c.Dir, 0o700); err != nil {
		return fmt.Errorf("%w: %w", ErrNotBegun, atomicfile.Reason(err))
	}
	c.sweep()
	at, err := os.MkdirTemp(c.Dir, scratch+"*")
	if err != nil {
		return fmt.Errorf("%w: %w", ErrNotBegun, atomicfile.Reason(err))
	}
	work, login, config := filepath.Join(at, "work"), filepath.Join(at, "login"), filepath.Join(at, "config")
	for _, d := range []string{work, login, config} {
		if err := os.Mkdir(d, 0o700); err != nil {
			return fmt.Errorf("%w: %w", ErrNotBegun, atomicfile.Reason(err))
		}
	}
	if o.settings != nil {
		if err := os.WriteFile(filepath.Join(config, "settings.json"), o.settings, 0o600); err != nil {
			return fmt.Errorf("%w: %w", ErrNotBegun, atomicfile.Reason(err))
		}
	}
	// A file, and not this program's pipe: it may outlive this program.
	said, err := os.Create(filepath.Join(at, "said"))
	if err != nil {
		return fmt.Errorf("%w: %w", ErrNotBegun, atomicfile.Reason(err))
	}
	cmd := exec.Command(c.Exe, append(append([]string{"plugin"}, args...), "--json")...) //nolint:gosec,noctx // G204: Claude Code's own program, by its absolute path; never ended in the middle
	cmd.Dir, cmd.Stdout, cmd.Env = work, said, c.environment(o, config, login)
	apart(cmd)
	err = cmd.Start()
	_ = said.Close() // the command has it by its own
	if err != nil {
		_ = os.RemoveAll(at)
		return fmt.Errorf("%w: %w", ErrNotBegun, atomicfile.Reason(err))
	}
	ended := make(chan error, 1)
	go func() { ended <- cmd.Wait() }()
	most := c.Most
	if most == 0 {
		most = 10 * time.Minute
	}
	t := time.NewTimer(most)
	defer t.Stop()
	select {
	case err = <-ended:
	case <-t.C:
		return fmt.Errorf("%w: claude plugin %s", ErrUnderWay, what)
	case <-ctx.Done():
		return fmt.Errorf("%w: claude plugin %s", ErrUnderWay, what)
	}
	defer func() { _ = os.RemoveAll(at) }()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		return fmt.Errorf("plugins: %w", err)
	}
	return answered(said.Name(), what)
}

// answered reads what a call said: one object, on its last line.
func answered(path, what string) error {
	data, err := os.ReadFile(path) //nolint:gosec // G304: this program's own
	if err != nil {
		return fmt.Errorf("plugins: %w", err)
	}
	lines := bytes.Split(bytes.TrimSpace(data), []byte("\n"))
	var a struct {
		Outcome     string `json:"outcome"`
		FailureCode string `json:"failureCode"`
	}
	if json.Unmarshal(lines[len(lines)-1], &a) != nil {
		return Failed{what, NoAnswer}
	}
	switch {
	case a.Outcome == "ok":
		return nil
	case !code.MatchString(a.FailureCode):
		return Failed{what, NoReason}
	}
	return Failed{what, a.FailureCode}
}

var code = regexp.MustCompile(`^[a-z_]{1,40}$`)

const scratch = "plugin-"

// sweep takes away the folders of calls that were left to end by themselves.
func (c Claude) sweep() {
	left, _ := os.ReadDir(c.Dir)
	for _, e := range left {
		if info, err := e.Info(); err == nil && e.IsDir() && strings.HasPrefix(e.Name(), scratch) && time.Since(info.ModTime()) > time.Hour {
			_ = os.RemoveAll(filepath.Join(c.Dir, e.Name()))
		}
	}
}
