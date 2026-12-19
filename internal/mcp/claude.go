package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/Danielrp551/ruki-station/internal/claudestate"
)

// Claude writes a profile's servers. Nothing else of this program writes that
// file: sessions do, at any moment, and Claude Code's own commands are what
// agrees with them (R9 of the milestone's plan).
type Claude interface {
	// Remove takes the server name out of the profile's file.
	Remove(ctx context.Context, name string) error
	// Add puts the server name in it. It refuses one that is there.
	Add(ctx context.Context, name string, entry json.RawMessage) error
}

// CLI is Claude Code's own program, over one profile.
type CLI struct {
	// Exe is the program, by its absolute path.
	Exe string
	// Profile is the profile's folder, "" for the default one's.
	Profile string
	// Dir is a folder of this program's own, for what a command needs.
	Dir string
	// Env is what it runs with beside the environment, for tests.
	Env []string
}

// commandTime is how long a command is waited for: each takes a quarter of a
// second, and up to twenty more when another holds the file.
const commandTime = time.Minute

// ErrUnderWay reports a command that went on for long. It is not ended in the
// middle: what it writes is read in the next turn.
var ErrUnderWay = errors.New("mcp: Claude Code's command is still under way")

// Remove runs claude mcp remove.
func (c CLI) Remove(ctx context.Context, name string) error {
	return c.call(ctx, "remove", nil, "remove", "--scope", "user", "--", name)
}

// Add runs claude mcp add-json. The entry goes by its input, and not in a
// command line, where every program of the machine reads it.
func (c CLI) Add(ctx context.Context, name string, entry json.RawMessage) error {
	return c.call(ctx, "add-json", entry, "add-json", "--scope", "user", "--", name, "-")
}

// call runs one command. What it says is in no error: it may have what is in
// the file in it.
func (c CLI) call(ctx context.Context, what string, in []byte, args ...string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.MkdirAll(c.Dir, 0o700); err != nil {
		return fmt.Errorf("mcp: %w", err)
	}
	at, err := os.MkdirTemp(c.Dir, "mcp-*")
	if err != nil {
		return fmt.Errorf("mcp: %w", err)
	}
	work, login := filepath.Join(at, "work"), filepath.Join(at, "login")
	for _, d := range []string{work, login} {
		if err := os.Mkdir(d, 0o700); err != nil {
			return fmt.Errorf("mcp: %w", err)
		}
	}
	cmd := exec.Command(c.Exe, append([]string{"mcp"}, args...)...) //nolint:gosec,noctx // Claude Code's own program, by its absolute path; never ended in the middle
	cmd.Dir, cmd.Env, cmd.Stdin = work, c.environment(login), bytes.NewReader(in)
	if err := cmd.Start(); err != nil {
		_ = os.RemoveAll(at)
		return fmt.Errorf("mcp: %w", err)
	}
	ended := make(chan error, 1)
	go func() {
		err := cmd.Wait()
		_ = os.RemoveAll(at)
		ended <- err
	}()
	late := time.NewTimer(commandTime)
	defer late.Stop()
	select {
	case err = <-ended:
	case <-late.C:
		return fmt.Errorf("%w: claude mcp %s", ErrUnderWay, what)
	}
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		return fmt.Errorf("mcp: claude mcp %s ended with %d", what, exit.ExitCode())
	}
	if err != nil {
		return fmt.Errorf("mcp: claude mcp %s: %w", what, err)
	}
	return nil
}

// environment is what a command runs with: the profile, and nothing of the
// session this may be in. It finds no login, so it renews none, and removing a
// server takes no sign-in away: one that is added again as it was keeps its own
// (design 54, B15).
func (c CLI) environment(login string) []string {
	env := append(claudestate.Cleared(os.Environ()), "CLAUDE_SECURESTORAGE_CONFIG_DIR="+login, "DISABLE_AUTOUPDATER=1", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1")
	if c.Profile != "" {
		env = append(env, "CLAUDE_CONFIG_DIR="+c.Profile)
	}
	return append(env, c.Env...)
}
