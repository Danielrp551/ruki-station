package talk

import (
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
	"sort"
	"strings"
	"time"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
)

// Shadow puts the conversations back together from the pieces, where another
// machine had a part in them, into a folder of this program's own, and says
// what writing them into Claude Code's folder would have done (design 67,
// 15a0). Nothing of Claude Code is touched.
type Shadow struct {
	// Root is the group's root; IndexPath where the headers read are kept.
	Root, IndexPath string
	// Dir is the folder the conversations are put together in.
	Dir string
	// StatePath is where what was put together is remembered; MemoPath
	// where what was found is kept, to look at nothing again while nothing
	// changed (empty: kept for the turn alone).
	StatePath, MemoPath string
	// Projects is Claude Code's projects folder, to compare with.
	Projects string
	// Machine is this machine's id.
	Machine string
	// CutPath is the cutter's state, which says how far this machine's own
	// files were cut.
	CutPath string
	// Open tells the conversations open on this machine now, by id.
	Open func() map[string]bool
	// Free returns the bytes free where path is; Floor is what must stay
	// free.
	Free  func(path string) (uint64, error)
	Floor uint64
	// Until is when it stops putting together, leaving the rest for the
	// next time; zero is never.
	Until time.Time
	// Place puts into the projects folder what this machine has none of
	// (place.go); KeepDays is how many days this machine keeps
	// conversations, zero for no limit. CutPath's state is written too, so
	// the caller holds the cutter's lock.
	Place    bool
	KeepDays int
	// Now is the clock.
	Now func() time.Time

	// memo is this turn's (Run).
	memo *memo
}

// Fork is a file that has more than one content nothing follows, none of
// which holds another.
type Fork struct {
	File string `json:"file"`
	// Heads is how many contents end it.
	Heads int `json:"heads"`
	// Said is how many of them said something since they parted.
	Said int `json:"said"`
	// Would is what writing it would do: "two conversations", "silent end
	// set aside", "the first kept, the others set aside", "the latest kept".
	Would string `json:"would"`
	// Keeper is the machine whose content keeps the name.
	Keeper string `json:"keeper,omitempty"`
}

// ShadowReport says what a turn of the shadow found.
type ShadowReport struct {
	At time.Time `json:"at"`
	// Files is how many files the root has pieces of; Foreign how many of
	// them have a piece of another machine.
	Files   int `json:"files"`
	Foreign int `json:"foreign"`
	// Pieces is how many pieces the root has, Mine how many this machine cut.
	Pieces int `json:"pieces"`
	Mine   int `json:"mine"`
	// Said and Silent count the pieces of conversations where something was
	// said and where nothing was; Kinds the kinds that made them said.
	Said   int            `json:"said"`
	Silent int            `json:"silent"`
	Kinds  map[string]int `json:"kinds,omitempty"`
	// Written are the files put together this turn, Bytes what was written.
	Written int   `json:"written"`
	Bytes   int64 `json:"bytes"`
	// Left counts the files not reached before Until.
	Left int `json:"left"`
	// Incomplete counts contents with a piece still missing here.
	Incomplete int `json:"incomplete"`
	// Folded counts contents that another holds whole at its start: one
	// machine is only behind the other there.
	Folded int `json:"folded"`
	// Forks are the files with more than one content.
	Forks []Fork `json:"forks,omitempty"`
	// ChainChecks are the pieces that follow another machine's, checked;
	// ChainFails those whose first message names something before what
	// came (design 67, "The chain check").
	ChainChecks int      `json:"chainChecks"`
	ChainFails  []string `json:"chainFails,omitempty"`
	// What the file here is, against what the group has: alike, ahead (it
	// has more of its own), behind (writing would add what came), apart.
	Alike  int `json:"alike"`
	Ahead  int `json:"ahead"`
	Behind int `json:"behind"`
	Apart  int `json:"apart"`
	// ApartFiles are the files apart, which writing would make two of;
	// BehindFiles those behind, which writing would add to.
	ApartFiles  []string `json:"apartFiles,omitempty"`
	BehindFiles []string `json:"behindFiles,omitempty"`
	// Unsettled are the files here not compared this turn, each with why:
	// not cut here, or written since it was cut (what was not cut is never
	// taken for the group's).
	Unsettled []string `json:"unsettled,omitempty"`
	// Temporary counts the files of temporary folders' projects that another
	// machine sent: never placed nor written into.
	Temporary int `json:"temporary,omitempty"`
	// WouldWait are the files that would be written into, behind, whose
	// conversation is open here now.
	WouldWait []string `json:"wouldWait,omitempty"`
	// OwnAlike and OwnOff tell this machine's own files against what it cut.
	OwnAlike int `json:"ownAlike"`
	OwnOff   int `json:"ownOff"`
	// Placed and PlacedBytes are the files put into Claude Code's folder
	// this turn; NotPlaced counts, by why, those that are not here and were
	// not put there.
	Placed      int            `json:"placed"`
	PlacedBytes int64          `json:"placedBytes"`
	NotPlaced   map[string]int `json:"notPlaced,omitempty"`
	// Held and HeldBytes are what the shadow holds now, all turns together.
	Held      int   `json:"held"`
	HeldBytes int64 `json:"heldBytes"`
	// Wrong are the files put together whose bytes are not the digest
	// their last piece says: never kept.
	Wrong []string `json:"wrong,omitempty"`
	// NoRoom are the files not put together, as the disk would be too full.
	NoRoom []string `json:"noRoom,omitempty"`
	// Problems are what went wrong, each with its file.
	Problems []string `json:"problems,omitempty"`
}

