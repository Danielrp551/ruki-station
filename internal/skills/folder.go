package skills

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Danielrp551/ruki-station/internal/claudestate"
	"github.com/Danielrp551/ruki-station/internal/workspace"
)

// ErrEdited reports a file that a skill coming from the group would write over
// and that is neither what was agreed nor what is coming: somebody wrote it.
var ErrEdited = errors.New("skills: a file of it was changed here meanwhile")

// entry is a skill's place in the skills folder.
type entry struct {
	name string
	// dir is the real folder; link tells that the place is a link to it.
	dir  string
	link bool
	// problem says why it cannot be looked at now, "" when it can.
	problem string
}

// isSkill tells whether its folder has a SKILL.md, whether it travels or not.
func (e entry) isSkill() bool {
	_, err := os.Stat(filepath.Join(e.dir, Main))
	return err == nil
}

// synced is Claude Code's folder of the skills of a claude.ai account.
const synced = "synced"

// entries lists the places of skills in the skills folder, by the fold of their
// names. What is no skill's place is not in it: a name that begins with a dot,
// synced, a file.
func entries(folder string) (map[string]entry, error) {
	des, err := os.ReadDir(folder)
	if err != nil {
		return nil, fmt.Errorf("skills: %w", err)
	}
	out := map[string]entry{}
	for _, d := range des {
		name := d.Name()
		key := workspace.Fold(name)
		if strings.HasPrefix(name, ".") || key == workspace.Fold(synced) {
			continue
		}
		e := entry{name: name, dir: filepath.Join(folder, name)}
		e.link = d.Type()&(fs.ModeSymlink|fs.ModeIrregular) != 0
		if !e.link && !d.IsDir() {
			e.problem = "a file is in its place"
		}
		if e.link {
			e.problem = follow(&e)
		}
		if !IsName(name) {
			e.problem = "its name is one that some machine, or the group, cannot hold"
		}
		if _, twice := out[key]; twice {
			e.problem = "there are two with that name, to Windows"
		}
		out[key] = e
	}
	return out, nil
}

// IsName tells whether a skill may have the name name: one that every machine can
// hold as a folder's, and the group as a zip's, and none of Claude Code's own. A
// zip with another name is no skill's: it would be written elsewhere (found by
// the review of the code, 48, 2: "..", from "...zip").
func IsName(name string) bool {
	p := zipPath(name)
	_, isCopy := workspace.CopyOf(p)
	return !strings.HasPrefix(name, ".") && !strings.Contains(name, "/") && workspace.Fold(name) != workspace.Fold(synced) && !isCopy &&
		workspace.CheckPath(name) == nil && workspace.CheckPath(p) == nil && workspace.Rules{}.Path(p) == workspace.Kept
}

// follow puts in e the folder that its link leads to, and returns why it leads
// to none.
func follow(e *entry) string {
	real, err := claudestate.RealPath(e.dir)
	if err != nil {
		return "it is a link that leads nowhere now"
	}
	info, err := os.Stat(real)
	if err != nil {
		return "it is a link that leads nowhere now"
	}
	if !info.IsDir() {
		return "it is a link to a file"
	}
	e.dir = real
	return ""
}

// Holds tells whether folder has anything but what Claude Code puts there by
// itself.
func Holds(folder string) (bool, error) {
	es, err := entries(folder)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	for _, e := range es {
		if e.problem == "" {
			return true, nil
		}
	}
	return false, err
}

// coming is a skill that is being written in its folder.
type coming struct {
	z *Zip
	// takes are the files of the zip that this machine carries.
	takes List
	// may are the lists a file there may be of, to be written over or taken
	// away: what was agreed, and, for one that was cut, what was coming.
	may []List
	// force writes over any file: the owner said that the group's is right.
	force bool
	// resumed tells that it goes on with one that was cut: a file that somebody
	// wrote meanwhile is left as it is, and the rest is written.
	resumed bool
	// step is Turn.step.
	step func()
}

func (c coming) remove(w *workspace.Writer, f File) error {
	if c.step != nil {
		c.step()
	}
	if err := w.Remove(f.Path, f.Hash); err != nil {
		return inFile{f.Path, err}
	}
	return nil
}

func isReadOnly(dir, path string) bool {
	info, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(path)))
	return err == nil && info.Mode().Perm()&0o200 == 0
}

// has tells whether f is of one of the lists, as it is there.
func (c coming) has(f File) bool {
	return c.force || slices.ContainsFunc(c.may, func(l List) bool {
		was, ok := l.byFold()[workspace.Fold(f.Path)]
		return ok && was.Hash == f.Hash
	})
}

