package station

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/Danielrp551/ruki-station/internal/aiconfig"
	"github.com/Danielrp551/ruki-station/internal/apply"
	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/decl"
	"github.com/Danielrp551/ruki-station/internal/notices"
	"github.com/Danielrp551/ruki-station/internal/profiles"
)

// Installed is the folder of this user's programs, where a release of this
// one is installed; "" where none is ever (the notices are Windows' so far).
// A test sets its own.
var Installed = func() string { return os.Getenv("LOCALAPPDATA") }

// noticesProgram is the installed program a session starts for its notices,
// "" when there is none: a build that is not installed is never put in a
// profile.
func noticesProgram() string {
	base := Installed()
	if base == "" || !filepath.IsAbs(base) {
		return ""
	}
	program := filepath.Join(base, "Programs", "ruki-station", "ruki-station.exe")
	if info, err := os.Stat(program); err != nil || !info.Mode().IsRegular() {
		return ""
	}
	return program
}

// ErrNotInstalled reports notices asked for with no release installed.
var ErrNotInstalled = errors.New("station: no release of this program is installed here, which a session would start for its notices")

// noticesEntry is the entry a profile's settings file is to have: nil to
// leave what there is, as no release is installed; one that says nothing when
// the profile's notices are off.
func (s Station) noticesEntry(root, id string) (*string, error) {
	none := ""
	on, err := noticesOn(root, id)
	if err != nil {
		return nil, err
	}
	if !on {
		return &none, nil
	}
	program := noticesProgram()
	if program == "" {
		return nil, nil //nolint:nilnil // left as it is
	}
	home, err := filepath.Abs(s.Home)
	if err != nil {
		return nil, fmt.Errorf("station: %w", err)
	}
	entry, err := notices.Entry(program, home)
	if err != nil {
		return nil, err
	}
	return &entry, nil
}

// noticesOn tells whether a profile's sessions are told what waits: unless
// its declaration says not. One in conflict, or that does not read, is told.
func noticesOn(root, id string) (bool, error) {
	rel := "profiles/" + id + "/profile.json"
	data, err := atomicfile.ReadFileLimit(filepath.Join(root, filepath.FromSlash(rel)), maxDeclaration)
	if errors.Is(err, fs.ErrNotExist) {
		return true, nil
	}
	if err != nil {
		return true, fmt.Errorf("station: %w", err)
	}
	l, err := decl.Read(rel, data)
	if err != nil {
		return true, nil //nolint:nilerr // the cycle says it: what waits is told meanwhile
	}
	return l.Units["/notices"] != "false", nil
}

// noticesOff tells whether the notices are off for the profile whose folder
// is dir.
func (s Station) noticesOff(dir string) bool {
	root, machine, err := s.ConfigDeclarations()
	if err != nil {
		return false
	}
	declared, err := profiles.Declared(root, machine)
	if err != nil {
		return false
	}
	for _, p := range declared {
		if p.Folder != "" && sameFolder(filepath.Join(s.UserHome, p.Folder), dir) {
			on, err := noticesOn(root, p.ID)
			return err == nil && !on
		}
	}
	return false
}

// entryMark is the file, beside what is remembered of a profile, that says its
// settings file was given the entry, and what it was before.
func (s Station) entryMark(id string) string {
	return filepath.Join(s.Config().appliedPath(), id, "entry")
}

// markEntry remembers that a profile's settings file has the entry, or was
// to have it no more.
func (s Station) markEntry(id string, has bool, made apply.Made) error {
	mark := s.entryMark(id)
	if !has {
		if err := os.Remove(mark); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("station: %w", err)
		}
		return nil
	}
	data, err := json.Marshal(made)
	if err != nil {
		return fmt.Errorf("station: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(mark), 0o700); err != nil {
		return fmt.Errorf("station: %w", err)
	}
	if err := atomicfile.Replace(mark, append(data, '\n')); err != nil {
		return fmt.Errorf("station: %w", err)
	}
	return nil
}

// entryMade is what the mark of a profile says, nil for none.
func (s Station) entryMade(id string) *apply.Made {
	data, err := atomicfile.ReadFileLimit(s.entryMark(id), maxDeclaration)
	if err != nil {
		return nil
	}
	var m apply.Made
	if json.Unmarshal(data, &m) != nil || m.Before == "" {
		return nil
	}
	return &m
}

// KeepEntry remembers what a run over a profile did of the entry.
func (s Station) KeepEntry(r apply.Run, d apply.EntryDone) error {
	switch {
	case d == apply.EntryPut:
		return s.markEntry(r.ID, true, apply.Made{})
	case d == apply.EntryTaken, d == apply.EntryLeft && r.Entry != nil && *r.Entry == "":
		return s.markEntry(r.ID, false, apply.Made{})
	}
	return nil
}