// shadowFile is what a file of the shadow is now: the content it holds, and
// the state of the hash after it, to go on without reading it again.
type shadowFile struct {
	Sum  string `json:"sum"`
	Size int64  `json:"size"`
	Hash []byte `json:"hash"`
}

type shadowState struct {
	Files map[string]shadowFile `json:"files"`
}

// memo is what the shadow keeps from turn to turn, so as to read nothing
// again while nothing changed (found by the PC reading 15 GB a minute, 72):
// what each file here was found to be against the group, and the time of
// each content's last line, by its digest. Kept apart from the state, and
// written once a turn, only when it changed.
type memo struct {
	Compared map[string]compared `json:"compared"`
	Times    map[string]int64    `json:"times"`
	// seen are what this turn looked up; changed whether it is to be written.
	seen    map[string]bool
	changed bool
}

func loadMemo(path string) *memo {
	m := &memo{}
	if path != "" {
		if b, err := os.ReadFile(path); err == nil {
			_ = json.Unmarshal(b, m)
		}
	}
	if m.Compared == nil {
		m.Compared = map[string]compared{}
	}
	if m.Times == nil {
		m.Times = map[string]int64{}
	}
	m.seen = map[string]bool{}
	return m
}

// keep forgets, after a turn that looked at every file, what it did not look
// up, and writes what is left when it changed.
func (m *memo) keep(path string, whole bool) error {
	if whole {
		for f := range m.Compared {
			if !m.seen["f "+f] {
				delete(m.Compared, f)
				m.changed = true
			}
		}
		for sum := range m.Times {
			if !m.seen["t "+sum] {
				delete(m.Times, sum)
				m.changed = true
			}
		}
	}
	if path == "" || !m.changed {
		return nil
	}
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if err := atomicfile.Replace(path, b); err != nil {
		return err
	}
	m.changed = false
	return nil
}

// compared is what a file here was against the group's content: Here and
// Size what the cutter knew of it then, Group the group's end, Is alike,
// ahead, behind or apart.
type compared struct {
	Here  string `json:"here"`
	Size  int64  `json:"size"`
	Group string `json:"group"`
	Is    string `json:"is"`
}

