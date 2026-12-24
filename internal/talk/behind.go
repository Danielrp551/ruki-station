package talk

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
)

// What a turn leaves for the hooks (research 79, 15c): talk/behind.json,
// written whole by the shadow under the cutter's lock, right after placing,
// at every turn. It names the conversations whose window here is behind what
// another machine said since, or read a file as it was written; a hook of
// Claude Code's reads it at each prompt, and stops the prompt typed in such a
// window, or says a word in one that already parted. It is small, and read
// with atomicfile's own open, which shares delete (S10).
//
// A conversation is named only for the reasons that pass by themselves once
// its window is closed (B2): open here, open lately, written in the last
// minute; never for a doubt, a chain check that failed, the disk's floor, a
// tail 15b2a refuses, or placing off. And only when the other machine said
// something after what this file holds in common with it (B6): a peek, a
// /rename or names carried never stop a window here.

// BehindFor is how long what a turn found holds: past it, a hook lets every
// prompt go (B2, S7).
const BehindFor = 5 * time.Minute

// carryFor is how long a conversation named is named again by a turn that
// could not compare it, as its file was written after it was cut: a window
// that writes as a turn runs is not let go for it, and what was found is not
// kept for ever.
const carryFor = 10 * time.Minute

// Why a conversation is named.
const (
	// WhyBehind is a file that is a beginning of the group's end: what came is
	// added once it is closed.
	WhyBehind = "behind"
	// WhyPartedSilent is a file that went on after the parting with a silent
	// tail only, its window's own control lines and stopped prompts (B1):
	// 15b2a sets it aside once closed.
	WhyPartedSilent = "parted-silent"
	// WhyReadBefore is a file a turn wrote into, whose window was found open
	// two seconds after: it may have read the file just before the writing
	// (S1). It is stopped in that window alone.
	WhyReadBefore = "read-before-writing"
	// WhyParted is a file where this machine and the other both said
	// something after they parted: not stopped, a word once (D15c-7).
	WhyParted = "parted"
)

// Every time in it is in Unix nanoseconds: a hook reads it at each prompt,
// and a time with an offset loads the time zone's data, which costs a fresh
// process on Windows 130 ms and more (the review of 15c, F2).

// Behind is what a turn left for the hooks.
type Behind struct {
	// At is when it was written, Until when it no longer holds.
	At    int64 `json:"at"`
	Until int64 `json:"until"`
	// Placing is off when nothing is placed: every prompt goes.
	Placing bool `json:"placing"`
	// Projects is Claude Code's projects folder, its real path.
	Projects string `json:"projects,omitempty"`
	// Entries are the conversations named.
	Entries []BehindEntry `json:"entries,omitempty"`
}

// BehindEntry is one conversation named.
type BehindEntry struct {
	// File is <key>/<id>.jsonl, the id in lower case.
	File string `json:"file"`
	// ID is the file's identity here when it was judged (its volume and
	// index), and Size its size then.
	ID   string `json:"id"`
	Size int64  `json:"size"`
	// Came is what the other machine said that this file does not hold.
	Came Came `json:"came"`
	// Why is one of WhyBehind, WhyPartedSilent, WhyReadBefore, WhyParted.
	Why string `json:"why"`
	// Windows are the processes of a window that may have read the file as it
	// was written (WhyReadBefore).
	Windows []Window `json:"windows,omitempty"`
	// Judged is when it was found so.
	Judged int64 `json:"judged"`
}

// Came is what the other machine said: the uuid of the first node of what is
// to be added, the machine's short id, the time written on its first word
// said, and on the first word of its last piece with something said, the
// nearest the pieces tell of its last word (0 where none is written).
type Came struct {
	UUID    string `json:"uuid,omitempty"`
	Machine string `json:"machine"`
	First   int64  `json:"first,omitempty"`
	Last    int64  `json:"last,omitempty"`
}

// Window is a Claude Code process: its pid, and its start as a registration
// records it ("" where that is not compared). Began is that start as a time,
// and Registered when its registration file was made, each zero where it is
// not known: never written.
type Window struct {
	PID        int       `json:"pid"`
	Start      string    `json:"start,omitempty"`
	Began      time.Time `json:"-"`
	Registered time.Time `json:"-"`
}

// maxBehind is the most a hook reads of behind.json.
const maxBehind = 1 << 20

