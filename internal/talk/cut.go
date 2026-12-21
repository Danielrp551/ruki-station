package talk

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
)

// tailSize is how much of a file before the end it was cut at is read again,
// each time it grew, to tell that it was not written anew.
const tailSize = 64 << 10

// session is the form of a conversation's id.
var session = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// File is a file of a conversation found below the projects folder.
type File struct {
	// Rel is its path below the projects folder, with slashes.
	Rel string
	// Kind is Grow or Whole.
	Kind string
	// Size and Mtime are as the folder's listing said.
	Size  int64
	Mtime time.Time
}

// Skip is a project that is not carried: a temporary folder's (design 67,
// "What travels"). key is the project's folder name.
type Skip func(key string) bool

// TempSkip skips the projects of the system's temporary folders: their key is
// the key of a folder below them, or it looks like one (TempLike).
func TempSkip(temps ...string) Skip {
	var keys []string
	for _, t := range temps {
		if t != "" {
			keys = append(keys, strings.ToLower(Key(t)))
		}
	}
	return func(key string) bool {
		if TempLike(key) {
			return true
		}
		k := strings.ToLower(key)
		for _, t := range keys {
			if k == t || strings.HasPrefix(k, t+"-") {
				return true
			}
		}
		return false
	}
}

// tempLike are the keys of the folders that are temporary on any machine: a
// user's on Windows, Windows' own, and those of Linux and macOS. A machine
// names its own in another way too (a short name, as C:\Users\ABCDEF~1): the
// key of what another machine sends is known by its look alone.
var tempLike = regexp.MustCompile(`(?i)(^|-)AppData-Local-Temp(-|$)|^[A-Z]--Windows-(System)?Temp(-|$)|^-(private-)?(var-)?tmp(-|$)|^-(private-)?var-folders(-|$)`)

// TempLike tells whether key is the project of a temporary folder by its look.
func TempLike(key string) bool { return tempLike.MatchString(key) }

// keyChar is what Claude Code keeps of a path in a project's key.
var keyChar = regexp.MustCompile(`[^A-Za-z0-9]`)

// Key is the folder name Claude Code gives the project of folder dir.
func Key(dir string) string { return keyChar.ReplaceAllString(filepath.Clean(dir), "-") }

// List finds the files of conversations below projects: in each project's
// folder, each <session>.jsonl, and every file of its folder <session>/ but
// mcp-tasks/, which a machine keeps for its own running tasks. Never memory/,
// never what Claude Code set aside, never through a link, never a temporary
// file of this program's own. The most recently changed come first.
func List(projects string, skip Skip) ([]File, []string, error) {
	files, problems, _, err := list(projects, skip)
	return files, problems, err
}

// list is List, and says which projects it did not carry.
func list(projects string, skip Skip) ([]File, []string, []string, error) {
	keys, err := os.ReadDir(projects)
	if err != nil {
		return nil, nil, nil, err
	}
	var out []File
	var problems, skipped []string
	for _, k := range keys {
		if !k.IsDir() || k.Type()&fs.ModeSymlink != 0 {
			continue
		}
		if skip != nil && skip(k.Name()) {
			skipped = append(skipped, k.Name())
			continue
		}
		dir := filepath.Join(projects, k.Name())
		entries, err := os.ReadDir(dir)
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s: %v", k.Name(), err))
			continue
		}
		for _, e := range entries {
			name := e.Name()
			switch {
			case e.Type().IsRegular() && strings.HasSuffix(name, ".jsonl") && session.MatchString(strings.TrimSuffix(name, ".jsonl")):
				if f, ok := found(dir, k.Name()+"/"+name, Grow, e); ok {
					out = append(out, f)
				}
			case e.IsDir() && e.Type()&fs.ModeSymlink == 0 && session.MatchString(name):
				fs, ps := listFolder(filepath.Join(dir, name), k.Name()+"/"+name)
				out = append(out, fs...)
				problems = append(problems, ps...)
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Mtime.After(out[j].Mtime) })
	return out, problems, skipped, nil
}