// Run puts together what it can, and says what it found.
func (s Shadow) Run() (ShadowReport, error) {
	now := s.Now
	if now == nil {
		now = time.Now
	}
	r := ShadowReport{At: now(), Kinds: map[string]int{}, NotPlaced: map[string]int{}}
	ix, err := LoadIndex(s.Root, s.IndexPath)
	if err != nil {
		return r, err
	}
	r.Problems = append(r.Problems, ix.Problems...)
	cut, err := LoadState(s.CutPath)
	if err != nil {
		// What this machine had cannot be told: nothing is placed, and what
		// the cutter remembers is never written over (found by the
		// independent review, 71).
		r.Problems = append(r.Problems, "nothing is placed: "+err.Error())
		s.Place = false
	}
	var st shadowState
	if b, err := os.ReadFile(s.StatePath); err == nil {
		_ = json.Unmarshal(b, &st)
	}
	if st.Files == nil {
		st.Files = map[string]shadowFile{}
	}
	s.memo = loadMemo(s.MemoPath)
	open := map[string]bool{}
	if s.Open != nil {
		open = s.Open()
	}
	files := make([]string, 0, len(ix.Pieces))
	for f := range ix.Pieces {
		files = append(files, f)
	}
	sort.Strings(files)
	r.Files = len(files)
	cutChanged := false
	// What the cutter remembers of a file placed is kept first: a turn
	// stopped after it leaves the file known, and never sent again.
	save := func() {
		if cutChanged {
			if err := cut.Save(s.CutPath); err != nil && len(r.Problems) < 100 {
				r.Problems = append(r.Problems, "the cutter's state: "+err.Error())
			} else {
				cutChanged = false
			}
		}
		if b, err := json.Marshal(st); err == nil {
			if err := atomicfile.Replace(s.StatePath, b); err != nil && len(r.Problems) < 100 {
				r.Problems = append(r.Problems, "the shadow's state: "+err.Error())
			}
		}
	}
	var here local
	placedNow := map[string]bool{}
	if s.Place {
		here = localOf(s.Projects)
	}
	for i, f := range files {
		if !s.Until.IsZero() && now().After(s.Until) {
			r.Left = len(files) - i
			break
		}
		changed, placed := s.file(f, ix.Pieces[f], cut, open, st, &r, here, placedNow)
		cutChanged = cutChanged || placed
		if changed {
			save()
		}
	}
	save()
	if err := s.memo.keep(s.MemoPath, r.Left == 0); err != nil && len(r.Problems) < 100 {
		r.Problems = append(r.Problems, "what was found: "+err.Error())
	}
	for _, held := range st.Files {
		r.Held++
		r.HeldBytes += held.Size
	}
	return r, nil
}