// ReadBehind reads what a turn left at path, opened sharing delete; none is
// the zero Behind, which lets every prompt go.
func ReadBehind(path string) (Behind, error) {
	var b Behind
	f, err := atomicfile.OpenNow(path)
	if errors.Is(err, fs.ErrNotExist) {
		return b, nil
	}
	if err != nil {
		return b, err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxBehind+1))
	if err != nil {
		return b, err
	}
	if len(data) > maxBehind {
		return b, fmt.Errorf("talk: %s holds more than %d bytes", path, maxBehind)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return b, nil
	}
	if err := json.Unmarshal(data, &b); err != nil {
		var kind *json.UnmarshalTypeError
		if errors.As(err, &kind) {
			// Of an earlier build, its times written as text: it holds
			// nothing, and the next turn writes it anew.
			return Behind{}, nil
		}
		return Behind{}, fmt.Errorf("talk: %s does not read: %w", path, err)
	}
	return b, nil
}

// Holds tells whether b says anything at now: written, not past its time, and
// placing on.
func (b Behind) Holds(now time.Time) bool {
	n := now.UnixNano()
	// Never longer than a turn writes: one damaged, or of a release to come,
	// holds no longer (the review of 15c, G5).
	until := min(b.Until, b.At+int64(BehindFor))
	return b.Placing && b.At != 0 && n < until && n >= b.At-int64(time.Minute)
}

// Stops tells an entry whose window is stopped: of the reasons this release
// knows, but parted, which is told. One of a release to come does neither
// (the review of 15c, G5).
func (e BehindEntry) Stops() bool {
	switch e.Why {
	case WhyBehind, WhyPartedSilent, WhyReadBefore:
		return true
	}
	return false
}

// Named are the entries of b for the conversation of project key and id, as
// a hook's transcript path names them: none when b holds nothing. The id is
// compared in lower case; the key as the projects folder's system compares
// names, fold tells whether in any case.
func (b Behind) Named(key, id string, now time.Time, fold bool) []BehindEntry {
	if !b.Holds(now) {
		return nil
	}
	id = strings.ToLower(id)
	var out []BehindEntry
	for _, e := range b.Entries {
		k, rest, ok := strings.Cut(e.File, "/")
		if !ok || rest != id+".jsonl" {
			continue
		}
		if k == key || fold && strings.EqualFold(k, key) {
			out = append(out, e)
		}
	}
	return out
}

// ClearBehind writes at path that nothing is placed: every prompt goes
// (place --off, a leave, the uninstall; S11).
func ClearBehind(path string) error {
	if _, err := os.Lstat(filepath.Dir(path)); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	now := time.Now().UnixNano()
	return writeBehind(path, Behind{At: now, Until: now})
}

func writeBehind(path string, b Behind) error {
	data, err := json.Marshal(b)
	if err != nil {
		return err
	}
	return atomicfile.Replace(path, data)
}

// What a hook finds of an entry, against the file now (research 79, the stop,
// step 4).
const (
	// StillSo: the entry holds; the window is stopped, or told.
	StillSo = "still so"
	// StillAnother: the file is another now (15b2a made the new one).
	StillAnother = "another file"
	// StillAdded: what came was added.
	StillAdded = "added"
	// StillOtherWindow: it was read before writing by another window.
	StillOtherWindow = "another window"
)

// stillRead is the most read of a file at the size judged, to find the first
// node there.
const stillRead = 64 << 10

