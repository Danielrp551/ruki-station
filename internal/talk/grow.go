package talk

import (
	"bytes"
	"crypto/sha256"
	"encoding"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
)

// Adding at the end (research 73, 15b1): a growing file here that is a step on
// the way to the group's one end gets what came added at its end, when its
// conversation is closed here. Nothing is chosen and nothing is set aside: two
// ends are 15b2's. The writing is noted first, so that a turn stopped in the
// middle is taken forward at the next, never back; the file is opened sharing
// all and for adding at its end only; what was written is read back; and what
// the cutter remembers is set, so that what was added is never sent again as
// this machine's.

// The reasons a file behind is not added to, in the order they are looked at.
const (
	whyEnds      = "more than one end"
	whyMidLine   = "it ends in the middle of a line"
	whyChain     = "a piece fails the chain check"
	whyNoWay     = "not on a way of pieces from here"
	whyNotGroups = "the group's bytes do not make its end"
	whyNoted     = "a writing of this program's waits in it"
	whyOpen      = "open here"
	whyLately    = "open here in the last two minutes"
	whyDoubt     = "what is open here cannot be told"
	whyTouched   = "written here in the last minute"
	whyNoRoom    = "the disk would be too full"
	whyNoFree    = "the disk's free space cannot be read"
	whyUnkept    = "what the cutter remembers could not be kept"
	whyLate      = "past the turn's eighth minute"
	whyChanged   = "it changed as it was opened"
)

// lately is how long a conversation seen open counts as open (73, condition
// 3): a Claude Code that left writes its last lines after its registration
// is gone (T20), and one that is opened reads before it registers (T17).
const lately = 2 * time.Minute

// untouched is how long nobody must have written a file before it is written
// into: opening a conversation touches its time (T19).
const untouched = time.Minute

// A batch is at most so many files and so many bytes: one note and one
// cutter's state for each.
const (
	batchFiles = 64
	batchBytes = 256 << 20
)

// note is what is written down of a file before something is written into it.
type note struct {
	// Kind is the writing's: "" adds what came at its end (15b1), noteAside
	// sets a silent end aside, noteNames adds the name lines given where the
	// end was set aside (15b2a, aside.go).
	Kind string `json:"kind,omitempty"`
	File string `json:"file"`
	// Was is what the cutter knew of it: its identity, size, time, digest,
	// the state of the hash, and the digest of its last bytes.
	Was cutState `json:"was"`
	// End is the content it is to be; Length and Own the length and the
	// digest of the bytes to add.
	End    string `json:"end"`
	Length int64  `json:"length,omitempty"`
	Own    string `json:"own,omitempty"`
	// Of a silent end set aside: At and AtSum are where the file parts from
	// the end, K, its size and digest; Size is the end's size; Tail the
	// digest of the bytes from K to the file's end, set aside; Copy where
	// they are copied, below the folder of what is set aside.
	At    int64  `json:"at,omitempty"`
	AtSum string `json:"atSum,omitempty"`
	Size  int64  `json:"size,omitempty"`
	Tail  string `json:"tail,omitempty"`
	Copy  string `json:"copy,omitempty"`
	// Lines are the name lines carried (names.go).
	Lines string `json:"lines,omitempty"`
	// Join is how far a putting together of a file set aside and what Claude
	// Code wrote by its name has gone (aside.go, together).
	Join *joining `json:"join,omitempty"`
	// placed tells, in a turn, that the end was given the file's name.
	placed bool
}

// notes are the notes of the writings not finished.
type notes struct {
	Files []note `json:"files"`
}

// loadNotes reads the notes at path; none is no notes.
func loadNotes(path string) (notes, error) {
	var n notes
	if path == "" {
		return n, nil
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return n, nil
	}
	if err != nil {
		return n, err
	}
	if err := json.Unmarshal(b, &n); err != nil {
		return notes{}, fmt.Errorf("talk: the notes of a writing %s do not read: %w", path, err)
	}
	return n, nil
}