// file looks at one file's pieces, puts it together where another machine
// had a part, places it when it may, and tells whether the shadow changed and
// whether it placed it.
func (s Shadow) file(f string, pieces []Piece, cut State, open map[string]bool, st shadowState, r *ShadowReport, local local, placedNow map[string]bool) (bool, bool) {
	r.Pieces += len(pieces)
	foreign := false
	for _, p := range pieces {
		if p.Machine == s.Machine {
			r.Mine++
		} else {
			foreign = true
		}
		if p.Kind == Grow {
			if len(p.Said) > 0 {
				r.Said++
				for _, k := range p.Said {
					r.Kinds[k]++
				}
			} else {
				r.Silent++
			}
		}
	}
	if project, _, _ := strings.Cut(f, "/"); TempLike(project) {
		// A temporary folder's, that another machine named otherwise (72):
		// never placed, kept nor written into, here or not.
		r.Temporary++
		return false, false
	}
	t := TreeOf(f, pieces)
	heads, incomplete := t.Heads()
	r.Incomplete += incomplete
	if !foreign {
		// Only this machine's: what it cut must be in the tree.
		if c, ok := cut.Files[f]; ok && c.Sum != "" {
			if t.Has(c.Sum) {
				r.OwnAlike++
			} else {
				r.OwnOff++
				r.Problems = append(r.Problems, f+": its pieces do not end where it was cut")
			}
		}
		return false, false
	}
	r.Foreign++
	if t.Kind == Grow {
		heads = s.fold(heads, r)
	}
	if len(heads) == 0 {
		return false, false
	}
	here := s.here(f)
	why := ""
	if s.Place && !here {
		why = s.placeable(f, heads, cut, open, local, placedNow)
		switch why {
		case "gone here", "older than this machine keeps", "no conversation's file":
			// Never brought back, nor kept in the shadow.
			r.NotPlaced[why]++
			return false, false
		}
	}
	main := keeper(t, heads)
	if len(heads) > 1 {
		r.Forks = append(r.Forks, fork(t, heads, main))
	}
	if t.Kind == Grow {
		s.checkChains(t, heads, r)
	}
	s.compare(f, t, heads[main], cut, open, r)
	if s.Place && here {
		// A file this machine has: written into by 15b, said here alone.
		return false, false
	}
	changed := false
	common := commonLen(heads)
	for i, h := range heads {
		name := f
		if i != main {
			name = f + ".fork-" + start(h, common).Sum[:8]
		}
		n, got, err := s.put(name, h, st.Files[name])
		switch {
		case errors.Is(err, errNoRoom):
			r.NoRoom = append(r.NoRoom, name)
		case errors.Is(err, errWrong):
			r.Wrong = append(r.Wrong, name)
		case err != nil:
			r.Problems = append(r.Problems, fmt.Sprintf("%s: %v", name, err))
		default:
			if n > 0 {
				r.Written++
				r.Bytes += n
			}
			if old := st.Files[name]; got.Sum != old.Sum || got.Size != old.Size {
				st.Files[name] = got
				changed = true
			}
		}
	}
	if !s.Place {
		return changed, false
	}
	if why != "" {
		r.NotPlaced[why]++
		return changed, false
	}
	_, id, _, _ := conversationOf(f)
	stillOpen := func() bool {
		if s.Open == nil {
			return false
		}
		return s.Open()[strings.ToLower(id)]
	}
	got, err := s.place(f, heads[main], f, st.Files[f], s.lastTime(heads[main]), stillOpen)
	switch {
	case errors.Is(err, errPlaced):
		r.NotPlaced["there already"]++
		return changed, false
	case errors.Is(err, errOpenNow):
		r.NotPlaced["open here"]++
		return changed, false
	case errors.Is(err, errMidLine):
		r.NotPlaced["it ends in the middle of a line"]++
		return changed, false
	case errors.Is(err, errLinked):
		// Placed: remembered, and said.
		r.Problems = append(r.Problems, fmt.Sprintf("%s: %v", f, err))
	case err != nil:
		r.Problems = append(r.Problems, fmt.Sprintf("%s: not placed: %v", f, err))
		return changed, false
	}
	placedNow[f] = true
	r.Placed++
	r.PlacedBytes += got.Size
	cut.Files[f] = got
	delete(st.Files, f)
	return true, true
}

// here tells whether Claude Code's folder has file.
func (s Shadow) here(file string) bool {
	_, err := os.Lstat(filepath.Join(s.Projects, filepath.FromSlash(file)))
	return err == nil
}

// fold takes out the contents that another holds whole at its start: cut at
// other points on two machines, one is only behind the other.
func (s Shadow) fold(heads []Chain, r *ShadowReport) []Chain {
	if len(heads) < 2 {
		return heads
	}
	var out []Chain
	for i, h := range heads {
		held := false
		for j, o := range heads {
			if i == j || o.Size() <= h.Size() {
				continue
			}
			sum, err := s.prefixSum(o, h.Size())
			if err != nil {
				r.Problems = append(r.Problems, fmt.Sprintf("%s: %v", h.End().File, err))
				continue
			}
			if sum == h.End().Sum {
				held = true
				break
			}
		}
		if held {
			r.Folded++
		} else {
			out = append(out, h)
		}
	}
	return out
}

// start is the first piece of h after the first common ones: what it went
// on with, which never changes as it grows.
func start(h Chain, common int) Piece {
	if common < len(h) {
		return h[common]
	}
	return h.End()
}