// listFolder lists a conversation's folder, rel below the projects folder.
func listFolder(dir, rel string) ([]File, []string) {
	var out []File
	var problems []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s: %v", rel, err))
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil //nolint:nilerr // what cannot be read is said, and the rest of the folder is listed
		}
		if p == dir {
			return nil
		}
		r, _ := filepath.Rel(dir, p)
		r = rel + "/" + filepath.ToSlash(r)
		if d.Type()&fs.ModeSymlink != 0 || d.Type()&fs.ModeIrregular != 0 {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if filepath.Dir(p) == dir && strings.EqualFold(d.Name(), "mcp-tasks") {
				return fs.SkipDir
			}
			return nil
		}
		// A name that cannot be a conversation's anywhere is passed over; so
		// is a temporary file of this program's own, left by a turn stopped
		// as it put a file in place (research 73, side files).
		if named := CheckFile(r) == nil; !d.Type().IsRegular() || !named || strings.HasPrefix(d.Name(), atomicfile.TempPrefix) {
			return nil
		}
		kind := Whole
		if strings.HasSuffix(d.Name(), ".jsonl") {
			kind = Grow
		}
		if f, ok := found(filepath.Dir(p), r, kind, d); ok {
			out = append(out, f)
		}
		return nil
	})
	if err != nil {
		problems = append(problems, fmt.Sprintf("%s: %v", rel, err))
	}
	return out, problems
}

func found(_ string, rel, kind string, d fs.DirEntry) (File, bool) {
	info, err := d.Info()
	if err != nil || CheckFile(rel) != nil {
		return File{}, false
	}
	return File{Rel: rel, Kind: kind, Size: info.Size(), Mtime: info.ModTime()}, true
}

// cutState is what is remembered of one file: how far it was cut, and how to
// go on from there.
type cutState struct {
	// ID is the file's identity when it was cut.
	ID string `json:"id"`
	// Size is how far it was cut; Mtime its time then, in nanoseconds.
	Size  int64 `json:"size"`
	Mtime int64 `json:"mtime"`
	// Sum is the digest of its first Size bytes, and Hash the state of the
	// hash after them, so that it goes on without reading them again.
	Sum  string `json:"sum"`
	Hash []byte `json:"hash"`
	// Tail is the digest of the tailSize bytes before Size.
	Tail string `json:"tail"`
	// Checked is when all of its first Size bytes were last read again, in
	// seconds since 1970.
	Checked int64 `json:"checked"`
}

// wholeEvery is how often a file that grew is read whole again (design 67,
// "Sending"): what changed in its middle, and not at its end nor its
// identity, is told within a day.
const wholeEvery = 24 * 60 * 60

// State is what the cutter remembers, by file.
type State struct {
	Files map[string]cutState `json:"files"`
}

// LoadState reads the cutter's state at path; none is an empty one.
func LoadState(path string) (State, error) {
	s := State{Files: map[string]cutState{}}
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(b, &s); err != nil {
		return State{Files: map[string]cutState{}}, fmt.Errorf("talk: the cutter's state %s does not read: %w", path, err)
	}
	if s.Files == nil {
		s.Files = map[string]cutState{}
	}
	return s, nil
}

// Save writes s at path, whole or not at all.
func (s State) Save(path string) error {
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return atomicfile.Replace(path, b)
}

// Cutter cuts what the conversations of this machine added into pieces of
// the group's root.
type Cutter struct {
	// Projects is Claude Code's projects folder.
	Projects string
	// Root is the conversations group's root.
	Root string
	// StatePath is where the cutter keeps its state.
	StatePath string
	// Machine is this machine's id.
	Machine string
	// Skip leaves projects out.
	Skip Skip
	// Until is when it stops, leaving the rest for the next time; zero is
	// never.
	Until time.Time
	// IndexPath is where the headers of the root's pieces are kept: a file the
	// cutter does not know, whose content the group has whole, is taken as
	// cut, never sent again. Empty: not looked at.
	IndexPath string
	// NotesPath is where the notes of a writing into Claude Code's files are
	// kept (grow.go): a file with a note is left alone, so that the bytes
	// this program added are never sent as this machine's. Empty: none.
	NotesPath string
	// Now is the clock.
	Now func() time.Time
}

// CutReport says what a cut did.
type CutReport struct {
	// Files is how many files were looked at; Cut how many gave pieces.
	Files, Cut int
	// Pieces and Bytes are what was cut.
	Pieces int
	Bytes  int64
	// Anew are the files written anew since they were cut.
	Anew []string
	// Left is how many files were not reached before Until.
	Left int
	// Noted are the files left alone, as a writing of this program's into
	// them waits (grow.go).
	Noted []string
	// Skipped are the projects not carried: the temporary folders'.
	Skipped []string
	// Problems are what could not be read, each with its file.
	Problems []string
}