// write puts the skill in the folder dir, which has h: the files that are new
// or changed, SKILL.md last, then without those that the zip has no more. It
// writes nothing when a file there is one that somebody wrote (ErrEdited), but
// for one resumed, which is ended around them, and returns them. What does not
// travel is not touched. One that is cut goes on when it is called again, with
// what was coming among may.
func (c coming) write(dir string, h Here) (edited []File, err error) {
	here, stays := h.List.byFold(), h.foldedStays()
	var puts []File
	for _, f := range c.takes {
		now, there := here[workspace.Fold(f.Path)]
		if stayed(stays, f.Path) != "" || there && now.Hash == f.Hash {
			continue
		}
		if there && !c.has(now) {
			if !c.resumed {
				return nil, inFile{f.Path, ErrEdited}
			}
			edited = append(edited, f)
			continue
		}
		puts = append(puts, f)
	}
	if slices.ContainsFunc(edited, func(f File) bool { return isMain(f.Path) }) && !slices.ContainsFunc(h.List, c.has) {
		// Nothing there is of what was, or was coming: somebody put another
		// skill in its place, and no file of this one goes among its.
		return nil, ErrEdited
	}
	// SKILL.md last: a session that looks meanwhile finds the skill as it was,
	// or whole.
	slices.SortStableFunc(puts, func(a, b File) int { return order(isMain(a.Path)) - order(isMain(b.Path)) })
	keeps := c.z.List.byFold()
	var drops []File
	for _, f := range h.List {
		if _, ok := keeps[workspace.Fold(f.Path)]; !ok && c.has(f) {
			drops = append(drops, f)
		}
	}
	// Before the first: one that its owner made read-only is the owner's to
	// free, and the skill is not left half of one and half of another.
	for _, f := range append(slices.Clone(puts), drops...) {
		if now, there := here[workspace.Fold(f.Path)]; there && isReadOnly(dir, now.Path) {
			return nil, inFile{f.Path, ErrReadOnly}
		}
	}
	w, err := writer(dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = w.Close() }()
	// A file where a folder is to be, and the other way, goes first.
	for _, f := range drops {
		if inTheWay(f.Path, puts) {
			if err := c.remove(w, f); err != nil {
				return nil, err
			}
		}
	}
	for _, f := range puts {
		expect := workspace.Absent
		if now, there := here[workspace.Fold(f.Path)]; there {
			expect = now.Hash
		}
		if err := c.put(w, f, expect); err != nil {
			return nil, err
		}
	}
	for _, f := range drops {
		if !inTheWay(f.Path, puts) {
			if err := c.remove(w, f); err != nil {
				return nil, err
			}
		}
	}
	return edited, nil
}

func order(last bool) int {
	if last {
		return 1
	}
	return 0
}

func (c coming) put(w *workspace.Writer, f File, expect string) error {
	if c.step != nil {
		c.step()
	}
	from, err := c.z.Open(f)
	if err != nil {
		return err
	}
	defer func() { _ = from.Close() }()
	if _, err = w.Write(workspace.Put{Path: f.Path, Data: from, Zone: f.Zone, Expect: expect, Check: func(sum [sha256.Size]byte) error {
		if hex.EncodeToString(sum[:]) != f.Hash {
			return ErrChanged
		}
		return nil
	}}); err != nil {
		return inFile{f.Path, err}
	}
	return nil
}

// inTheWay tells whether a file at path keeps one of puts from being written:
// it is where a folder of it is to be, or in a folder where it is to be.
func inTheWay(path string, puts []File) bool {
	p := workspace.Fold(path) + "/"
	return slices.ContainsFunc(puts, func(f File) bool {
		q := workspace.Fold(f.Path) + "/"
		return p != q && (strings.HasPrefix(q, p) || strings.HasPrefix(p, q))
	})
}

func writer(dir string) (*workspace.Writer, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil { //nolint:gosec // G301: a skill's folder, as Claude Code and the skills CLI make it
		return nil, fmt.Errorf("skills: %w", err)
	}
	w, err := workspace.NewWriter(dir, rules)
	if err != nil {
		return nil, err
	}
	w.Own = true
	return w, nil
}

// takeAway deletes a skill from its place: of a link the link alone, as what it
// leads to is other tools' or a repository; of a folder, its files that are of
// one of the lists may, SKILL.md first, and the folders left empty. What does not
// travel stays, and the folder with it.
func takeAway(e entry, place string, h Here, step func(), may ...List) error {
	if e.link {
		// Asked again: what is taken away is a link, never a folder.
		if info, err := os.Lstat(place); err != nil || info.Mode()&(fs.ModeSymlink|fs.ModeIrregular) == 0 {
			return fmt.Errorf("skills: %s is no longer a link", e.name)
		}
		if step != nil {
			step()
		}
		if err := os.Remove(place); err != nil {
			return fmt.Errorf("skills: %w", err)
		}
		return nil
	}
	c := coming{may: may, step: step}
	var files []File
	for _, f := range h.List {
		if !c.has(f) {
			continue
		}
		if isReadOnly(e.dir, f.Path) {
			return inFile{f.Path, ErrReadOnly}
		}
		files = append(files, f)
	}
	slices.SortStableFunc(files, func(a, b File) int { return order(!isMain(a.Path)) - order(!isMain(b.Path)) })
	w, err := writer(e.dir)
	if err != nil {
		return err
	}
	closed := false
	defer func() {
		if !closed {
			_ = w.Close()
		}
	}()
	for _, f := range files {
		if err := c.remove(w, f); err != nil {
			return err
		}
	}
	closed = true
	if err := w.Close(); err != nil {
		return fmt.Errorf("skills: %w", err)
	}
	// Only an empty folder goes: what does not travel keeps it.
	if left, err := os.ReadDir(e.dir); err == nil && len(left) == 0 {
		if err := os.Remove(e.dir); err != nil {
			return fmt.Errorf("skills: %w", err)
		}
	}
	return nil
}

// Folder is where the zips are below the config group's root.
const Folder = "skills/packed"

// zipPath is the path of the zip of the skill name, below the group's root.
func zipPath(name string) string { return Folder + "/" + name + zipExt }

const zipExt = ".zip"

// nameOf returns the skill that a path below the group's root is the zip of,
// and, of a conflict copy, the skill whose it is. One with a name that is no
// skill's is no zip of one.
func nameOf(p string) (name string, isCopy, ok bool) {
	if of, yes := workspace.CopyOf(p); yes {
		p, isCopy = of, true
	}
	name, ok = strings.CutPrefix(p, Folder+"/")
	if !ok || strings.Contains(name, "/") {
		return "", false, false
	}
	name, ok = strings.CutSuffix(name, zipExt)
	return name, isCopy, ok && IsName(name)
}
