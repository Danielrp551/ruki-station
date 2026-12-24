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
	"path/filepath"
	"slices"
	"time"
)

// The name lines (research 76, the owner's D15b2-2). A name given in an old
// window that was then left with nothing said (a /rename there) is in a tail
// set aside. Its machine does not write it again after the end: the other
// machine's words could set it aside again each time (77, 7). The machine
// where the conversation went on adds it at the end of its own file, once the
// conversation is closed there, as 15b1 adds anything, and only if no name was
// given on its side since the two parted. It is then a piece of that
// machine's after its own, and the machine that set its end aside adds it as
// it adds anything.

// nameKinds are the lines that give a name a person gave: written together by
// /rename (research 76, lines that only name).
var nameKinds = map[string]bool{"custom-title": true, "agent-name": true}

// nameLine tells whether raw is a line that gives a name, and names no line.
func nameLine(raw []byte) bool {
	var l struct {
		Type   string          `json:"type"`
		UUID   string          `json:"uuid"`
		Parent json.RawMessage `json:"parentUuid"`
		Leaf   string          `json:"leafUuid"`
	}
	if json.Unmarshal(raw, &l) != nil {
		return false
	}
	return nameKinds[l.Type] && l.UUID == "" && len(l.Parent) == 0 && l.Leaf == ""
}

// lines calls each with every line of b, its line end included.
func lines(b []byte, each func(raw []byte)) {
	for len(b) > 0 {
		i := bytes.IndexByte(b, '\n')
		if i < 0 {
			each(b)
			return
		}
		each(b[:i+1])
		b = b[i+1:]
	}
}

// pieceNamed tells whether piece p gives a name: read once, and what was
// found kept by its name.
func (s Shadow) pieceNamed(p Piece) (bool, error) {
	key := "n " + p.Path
	if s.memo != nil {
		s.memo.seen[key] = true
		if got, ok := s.memo.Named[key]; ok {
			return got, nil
		}
	}
	b, err := s.bytes(p)
	if err != nil {
		return false, err
	}
	got := false
	lines(b, func(raw []byte) { got = got || nameLine(bytes.TrimSpace(raw)) })
	if s.memo != nil {
		s.memo.Named[key] = got
		s.memo.changed = true
	}
	return got, nil
}

// named tells whether a piece of c gives a name.
func (s Shadow) named(c Chain) (bool, error) {
	for _, p := range c {
		if got, err := s.pieceNamed(p); err != nil || got {
			return got, err
		}
	}
	return false, nil
}

// lastNamed is the last piece of c that gives a name; ok is false when none
// does.
func (s Shadow) lastNamed(c Chain) (Piece, bool, error) {
	for i := len(c) - 1; i >= 0; i-- {
		if got, err := s.pieceNamed(c[i]); err != nil || got {
			return c[i], got, err
		}
	}
	return Piece{}, false, nil
}

// nameLines are the lines of c that give the last name given in it: the last
// line of each kind, in their order, each as it was written.
func (s Shadow) nameLines(c Chain) ([]byte, error) {
	last := map[string][]byte{}
	var order []string
	for _, p := range c {
		b, err := s.bytes(p)
		if err != nil {
			return nil, err
		}
		lines(b, func(raw []byte) {
			l := bytes.TrimSpace(raw)
			if !nameLine(l) || raw[len(raw)-1] != '\n' {
				return
			}
			var k struct {
				Type string `json:"type"`
			}
			_ = json.Unmarshal(l, &k)
			if _, ok := last[k.Type]; ok {
				order = slices.DeleteFunc(order, func(o string) bool { return o == k.Type })
			}
			last[k.Type] = append([]byte(nil), l...)
			order = append(order, k.Type)
		})
	}
	var out []byte
	for _, k := range order {
		out = append(append(out, last[k]...), '\n')
	}
	return out, nil
}

// toName is a file here that carries the names given in an end set aside.
type toName struct {
	file  string
	known cutState
	lines []byte
}