// Cut cuts what every file added since it was cut last, and remembers it.
// A file of a conversation is read sharing everything, never held, and up to
// its last whole line.
func (c Cutter) Cut(ctx context.Context) (CutReport, error) {
	var r CutReport
	now := c.Now
	if now == nil {
		now = time.Now
	}
	if !machineID.MatchString(c.Machine) {
		return r, fmt.Errorf("talk: %q is no machine", c.Machine)
	}
	state, err := LoadState(c.StatePath)
	if err != nil {
		return r, err
	}
	noted := map[string]bool{}
	if c.NotesPath != "" {
		n, err := loadNotes(c.NotesPath)
		if err != nil {
			// Which files this program wrote into cannot be told: nothing is
			// cut, rather than its bytes sent as this machine's.
			return r, err
		}
		for _, w := range n.Files {
			noted[w.File] = true
		}
	}
	files, problems, skipped, err := list(c.Projects, c.Skip)
	if err != nil {
		return r, fmt.Errorf("talk: the projects folder %s does not list: %w", c.Projects, err)
	}
	r.Skipped = skipped
	var group Index
	if c.IndexPath != "" {
		if group, err = LoadIndex(c.Root, c.IndexPath); err != nil {
			return r, err
		}
	}
	r.Problems = problems
	r.Files = len(files)
	// Written only when it changed: 3.5 MB each turn, with nothing cut, was
	// most of what a turn wrote (research 73, the quiet fixes).
	changed := false
	defer func() {
		if !changed {
			return
		}
		if err := state.Save(c.StatePath); err != nil && len(r.Problems) < 100 {
			r.Problems = append(r.Problems, "the cutter's state: "+err.Error())
		}
	}()
	keep := func(rel string, got cutState) {
		if old, ok := state.Files[rel]; !ok || !sameCut(old, got) {
			state.Files[rel] = got
			changed = true
		}
	}
	saved := time.Now()
	for i, f := range files {
		if ctx.Err() != nil || (!c.Until.IsZero() && now().After(c.Until)) {
			r.Left = len(files) - i
			break
		}
		if noted[f.Rel] {
			r.Noted = append(r.Noted, f.Rel)
			continue
		}
		old, known := state.Files[f.Rel]
		if known && old.Size == f.Size && old.Mtime == f.Mtime.UnixNano() {
			continue
		}
		if !known {
			if got, ok := c.adopt(f, group.Pieces[f.Rel], now); ok {
				keep(f.Rel, got)
				continue
			}
		}
		got, n, b, anew, err := c.cutFile(f, old, known, group.Pieces[f.Rel], now)
		if err != nil {
			if len(r.Problems) < 100 {
				r.Problems = append(r.Problems, fmt.Sprintf("%s: %v", f.Rel, err))
			}
			continue
		}
		if anew {
			r.Anew = append(r.Anew, f.Rel)
		}
		if n > 0 {
			r.Cut++
			r.Pieces += n
			r.Bytes += b
		}
		keep(f.Rel, got)
		if changed && time.Since(saved) >= saveEvery {
			// Cut a while, kept: a cut stopped here cuts none of it again.
			if err := state.Save(c.StatePath); err == nil {
				saved = time.Now()
				changed = false
			}
		}
	}
	return r, nil
}

// sameCut tells whether two states of a file are alike.
func sameCut(a, b cutState) bool {
	return a.ID == b.ID && a.Size == b.Size && a.Mtime == b.Mtime && a.Sum == b.Sum && bytes.Equal(a.Hash, b.Hash) && a.Tail == b.Tail && a.Checked == b.Checked
}

// saveEvery is how often a long cut keeps what it did.
const saveEvery = 10 * time.Second

