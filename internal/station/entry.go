package station

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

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

// talkEntry is the conversations' entry a profile's settings file is to have
// (research 79): nil to leave what there is, as no release is installed; one
// that says nothing unless the owner turned it on for the profile.
func (s Station) talkEntry(root, id string) (*string, error) {
	none := ""
	if !talkOn(root, id) {
		return &none, nil
	}
	program := noticesProgram()
	if program == "" {
		return nil, nil //nolint:nilnil // left as it is
	}
	return s.talkEntryOf(program)
}

func (s Station) talkEntryOf(program string) (*string, error) {
	home, err := filepath.Abs(s.Home)
	if err != nil {
		return nil, fmt.Errorf("station: %w", err)
	}
	entry, err := notices.TalkEntry(program, home)
	if err != nil {
		return nil, err
	}
	return &entry, nil
}

// talkOn tells whether a window of a profile behind what another machine
// said is stopped: only where its declaration says so, as the owner turns it
// on one profile at a time (research 79, "Where the entries go"). One in
// conflict, or that does not read, is not.
func talkOn(root, id string) bool {
	rel := "profiles/" + id + "/profile.json"
	data, err := atomicfile.ReadFileLimit(filepath.Join(root, filepath.FromSlash(rel)), maxDeclaration)
	if err != nil {
		return false
	}
	l, err := decl.Read(rel, data)
	return err == nil && l.Units["/talk"] == "true"
}

// TalkHooksOn tells whether the conversations' hooks are on for the profile
// whose folder is dir: its switch on, and this machine's settings file of it
// holding them, of a prompt and of a session's end. A word at the open is
// said only where its stop and its note at /exit are too (the review of 15c,
// F5, G2). Not when it cannot be told.
func (s Station) TalkHooksOn(dir string) bool {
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
			return talkOn(root, p.ID) && talkHandlersIn(filepath.Join(dir, "settings.json"))
		}
	}
	return false
}