// Still tells what entry e is against the conversation's file at path now, in
// the window whose process is pid, begun at start: of another identity, it
// lets go; of the same, with the line of what came at the size judged, what
// came was added; read before writing by another window, it is not this
// one's. An error lets the prompt go.
func Still(path string, e BehindEntry, pid int, start string) (string, error) {
	f, id, err := openShared(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	if id != e.ID {
		return StillAnother, nil
	}
	if e.Why == WhyReadBefore {
		if slices.ContainsFunc(e.Windows, func(w Window) bool {
			return w.PID == pid && (w.Start == "" || start == "" || w.Start == start)
		}) {
			return StillSo, nil
		}
		return StillOtherWindow, nil
	}
	if e.Came.UUID == "" {
		return StillSo, nil
	}
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	if info.Size() <= e.Size {
		return StillSo, nil
	}
	first, whole, err := firstNode(io.NewSectionReader(f, e.Size, min(info.Size()-e.Size, stillRead)), info.Size()-e.Size <= stillRead)
	switch {
	case err != nil:
		return "", err
	case first == e.Came.UUID:
		return StillAdded, nil
	case first == "" && !whole:
		return "", errors.New("talk: no node in what follows the size judged")
	}
	return StillSo, nil
}

// firstNode is the uuid of the first line of r that has one, "" for none;
// whole tells r holds the rest of the file, so that none is no node at all.
func firstNode(r io.Reader, whole bool) (string, bool, error) {
	br := bufio.NewReader(r)
	for {
		raw, err := br.ReadBytes('\n')
		if len(raw) > 0 && (err == nil || whole) {
			var l struct {
				UUID string `json:"uuid"`
			}
			if json.Unmarshal(bytes.TrimSpace(raw), &l) == nil && l.UUID != "" {
				return l.UUID, whole, nil
			}
		}
		if errors.Is(err, io.EOF) {
			return "", whole, nil
		}
		if err != nil {
			return "", whole, err
		}
	}
}

// fireTail is how much of a transcript's end is read for its last line.
const fireTail = 8 << 10

// ScheduledFire tells whether the transcript at path ends with a cron's or a
// /loop's firing: its last line, in the last 8 KB, is a system line
// scheduled_task_fire (research 79, T50). A typed prompt's line is written
// after the hook, so it is never the last.
func ScheduledFire(path string) (bool, error) {
	f, _, err := openShared(path)
	if err != nil {
		return false, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return false, err
	}
	from := max(0, info.Size()-fireTail)
	b := make([]byte, info.Size()-from)
	if _, err := f.ReadAt(b, from); err != nil && !errors.Is(err, io.EOF) {
		return false, err
	}
	b = bytes.TrimRight(b, "\r\n\t ")
	if i := bytes.LastIndexByte(b, '\n'); i >= 0 {
		b = b[i+1:]
	} else if from > 0 {
		return false, nil // a last line longer than what is read: no firing's
	}
	var l struct {
		Type    string `json:"type"`
		Subtype string `json:"subtype"`
	}
	if json.Unmarshal(bytes.TrimSpace(b), &l) != nil {
		return false, nil
	}
	return l.Type == "system" && l.Subtype == "scheduled_task_fire", nil
}

// behindTurn is what a turn of the shadow finds for the hooks, and the notes
// a window left at /exit that it honors.
type behindTurn struct {
	// was is what the turn before left; entries are this turn's; judged the
	// files compared this turn, which it names or not by what it found.
	was     Behind
	entries []BehindEntry
	judged  map[string]bool
	// read are the files written this turn that a window had open two seconds
	// after.
	read []readBefore
	// free is what is free where each folder is, asked once a turn.
	free map[string]freeSpace
	// left are the notes a window left at /exit, by their file in lower case;
	// honored the files whose note let them go this turn; gone the notes to
	// take away.
	left    map[string]Left
	honored map[string]bool
	gone    []string
	// short is how many bytes the disk lacked for the most the floor kept
	// from being written this turn (ShadowReport.Short).
	short uint64
}

type freeSpace struct {
	n   uint64
	err error
}

// readBefore is a file written, whose window was open right after.
type readBefore struct {
	file    string
	c       Chain
	from    int64
	windows []Window
	// id and size are the file's, where the cutter does not know it yet.
	id   string
	size int64
}

// short keeps that want bytes were to be free where free are: what the
// floor kept from being written, said in the notices with how much to free.
func (s Shadow) short(free, want uint64) {
	if s.behind != nil && want > free {
		s.behind.short = max(s.behind.short, want-free)
	}
}

// passes tells a reason a writing waits that passes by itself once the window
// is closed (B2).
func passes(why string) bool { return why == whyOpen || why == whyLately || why == whyTouched }

// saidAfter are the first and the last pieces of c from the byte from on that
// another machine cut with something said.
func (s Shadow) saidAfter(c Chain, from int64) (first, last Piece, ok bool) {
	for _, p := range c {
		if p.Offset+p.Size <= from || p.Machine == s.Machine || len(p.Said) == 0 {
			continue
		}
		if !ok {
			first, ok = p, true
		}
		last = p
	}
	return first, last, ok
}

// cameOf is what came in c from the byte from on: the uuid of its first node,
// when it is to be added, and its pieces said.
func (s Shadow) cameOf(c Chain, from int64, first, last Piece, added bool) Came {
	cm := Came{Machine: first.Machine[:min(8, len(first.Machine))], First: saidAt(first.First), Last: saidAt(last.First)}
	if !added {
		return cm
	}
	const most = 4 << 20
	var pending []byte
	read := int64(0)
	_ = s.rangeOf(c, from, func(b []byte) error {
		pending = append(pending, b...)
		read += int64(len(b))
		for {
			i := bytes.IndexByte(pending, '\n')
			if i < 0 {
				break
			}
			var l struct {
				UUID string `json:"uuid"`
			}
			if json.Unmarshal(bytes.TrimSpace(pending[:i]), &l) == nil && l.UUID != "" {
				cm.UUID = l.UUID
				return errStop
			}
			pending = pending[i+1:]
		}
		if read > most {
			return errStop
		}
		return nil
	})
	return cm
}

// saidAt is a time written on a line, in Unix nanoseconds; 0 for none.
func saidAt(written string) int64 {
	t, err := time.Parse(time.RFC3339Nano, written)
	if err != nil {
		return 0
	}
	return t.UnixNano()
}

// room tells whether need more bytes keep the disk's floor where dir is: one
// whose free space cannot be read has none.
func (s Shadow) room(dir string, need int64) bool {
	if s.Free == nil {
		return true
	}
	bt := s.behind
	f, ok := bt.free[dir]
	if !ok {
		f.n, f.err = s.Free(dir)
		bt.free[dir] = f
	}
	return f.err == nil && f.n >= s.Floor+uint64(max(need, 0)) //nolint:gosec // a size, never negative
}

// unjudged takes file as not compared this turn: it was written after it was
// cut, and what the turn before named of it holds a while yet.
func (s Shadow) unjudged(file string) {
	if s.behind != nil {
		delete(s.behind.judged, file)
	}
}

// name keeps entry for the hooks.
func (s Shadow) name(e BehindEntry) {
	if s.behind == nil {
		return
	}
	e.Judged = s.now().UnixNano()
	s.behind.entries = append(s.behind.entries, e)
}

// nameBehind names file, behind the group's end and held back now by why
// (research 79, behind): when why passes by itself, the other machine said
// something after what the file holds, and the disk keeps its floor for what
// is to be added.
func (s Shadow) nameBehind(file string, e ending, known cutState, why string, check addCheck) {
	if s.behind == nil || e.c == nil || !passes(why) {
		return
	}
	first, last, ok := s.saidAfter(e.c, known.Size)
	if !ok || !s.room(s.Projects, check.Length) {
		return
	}
	s.name(BehindEntry{File: file, ID: known.ID, Size: known.Size, Why: WhyBehind, Came: s.cameOf(e.c, known.Size, first, last, true)})
}

// namePartedSilent names file, a head set aside with its silent tail after k
// and held back now by why (B1): when why passes by itself, the other machine
// said something after k, and 15b2a would set the tail aside once it does:
// every line of it silent, nothing set aside under its other name, and room
// for the new file and the tail.
func (s Shadow) namePartedSilent(file string, end Chain, known cutState, k Piece, why string) {
	if s.behind == nil || !passes(why) {
		return
	}
	at := k.Offset + k.Size
	first, last, ok := s.saidAfter(end, at)
	if !ok || !s.room(s.Projects, end.Size()+known.Size-at) || s.AsideDir != "" && !s.room(s.AsideDir, known.Size-at) {
		return
	}
	name := filepath.Join(s.Projects, filepath.FromSlash(file))
	if ok, err := there(name + asideSuffix); err != nil || ok {
		return
	}
	if came, err := moved(name); err != nil || len(came) > 0 {
		return
	}
	if !s.silentTail(file, known, k) {
		return
	}
	s.name(BehindEntry{File: file, ID: known.ID, Size: known.Size, Why: WhyPartedSilent, Came: s.cameOf(end, at, first, last, true)})
}

// silentTail tells whether this machine's own tail of file, after k, is all of
// kinds known to say nothing, as weighAside reads it, and keeps what it found.
// One that cannot be read is not.
func (s Shadow) silentTail(file string, known cutState, k Piece) bool {
	key := "q " + known.Sum + " " + k.Sum
	if s.memo != nil {
		s.memo.seen[key] = true
		if why, ok := s.memo.Tails[key]; ok {
			return why == ""
		}
	}
	f, id, err := openShared(filepath.Join(s.Projects, filepath.FromSlash(file)))
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil || id != known.ID || info.Size() != known.Size || info.ModTime().UnixNano() != known.Mtime {
		return false
	}
	if tail, err := tailOf(f, known.Size); err != nil || tail != known.Tail {
		return false
	}
	_, _, loud, err := readTail(f, k.Offset+k.Size, known.Size)
	if err != nil {
		return false
	}
	if s.memo != nil {
		s.memo.Tails[key] = loud
		s.memo.changed = true
	}
	return loud == ""
}

// nameParted names file, where this machine and another both said something
// since they parted (D15c-7): a word, once a session, and the prompt goes.
// Only while its window is open here, lately, or wrote it a minute ago.
func (s Shadow) nameParted(file string, t Tree, heads []Chain, known cutState, why string) {
	if s.behind == nil || !passes(why) {
		return
	}
	kc := t.Chain(known.Sum)
	if kc == nil {
		return
	}
	for _, g := range heads {
		if g.End().Sum == known.Sum || t.Leads(known.Sum, g.End().Sum) {
			continue
		}
		b := branch(kc, g)
		if !saidFrom(kc, b) {
			continue
		}
		at := int64(0)
		if b > 0 {
			at = g[b-1].Offset + g[b-1].Size
		}
		if first, last, ok := s.saidAfter(g, at); ok {
			s.name(BehindEntry{File: file, ID: known.ID, Size: known.Size, Why: WhyParted, Came: s.cameOf(g, at, first, last, false)})
			return
		}
	}
}

// writeBehindTurn writes what this turn found for the hooks: what it named,
// the windows that read a file as it was written, and what the turn before
// named that this one could not compare, for a while (carryFor). cut is what
// the cutter remembers now; noted the files a writing waits in.
func (s Shadow) writeBehindTurn(cut State, noted map[string]bool, doubt bool, r *ShadowReport) {
	if s.BehindPath == "" || s.behind == nil {
		return
	}
	bt := s.behind
	now := s.now()
	out := Behind{At: now.UnixNano(), Until: now.Add(BehindFor).UnixNano(), Placing: s.Place, Projects: s.Projects}
	if !s.Place {
		s.saveBehind(out, r)
		return
	}
	out.Entries = append(out.Entries, bt.entries...)
	read := map[string]int{}
	for _, rb := range bt.read {
		st, ok := cut.Files[rb.file]
		if rb.id != "" {
			st, ok = cutState{ID: rb.id, Size: rb.size}, true
		}
		if !ok {
			continue
		}
		// Only what came with something said stops a window (B6): a peek, a
		// /rename or names carried never do (the review of 15c, F3).
		first, last, said := s.saidAfter(rb.c, rb.from)
		if !said {
			continue
		}
		e := BehindEntry{File: rb.file, ID: st.ID, Size: st.Size, Why: WhyReadBefore, Windows: rb.windows, Judged: now.UnixNano(),
			Came: s.cameOf(rb.c, rb.from, first, last, false)}
		read[rb.file] = len(out.Entries)
		out.Entries = append(out.Entries, e)
	}
	for _, e := range bt.was.Entries {
		if !strings.EqualFold(bt.was.Projects, s.Projects) || !bt.was.Placing {
			break
		}
		path := filepath.Join(s.Projects, filepath.FromSlash(e.File))
		if e.Why == WhyReadBefore {
			// Named for as long as a window that may have read the file before
			// it was written runs, and the file is the one written.
			st, ok := cut.Files[e.File]
			if !ok || st.ID != e.ID || s.Alive == nil {
				continue
			}
			live := slices.DeleteFunc(slices.Clone(e.Windows), func(w Window) bool { return !s.Alive(w.PID, w.Start) })
			if len(live) == 0 {
				continue
			}
			if i, ok := read[e.File]; ok {
				for _, w := range live {
					if !slices.ContainsFunc(out.Entries[i].Windows, func(v Window) bool { return v.PID == w.PID && v.Start == w.Start }) {
						out.Entries[i].Windows = append(out.Entries[i].Windows, w)
					}
				}
				continue
			}
			e.Windows = live
			out.Entries = append(out.Entries, e)
			continue
		}
		// Not compared this turn: named again for a while, unless a doubt or a
		// writing of this program's waits in it, or it is another file now,
		// or it is of a reason this release does not know.
		if !e.Stops() && e.Why != WhyParted || bt.judged[e.File] || noted[e.File] || doubt || now.UnixNano()-e.Judged >= int64(carryFor) || now.UnixNano() < e.Judged-int64(time.Minute) {
			continue
		}
		if _, id, err := identity(path); err != nil || id != e.ID {
			continue
		}
		out.Entries = append(out.Entries, e)
	}
	s.saveBehind(out, r)
}

func (s Shadow) saveBehind(b Behind, r *ShadowReport) {
	if err := os.MkdirAll(filepath.Dir(s.BehindPath), 0o700); err != nil {
		r.Problems = append(r.Problems, "what is left for the hooks: "+err.Error())
		return
	}
	if err := writeBehind(s.BehindPath, b); err != nil {
		r.Problems = append(r.Problems, "what is left for the hooks: "+err.Error())
	}
	for _, e := range b.Entries {
		r.Named = append(r.Named, e.File+": "+e.Why)
	}
}