// cutFile cuts what f added since old, or all of it when it is new to the
// cutter, written anew, or whole. It returns what to remember, the pieces and
// bytes cut, and whether it was written anew.
func (c Cutter) cutFile(f File, old cutState, known bool, pieces []Piece, now func() time.Time) (cutState, int, int64, bool, error) {
	file, id, err := openShared(filepath.Join(c.Projects, filepath.FromSlash(f.Rel)))
	if err != nil {
		return old, 0, 0, false, err
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return old, 0, 0, false, err
	}
	size, mtime := info.Size(), info.ModTime().UnixNano()
	from := cutState{ID: id, Mtime: mtime, Checked: now().Unix()}
	anew := false
	if f.Kind == Grow && known {
		switch {
		case size < old.Size:
			anew = true
		default:
			// Its last bytes before where it was cut are read again; when they
			// are not as they were, or it is another file now, all of them
			// are: a rewrite that kept the end (migrate's, of a path in the
			// middle) or the same bytes under a rename is told from a file
			// that only grew. Also a file of the same size written since: a
			// rewrite in its place (found by the independent review of 15a1).
			ok, err := sameTail(file, old)
			if err != nil {
				return old, 0, 0, false, err
			}
			checked := old.Checked
			if ok && (old.ID != id || now().Unix()-old.Checked >= wholeEvery) {
				ok, err = samePrefix(file, old)
				if err != nil {
					return old, 0, 0, false, err
				}
				checked = now().Unix()
			}
			if ok {
				from = old
				from.ID, from.Mtime, from.Checked = id, mtime, checked
			} else {
				anew = true
			}
		}
	}
	if f.Kind == Whole && known && old.ID == id && old.Size == size && old.Mtime == mtime {
		return old, 0, 0, false, nil
	}
	if f.Kind == Grow && known && !anew {
		// What it grew by that the group has already, piece by piece on a
		// way from where it was cut, is taken as cut: never sent again as
		// this machine's (found by the independent review of 15b1; the notes
		// of a writing are the first guard).
		var err error
		if from, err = follow(file, from, size, pieces); err != nil {
			return old, 0, 0, false, err
		}
	}
	h := sha256.New()
	if from.Size > 0 {
		if err := h.(encoding.BinaryUnmarshaler).UnmarshalBinary(from.Hash); err != nil {
			return old, 0, 0, false, fmt.Errorf("talk: its hash does not go on: %w", err)
		}
	}
	if _, err := file.Seek(from.Size, io.SeekStart); err != nil {
		return old, 0, 0, false, err
	}
	n, b := 0, int64(0)
	at, after := from.Size, from.Sum
	buf := make([]byte, MaxPiece)
	for at < size {
		want := min(size-at, MaxPiece)
		got, err := io.ReadFull(file, buf[:want])
		if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
			return old, 0, 0, false, err
		}
		chunk := buf[:got]
		if f.Kind == Grow {
			// Up to the last whole line: what follows is being written. A
			// line longer than a piece is cut where the piece ends.
			if i := bytes.LastIndexByte(chunk, '\n'); i >= 0 {
				chunk = chunk[:i+1]
			} else if int64(got) < MaxPiece {
				break
			}
		}
		if len(chunk) == 0 {
			break
		}
		if f.Kind == Whole && int64(got) < want {
			return old, 0, 0, false, errors.New("talk: it shrank while it was read")
		}
		h.Write(chunk)
		sum := hex.EncodeToString(h.Sum(nil))
		own := sha256.Sum256(chunk)
		head := Header{File: f.Rel, Kind: f.Kind, After: after, Offset: at, Size: int64(len(chunk)), Own: hex.EncodeToString(own[:]),
			Sum: sum, Anew: anew && at == 0 && known, Machine: c.Machine, Time: now().Unix()}
		if f.Kind == Whole {
			head.Mtime = mtime
		} else {
			rd := Read(chunk)
			head.Said, head.First = rd.Said, rd.First
		}
		if err := c.put(head, chunk); err != nil {
			return old, 0, 0, false, err
		}
		n++
		b += int64(len(chunk))
		at += int64(len(chunk))
		after = sum
		if _, err := file.Seek(at, io.SeekStart); err != nil {
			return old, 0, 0, false, err
		}
	}
	state, err := h.(encoding.BinaryMarshaler).MarshalBinary()
	if err != nil {
		return old, 0, 0, false, err
	}
	tail, err := tailOf(file, at)
	if err != nil {
		return old, 0, 0, false, err
	}
	if f.Kind == Whole && at != size {
		return old, 0, 0, false, errors.New("talk: it changed while it was read")
	}
	return cutState{ID: id, Size: at, Mtime: mtime, Sum: after, Hash: state, Tail: tail, Checked: from.Checked}, n, b, anew && known, nil
}