// entriesGone are the profiles whose settings file was given the entry, is to
// have it still, and has it no more.
func (s Station) entriesGone() []string {
	marks, _ := filepath.Glob(filepath.Join(s.Config().appliedPath(), "*", "entry"))
	var out []string
	for _, mark := range marks {
		id := filepath.Base(filepath.Dir(mark))
		r, err := s.ProfileRun(id, s.ClaudeCode())
		if err != nil || r.Entry != nil && *r.Entry == "" {
			continue
		}
		if gone, err := r.LostEntry(); err == nil && gone {
			out = append(out, id)
		}
	}
	return out
}

// InstallNotices puts in the settings file of the profile id the entry that
// tells its sessions what waits, and changes nothing else of it. claude is
// the Claude Code that checks the file.
func (s Station) InstallNotices(ctx context.Context, id, claude string, preview bool) (apply.Run, apply.Result, error) {
	r, err := s.ProfileRun(id, claude)
	switch {
	case err != nil:
		return r, apply.Result{}, err
	case r.Entry == nil:
		return r, apply.Result{}, ErrNotInstalled
	case *r.Entry == "":
		return r, apply.Result{}, fmt.Errorf("station: the notices of the profile %s are off, on every machine: turn them on first (notices --on --profile %s)", id, id)
	}
	if c, ok := r.Doctor.(apply.Claude); ok {
		if err := c.Native(); err != nil {
			return r, apply.Result{}, err
		}
	}
	out, err := r.PutEntry(ctx, preview, nil)
	switch {
	case err != nil || preview:
		return r, out, err
	case out.Entry == apply.EntryPut:
		return r, out, s.markEntry(id, true, apply.Made{Before: out.Copy, Entry: *r.Entry})
	case s.entryMade(id) == nil: // there already, and not known to be
		return r, out, s.markEntry(id, true, apply.Made{})
	}
	return r, out, nil
}

// UninstallNotices takes the entry out of the settings file of the profile
// id. It needs no declaration of it, nor a config group: the entry is this
// machine's, and may outlive both.
func (s Station) UninstallNotices(ctx context.Context, id string, preview bool) (apply.Run, apply.Result, error) {
	folder := ".claude-" + id
	if id == "default" {
		folder = ".claude"
	}
	if id == "codex" || aiconfig.ProfileID(folder) != id {
		return apply.Run{}, apply.Result{}, fmt.Errorf("%w: %s is no Claude Code profile", ErrNotApplied, id)
	}
	none := ""
	r := apply.Run{ID: id, File: filepath.Join(s.UserHome, folder, "settings.json"), Dir: filepath.Join(s.Config().appliedPath(), id),
		Entry: &none, Quiet: applyQuiet, Patience: applyPatience}
	r.Policy.Ours = notices.Ours
	out, err := r.PutEntry(ctx, preview, s.entryMade(id))
	if err != nil || preview {
		return r, out, err
	}
	return r, out, s.markEntry(id, false, apply.Made{})
}

// WithEntry are the profiles of this machine whose settings file has the
// entry, whatever is declared or remembered of them: what the files say. An
// error names those that cannot be told.
func (s Station) WithEntry() (ids []string, err error) {
	folders, err := os.ReadDir(s.UserHome)
	if err != nil {
		return nil, fmt.Errorf("station: %w", err)
	}
	for _, folder := range folders {
		id := aiconfig.ProfileID(folder.Name())
		if id == "" || id == "codex" {
			continue
		}
		r := apply.Run{ID: id, File: filepath.Join(s.UserHome, folder.Name(), "settings.json")}
		r.Policy.Ours = notices.Ours
		has, herr := r.HasEntry()
		switch {
		case herr != nil:
			err = errors.Join(err, fmt.Errorf("%s: %w", r.File, herr))
		case has:
			ids = append(ids, id)
		}
	}
	return ids, err
}

// SetNotices turns the notices of the profile id on or off, for every machine
// (D14e-16): a person's edit of its declaration.
func (s Station) SetNotices(ctx context.Context, id string, on bool) error {
	if _, err := s.ProfileRun(id, ""); err != nil {
		return err
	}
	var value json.RawMessage // on is what it is with nothing said
	if !on {
		value = json.RawMessage("false")
	}
	rel := "profiles/" + id + "/profile.json"
	return s.asPersonLocked(ctx, func(root string) error {
		return editLocked(root, rel, func(data []byte) ([]byte, error) {
			if data == nil {
				return nil, fmt.Errorf("station: the config root holds no %s", rel)
			}
			return decl.Set(rel, data, Pointer("notices"), value)
		})
	})
}
