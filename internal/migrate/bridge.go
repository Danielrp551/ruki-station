package migrate

import (
	"fmt"
	"os"
	"strings"

	"github.com/Danielrp551/ruki-station/internal/claudestate"
	"github.com/Danielrp551/ruki-station/internal/link"
)

// bridged reports whether from is a link to the folder to, the bridge a
// migration leaves.
func bridged(from, to string) bool {
	t, ok := link.Target(from)
	return ok && strings.EqualFold(canonical(t), canonical(to))
}

// Unbridge removes the link a migration left at from. While a Claude Code
// session that started before the link runs, it may still use the old path,
// so removing it is refused unless forced; a session whose start cannot be
// told counts as one from before.
func Unbridge(home, from, to string, force bool) error {
	home, from, to = canonical(home), canonical(from), canonical(to)
	if !bridged(from, to) {
		return fmt.Errorf("migrate: %s is not a bridge to %s", from, to)
	}
	info, err := os.Lstat(from)
	if err != nil {
		return err
	}
	made := info.ModTime()
	if !force {
		profiles, err := claudestate.Profiles(home)
		if err != nil {
			return err
		}
		var older []claudestate.Session
		for _, s := range claudestate.LiveSessions(profiles) {
			if started, known := s.StartedAt(); !known || started.Before(made) {
				older = append(older, s)
			}
		}
		if len(older) > 0 {
			s := older[0]
			return fmt.Errorf("migrate: %s may still use the old path, having started before the bridge; the first: %q (pid %d) in %s. Restart them, or pass --force",
				count(len(older), "Claude Code session", "Claude Code sessions"), s.Name, s.PID, s.Cwd)
		}
	}
	return os.Remove(from)
}