// talkHandlersIn tells whether the settings file at path has the
// conversations' handlers of a prompt and of a session's end, as this
// program puts them.
func talkHandlersIn(path string) bool {
	data, err := atomicfile.ReadFileLimit(path, maxDeclaration)
	if err != nil {
		return false
	}
	var f struct {
		Hooks map[string][]struct {
			Hooks []json.RawMessage `json:"hooks"`
		} `json:"hooks"`
	}
	if json.Unmarshal(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")), &f) != nil {
		return false
	}
	for _, event := range []string{"UserPromptSubmit", "SessionEnd"} {
		has := false
		for _, g := range f.Hooks[event] {
			has = has || slices.ContainsFunc(g.Hooks, func(h json.RawMessage) bool { return notices.OursTalking(string(h)) })
		}
		if !has {
			return false
		}
	}
	return true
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
// settings file was given the entry, and what it was before; talkMark the
// same of the conversations' entry.
func (s Station) entryMark(id string) string {
	return filepath.Join(s.Config().appliedPath(), id, "entry")
}

func (s Station) talkMark(id string) string {
	return filepath.Join(s.Config().appliedPath(), id, "talk-entry")
}

// markEntry remembers that a profile's settings file has the entry, or was
// to have it no more.
func (s Station) markEntry(id string, has bool, made apply.Made) error {
	return markAt(s.entryMark(id), has, made)
}

func markAt(mark string, has bool, made apply.Made) error {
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
func (s Station) entryMade(id string) *apply.Made { return madeAt(s.entryMark(id)) }

func madeAt(mark string) *apply.Made {
	data, err := atomicfile.ReadFileLimit(mark, maxDeclaration)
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
	case d == apply.EntryTaken && (r.Entry == nil || *r.Entry == ""), d == apply.EntryLeft && r.Entry != nil && *r.Entry == "":
		// The conversations' handlers taken out alone leave the notices'.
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
	// The notices' alone: the conversations' go by their own switch.
	r.Talk = nil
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
	folder, err := profileFolder(id)
	if err != nil {
		return apply.Run{}, apply.Result{}, err
	}
	none := ""
	r := apply.Run{ID: id, File: filepath.Join(s.UserHome, folder, "settings.json"), Dir: filepath.Join(s.Config().appliedPath(), id),
		Entry: &none, Talk: &none, Quiet: applyQuiet, Patience: applyPatience}
	r.Policy.Ours = notices.Ours
	made := s.entryMade(id)
	if made == nil {
		made = madeAt(s.talkMark(id))
	}
	out, err := r.PutEntry(ctx, preview, made)
	if err != nil || preview {
		return r, out, err
	}
	if err := markAt(s.talkMark(id), false, apply.Made{}); err != nil {
		return r, out, err
	}
	return r, out, s.markEntry(id, false, apply.Made{})
}

// profileFolder is the folder of the Claude Code profile id below the home,
// with no declaration of it: the entries are this machine's, and may outlive
// both.
func profileFolder(id string) (string, error) {
	folder := ".claude-" + id
	if id == "default" {
		folder = ".claude"
	}
	if id == "codex" || aiconfig.ProfileID(folder) != id {
		return "", fmt.Errorf("%w: %s is no Claude Code profile", ErrNotApplied, id)
	}
	return folder, nil
}

// InstallTalk puts in this machine's settings file of the profile id the
// hooks that stop a prompt typed in a window behind what another machine said
// (research 79), checked by claude as the notices' entry is, and nothing else
// of it; once it took them, it turns them on for the profile on every
// machine. A preview says what it would do, changing nothing.
func (s Station) InstallTalk(ctx context.Context, id, claude string, preview bool) (apply.Run, apply.Result, error) {
	r, err := s.ProfileRun(id, claude)
	if err != nil {
		return r, apply.Result{}, err
	}
	program := noticesProgram()
	if program == "" {
		return r, apply.Result{}, ErrNotInstalled
	}
	if c, ok := r.Doctor.(apply.Claude); ok {
		if err := c.Native(); err != nil {
			return r, apply.Result{}, err
		}
	}
	if r.Talk, err = s.talkEntryOf(program); err != nil {
		return r, apply.Result{}, err
	}
	r.Entry = nil
	// Here first: turned on for every machine only once this machine's file
	// took them (the review of 15c, F14).
	out, err := r.PutEntry(ctx, preview, nil)
	if err != nil || preview {
		return r, out, err
	}
	if out.Entry == apply.EntryPut {
		if err := markAt(s.talkMark(id), true, apply.Made{Before: out.Copy, Talk: *r.Talk}); err != nil {
			return r, out, err
		}
	}
	if err := s.SetTalk(ctx, id, true); err != nil {
		return r, out, fmt.Errorf("station: they are in this machine's settings file, but not turned on for every machine, and the next config apply takes them out: %w", err)
	}
	return r, out, nil
}

// UninstallTalk turns the conversations' hooks of the profile id off, on
// every machine, then takes them out of this machine's settings file of it,
// the notices' left: off first, every config apply takes them out, so that
// one between the two steps puts nothing back (the review of 15c, G6). Taking
// them out here needs no declaration: it is done whatever became of the
// first step, which is said.
func (s Station) UninstallTalk(ctx context.Context, id string, preview bool) (apply.Run, apply.Result, error) {
	folder, err := profileFolder(id)
	if err != nil {
		return apply.Run{}, apply.Result{}, err
	}
	none := ""
	r := apply.Run{ID: id, File: filepath.Join(s.UserHome, folder, "settings.json"), Dir: filepath.Join(s.Config().appliedPath(), id),
		Talk: &none, Quiet: applyQuiet, Patience: applyPatience}
	r.Policy.Ours = notices.Ours
	var offErr error
	if !preview {
		offErr = s.SetTalk(ctx, id, false)
	}
	out, err := r.PutEntry(ctx, preview, madeAt(s.talkMark(id)))
	switch {
	case preview:
		return r, out, err
	case err != nil && offErr == nil:
		return r, out, fmt.Errorf("station: they are off for every machine, but not out of this machine's settings file yet: the next config apply takes them out: %w", err)
	case err != nil:
		return r, out, errors.Join(err, fmt.Errorf("station: nor turned off for every machine: %w", offErr))
	}
	if err := markAt(s.talkMark(id), false, apply.Made{}); err != nil {
		return r, out, err
	}
	if offErr != nil {
		return r, out, fmt.Errorf("station: they are out of this machine's settings file, but not turned off for every machine: the next config apply puts them back: %w", offErr)
	}
	return r, out, nil
}

// SetTalk turns the conversations' hooks of the profile id on or off, for
// every machine: a person's edit of its declaration. Off is what it is with
// nothing said.
func (s Station) SetTalk(ctx context.Context, id string, on bool) error {
	if _, err := s.ProfileRun(id, ""); err != nil {
		return err
	}
	var value json.RawMessage
	if on {
		value = json.RawMessage("true")
	}
	rel := "profiles/" + id + "/profile.json"
	return s.asPersonLocked(ctx, func(root string) error {
		return editLocked(root, rel, func(data []byte) ([]byte, error) {
			if data == nil {
				return nil, fmt.Errorf("station: the config root holds no %s", rel)
			}
			return decl.Set(rel, data, Pointer("talk"), value)
		})
	})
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