// keeper returns which head keeps the file's name: of those that said
// something since they parted, the one whose first word said is the oldest
// (D15-3); when none did, or two say the same time, the one whose first piece
// after the parting has the lower digest, which stays as they grow. A whole
// file's is the one of the latest time.
func keeper(t Tree, heads []Chain) int {
	if len(heads) == 1 {
		return 0
	}
	if t.Kind == Whole {
		// The latest time any machine cut it at: a whole file that came back
		// to what it was is that, though the way chosen to it is the first.
		latest := func(h Chain) int64 { return t.Latest(h.End().Sum) }
		best := 0
		for i, h := range heads {
			a, b := latest(h), latest(heads[best])
			if a > b || (a == b && h.End().Sum < heads[best].End().Sum) {
				best = i
			}
		}
		return best
	}
	common := commonLen(heads)
	firstSaid := func(h Chain) string {
		for _, p := range h[common:] {
			if len(p.Said) > 0 {
				if p.First == "" {
					return "~" // said, with no time on it: after every time
				}
				return p.First
			}
		}
		return "~~" // nothing said: after every one that said
	}
	best := 0
	for i := 1; i < len(heads); i++ {
		a, b := firstSaid(heads[i]), firstSaid(heads[best])
		if a < b || (a == b && start(heads[i], common).Sum < start(heads[best], common).Sum) {
			best = i
		}
	}
	return best
}

// commonLen is how many pieces every head begins with alike.
func commonLen(heads []Chain) int {
	n := 0
	for {
		for _, h := range heads {
			if n >= len(h) || h[n].Sum != heads[0][n].Sum {
				return n
			}
		}
		n++
	}
}

// fork says what writing a file of several heads would do.
func fork(t Tree, heads []Chain, main int) Fork {
	f := Fork{File: t.File, Heads: len(heads), Keeper: heads[main].End().Machine}
	if t.Kind == Whole {
		f.Would = "the latest kept"
		return f
	}
	common := commonLen(heads)
	for _, h := range heads {
		for _, p := range h[common:] {
			if len(p.Said) > 0 {
				f.Said++
				break
			}
		}
	}
	switch {
	case f.Said > 1:
		f.Would = "two conversations"
	case f.Said == 1:
		f.Would = "silent end set aside"
	default:
		f.Would = "the first kept, the others set aside"
	}
	return f
}

// checkChains checks every piece that follows another machine's: its first
// message must name a line of what came (design 67, "The chain check").
func (s Shadow) checkChains(t Tree, heads []Chain, r *ShadowReport) {
	seen := map[string]bool{}
	for _, h := range heads {
		for i := 1; i < len(h); i++ {
			p, q := h[i], h[i-1]
			if p.Machine == q.Machine || seen[p.Sum] {
				continue
			}
			seen[p.Sum] = true
			pb, err := s.bytes(p)
			if err != nil {
				r.Problems = append(r.Problems, fmt.Sprintf("%s: %v", p.Path, err))
				continue
			}
			pr := Read(pb)
			if !pr.FirstParentSet {
				continue
			}
			r.ChainChecks++
			qb, err := s.bytes(q)
			if err != nil {
				r.Problems = append(r.Problems, fmt.Sprintf("%s: %v", q.Path, err))
				continue
			}
			if !Read(qb).UUIDs[pr.Parent] {
				r.ChainFails = append(r.ChainFails, fmt.Sprintf("%s at %d: a piece of %s names no line of what %s had sent", t.File, p.Offset, p.Machine[:8], q.Machine[:8]))
			}
		}
	}
}

