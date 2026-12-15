package skills

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/workspace"
)

// memory is what this machine remembers of its skills between turns. With none,
// everything is met again as never agreed, which deletes nothing.
type memory struct {
	Format int `json:"format"`
	// Folder is the skills folder, by its real path: over another, all is met
	// again.
	Folder string            `json:"folder"`
	Skills map[string]*skill `json:"skills"`
	// Packed is the last reading of the zips in the root.
	Packed workspace.Scan `json:"packed"`
	// News are what happened here since each profile was last told, by name.
	News []News `json:"news,omitempty"`
	// Again tells that all was met again, since when, and why.
	Again string `json:"again,omitempty"`

	path string
}

const memoryFormat = 1

// skill is what is remembered of one.
type skill struct {
	// Agreed is what it was when both were last alike, nil for never.
	Agreed *Agreed `json:"agreed,omitempty"`
	// Scan is the last reading of its folder.
	Scan workspace.Scan `json:"scan"`
	// Zip is the list of the zip whose hash is ZipHash.
	ZipHash string `json:"zipHash,omitempty"`
	// Clone tells that the zip is one of a git clone's.
	Clone bool `json:"clone,omitempty"`
	Zip   List `json:"zip,omitempty"`
	// Gone is when it was first seen gone from its folder.
	Gone time.Time `json:"gone,omitzero"`
	// LetGo tells that the owner let it go, gone or changed with many others:
	// it is not held for that until it has gone, though it waits for something
	// else meanwhile.
	LetGo bool `json:"letGo,omitempty"`
	// Sending is what both are to be once the zip with the hash File, put in
	// the root by this machine, is a version of the group.
	Sending *Agreed `json:"sending,omitempty"`
	File    string  `json:"file,omitempty"`
	// Over is the hash of the group's zip that it was put over.
	Over string `json:"over,omitempty"`
	// TooLarge is the sum of the list whose zip was too large to go.
	TooLarge string `json:"tooLarge,omitempty"`
	// Deleting are the hashes of the zip that this machine deletes, empty for
	// none: written before the file goes, it is what lets the group publish it,
	// and no later version's.
	Deleting []string `json:"deleting,omitempty"`
	// Coming are the lists that were being written in its folder since it was
	// last whole, and Removing that its files are being taken away: what is
	// there meanwhile is nobody's change.
	Coming   []List `json:"coming,omitempty"`
	Removing bool   `json:"removing,omitempty"`
	// Ran tells that it ran programs by itself before what is coming.
	Ran bool `json:"ran,omitempty"`
	// Updating is the update from its author that is being written here, nil
	// for none (design 50); Brought, the record of the version last brought,
	// until the turn has sent it: so the record is never lost.
	Updating *Updating `json:"updating,omitempty"`
	Brought  *Version  `json:"brought,omitempty"`
	// Asked is the hash of the zip that the owner asked for here, "" for none:
	// when that one comes it is not held, nor told as news. Another is.
	Asked string `json:"asked,omitempty"`
	// Waits is why nothing is done of it, Word the owner's word that it waits
	// for, if any, and Since when that began.
	Waits string    `json:"waits,omitempty"`
	Word  Word      `json:"word,omitempty"`
	Since time.Time `json:"since,omitzero"`
}

// loadMemory reads what is remembered at path of the skills folder. What does
// not read, or is of another folder, is begun again, and Again says it.
func loadMemory(path, folder string) (*memory, error) {
	m := &memory{Format: memoryFormat, Folder: folder, Skills: map[string]*skill{}, path: path}
	data, err := atomicfile.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return m, nil
	}
	if err != nil {
		return nil, fmt.Errorf("skills: %w", err)
	}
	var was memory
	if err := json.Unmarshal(data, &was); err != nil || was.Format != memoryFormat || was.Skills == nil {
		m.Again = "what was remembered of them did not read"
		return m, nil //nolint:nilerr // said, and begun again: it deletes nothing
	}
	for name, s := range was.Skills {
		if s == nil {
			delete(was.Skills, name)
		}
	}
	if was.Folder != folder {
		m.Packed, m.News, m.Again = was.Packed, was.News, "the skills folder is another one"
		return m, nil
	}
	was.path = path
	return &was, nil
}

func (m *memory) save() error {
	data, err := json.Marshal(m)
	if err != nil {
		return fmt.Errorf("skills: %w", err)
	}
	if err := place(m.path, data, atomicfile.Replace); err != nil {
		return fmt.Errorf("skills: %w", err)
	}
	return nil
}

// aside ends the names of what place put aside.
const aside = ".old-"