// save writes n at path whole, flushed, or takes the file away when there is
// no note. With no path, nothing can be noted, and nothing is written.
func (n notes) save(path string) error {
	if path == "" {
		if len(n.Files) == 0 {
			return nil
		}
		return errors.New("talk: no place for the notes of a writing")
	}
	if len(n.Files) == 0 {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	b, err := json.Marshal(n)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return atomicfile.Replace(path, b)
}

// look is what was found of the conversations open here, at one reading.
type look struct {
	// now are those open now, recent those seen open in the last two minutes.
	now, recent map[string]bool
	// doubt is why it cannot be told, "" when it can: every conversation is
	// then open.
	doubt string
}

// why tells why the conversation id is open, or "" when it is not.
func (l look) why(id string) string {
	id = strings.ToLower(id)
	switch {
	case l.doubt != "":
		return whyDoubt
	case l.now[id]:
		return whyOpen
	case l.recent[id]:
		return whyLately
	}
	return ""
}

// openNow reads the registrations again, and keeps what it found: a
// conversation seen open, and a doubt, count for two minutes after they were
// last seen. Only a change is kept, so that found.json is not written each
// turn while a conversation is open.
func (s Shadow) openNow() look {
	l := look{now: map[string]bool{}, recent: map[string]bool{}}
	if s.Open == nil {
		return l
	}
	ids, err := s.Open()
	now := s.now().UnixNano()
	for id := range ids {
		l.now[strings.ToLower(id)] = true
	}
	m := s.memo
	if m == nil {
		m = &memo{}
	}
	if m.unread != nil && err == nil {
		// What was open lately is not known: a doubt, now and, kept, for two
		// minutes.
		err = m.unread
	}
	if m.Open == nil {
		m.Open = map[string]int64{}
	}
	for id := range l.now {
		if v, ok := m.Open[id]; !ok || v != 0 {
			m.Open[id] = 0
			m.changed = true
		}
	}
	for id, v := range m.Open {
		switch {
		case l.now[id]:
		case v == 0:
			m.Open[id] = now
			m.changed = true
			l.recent[id] = true
		case now-v < int64(lately):
			l.recent[id] = true
		default:
			delete(m.Open, id)
			m.changed = true
		}
	}
	switch {
	case err != nil:
		l.doubt = err.Error()
		if !m.Doubt {
			m.Doubt = true
			m.changed = true
		}
	case m.Doubt:
		m.Doubt, m.DoubtGone = false, now
		m.changed = true
		l.doubt = "in doubt at the last look"
	case m.DoubtGone != 0 && now-m.DoubtGone < int64(lately):
		l.doubt = "in doubt in the last two minutes"
	case m.DoubtGone != 0:
		m.DoubtGone = 0
		m.changed = true
	}
	return l
}

// addCheck is what the bytes from a content here to the group's end were
// found to be: whether the cutter's hash, continued over them, makes the end;
// whether the end is at a line's end; their length and digest.
type addCheck struct {
	OK      bool   `json:"ok"`
	LineEnd bool   `json:"lineEnd"`
	Length  int64  `json:"length"`
	Own     string `json:"own"`
}

// checkAdd weighs the bytes of content c after the cutter's known: the
// content's range from its size to the end, whatever the pieces' borders,
// with nothing of Claude Code's opened (74, 8: the group's digests are
// another machine's data). Kept by both digests.
func (s Shadow) checkAdd(c Chain, known cutState) (addCheck, error) {
	key := "a " + known.Sum + " " + c.End().Sum
	if s.memo != nil {
		s.memo.seen[key] = true
		if got, ok := s.memo.Adds[key]; ok {
			return got, nil
		}
	}
	var got addCheck
	h := sha256.New()
	goesOn := h.(encoding.BinaryUnmarshaler).UnmarshalBinary(known.Hash) == nil
	own := sha256.New()
	var last byte
	err := s.rangeOf(c, known.Size, func(b []byte) error {
		h.Write(b)
		own.Write(b)
		got.Length += int64(len(b))
		last = b[len(b)-1]
		return nil
	})
	if err != nil {
		return got, err
	}
	got.OK = goesOn && got.Length > 0 && hex.EncodeToString(h.Sum(nil)) == c.End().Sum
	got.LineEnd = last == '\n'
	got.Own = hex.EncodeToString(own.Sum(nil))
	if s.memo != nil {
		s.memo.Adds[key] = got
		s.memo.changed = true
	}
	return got, nil
}

// errStop ends a walk of rangeOf early.
var errStop = errors.New("talk: stop")

// rangeOf gives each of c's pieces' bytes from from to the content's end, in
// order: one slice per piece, never empty.
func (s Shadow) rangeOf(c Chain, from int64, each func([]byte) error) error {
	for _, p := range c {
		if p.Offset+p.Size <= from {
			continue
		}
		b, err := s.bytes(p)
		if err != nil {
			return err
		}
		if p.Offset < from {
			b = b[from-p.Offset:]
		}
		if len(b) == 0 {
			continue
		}
		if err := each(b); err != nil {
			if errors.Is(err, errStop) {
				return nil
			}
			return err
		}
	}
	return nil
}

// toAdd is a file behind that may be added to this turn.
type toAdd struct {
	file  string
	c     Chain
	known cutState
	check addCheck
	last  time.Time
}

// addable tells why file, here as the cutter cut it (known) and behind the
// group's content, is not to be added to now, or "" when it is (73,
// conditions 1 to 4, in their order; the disk's floor is the batch's). The
// group's one end is the conversation's end (research 76): a head set aside
// stays in the tree for good, and keeps nothing from being added.
func (s Shadow) addable(file string, t Tree, e ending, known cutState, l look, noted map[string]bool) (string, addCheck, error) {
	if e.c == nil {
		return e.why, addCheck{}, nil
	}
	c := e.c
	check, err := s.checkAdd(c, known)
	if err != nil {
		return "", check, err
	}
	if !check.LineEnd {
		return whyMidLine, check, nil
	}
	for _, p := range c {
		if p.Offset+p.Size > known.Size && e.ck.failed[p.Path] {
			return whyChain, check, nil
		}
	}
	if !t.Leads(known.Sum, c.End().Sum) {
		return whyNoWay, check, nil
	}
	if !check.OK {
		return whyNotGroups, check, nil
	}
	if noted[file] {
		return whyNoted, check, nil
	}
	return s.heldBy(file, known, l), check, nil
}

// openNowFor is why file's conversation is open, read again right before it
// is written: open lately is not, when the note its window left at /exit was
// honored this turn (research 79, D15c-1).
func (s Shadow) openNowFor(file string) string {
	why := s.openNow().why(sessionOf(file))
	if why == whyLately && s.behind != nil && s.behind.honored[file] {
		return ""
	}
	return why
}

// heldBy tells why file, here as the cutter cut it (known), waits for its
// window: open now, in doubt, open lately, written in the last minute; ""
// when it does not. A note its window left at /exit, honored, waits for
// neither lately nor untouched (research 79, D15c-1).
func (s Shadow) heldBy(file string, known cutState, l look) string {
	why := l.why(sessionOf(file))
	honored := (why == "" || why == whyLately) && s.leftHonored(file, known, l)
	if honored && s.behind != nil {
		s.behind.honored[file] = true
	}
	if why == whyLately && honored {
		why = ""
	}
	if why == "" && !honored && s.now().Sub(time.Unix(0, known.Mtime)) <= untouched {
		why = whyTouched
	}
	return why
}

// addAll adds what came to the files of adds, the most recent conversations
// first, in batches: the notes written first, the cutter's state kept once a
// batch is done, and only then the notes taken away (73, the writing, 1 to
// 7). waiting are the notes that stay: those a turn before left, and those of
// a writing that broke off or that the cutter could not keep.
func (s Shadow) addAll(adds []toAdd, cut State, waiting *notes, r *ShadowReport) {
	sort.SliceStable(adds, func(i, j int) bool { return adds[i].last.After(adds[j].last) })
	for len(adds) > 0 {
		if !s.WriteUntil.IsZero() && s.now().After(s.WriteUntil) {
			r.NotAdded[whyLate] += len(adds)
			return
		}
		// The batch: as many as fit, and the disk keeps its floor after them.
		// What is free that cannot be told writes nothing.
		var free uint64
		if s.Free != nil {
			got, err := s.Free(s.Projects)
			if err != nil {
				r.NotAdded[whyNoFree] += len(adds)
				r.Problems = append(r.Problems, fmt.Sprintf("the free space where %s is: %v", s.Projects, err))
				return
			}
			free = got
		}
		var batch []toAdd
		var size int64
		rest := adds[:0:0]
		for _, a := range adds {
			switch {
			case len(batch) >= batchFiles || (len(batch) > 0 && size+a.check.Length > batchBytes):
				rest = append(rest, a)
			case s.Free != nil && free < s.Floor+uint64(size+a.check.Length): //nolint:gosec // sizes, never negative
				r.NotAdded[whyNoRoom]++
				s.short(free, s.Floor+uint64(size+a.check.Length)) //nolint:gosec // sizes, never negative
			default:
				batch = append(batch, a)
				size += a.check.Length
			}
		}
		adds = rest
		if len(batch) == 0 {
			continue
		}
		if !s.addBatch(batch, cut, waiting, r) {
			// What the cutter remembers could not be kept: nothing more is
			// written this turn.
			r.NotAdded[whyUnkept] += len(adds)
			return
		}
	}
}

// added is what came of one file of a batch.
type added struct {
	a       toAdd
	n       note
	outcome string
	// ended is when its bytes were written and flushed: a window that read
	// the file before is told by it (research 79, read-before-writing). id
	// and size are the file's then, where the cutter does not know it.
	ended time.Time
	id    string
	size  int64
}

// addBatch writes one batch, and tells whether what the cutter remembers was
// kept: when it was not, the notes of what was written stay, for the next
// turn to take forward, and nothing is counted as added (found by the
// independent review of 15b1: a second batch wrote its notes over the
// first's).
func (s Shadow) addBatch(batch []toAdd, cut State, waiting *notes, r *ShadowReport) bool {
	all := notes{Files: append([]note(nil), waiting.Files...)}
	for _, a := range batch {
		all.Files = append(all.Files, note{File: a.file, Was: a.known, End: a.c.End().Sum, Length: a.check.Length, Own: a.check.Own})
	}
	if err := all.save(s.NotesPath); err != nil {
		r.Problems = append(r.Problems, "the notes of a writing: "+err.Error())
		return true
	}
	var done []added
	changed := false
	base := len(waiting.Files)
	for i, a := range batch {
		n := all.Files[base+i]
		if why := s.openNowFor(a.file); why != "" {
			// Read again right before the file is opened (73, condition 3).
			r.NotAdded[why]++
			s.nameBehind(a.file, ending{c: a.c}, a.known, why, a.check)
			continue
		}
		outcome, state, err := s.addOne(n, a.c, a.last)
		ended := time.Now()
		if err != nil {
			r.Problems = append(r.Problems, fmt.Sprintf("%s: not added: %v", a.file, err))
		}
		switch outcome {
		case addWritten, addLonger:
			cut.Files[a.file] = state
			changed = true
			done = append(done, added{a: a, n: n, outcome: outcome, ended: ended})
		case addNotOurs:
			done = append(done, added{a: a, n: n, outcome: outcome, ended: ended})
		case addRefused:
			r.NotAdded[whyChanged]++
			s.unjudged(a.file)
		case addBroken:
			// What was written of it is the next turn's to take forward.
			waiting.Files = append(waiting.Files, n)
		}
	}
	// What the cutter remembers is kept first; only then are the notes taken
	// away. A turn stopped between finds them, and goes forward.
	if s.testHook != nil {
		s.testHook("save", s.CutPath)
	}
	if changed {
		if err := cut.Save(s.CutPath); err != nil {
			r.Problems = append(r.Problems, "the cutter's state: "+err.Error())
			for _, d := range done {
				if d.outcome != addNotOurs {
					waiting.Files = append(waiting.Files, d.n)
				}
			}
			if err := waiting.save(s.NotesPath); err != nil {
				r.Problems = append(r.Problems, "the notes of a writing: "+err.Error())
			}
			// Written all the same: one opened as it was written is said.
			s.recheck(done, r)
			return false
		}
	}
	if err := waiting.save(s.NotesPath); err != nil {
		r.Problems = append(r.Problems, "the notes of a writing: "+err.Error())
	}
	for _, d := range done {
		switch d.outcome {
		case addWritten:
			r.Added++
			r.AddedBytes += d.n.Length
			r.nowIs(d.a.file, "alike")
		case addLonger:
			r.Added++
			r.AddedBytes += d.n.Length
			r.nowIs(d.a.file, "ahead")
			r.MetAnother = append(r.MetAnother, d.a.file+": somebody added after what came was added; what they added goes on as this machine's")
		case addNotOurs:
			r.nowIs(d.a.file, "written into")
			r.MetAnother = append(r.MetAnother, d.a.file+": somebody added as what came was added: it stopped there, and the next cut sends what is there, two ends")
		}
	}
	s.recheck(done, r)
	return true
}

// recheck looks again, a moment after, at the conversations written: a
// Claude Code reads a conversation before it registers (T17), so one
// registered a moment after it was written may have read it before. Each is
// said in MayHaveBeenOpened; and, for the hooks, a window that may have read
// its file before the writing is stopped until it is closed (nameWindows).
func (s Shadow) recheck(done []added, r *ShadowReport) {
	if len(done) == 0 {
		return
	}
	if s.RecheckAfter > 0 {
		time.Sleep(s.RecheckAfter)
	}
	l := s.openNow()
	for _, d := range done {
		if why := l.why(sessionOf(d.a.file)); why == whyOpen || why == whyDoubt {
			r.MayHaveBeenOpened = append(r.MayHaveBeenOpened, d.a.file+": may have been opened as it was written; leave it there and open it again")
		}
	}
	s.nameWindows(done, l)
}

// readWithin is how long after a writing's end a window that read the file
// before it may have registered: measured with Claude Code 2.1.355 under
// load, one that read before had its registration made 0.17 to 0.70 s before
// the end, one that read after 0.12 to 1.63 s after it (research 79, L8;
// x21). A margin on the side of stopping.
const readWithin = 500 * time.Millisecond

// nameWindows keeps, for the hooks, the windows that l, the reading after the
// writings, found registered for a conversation written that the reading
// right before its writing did not (none: it would not have been written):
// those whose registration file was made no later than readWithin after the
// file's own end, or when that cannot be told; and none whose process began
// after the end. With a doubt at l, every window of it that could be read (the
// review of 15c, G1).
func (s Shadow) nameWindows(done []added, l look) {
	if s.behind == nil || s.Windows == nil {
		return
	}
	for _, d := range done {
		id := sessionOf(d.a.file)
		why := l.why(id)
		if why != whyOpen && why != whyDoubt || d.outcome == addNotOurs {
			continue
		}
		ws := s.Windows(strings.ToLower(id))
		if why == whyOpen {
			ws = slices.DeleteFunc(ws, func(w Window) bool {
				return !w.Registered.IsZero() && w.Registered.After(d.ended.Add(readWithin)) || !w.Began.IsZero() && w.Began.After(d.ended)
			})
		}
		if len(ws) == 0 {
			continue
		}
		from := d.n.Was.Size
		if d.n.Kind == noteAside {
			from = d.n.At
		}
		s.behind.read = append(s.behind.read, readBefore{file: d.a.file, c: d.a.c, from: from, windows: ws, id: d.id, size: d.size})
	}
}

// nowIs counts file, said behind when it was compared, as it is now that it
// was written into: alike, ahead, or neither (somebody wrote into it too:
// it is cut, and compared, at the next turn).
func (r *ShadowReport) nowIs(file, is string) {
	i := slices.Index(r.BehindFiles, file)
	if i < 0 {
		return
	}
	r.BehindFiles = slices.Delete(r.BehindFiles, i, i+1)
	r.Behind--
	r.counted(is, file)
}

// wasSetAside counts file, said apart or ahead (was) when it was compared, as
// alike now that its silent end was set aside.
func (r *ShadowReport) wasSetAside(file, was string) {
	switch was {
	case "apart":
		if i := slices.Index(r.ApartFiles, file); i >= 0 {
			r.ApartFiles = slices.Delete(r.ApartFiles, i, i+1)
			r.Apart--
		}
	case "ahead":
		r.Ahead--
	default:
		return
	}
	r.counted("alike", file)
}

// counted counts file as is.
func (r *ShadowReport) counted(is, file string) {
	switch is {
	case "alike":
		r.Alike++
	case "ahead":
		r.Ahead++
	default:
		r.Unsettled = append(r.Unsettled, file+": "+is+" as what came was added; cut and compared at the next turn")
	}
}

// What came of one file's adding.
const (
	addRefused = "refused"  // not as it was cut: nothing written
	addWritten = "written"  // written, and the file is as meant
	addLonger  = "longer"   // written, and somebody added after it
	addNotOurs = "not ours" // somebody added before it: the range is not ours
	addBroken  = "broken"   // the writing broke off: its note stays
)

// addOne adds the bytes n says, from content c, at the end of its file
// (73, the writing, 2 to 6): opened sharing all and for adding at the end
// only, it must be the file the cutter cut, of the size and time it cut it
// at, its last bytes as they were; the bytes are written one write per piece
// and flushed, read back, and the file's time set to its last line's.
func (s Shadow) addOne(n note, c Chain, last time.Time) (string, cutState, error) {
	path := filepath.Join(s.Projects, filepath.FromSlash(n.File))
	if s.testHook != nil {
		s.testHook("open", path)
	}
	f, id, err := openAppend(path)
	if err != nil {
		return addRefused, cutState{}, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return addRefused, cutState{}, err
	}
	if id != n.Was.ID || info.Size() != n.Was.Size || info.ModTime().UnixNano() != n.Was.Mtime {
		return addRefused, cutState{}, nil
	}
	if tail, err := tailOf(f.File, n.Was.Size); err != nil || tail != n.Was.Tail {
		return addRefused, cutState{}, err
	}
	if s.testHook != nil {
		s.testHook("checked", path)
	}
	h := sha256.New()
	if err := h.(encoding.BinaryUnmarshaler).UnmarshalBinary(n.Was.Hash); err != nil {
		return addRefused, cutState{}, err
	}
	// Every write ends at a line's end: a piece may end in the middle of a
	// line (one longer than a piece), and a line another program writes
	// between two of ours must never land inside one of ours. A long line goes
	// whole, in one write. Before each, the file must end where the last one
	// ended: a line of Claude Code's written between two of ours would else be
	// followed by our next, which hides it (research 77, 10). It stops there.
	var pending []byte
	at, met := n.Was.Size, false
	part := func(b []byte) error {
		info, err := f.Stat()
		if err != nil {
			return err
		}
		if info.Size() != at {
			met = true
			return errStop
		}
		if err := f.Append(b); err != nil {
			return err
		}
		at += int64(len(b))
		return nil
	}
	err = s.rangeOf(c, n.Was.Size, func(b []byte) error {
		h.Write(b)
		pending = append(pending, b...)
		i := bytes.LastIndexByte(pending, '\n')
		if i < 0 {
			return nil
		}
		if err := part(pending[:i+1]); err != nil {
			return err
		}
		if s.testHook != nil {
			s.testHook("appended", path)
		}
		pending = append(pending[:0], pending[i+1:]...)
		return nil
	})
	if err == nil && !met && len(pending) > 0 {
		// The end is at a line's end (condition 1): never so.
		err = part(pending)
	}
	if err == nil {
		err = f.Sync()
	}
	if err != nil {
		// What was written, if any, is the next turn's to take forward.
		return addBroken, cutState{}, err
	}
	if met {
		// What was written of ours, if any, is the start of what came: the
		// cutter's state stays, and the next cut sends what is there.
		return addNotOurs, cutState{}, nil
	}
	if s.testHook != nil {
		s.testHook("written", path)
	}
	meant := n.Was.Size + n.Length
	state, outcome, err := s.readBack(f, id, n, h, meant)
	if err != nil {
		return addBroken, cutState{}, err
	}
	if outcome == addNotOurs {
		return outcome, cutState{}, nil
	}
	if outcome == addWritten {
		// Its time is its last line's, never later than now (74, 10); a
		// file somebody added to after is left the time they gave it.
		if now := s.now(); last.IsZero() || last.After(now) {
			last = now
		}
		if err := f.SetTime(last); err != nil {
			return addBroken, cutState{}, err
		}
	}
	info, err = f.Stat()
	if err != nil {
		return addBroken, cutState{}, err
	}
	state.Mtime = info.ModTime().UnixNano()
	return outcome, state, nil
}

// readBack reads what was written through f, the file of note n, and tells
// whether it is ours: the range written read back and hashed, and the size
// looked at. h is the hash continued over what was written. The state is
// what the cutter is to remember, but its time.
func (s Shadow) readBack(f *appendFile, id string, n note, h io.Writer, meant int64) (cutState, string, error) {
	info, err := f.Stat()
	if err != nil {
		return cutState{}, addNotOurs, err
	}
	size := info.Size()
	if size < meant {
		return cutState{}, addNotOurs, nil
	}
	own := sha256.New()
	if _, err := io.Copy(own, io.NewSectionReader(f, n.Was.Size, n.Length)); err != nil {
		return cutState{}, addNotOurs, err
	}
	if hex.EncodeToString(own.Sum(nil)) != n.Own {
		return cutState{}, addNotOurs, nil
	}
	hh := h.(interface {
		Sum([]byte) []byte
		encoding.BinaryMarshaler
	})
	if hex.EncodeToString(hh.Sum(nil)) != n.End {
		return cutState{}, addNotOurs, errors.New("talk: what was added does not make the group's end")
	}
	state, err := hh.MarshalBinary()
	if err != nil {
		return cutState{}, addNotOurs, err
	}
	tail, err := tailOf(f.File, meant)
	if err != nil {
		return cutState{}, addNotOurs, err
	}
	// The size meant, not the size now: what somebody added after is cut on
	// from there, as a piece after the other machine's, where the chain
	// check sees it (74, 3).
	st := cutState{ID: id, Size: meant, Sum: n.End, Hash: state, Tail: tail, Checked: n.Was.Checked}
	if size > meant {
		return st, addLonger, nil
	}
	return st, addWritten, nil
}

// ForwardReport says what was found of the notes a turn left.
type ForwardReport struct {
	// Ended are the writings of what came that a turn stopped before it
	// looked again at their windows (recheck): the next shadow names every
	// window it finds on them (the review of 15c, H3).
	Ended []Ended `json:"ended,omitempty"`
	// Kept are the notes whose writing the cutter already knew; Finished
	// those whose writing was whole, and is known now; CutBack those whose
	// own bytes, or zeros, were cut back; Waiting those left for a later
	// turn, Dropped those taken away with nothing done, each with why.
	Kept, Finished, CutBack, Waiting, Dropped []string
	Problems                                  []string
}

// Forward takes forward the notes a turn left, before the cutter runs, under
// its lock (73, the notes are taken forward; 74, 4): a turn stopped between
// writing into a file and keeping what the cutter remembers would else send
// this program's bytes as this machine's. Forward, never back:
//
//   - the cutter already at the note's end: the note goes;
//   - what follows the old end is all of what was meant: what the cutter
//     remembers is set, as after a writing;
//   - it is the start of what was meant, or zeros, and the file no longer than
//     meant: with the conditions met again, it is cut back to the old end, and
//     the cutter and the shadow take it from there; else it waits;
//   - anything else: nothing is cut, the note goes, and it is said.
func (s Shadow) Forward() (ForwardReport, error) {
	var r ForwardReport
	ns, err := loadNotes(s.NotesPath)
	if err != nil || len(ns.Files) == 0 {
		return r, err
	}
	cut, err := LoadState(s.CutPath)
	if err != nil {
		return r, err
	}
	ix, err := LoadIndex(s.Root, s.IndexPath)
	if err != nil {
		return r, err
	}
	s.memo = loadMemo(s.MemoPath)
	if s.memo.unread != nil {
		// Said here: what is kept below reads again, and the turn after
		// would say nothing of it (found by the second review of 15b1).
		r.Problems = append(r.Problems, "what was found: "+s.memo.unread.Error())
	}
	var waiting []note
	changed := false
	for i := range ns.Files {
		n := ns.Files[i]
		// A note that changes as its writing goes on is kept at once, with
		// every other note as it was found: none is lost on a stop.
		keep := func(u note) error {
			all := slices.Clone(ns.Files)
			all[i] = u
			return notes{Files: all}.save(s.NotesPath)
		}
		what, st, why, err := s.forward(&n, cut, ix, keep)
		if err != nil {
			r.Problems = append(r.Problems, fmt.Sprintf("%s: %v", n.File, err))
		}
		say := n.File
		if why != "" {
			say += ": " + why
		}
		switch what {
		case "kept", "finished":
			if n.Kind == "" || n.Kind == noteAside {
				from := n.Was.Size
				if n.Kind == noteAside {
					from = n.At
				}
				r.Ended = append(r.Ended, Ended{File: n.File, End: n.End, From: from})
			}
			if what == "kept" {
				r.Kept = append(r.Kept, say)
				break
			}
			cut.Files[n.File] = st
			changed = true
			r.Finished = append(r.Finished, say)
		case "written":
			// The names carried: the cutter cuts them as this machine's.
			r.Finished = append(r.Finished, say)
		case "cut back":
			r.CutBack = append(r.CutBack, say)
		case "wait":
			waiting = append(waiting, n)
			r.Waiting = append(r.Waiting, say)
		default:
			r.Dropped = append(r.Dropped, say)
		}
	}
	if changed {
		if err := cut.Save(s.CutPath); err != nil {
			return r, err
		}
	}
	if err := (notes{Files: waiting}).save(s.NotesPath); err != nil {
		return r, err
	}
	if err := s.memo.keep(s.MemoPath, false, s.now()); err != nil {
		r.Problems = append(r.Problems, "what was found: "+err.Error())
	}
	return r, nil
}

// Ended is a writing of what came into a conversation's file, to the content
// End, from the byte From on, that a turn took forward from its note.
type Ended struct {
	File string `json:"file"`
	End  string `json:"end"`
	From int64  `json:"from"`
}

// nameForwarded keeps, for the hooks, every window that l finds open on a
// conversation whose writing a turn before did not finish looking at
// (Forwarded): when it ended is not known, so none is left out, the safe
// side (the review of 15c, H3).
func (s Shadow) nameForwarded(pieces map[string][]Piece, l look) {
	if s.behind == nil || s.Windows == nil {
		return
	}
	for _, e := range s.Forwarded {
		id := sessionOf(e.File)
		if why := l.why(id); why != whyOpen && why != whyDoubt {
			continue
		}
		c := TreeOf(e.File, pieces[e.File]).Chain(e.End)
		ws := s.Windows(strings.ToLower(id))
		if c == nil || len(ws) == 0 {
			continue
		}
		s.behind.read = append(s.behind.read, readBefore{file: e.File, c: c, from: e.From, windows: ws})
	}
}

// forward takes one note forward: "kept", "finished" with the state to
// remember, "cut back", "wait", or "drop"; and why. A note of a file set
// aside may change as it goes: keep keeps it so at once, and n is what it is
// then.
func (s Shadow) forward(np *note, cut State, ix Index, keep func(note) error) (string, cutState, string, error) {
	n := *np
	switch n.Kind {
	case noteAside:
		return s.forwardAside(np, cut, ix, keep)
	case noteNames:
		return s.forwardNames(n, cut)
	case "":
	default:
		// A writing of a later program's: nothing is done with it, and it is
		// kept for that program.
		return "wait", cutState{}, "a writing of a kind not known here: " + n.Kind, nil
	}
	meant := n.Was.Size + n.Length
	known, ok := cut.Files[n.File]
	if ok && known.Sum == n.End && known.Size == meant {
		return "kept", cutState{}, "", nil
	}
	if !ok || !sameCut(known, n.Was) {
		return "drop", cutState{}, "the cutter knows it otherwise now", nil
	}
	path := filepath.Join(s.Projects, filepath.FromSlash(n.File))
	f, id, err := openShared(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "drop", cutState{}, "it is gone", nil
	}
	if err != nil {
		return "wait", cutState{}, "it does not open", err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return "wait", cutState{}, "it does not open", err
	}
	size := info.Size()
	if id != n.Was.ID {
		return "drop", cutState{}, "another file is there now; left as it is", nil
	}
	if tail, err := tailOf(f, n.Was.Size); err != nil || tail != n.Was.Tail || size < n.Was.Size {
		return "drop", cutState{}, "not as it was before its old end; left as it is", err
	}
	if size == n.Was.Size {
		return "drop", cutState{}, "nothing was added", nil
	}
	if size >= meant {
		own := sha256.New()
		if _, err := io.Copy(own, io.NewSectionReader(f, n.Was.Size, n.Length)); err != nil {
			return "wait", cutState{}, "it does not read", err
		}
		if hex.EncodeToString(own.Sum(nil)) == n.Own {
			return s.finish(n, f, id, size)
		}
	}
	if size > meant {
		return "drop", cutState{}, "not what was added; left as it is", nil
	}
	// The start of what was meant, then zeros, or zeros: this program's own.
	t := TreeOf(n.File, ix.Pieces[n.File])
	c := t.Chain(n.End)
	if c == nil {
		return "wait", cutState{}, "the group's pieces of what was meant are not all here", nil
	}
	mine, err := s.ownOrZeros(f, c, n, size)
	if err != nil {
		return "wait", cutState{}, "it does not read", err
	}
	if !mine {
		return "drop", cutState{}, "not what was added; left as it is", nil
	}
	if !s.Place {
		return "wait", cutState{}, "placing is off: nothing is cut back", nil
	}
	if why := s.again(n, t, info.ModTime()); why != "" {
		return "wait", cutState{}, why, nil
	}
	if err := s.cutBack(path, id, n.Was.Size, size); err != nil {
		return "wait", cutState{}, "it could not be cut back", err
	}
	return "cut back", cutState{}, "", nil
}

// finish sets what the cutter remembers of a file whose writing was whole
// (73, steps 4 to 7). Its time is set only with placing on and its
// conversation closed; else it keeps the time the writing gave it.
func (s Shadow) finish(n note, f *os.File, id string, size int64) (string, cutState, string, error) {
	meant := n.Was.Size + n.Length
	h := sha256.New()
	if err := h.(encoding.BinaryUnmarshaler).UnmarshalBinary(n.Was.Hash); err != nil {
		return "drop", cutState{}, "the cutter's hash does not go on", nil
	}
	added := make([]byte, 0, min(n.Length, 1<<20))
	if _, err := io.Copy(io.MultiWriter(h, &tailWriter{b: &added}), io.NewSectionReader(f, n.Was.Size, n.Length)); err != nil {
		return "wait", cutState{}, "it does not read", err
	}
	if hex.EncodeToString(h.Sum(nil)) != n.End {
		return "drop", cutState{}, "what was added does not make the group's end", nil
	}
	hash, err := h.(encoding.BinaryMarshaler).MarshalBinary()
	if err != nil {
		return "wait", cutState{}, "", err
	}
	tail, err := tailOf(f, meant)
	if err != nil {
		return "wait", cutState{}, "it does not read", err
	}
	st := cutState{ID: id, Size: meant, Sum: n.End, Hash: hash, Tail: tail, Checked: n.Was.Checked}
	why := ""
	if size > meant {
		why = "somebody added after it; what they added goes on as this machine's"
	}
	info, err := f.Stat()
	if err != nil {
		return "wait", cutState{}, "", err
	}
	st.Mtime = info.ModTime().UnixNano()
	if size != meant || !s.Place || s.openNow().why(sessionOf(n.File)) != "" {
		return "finished", st, why, nil
	}
	last, ok := lastStamp(added)
	if !ok {
		return "finished", st, why, nil
	}
	if now := s.now(); last.After(now) {
		last = now
	}
	a, aid, err := openAppend(filepath.Join(s.Projects, filepath.FromSlash(n.File)))
	if err != nil {
		return "finished", st, why, nil //nolint:nilerr // its time stays; what is remembered is right
	}
	defer func() { _ = a.Close() }()
	if ai, err := a.Stat(); err != nil || aid != id || ai.Size() != meant || a.SetTime(last) != nil {
		return "finished", st, why, nil
	}
	if ai, err := a.Stat(); err == nil {
		st.Mtime = ai.ModTime().UnixNano()
	}
	return "finished", st, why, nil
}

// tailWriter keeps the last MB written to it.
type tailWriter struct{ b *[]byte }

func (w *tailWriter) Write(p []byte) (int, error) {
	*w.b = append(*w.b, p...)
	if over := len(*w.b) - 1<<20; over > 0 {
		*w.b = append((*w.b)[:0], (*w.b)[over:]...)
	}
	return len(p), nil
}

// ownOrZeros tells whether the bytes of f from the note's old end to size are
// the start of what the note meant to add, then zeros, or zeros alone: what a
// writing stopped, or a power cut, leaves (74, 5). c is the group's content
// the note was for; what it gives from the old end must be the note's bytes.
func (s Shadow) ownOrZeros(f *os.File, c Chain, n note, size int64) (bool, error) {
	at := n.Was.Size
	zeros := false
	own := sha256.New()
	var length int64
	var ferr error
	err := s.rangeOf(c, n.Was.Size, func(b []byte) error {
		own.Write(b)
		length += int64(len(b))
		if at >= size {
			return nil
		}
		k := min(int64(len(b)), size-at)
		got := make([]byte, k)
		if _, err := f.ReadAt(got, at); err != nil {
			ferr = err
			return errStop
		}
		for i := range got {
			if !zeros && got[i] != b[i] {
				zeros = true
			}
			if zeros && got[i] != 0 {
				ferr = errStop
				return errStop
			}
		}
		at += k
		return nil
	})
	if err != nil {
		return false, err
	}
	if errors.Is(ferr, errStop) {
		return false, nil
	}
	if ferr != nil {
		return false, ferr
	}
	return length == n.Length && hex.EncodeToString(own.Sum(nil)) == n.Own && at == size, nil
}

// again tells why the conditions for writing into the file of n do not hold
// now, or "" when they do (73: conditions 1 to 4, checked again before this
// program's own bytes are cut back): the conversation's end (end.go) on the
// way from the old end, every piece on the way passing the chain check;
// closed here; nobody writing it in the last minute. The disk's floor is not
// a reason to keep what is cut back.
func (s Shadow) again(n note, t Tree, mtime time.Time) string {
	heads, _ := t.Heads()
	var r ShadowReport
	heads, told := s.fold(heads, &r)
	e := s.theEnd(t, heads, told, &r)
	if e.c == nil {
		return e.why
	}
	if e.c.End().Sum != n.End && !t.Leads(n.End, e.c.End().Sum) {
		return whyEnds
	}
	c := t.Chain(n.End)
	for _, p := range c {
		if p.Offset+p.Size > n.Was.Size && e.ck.failed[p.Path] {
			return whyChain
		}
	}
	if !t.Leads(n.Was.Sum, n.End) {
		return whyNoWay
	}
	if why := s.openNow().why(sessionOf(n.File)); why != "" {
		return why
	}
	if s.now().Sub(mtime) <= untouched {
		return whyTouched
	}
	return ""
}

// cutBack cuts the file at path, of identity id and size size, back to at:
// only what follows at, which was found this program's own or zeros. Between
// the look that found its conversation closed and the cut there is a moment
// in which Claude Code could open it and write: it is taken, as the look was
// made right before, and the identity and size are checked again here.
func (s Shadow) cutBack(path, id string, at, size int64) error {
	f, got, err := openCut(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if got != id || info.Size() != size {
		return errors.New("talk: it changed as it was to be cut back")
	}
	if err := f.Truncate(at); err != nil {
		return err
	}
	return f.Sync()
}