// compare says what the file here is against the group's content c, by
// content and not by where either was cut, and whether writing it would meet
// its conversation open. The file here is what the cutter knew of it, when it
// is still so: its digest is then known, and the tree tells most of it without
// a byte read. What is found is kept, and said again while neither changed. A
// file not cut here, or written since it was cut, is said unsettled, and left
// for the next turn.
func (s Shadow) compare(file string, t Tree, c Chain, cut State, open map[string]bool, r *ShadowReport) {
	p := filepath.Join(s.Projects, filepath.FromSlash(file))
	info, err := os.Lstat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	if err != nil {
		r.Problems = append(r.Problems, fmt.Sprintf("%s: %v", file, err))
		return
	}
	known, ok := cut.Files[file]
	switch {
	case !ok:
		r.Unsettled = append(r.Unsettled, file+": not cut here")
		return
	case info.Size() != known.Size || info.ModTime().UnixNano() != known.Mtime:
		r.Unsettled = append(r.Unsettled, file+": not as it was cut: written since, or its last line not whole yet")
		return
	}
	end := c.End()
	s.memo.seen["f "+file] = true
	was, ok := s.memo.Compared[file]
	is := was.Is
	if !ok || was.Here != known.Sum || was.Size != known.Size || was.Group != end.Sum || !settled[is] {
		if is, err = s.weigh(p, t, c, known); err != nil {
			r.Problems = append(r.Problems, fmt.Sprintf("%s: %v", file, err))
			return
		}
		s.memo.Compared[file] = compared{Here: known.Sum, Size: known.Size, Group: end.Sum, Is: is}
		s.memo.changed = true
	}
	switch is {
	case "apart":
		r.Apart++
		r.ApartFiles = append(r.ApartFiles, file)
	case "alike":
		r.Alike++
	case "ahead":
		r.Ahead++
	case "behind":
		r.Behind++
		r.BehindFiles = append(r.BehindFiles, file)
		if id := sessionOf(file); id != "" && open[id] {
			r.WouldWait = append(r.WouldWait, file)
		}
	}
}

// settled are what a file here is found to be.
var settled = map[string]bool{"alike": true, "ahead": true, "behind": true, "apart": true}

// weigh tells what the file at p, which holds the content known, is against
// the group's content c: by the tree when a way of pieces goes from one to the
// other, else by their bytes.
func (s Shadow) weigh(p string, t Tree, c Chain, known cutState) (string, error) {
	end := c.End()
	switch {
	case known.Sum == end.Sum:
		return "alike", nil
	case t.Leads(known.Sum, end.Sum):
		return "behind", nil
	case t.Leads(end.Sum, known.Sum):
		return "ahead", nil
	case known.Size == c.Size():
		return "apart", nil
	case known.Size < c.Size():
		group, err := s.prefixSum(c, known.Size)
		if err != nil {
			return "", err
		}
		if group == known.Sum {
			return "behind", nil
		}
		return "apart", nil
	}
	f, _, err := openShared(p)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	n, err := io.Copy(h, io.NewSectionReader(f, 0, c.Size()))
	if err != nil {
		return "", err
	}
	if n != c.Size() {
		return "", fmt.Errorf("talk: %d bytes of %d read", n, c.Size())
	}
	if hex.EncodeToString(h.Sum(nil)) == end.Sum {
		return "ahead", nil
	}
	return "apart", nil
}

