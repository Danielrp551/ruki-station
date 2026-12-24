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
	"strings"
	"time"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
)

// Placing (design 67, 15a): what another machine had and this one never did
// is put into Claude Code's projects folder, where `claude --resume` finds it.
// Only a file that is not here, has one content, came whole and checked, ends
// at a line's end, and is no conversation open here; never one this machine
// had and has no more (Claude Code aged it out, or a person deleted it), nor
// one older than what this machine keeps, nor a conversation whose id is here
// in another project; a file of a conversation's folder only with its
// conversation. What the shadow put together is moved there, never written
// again: on the same disk, a second name and the first taken away.

var (
	// errPlaced is a file that is here already: another took the name first.
	errPlaced = errors.New("talk: a file is there already")
	// errOpenNow is a conversation that a session opened as it was placed.
	errOpenNow = errors.New("talk: its conversation is open here now")
	// errLinked is a file placed whose name in the shadow could not be taken
	// away: placed, and said.
	errLinked = errors.New("talk: placed, but its name in the shadow stays")
	// errMidLine is a conversation that ends in the middle of a line: the
	// rest of the line is to come.
	errMidLine = errors.New("talk: it ends in the middle of a line")
)

// local is what this machine's projects folder has of conversations: the
// project of each conversation id, read once a turn.
type local map[string]string

// localOf reads which conversation ids are in which project here.
func localOf(projects string) local {
	l := local{}
	keys, err := os.ReadDir(projects)
	if err != nil {
		return l
	}
	for _, k := range keys {
		if !k.IsDir() {
			continue
		}
		entries, err := os.ReadDir(filepath.Join(projects, k.Name()))
		if err != nil {
			continue
		}
		for _, e := range entries {
			if id := strings.TrimSuffix(e.Name(), ".jsonl"); id != e.Name() && session.MatchString(id) {
				l[strings.ToLower(id)] = k.Name()
			}
		}
	}
	return l
}

// conversationOf splits file into its project, its conversation's id, and
// whether it is a file of the conversation's folder rather than the
// conversation itself; ok is false for a path that is no conversation's (the
// design's list of what travels: <project>/<id>.jsonl, <project>/<id>/..., but
// mcp-tasks).
func conversationOf(file string) (project, id string, side, ok bool) {
	parts := strings.Split(file, "/")
	if len(parts) < 2 {
		return "", "", false, false
	}
	if len(parts) == 2 {
		id = strings.TrimSuffix(parts[1], ".jsonl")
		return parts[0], id, false, id != parts[1] && session.MatchString(id)
	}
	if !session.MatchString(parts[1]) || strings.EqualFold(parts[2], "mcp-tasks") {
		return "", "", false, false
	}
	return parts[0], parts[1], true, true
}

// placeable tells why file, which is not here, is not to be placed now, or ""
// when it is. placedNow are the conversations placed this turn.
func (s Shadow) placeable(file string, e ending, cut State, l look, here local, placedNow map[string]bool) string {
	project, id, side, ok := conversationOf(file)
	if !ok {
		return "no conversation's file"
	}
	if _, had := cut.Files[file]; had {
		return "gone here"
	}
	main := project + "/" + id + ".jsonl"
	if side {
		// A file of a conversation's folder goes only with the conversation.
		if !s.here(main) && !placedNow[main] {
			if _, had := cut.Files[main]; had {
				return "gone here"
			}
			return "its conversation is not here"
		}
	} else if at, elsewhere := here[strings.ToLower(id)]; elsewhere && at != project {
		// One id in two projects: claude --resume <id> finds neither.
		return "its conversation is here in another project"
	}
	if e.c == nil {
		// Two conversations, or an end that cannot be told (research 76). A
		// side file's newest version is its end (research 73, side files).
		return e.why
	}
	if s.KeepDays > 0 && s.now().Sub(s.lastTime(e.c)) > time.Duration(s.KeepDays)*24*time.Hour {
		return "older than this machine keeps"
	}
	// Open now, or in doubt (73, condition 3); not open lately, as a file not
	// here was read by no Claude Code here.
	if why := l.why(id); why == whyOpen || why == whyDoubt {
		return why
	}
	return ""
}

func (s Shadow) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// lastTime is when content c was last written: for a whole file its time on
// the machine that cut it; for a conversation the time on its last line that
// has one, as Claude Code wrote it, else when its last piece was cut.
func (s Shadow) lastTime(c Chain) time.Time {
	if c[0].Kind == Whole {
		return time.Unix(0, c[0].Mtime)
	}
	// Kept by its content's digest: an old conversation never placed is not
	// read again each turn.
	sum := c.End().Sum
	if s.memo != nil {
		s.memo.seen["t "+sum] = true
		if t, ok := s.memo.Times[sum]; ok {
			return time.Unix(0, t)
		}
	}
	t := s.readLastTime(c)
	if s.memo != nil {
		s.memo.Times[sum] = t.UnixNano()
		s.memo.changed = true
	}
	return t
}

// readLastTime is lastTime read from the pieces.
func (s Shadow) readLastTime(c Chain) time.Time {
	for i := len(c) - 1; i >= 0 && i >= len(c)-2; i-- {
		b, err := s.bytes(c[i])
		if err != nil {
			break
		}
		if t, ok := lastStamp(b); ok {
			return t
		}
	}
	var cut int64
	for _, p := range c {
		cut = max(cut, p.Time)
	}
	return time.Unix(cut, 0)
}