// toCarryNames looks at file, here as the cutter cut it and alike to the end:
// when this machine went on with the conversation (it cut the end's last
// piece), a head set aside gave a name since it parted from the end, and no
// name was given on the end's side since, the name is carried after every
// file was looked at, if the conversation is closed here then too.
func (s Shadow) toCarryNames(file string, t Tree, e ending, known cutState, tn *turn) {
	if _, _, side, ok := conversationOf(file); !ok || side || e.c == nil || len(e.aside) == 0 || known.Sum != e.c.End().Sum {
		return
	}
	if !slices.ContainsFunc(t.bySum[known.Sum], func(p Piece) bool { return p.Machine == s.Machine }) {
		return
	}
	var from Chain
	var last Piece
	for _, h := range e.aside {
		k := branch(h, e.c)
		p, named, err := s.lastNamed(h[k:])
		if err == nil && named {
			var given bool
			if given, err = s.named(e.c[k:]); err == nil && given {
				continue
			}
		}
		if err != nil {
			// What cannot be read decides nothing: nothing is carried.
			tn.r.Problems = append(tn.r.Problems, fmt.Sprintf("%s: the names given: %v", file, err))
			return
		}
		if !named {
			continue
		}
		// Of several, the one whose last name was cut last.
		if from == nil || p.Time > last.Time || (p.Time == last.Time && p.Sum > last.Sum) {
			from, last = h[k:], p
		}
	}
	if from == nil {
		return
	}
	why := ""
	if tn.noted[file] {
		why = whyNoted
	}
	if why == "" {
		why = tn.look.why(sessionOf(file))
	}
	if why == "" && s.now().Sub(time.Unix(0, known.Mtime)) <= untouched {
		why = whyTouched
	}
	if why != "" {
		tn.r.NotAdded[why]++
		return
	}
	b, err := s.nameLines(from)
	if err != nil {
		tn.r.Problems = append(tn.r.Problems, fmt.Sprintf("%s: the names given: %v", file, err))
		return
	}
	if len(b) > 0 {
		tn.names = append(tn.names, toName{file: file, known: known, lines: b})
	}
}

// carryAll adds the names of names at the end of their files, one note each,
// as 15b1 adds: noted first, opened sharing all and to add at the end only,
// the file as the cutter cut it, written in one write and read back. What the
// cutter remembers is left as it was: it cuts the names as this machine's.
func (s Shadow) carryAll(names []toName, waiting *notes, r *ShadowReport) {
	for _, a := range names {
		if !s.WriteUntil.IsZero() && s.now().After(s.WriteUntil) {
			r.NotAdded[whyLate]++
			continue
		}
		if s.Free != nil {
			free, err := s.Free(s.Projects)
			if err != nil {
				r.NotAdded[whyNoFree]++
				r.Problems = append(r.Problems, fmt.Sprintf("the free space where %s is: %v", s.Projects, err))
				continue
			}
			if free < s.Floor+uint64(len(a.lines)) {
				r.NotAdded[whyNoRoom]++
				s.short(free, s.Floor+uint64(len(a.lines)))
				continue
			}
		}
		h := sha256.New()
		if err := h.(encoding.BinaryUnmarshaler).UnmarshalBinary(a.known.Hash); err != nil {
			r.Problems = append(r.Problems, fmt.Sprintf("%s: the names given: %v", a.file, err))
			continue
		}
		h.Write(a.lines)
		n := note{Kind: noteNames, File: a.file, Was: a.known, End: hex.EncodeToString(h.Sum(nil)), Length: int64(len(a.lines)), Own: sumBytes(a.lines), Lines: string(a.lines)}
		all := notes{Files: append(slices.Clone(waiting.Files), n)}
		if err := all.save(s.NotesPath); err != nil {
			r.Problems = append(r.Problems, "the notes of a writing: "+err.Error())
			return
		}
		outcome := addRefused
		why := s.openNow().why(sessionOf(a.file))
		if why == "" {
			var err error
			if outcome, err = s.appendNames(n); err != nil {
				r.Problems = append(r.Problems, fmt.Sprintf("%s: the names given: %v", a.file, err))
			}
		}
		switch outcome {
		case addWritten, addLonger:
			r.NamesCarried = append(r.NamesCarried, a.file+": "+titleOf(a.lines))
		case addNotOurs:
			r.MetAnother = append(r.MetAnother, a.file+": somebody added as the names given were carried: it stopped there")
		case addBroken:
			waiting.Files = append(waiting.Files, n)
		default:
			if why == "" {
				why = whyChanged
			}
			r.NotAdded[why]++
		}
		if err := waiting.save(s.NotesPath); err != nil {
			r.Problems = append(r.Problems, "the notes of a writing: "+err.Error())
		}
	}
}