// place puts data at path with replace, atomicfile's. Windows refuses for a long
// time to replace a file that another program has mapped in its memory, though
// nobody has it open, and lets it be renamed: seen under the load of many tests,
// for minutes, most likely an antivirus's doing. Then the old one is put aside
// first. A program that ends between the two leaves none, which is all met again
// and deletes nothing.
func place(path string, data []byte, replace func(string, []byte) error) error {
	err := replace(path, data)
	if err == nil || !atomicfile.InUse(err) {
		return err
	}
	// What was put aside before, and could not be deleted then.
	was, _ := filepath.Glob(path + aside + "*")
	for _, p := range was {
		_ = os.Remove(p)
	}
	old := path + aside + strconv.FormatInt(time.Now().UnixNano(), 36)
	if os.Rename(path, old) != nil {
		return err
	}
	if err := replace(path, data); err != nil {
		return errors.Join(err, os.Rename(old, path))
	}
	_ = os.Remove(old)
	return nil
}

// of returns what is remembered of the skill name, made when there is nothing.
func (m *memory) of(name string) *skill {
	if m.Skills[name] == nil {
		m.Skills[name] = &skill{}
	}
	return m.Skills[name]
}

// Kind is what happened to a skill.
type Kind string

const (
	// Came is another machine's, new here.
	Came Kind = "came"
	// Changed is one that another machine changed.
	Changed Kind = "changed"
	// Deleted is one that another machine deleted.
	Deleted Kind = "deleted"
	// Stays is one deleted here and changed on another machine, so it is back.
	Stays Kind = "stays"
)

// News is something that another machine did of a skill here.
type News struct {
	Name string    `json:"name"`
	Kind Kind      `json:"kind"`
	At   time.Time `json:"at"`
	// Runs tells that it may run programs by itself now, as a plugin of Claude
	// Code's does, and could not before.
	Runs bool `json:"runs,omitempty"`
}

// maxNews bounds what is kept for the notices.
const maxNews = 200

// Word is a word of the owner's that a skill waits for.
type Word string

const (
	// ToKeep says that it was changed here and on another machine, and one is to be
	// kept.
	ToKeep Word = "keep"
	// ToDelete says that it is gone from here with many others at once, and is deleted
	// on the other machines when it is let go.
	ToDelete Word = "delete"
	// ToSend says that it was changed here with many others at once, and goes when it is
	// let go.
	ToSend Word = "send"
	// ToMend says that it has files here and no SKILL.md, so it is none here, and the
	// group has it.
	ToMend Word = "mend"
	// ToLetIn says that it came from another machine, and this one lets nothing in by
	// itself.
	ToLetIn Word = "let in"
)

// Told is what there is to say of the skills in a notice.
type Told struct {
	News []News
	// Words are the skills that wait for each word, by name.
	Words map[Word][]string
}

// Recorded forgets, of the versions brought that the memory at path holds,
// those that the group's records now say (design 50, 52, 7): until then the
// first half says them in every cycle. It is to be called with the skills' lock.
func Recorded(path string, recs map[string]Version) error {
	data, err := atomicfile.ReadFile(path)
	if err != nil {
		return nil //nolint:nilerr // nothing remembered: nothing to forget
	}
	var m memory
	if err := json.Unmarshal(data, &m); err != nil || m.Format != memoryFormat {
		return nil //nolint:nilerr // what does not read is the next turn's to begin again
	}
	changed := false
	for name, s := range m.Skills {
		if rec, ok := recs[name]; ok && s != nil && s.Brought != nil && *s.Brought == rec {
			s.Brought, changed = nil, true
		}
	}
	if !changed {
		return nil
	}
	m.path = path
	return m.save()
}

// AgreedSums are, by skill, the sum of the group's list that this machine
// was last alike with, as remembered at path.
func AgreedSums(path string) map[string]string {
	out := map[string]string{}
	data, err := atomicfile.ReadFile(path)
	if err != nil {
		return out
	}
	var m memory
	if json.Unmarshal(data, &m) != nil {
		return out
	}
	for name, s := range m.Skills {
		if s != nil && s.Agreed != nil {
			out[name] = s.Agreed.Group
		}
	}
	return out
}

// ToTell reads what is remembered at path for a notice, with no lock: the file is
// always whole.
func ToTell(path string) (Told, error) {
	out := Told{Words: map[Word][]string{}}
	data, err := atomicfile.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return out, fmt.Errorf("skills: %w", err)
	}
	var m memory
	if err := json.Unmarshal(data, &m); err != nil || m.Format != memoryFormat {
		return out, nil //nolint:nilerr // the next turn begins it again, and says so
	}
	out.News = m.News
	for _, name := range slices.Sorted(maps.Keys(m.Skills)) {
		if s := m.Skills[name]; s != nil && s.Word != "" {
			out.Words[s.Word] = append(out.Words[s.Word], name)
		}
	}
	return out, nil
}

// deletingIn are the skills whose zips what is remembered in data says are to be
// deleted, with their hashes; none when it does not read.
func deletingIn(data []byte) map[string][]string {
	var m struct {
		Format int `json:"format"`
		Skills map[string]struct {
			Deleting []string `json:"deleting"`
		} `json:"skills"`
	}
	out := map[string][]string{}
	if json.Unmarshal(data, &m) != nil || m.Format != memoryFormat {
		return out
	}
	for name, s := range m.Skills {
		out[name] = s.Deleting
	}
	return out
}