// lastStamp is the time on the last line of b that has one.
func lastStamp(b []byte) (time.Time, bool) {
	for len(b) > 0 {
		b = bytes.TrimRight(b, "\n")
		i := bytes.LastIndexByte(b, '\n')
		line := b[i+1:]
		b = b[:max(i, 0)]
		var l struct {
			Timestamp string `json:"timestamp"`
		}
		if json.Unmarshal(line, &l) == nil && l.Timestamp != "" {
			if t, err := time.Parse(time.RFC3339Nano, l.Timestamp); err == nil {
				return t, true
			}
		}
		if i < 0 {
			break
		}
	}
	return time.Time{}, false
}

// place puts file into the projects folder as the content c, which the
// shadow holds at shadowName as was, dated at, and returns what the cutter is
// to remember of it, so that it is cut on from there and never sent again.
// Its time and what is to be remembered are made on the shadow's file first:
// once it has its second name, nothing is left to do but take the first away.
// stillOpen is asked right before it is placed.
func (s Shadow) place(file string, c Chain, shadowName string, was shadowFile, at time.Time, stillOpen func() bool) (cutState, error) {
	if was.Sum != c.End().Sum || was.Size != c.Size() {
		return cutState{}, errors.New("talk: the shadow does not hold it whole")
	}
	from := filepath.Join(s.Dir, filepath.FromSlash(shadowName))
	to := filepath.Join(s.Projects, filepath.FromSlash(file))
	if c[0].Kind == Grow {
		if end, err := lastByte(from); err != nil || end != '\n' {
			return cutState{}, errMidLine
		}
	}
	// The writer's time, never later than now: a clock ahead would keep it
	// "written in the last minute" here (found by the second review of 15b1).
	if now := s.now(); at.After(now) {
		at = now
	}
	if err := os.Chtimes(from, at, at); err != nil {
		return cutState{}, err
	}
	state, err := placedState(from, was)
	if err != nil {
		return cutState{}, err
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return cutState{}, err
	}
	if _, err := os.Lstat(to); err == nil {
		return cutState{}, errPlaced
	}
	if stillOpen != nil && stillOpen() {
		return cutState{}, errOpenNow
	}
	// The same disk: a second name for the same bytes, taken only if free.
	// Another disk: copied whole beside it and given its name only if free,
	// checked against the digest first.
	if err := os.Link(from, to); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return cutState{}, errPlaced
		}
		// Copied to another disk: it must keep its floor, and what is free
		// must be told.
		if s.Free != nil {
			free, err := s.Free(s.Projects)
			if err != nil {
				return cutState{}, fmt.Errorf("talk: the free space where %s is: %w", s.Projects, err)
			}
			if free < s.Floor+uint64(was.Size) { //nolint:gosec // a size, never negative
				s.short(free, s.Floor+uint64(was.Size)) //nolint:gosec // a size, never negative
				return cutState{}, errNoRoom
			}
		}
		if err := copyChecked(from, to, was); err != nil {
			return cutState{}, err
		}
		if err := os.Chtimes(to, at, at); err != nil {
			return cutState{}, err
		}
		if state, err = placedState(to, was); err != nil {
			return cutState{}, err
		}
	}
	if err := os.Remove(from); err != nil {
		return state, errLinked
	}
	return state, nil
}

// lastByte is the last byte of the file at path.
func lastByte(path string) (byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil || info.Size() == 0 {
		return 0, errors.New("talk: empty")
	}
	b := make([]byte, 1)
	if _, err := f.ReadAt(b, info.Size()-1); err != nil {
		return 0, err
	}
	return b[0], nil
}

// copyChecked copies from to to, a name not taken, checking that the bytes
// are the content was says.
func copyChecked(from, to string, was shadowFile) error {
	f, err := os.Open(from)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	err = atomicfile.CreateNewFrom(to, io.TeeReader(f, h), func() error {
		if hex.EncodeToString(h.Sum(nil)) != was.Sum {
			return errWrong
		}
		return nil
	})
	if errors.Is(err, fs.ErrExist) {
		return errPlaced
	}
	return err
}

// placedState is what the cutter remembers of a file at path holding the
// content was: its identity, size, time, digest, the hash's state, the digest
// of its last bytes, and that it was read whole now. A second name of the
// file has the same identity.
func placedState(path string, was shadowFile) (cutState, error) {
	f, id, err := openShared(path)
	if err != nil {
		return cutState{}, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return cutState{}, err
	}
	if info.Size() != was.Size {
		return cutState{}, fmt.Errorf("talk: %s is %d bytes, not %d", path, info.Size(), was.Size)
	}
	h := sha256.New()
	if err := h.(encoding.BinaryUnmarshaler).UnmarshalBinary(was.Hash); err != nil {
		return cutState{}, err
	}
	tail, err := tailOf(f, was.Size)
	if err != nil {
		return cutState{}, err
	}
	return cutState{ID: id, Size: was.Size, Mtime: info.ModTime().UnixNano(), Sum: was.Sum, Hash: was.Hash, Tail: tail, Checked: time.Now().Unix()}, nil
}