// prefixSum is the digest of the first n bytes of c's content.
func (s Shadow) prefixSum(c Chain, n int64) (string, error) {
	h := sha256.New()
	for _, p := range c {
		if p.Offset >= n {
			break
		}
		b, err := s.bytes(p)
		if err != nil {
			return "", err
		}
		h.Write(b[:min(int64(len(b)), n-p.Offset)])
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// sessionOf is the conversation a file belongs to: <project>/<session>...
func sessionOf(file string) string {
	parts := strings.Split(file, "/")
	if len(parts) < 2 {
		return ""
	}
	id := strings.TrimSuffix(parts[1], ".jsonl")
	if session.MatchString(id) {
		return id
	}
	return ""
}

// errNoRoom is a file left out because the disk would be too full; errWrong
// one whose bytes put together are not the digest of its content.
var (
	errNoRoom = errors.New("talk: no room for it")
	errWrong  = errors.New("talk: put together, its bytes are not what its pieces say")
)

// put makes name in the shadow's folder the content c, from was (what it was
// put together as before): what follows was is added at its end, or else it
// is made whole again beside and put in its place. Either way the bytes are
// hashed as they are written, and must end at c's digest. It returns the bytes
// written and what the file is now.
func (s Shadow) put(name string, c Chain, was shadowFile) (int64, shadowFile, error) {
	end := c.End()
	if was.Sum == end.Sum {
		return 0, was, nil
	}
	p := filepath.Join(s.Dir, filepath.FromSlash(name))
	from := -1
	if was.Sum != "" {
		for i, piece := range c {
			if piece.Sum == was.Sum && piece.Offset+piece.Size == was.Size {
				from = i + 1
				break
			}
		}
	}
	need := c.Size()
	if from > 0 {
		need -= was.Size
	}
	if s.Free != nil {
		free, err := s.Free(s.Dir)
		if err == nil && free < s.Floor+uint64(need) { //nolint:gosec // need is a size, never negative
			return 0, was, errNoRoom
		}
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return 0, was, err
	}
	if from > 0 {
		if n, got, ok, err := s.append(p, c[from:], was); ok {
			return n, got, err
		}
	}
	h := sha256.New()
	pend, err := atomicfile.PrepareFrom(p, func(w io.Writer) error {
		_, err := s.write(io.MultiWriter(w, h), c)
		return err
	})
	if err != nil {
		return 0, was, err
	}
	if hex.EncodeToString(h.Sum(nil)) != end.Sum {
		pend.Abort()
		return 0, was, errWrong
	}
	if err := pend.Commit(); err != nil {
		return 0, was, err
	}
	return c.Size(), stateOf(h, end), nil
}

// append adds rest at the end of the shadow's file p, which holds was: ok is
// false when the file is not as was says, and it is to be made whole again.
func (s Shadow) append(p string, rest Chain, was shadowFile) (int64, shadowFile, bool, error) {
	h := sha256.New()
	if err := h.(encoding.BinaryUnmarshaler).UnmarshalBinary(was.Hash); err != nil {
		return 0, was, false, nil
	}
	// A file of the shadow with another name is one placed whose name here
	// could not be taken away: never written into, only made again beside.
	if n, err := links(p); err != nil || n != 1 {
		return 0, was, false, nil
	}
	f, err := os.OpenFile(p, os.O_RDWR, 0)
	if err != nil {
		return 0, was, false, nil
	}
	defer func() { _ = f.Close() }()
	if info, err := f.Stat(); err != nil || info.Size() != was.Size {
		return 0, was, false, nil
	}
	if _, err := f.Seek(was.Size, io.SeekStart); err != nil {
		return 0, was, false, nil
	}
	n, err := s.write(io.MultiWriter(f, h), rest)
	if err == nil && hex.EncodeToString(h.Sum(nil)) != rest.End().Sum {
		err = errWrong
	}
	if err != nil {
		// What was added is taken back: the file stays as it was.
		_ = f.Truncate(was.Size)
		return 0, was, true, err
	}
	if err := f.Sync(); err != nil {
		return 0, was, true, err
	}
	return n, stateOf(h, rest.End()), true, nil
}

// stateOf is what a shadow's file is after the hash h, ending at end.
func stateOf(h hash.Hash, end Piece) shadowFile {
	state, _ := h.(encoding.BinaryMarshaler).MarshalBinary()
	return shadowFile{Sum: end.Sum, Size: end.Offset + end.Size, Hash: state}
}

// write writes the pieces of c in order.
func (s Shadow) write(w io.Writer, c Chain) (int64, error) {
	var n int64
	for _, p := range c {
		b, err := s.bytes(p)
		if err != nil {
			return n, err
		}
		m, err := w.Write(b)
		n += int64(m)
		if err != nil {
			return n, err
		}
	}
	return n, nil
}

// bytes reads a piece's content from the root.
func (s Shadow) bytes(p Piece) ([]byte, error) {
	f, err := os.Open(filepath.Join(s.Root, filepath.FromSlash(p.Path)))
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	h, b, err := Decode(f)
	if err != nil {
		return nil, err
	}
	if h.Sum != p.Sum || h.File != p.File || h.After != p.After || h.Offset != p.Offset {
		return nil, errors.New("talk: a piece is not what its header was")
	}
	return b, nil
}