// titleOf is the name the lines b give.
func titleOf(b []byte) string {
	if t := readLinks(b, false).Title; t != "" {
		return fmt.Sprintf("the name %q, given where its end was set aside, carried", t)
	}
	return "the name given where its end was set aside, carried"
}

// sumBytes is the digest of b, in hex.
func sumBytes(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

// appendNames writes the names of n at the end of its file, which must be as
// the cutter cut it, in one write, and reads them back.
func (s Shadow) appendNames(n note) (string, error) {
	path := filepath.Join(s.Projects, filepath.FromSlash(n.File))
	s.hook("names-open", n.File)
	f, id, err := openAppend(path)
	if err != nil {
		return addRefused, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return addRefused, err
	}
	if id != n.Was.ID || info.Size() != n.Was.Size || info.ModTime().UnixNano() != n.Was.Mtime {
		return addRefused, nil
	}
	if tail, err := tailOf(f.File, n.Was.Size); err != nil || tail != n.Was.Tail {
		return addRefused, err
	}
	s.hook("names-checked", n.File)
	if info, err := f.Stat(); err != nil || info.Size() != n.Was.Size {
		return addNotOurs, err
	}
	if err := f.Append([]byte(n.Lines)); err != nil {
		return addBroken, err
	}
	if err := f.Sync(); err != nil {
		return addBroken, err
	}
	s.hook("names-written", n.File)
	info, err = f.Stat()
	if err != nil {
		return addBroken, err
	}
	meant := n.Was.Size + n.Length
	if info.Size() < meant {
		return addNotOurs, nil
	}
	own := sha256.New()
	if _, err := io.Copy(own, io.NewSectionReader(f, n.Was.Size, n.Length)); err != nil {
		return addBroken, err
	}
	if hex.EncodeToString(own.Sum(nil)) != n.Own {
		return addNotOurs, nil
	}
	if info.Size() > meant {
		return addLonger, nil
	}
	return addWritten, nil
}

// forwardNames takes a note of the names carried forward: written whole, the
// note goes and the cutter cuts them as this machine's; the start of them, or
// zeros, are cut back once the conversation is closed; anything else is left
// as it is, and said.
func (s Shadow) forwardNames(n note, cut State) (string, cutState, string, error) {
	known, ok := cut.Files[n.File]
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
	size, meant := info.Size(), n.Was.Size+n.Length
	if id != n.Was.ID {
		return "drop", cutState{}, "another file is there now; left as it is", nil
	}
	if tail, err := tailOf(f, n.Was.Size); err != nil || tail != n.Was.Tail || size < n.Was.Size {
		return "drop", cutState{}, "not as it was before its old end; left as it is", err
	}
	if size == n.Was.Size {
		return "drop", cutState{}, "nothing was added", nil
	}
	got := make([]byte, min(size, meant)-n.Was.Size)
	if _, err := f.ReadAt(got, n.Was.Size); err != nil && !errors.Is(err, io.EOF) {
		return "wait", cutState{}, "it does not read", err
	}
	if size >= meant && string(got) == n.Lines {
		return "written", cutState{}, "the names given were written; cut as this machine's", nil
	}
	mine := size <= meant
	zeros := false
	for i := range got {
		if !zeros && got[i] != n.Lines[i] {
			zeros = true
		}
		if zeros && got[i] != 0 {
			mine = false
		}
	}
	if !mine {
		return "drop", cutState{}, "not what was added; left as it is", nil
	}
	if !s.Place {
		return "wait", cutState{}, "placing is off: nothing is cut back", nil
	}
	if why := s.openNow().why(sessionOf(n.File)); why != "" {
		return "wait", cutState{}, why, nil
	}
	if s.now().Sub(info.ModTime()) <= untouched {
		return "wait", cutState{}, whyTouched, nil
	}
	if err := s.cutBack(path, id, n.Was.Size, size); err != nil {
		return "wait", cutState{}, "it could not be cut back", err
	}
	return "cut back", cutState{}, "", nil
}