// adopt takes f, which the cutter does not know, as cut when the group has its
// content whole: read whole and hashed, its digest and size are those of the
// end of a piece of it. A file placed here, or the same on two machines, is
// so never sent again.
func (c Cutter) adopt(f File, pieces []Piece, now func() time.Time) (cutState, bool) {
	if len(pieces) == 0 {
		return cutState{}, false
	}
	file, id, err := openShared(filepath.Join(c.Projects, filepath.FromSlash(f.Rel)))
	if err != nil {
		return cutState{}, false
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return cutState{}, false
	}
	size := info.Size()
	ends := false
	for _, p := range pieces {
		if p.Offset+p.Size == size {
			ends = true
			break
		}
	}
	if !ends {
		return cutState{}, false
	}
	h := sha256.New()
	if n, err := io.Copy(h, io.NewSectionReader(file, 0, size)); err != nil || n != size {
		return cutState{}, false
	}
	sum := hex.EncodeToString(h.Sum(nil))
	for _, p := range pieces {
		if p.Sum != sum || p.Offset+p.Size != size {
			continue
		}
		state, err := h.(encoding.BinaryMarshaler).MarshalBinary()
		if err != nil {
			return cutState{}, false
		}
		tail, err := tailOf(file, size)
		if err != nil {
			return cutState{}, false
		}
		return cutState{ID: id, Size: size, Mtime: info.ModTime().UnixNano(), Sum: sum, Hash: state, Tail: tail, Checked: now().Unix()}, true
	}
	return cutState{}, false
}

// follow goes on from the content from of file, whose size is size, along
// the group's pieces that follow it, as long as the file has their bytes:
// read and hashed on, each must make the digest its piece says.
func follow(file *os.File, from cutState, size int64, pieces []Piece) (cutState, error) {
	for {
		next := false
		for _, p := range pieces {
			end := p.Offset + p.Size
			if p.After != from.Sum || p.Offset != from.Size || end > size || from.Sum == "" {
				continue
			}
			h := sha256.New()
			if err := h.(encoding.BinaryUnmarshaler).UnmarshalBinary(from.Hash); err != nil {
				return from, nil //nolint:nilerr // a state that does not go on follows nothing
			}
			if _, err := io.Copy(h, io.NewSectionReader(file, p.Offset, p.Size)); err != nil {
				return from, err
			}
			if hex.EncodeToString(h.Sum(nil)) != p.Sum {
				continue
			}
			state, err := h.(encoding.BinaryMarshaler).MarshalBinary()
			if err != nil {
				return from, err
			}
			from.Size, from.Sum, from.Hash = end, p.Sum, state
			next = true
			break
		}
		if !next {
			return from, nil
		}
	}
}

// put writes a piece into the root, once: a piece of the same name is the
// same bytes, cut by this machine before.
func (c Cutter) put(h Header, content []byte) error {
	b, err := Encode(h, content)
	if err != nil {
		return err
	}
	p := filepath.Join(c.Root, filepath.FromSlash(h.Name()))
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	if err := atomicfile.CreateNew(p, b); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	return nil
}

// sameTail tells whether the tailSize bytes before old's end are as they were.
func sameTail(f *os.File, old cutState) (bool, error) {
	t, err := tailOf(f, old.Size)
	if err != nil {
		return false, err
	}
	return t == old.Tail, nil
}

// samePrefix tells whether the first old.Size bytes of f are those that were
// cut: read whole again.
func samePrefix(f *os.File, old cutState) (bool, error) {
	h := sha256.New()
	n, err := io.Copy(h, io.NewSectionReader(f, 0, old.Size))
	if err != nil {
		return false, err
	}
	return n == old.Size && hex.EncodeToString(h.Sum(nil)) == old.Sum, nil
}

// tailOf is the digest of the tailSize bytes of f before at.
func tailOf(f *os.File, at int64) (string, error) {
	from := max(0, at-tailSize)
	b := make([]byte, at-from)
	if _, err := f.ReadAt(b, from); err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:]), nil
}

// keep the hash's interface named for readers of the state.
var _ hash.Hash = sha256.New()
