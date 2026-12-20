package launchers

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/launch"
)

// ErrProblems reports a plan Apply refuses: it has problems, each said.
var ErrProblems = errors.New("launchers: nothing is made while the preview says a problem")

// rename renames a file within one folder, as atomicfile does: tried again
// for a moment when Windows refuses for a reason that passes, as a scanner
// reading a new program. A test sets its own.
var rename = atomicfile.Rename

// Done is what Apply did.
type Done struct {
	// Exes are the launchers whose program it wrote, Launches those whose
	// .launch it wrote, by name.
	Exes, Launches []string
	// Removed are the leftovers it removed; Running those it left, which
	// something still runs: the next Apply removes them.
	Removed, Running []string
}

// Apply does what p says in p.Dir: each launcher's program, then its
// .launch, each written whole; a program in use is moved aside, never
// overwritten (design 33, L10). Then it removes the leftovers nothing runs.
// It refuses a plan with a problem, and a launcher program that is not the
// one previewed, before changing anything. now names the asides.
func Apply(p Plan, now time.Time) (Done, error) {
	var d Done
	if len(p.Problems) > 0 {
		return d, fmt.Errorf("%w:\n  %s", ErrProblems, strings.Join(p.Problems, "\n  "))
	}
	src, err := os.ReadFile(p.Source)
	if err != nil {
		return d, fmt.Errorf("launchers: %w", err)
	}
	if sum := sha256.Sum256(src); hex.EncodeToString(sum[:]) != p.SourceDigest {
		return d, fmt.Errorf("launchers: %s changed since the preview: preview again", p.Source)
	}
	if err := os.MkdirAll(p.Dir, 0o700); err != nil {
		return d, fmt.Errorf("launchers: %w", err)
	}
	stamp := now.UTC().Format("20060102T150405.000000000Z")
	for _, l := range p.Launchers {
		name := l.Profile.Launcher
		if l.Exe != Same {
			if err := putExe(filepath.Join(p.Dir, name+".exe"), src, stamp); err != nil {
				return d, err
			}
			d.Exes = append(d.Exes, name)
		}
		if l.Launch != Same {
			data, err := launch.Encode(l.File)
			if err != nil {
				return d, err
			}
			if err := atomicfile.Replace(filepath.Join(p.Dir, name+launch.Ext), data); err != nil {
				return d, fmt.Errorf("launchers: %w", err)
			}
			d.Launches = append(d.Launches, name)
		}
	}
	d.Removed, d.Running, err = sweep(p.Dir)
	return d, err
}

// sweep removes from dir the launchers moved aside and the writes that stopped
// midway, but those that something runs.
func sweep(dir string) (removed, running []string, err error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil, fmt.Errorf("launchers: %w", err)
	}
	for _, e := range entries {
		path := filepath.Join(dir, e.Name())
		switch {
		case !e.Type().IsRegular():
			continue
		case strings.HasPrefix(e.Name(), atomicfile.TempPrefix):
		case leftover.MatchString(e.Name()) && IsLauncher(path):
		default:
			continue
		}
		if err := os.Remove(path); err != nil {
			running = append(running, path)
			continue
		}
		removed = append(removed, path)
	}
	return removed, running, nil
}

// putExe puts the launcher program, data, at exe: written whole beside it
// first, then the one there, which must be a build of ruki-launch, moved
// aside (Windows lets a running program be renamed, never overwritten) and
// the new one renamed into place, back to back. If the last rename fails,
// the old one is put back; if that fails too, the error says where it is.
func putExe(exe string, data []byte, stamp string) error {
	if _, err := os.Lstat(exe); err == nil && !IsLauncher(exe) {
		return fmt.Errorf("launchers: %s is no build of ruki-launch: nothing was done to it; preview again", exe)
	}
	staged := exe + ".new-" + stamp
	if err := atomicfile.CreateNew(staged, data); err != nil {
		return fmt.Errorf("launchers: %w", err)
	}
	aside := exe + ".old-" + stamp
	moved := true
	if err := rename(exe, aside); errors.Is(err, fs.ErrNotExist) {
		moved = false
	} else if err != nil {
		_ = os.Remove(staged)
		return fmt.Errorf("launchers: moving %s aside: %w", exe, err)
	}
	if err := rename(staged, exe); err != nil {
		_ = os.Remove(staged)
		if !moved {
			return fmt.Errorf("launchers: putting %s in place: %w", exe, err)
		}
		if back := rename(aside, exe); back != nil {
			return fmt.Errorf("launchers: putting %s in place: %w; the launcher it replaces is at %s, and could not be put back (%w): --apply again makes it", exe, err, aside, back)
		}
		return fmt.Errorf("launchers: putting %s in place: %w; the launcher it replaces is back", exe, err)
	}
	return nil
}

// Renewed is what Renew did.
type Renewed struct {
	// Exes are the launchers whose program it put in place, by name, and Left
	// those it did not, each with why.
	Exes []string
	Left map[string]string
	// There is how many launchers there are.
	There int
	// Removed and Running are the leftovers, as Apply has them.
	Removed, Running []string
}

// Renew brings the program of each launcher in dir to source, the installed
// ruki-launch: a release brings another, and the launchers are copies. It makes
// no launcher, and changes no .launch: one whose .launch this release does not
// read keeps the program it has, as the new one would start nothing.
func Renew(dir, source string, now time.Time) (Renewed, error) {
	out := Renewed{Left: map[string]string{}}
	found, compared, err := Installed(dir, source)
	if err != nil || len(found) == 0 {
		return out, err
	}
	if !compared {
		return out, fmt.Errorf("launchers: %s is no launcher program", source)
	}
	src, err := os.ReadFile(source)
	if err != nil {
		return out, fmt.Errorf("launchers: %w", err)
	}
	stamp := now.UTC().Format("20060102T150405.000000000Z")
	var bad error
	for _, f := range found {
		out.There++
		switch {
		case f.Foreign != "":
			out.Left[f.Name] = "its program is not Ruki's"
		case f.Launch == "":
			out.Left[f.Name] = "nothing says what it starts"
		case f.Err != "":
			out.Left[f.Name] = f.Err
		case f.Exe == "" && !aside(dir, f.Name):
			out.Left[f.Name] = "it has no program"
		case f.Current:
		default:
			// One whose program is aside alone was cut between its two renames: the
			// name starts nothing until it has the new one.
			if err := putExe(filepath.Join(dir, f.Name+".exe"), src, stamp); err != nil {
				bad = errors.Join(bad, err)
				continue
			}
			out.Exes = append(out.Exes, f.Name)
		}
	}
	if bad != nil {
		return out, bad // what is aside may be the only one there is
	}
	out.Removed, out.Running, err = sweep(dir)
	return out, err
}

// aside tells whether the program of the launcher name was moved aside in dir.
func aside(dir, name string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if is := strings.ToLower(e.Name()); strings.HasPrefix(is, strings.ToLower(name)+".exe.old-") && leftover.MatchString(e.Name()) && IsLauncher(filepath.Join(dir, e.Name())) {
			return true
		}
	}
	return false
}
