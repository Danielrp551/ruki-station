package reconcile

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/ledger"
	"github.com/Danielrp551/ruki-station/internal/workspace"
)

// The workspace class keeps its state in a store, not in a state.json
// written whole: its versions grow by thousands a month, and memory's way,
// the whole state rewritten every cycle that changed anything, would rewrite
// tens of megabytes each time. Measured on the laptop (Windows 11, Defender
// on, Go 1.26): 100,000 versions are read and their graph built in 0.6 to
// 0.7 s, where state.json's versions alone read in 0.67 s; a year of use
// (276,000 versions over 100,000 paths, with the scan cache and the blobs
// stored) takes 119 MB, read in 0.87 s and built in 0.99 s; 1,000,000
// versions take 9.3 s, most of it the graph, against 19.4 s for JSON and
// graph as the design's review measured.
//
// The store is one file. It begins with a frame naming it and its format;
// each frame after it holds entries, each saying one thing the state now
// holds: a version, the version a path is on this machine, a file as the
// last scan saw it, where this machine stored a content, the rest of the
// state. Loading replays the entries in order, the last saying of a thing
// standing. A change is a frame appended, once its step is done: a record
// published or read, a file written, a blob stored. Appending is not
// flushed to disk each time: a process killed loses nothing written, as the
// system holds it, and only a power cut can lose what came after the last
// commit, which flushes: a small one, a version, its path and the log
// position, takes 1.9 ms as above. What a power cut loses this machine reads
// again: its own log's records, and the disk's files by their content.
//
// Each frame carries its length, a CRC-32C of it and one of its entries,
// so a length damaged is told from a frame a stop left part of, and a frame
// cut short
// by a stop, or left part or all zeros by a power cut, does not read:
// loading stops at the first frame that does not, and the file is cut back
// to there before anything more is appended. Only zeros may follow such a
// frame: anything more is damage that neither leaves, and the store is
// refused, left as it is, as is a store holding a frame that reads but an
// entry this program does not know, written by a newer version. Entries are
// appended in the order that keeps any prefix of them sound (a version after
// its parents and before the path that is on it, versions and paths before
// the log positions), so whatever a stop leaves reads as a state this
// machine was in or could have been.
//
// When the file holds more than twice what its entries now say, and a
// megabyte more, a commit writes it anew, whole, and puts it in place in one
// step (atomicfile). A reader without the lock, as status, opens it sharing
// delete, so neither an append nor that step waits for it, and reads its
// frames to the last whole one: a prefix of what the writer wrote, or the
// file written anew whole.

const (
	storeFile   = "store"
	storeFormat = 1
	storeMagic  = "ruki-station workspace store\n"
	// frameHead is a frame's length, the length's CRC and the payload's.
	frameHead = 12
	// maxFrame is the largest frame read; frames written are split well
	// below it.
	maxFrame = 64 << 20
	// frameTarget is where a frame being written is closed and another
	// begun.
	frameTarget = 1 << 20
	// compactSlack is how much more than twice what is live a store may hold
	// before a commit writes it anew.
	compactSlack = 1 << 20
)

// The kinds of entry.
const (
	opHead      byte = 1  // the state but its versions and Local: JSON
	opVersion   byte = 2  // a version
	opLocal     byte = 3  // a path and the version it is here, "" for none
	opFile      byte = 4  // a file as the scan cache keeps it
	opGone      byte = 5  // a path the scan cache no longer keeps
	opStarted   byte = 6  // when the scan cached began, Unix nanoseconds
	opBlob      byte = 7  // a content's SHA-256 and where this machine stored it
	opHeld      byte = 8  // a path the last scan held, why, and whether a waiting file keeps it (design, step 9)
	opUnheld    byte = 9  // a path the last scan no longer holds
	opRules     byte = 10 // a version of the ignore file the last scan was judged by: its content name and text
	opNoRules   byte = 11 // a version of the ignore file no longer among them
	opOrigin    byte = 12 // a version read from another machine: its id, that machine, and the cycle it published it in (design, step 9)
	opDone      byte = 13 // a file one sender cycle removed or wrote over here: the cycle, and how many of each more (design, step 9)
	opUndone    byte = 14 // a sender cycle no longer counted
	opSend      byte = 15 // a version admitted to a change (Going) or held back past the sender's caps (Said): its set, path, content and size (design, step 11)
	opUnsend    byte = 16 // a path no longer in that set
	opRewrite   byte = 17 // a path changed lately here: when, in what cycle, how many cycles in a row, from where, what it waited holding (design, step 11b)
	opNoRewrite byte = 18 // a path no longer kept so
)

// origin is where a version read from another machine came from: that
// machine, and its cycle that published it. A rename's removal waits for
// its arrival only when both came from one cycle (found by the independent
// review of step 9b2: any head holding the content kept a removal waiting
// for good), and a receiver's caps count by it (design, step 9).
type origin struct {
	Machine string
	Cycle   uint64
}

// hold is a hold the last scan made, or kept: why, and whether it is kept
// only for a file it covered that waits to be let in (design, step 9).
type hold struct {
	Why     workspace.Reason
	Waiting bool
}

// waitingBit marks, in a hold's entry, one kept for a waiting file.
const waitingBit = 1 << 20

func (h hold) code() int64 {
	c := int64(h.Why)
	if h.Waiting {
		c |= waitingBit
	}
	return c
}

func holdOf(code int64) hold {
	return hold{Why: workspace.Reason(code &^ waitingBit), Waiting: code&waitingBit != 0}
}

var castagnoli = crc32.MakeTable(crc32.Castagnoli)

// errNotStore reports a file whose first frame does not name it a store.
var errNotStore = errors.New("reconcile: the workspace state does not begin as a store")

// store is a workspace machine's state on disk, and what its entries say.
type store struct {
	path string
	// f is the file appended to; nil for a store read without the lock.
	f *os.File
	// size is where the next frame goes: the end of the last whole frame.
	size int64
	// onDisk is how many bytes the file held when it was read: more than
	// size when a reader without the lock stopped before its end.
	onDisk int64
	// live is about how many bytes the entries standing take, to tell when
	// the file is worth writing anew; slack is compactSlack but in tests.
	live, slack int64
	// broken holds the error of an append that may have left part of a
	// frame: nothing more is appended until the store is opened again,
	// which cuts it off.
	broken error
	// unsettled holds why the store could not be written anew this
	// session, which leaves it as it was and whole: a cycle says it, and the
	// next session tries again.
	unsettled error
	// prepare is atomicfile.PrepareFrom but in tests.
	prepare func(string, func(io.Writer) error) (*atomicfile.Pending, error)

	// What the entries say. order holds the versions' ids in the order they
	// were first written: a version's parents before it, as a version is
	// made or read after its parents, so a graph built in that order has
	// none waiting (at 100,000 versions, built by their ids instead, half
	// the load went to versions waiting for their parents).
	head     []byte
	versions map[string]Version
	order    []string
	local    map[string]string
	files    map[string]workspace.File
	started  int64
	blobs    map[string]string
	// held are what the last scan held (folders and files), and why, with
	// what a widening keeps held until it is let in (design, step 9).
	held map[string]hold
	// rules are the texts of the versions of the ignore file the last scan
	// was judged by, by content name: the next scan is judged by them too,
	// so a rule written over goes only once a scan judged without it is
	// kept (found by the independent review of step 9a).
	rules map[string][]byte
	// origins are where the versions read from other machines came from,
	// by id; noted, those read since the last flush, written by it.
	origins, noted map[string]origin
	// done are how many files each sender cycle ("machine/cycle") removed
	// and wrote over here, kept with each file written: what a receiver's
	// caps count (wcaps.go).
	done map[string]tally
	// going are the versions this machine admitted to a change, by path,
	// which go on until published; said, those the last cycle held back
	// past the sender's caps (wsend.go). By identity, not counts.
	going, said map[string]sendEntry
	// approved, the versions a person approved in a preview, which go out of
	// the sender's caps until sent or changed (wpreview.go).
	approved map[string]sendEntry
	// rewrites are the paths changed here lately, as the wait for files
	// rewritten often counts them (wrewrite.go).
	rewrites map[string]rewrite
}

// sendEntry is a version of a path the sender's caps admitted or held: its
// content ("" for a deletion) and size.
type sendEntry struct {
	Content string
	Size    int64
}

// The sets of sendEntry the store keeps.
const (
	sendGoing    byte = 1
	sendSaid     byte = 2
	sendApproved byte = 3
)

func newStore(path string) *store {
	return &store{
		path: path, slack: compactSlack, prepare: atomicfile.PrepareFrom,
		versions: map[string]Version{}, local: map[string]string{},
		files: map[string]workspace.File{}, blobs: map[string]string{},
		held: map[string]hold{}, rules: map[string][]byte{},
		origins: map[string]origin{}, noted: map[string]origin{},
		done: map[string]tally{}, going: map[string]sendEntry{}, said: map[string]sendEntry{}, approved: map[string]sendEntry{},
		rewrites: map[string]rewrite{},
	}
}

// sendSetOf returns the set an entry names by n, if it is one.
func sendSetOf(n int64) (byte, bool) {
	switch n {
	case int64(sendGoing):
		return sendGoing, true
	case int64(sendSaid):
		return sendSaid, true
	case int64(sendApproved):
		return sendApproved, true
	}
	return 0, false
}

// sendSet returns the store's set named by set.
func (s *store) sendSet(set byte) map[string]sendEntry {
	switch set {
	case sendSaid:
		return s.said
	case sendApproved:
		return s.approved
	}
	return s.going
}

// note keeps where version id came from, written by the next flush; a
// version known already keeps where it first came from.
func (s *store) note(id string, o origin) {
	if _, ok := s.origins[id]; ok {
		return
	}
	if _, ok := s.noted[id]; !ok {
		s.noted[id] = o
	}
}

// originOf returns where version id came from, if it was read from another
// machine since origins are kept.
func (s *store) originOf(id string) (origin, bool) {
	if o, ok := s.origins[id]; ok {
		return o, true
	}
	o, ok := s.noted[id]
	return o, ok
}

func storeExists(dir string) bool {
	_, err := os.Lstat(filepath.Join(dir, storeFile))
	return err == nil
}

// createStore makes a workspace machine's store holding st, which must hold
// no versions. A store already there is not replaced: an error matching
// fs.ErrExist.
func createStore(dir string, st *state) error {
	s := newStore(filepath.Join(dir, storeFile))
	var w opWriter
	if err := w.head(st); err != nil {
		return err
	}
	for _, path := range slices.Sorted(maps.Keys(st.Local)) {
		w.local(path, st.Local[path])
	}
	var data bytes.Buffer
	data.Write(frame(header()))
	for _, p := range w.frames() {
		data.Write(frame(p))
	}
	if err := atomicfile.CreateNew(s.path, data.Bytes()); err != nil {
		return fmt.Errorf("reconcile: making the workspace state: %w", err)
	}
	return nil
}

// openStore opens the store in dir to change it, with the state's lock
// held: a frame a stop cut short is cut off, and what a stopped writing
// anew left beside it removed. A store of a class other than class is
// refused before anything is written (found by the independent review of
// step 14c1: the check came after the cut).
func openStore(dir, machine string, class ledger.Class) (*store, *state, error) {
	s, st, err := loadStore(dir, machine, true)
	if err != nil {
		return nil, nil, err
	}
	if st.Class != class {
		return nil, nil, fmt.Errorf("reconcile: the state in %s is of the %s, not of the %s this operation was given", dir, className(st.Class), className(class))
	}
	if err := s.reopen(false); err != nil {
		return nil, nil, fmt.Errorf("reconcile: opening the workspace state: %w", err)
	}
	sweep(dir)
	return s, st, nil
}

// reopen opens the file to write after its last whole frame, cutting off
// anything after it, flushed; or, whole, after all it holds, as a file just
// written anew is.
func (s *store) reopen(whole bool) error {
	// Found by the independent review: opened once, a store an antivirus
	// held a moment after it was written, as atomicfile's retry is for,
	// failed to open, or, after it was written anew, broke the session.
	f, err := atomicfile.OpenWrite(s.path)
	if err != nil {
		return err
	}
	info, err := f.Stat()
	if err == nil && whole {
		s.size = info.Size()
	}
	if err == nil && info.Size() > s.size {
		if err = f.Truncate(s.size); err == nil {
			err = f.Sync()
		}
	}
	if err == nil {
		_, err = f.Seek(s.size, io.SeekStart)
	}
	if err != nil {
		_ = f.Close()
		return err
	}
	s.f = f
	return nil
}

// readStore reads the store in dir without the lock: as it was when opened,
// to the last whole frame.
func readStore(dir, machine string) (*store, *state, error) {
	return loadStore(dir, machine, false)
}

func loadStore(dir, machine string, owner bool) (*store, *state, error) {
	s := newStore(filepath.Join(dir, storeFile))
	f, err := atomicfile.Open(s.path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, errNoState
	}
	if err != nil {
		return nil, nil, fmt.Errorf("reconcile: %w", err)
	}
	info, err := f.Stat()
	if err == nil {
		// Room for about as many versions as the file can hold, so the maps
		// are not grown again and again while it is read.
		hint := int(min(info.Size()/400, 1<<24))
		s.versions, s.order = make(map[string]Version, hint), make([]string, 0, hint)
		s.onDisk = info.Size()
		s.size, err = s.read(f, owner)
	}
	_ = f.Close()
	if err != nil {
		return nil, nil, fmt.Errorf("reconcile: the workspace state in %s does not read: %w", dir, err)
	}
	st, err := s.state(dir, machine)
	if err != nil {
		return nil, nil, err
	}
	if st.Class != ledger.Workspace {
		s.rekey(st.Class)
	}
	return s, st, nil
}

// rekey keys the versions read by class c's ids: a store's class is in its
// head, read after its versions, which were keyed by the workspace's. Found
// by the independent review of step 14c1: a store of another class kept the
// workspace's ids, and every version with a parent waited. A store is read
// once, so nothing is keyed after.
func (s *store) rekey(c ledger.Class) {
	id := classID(c)
	versions := make(map[string]Version, len(s.versions))
	order := make([]string, 0, len(s.order))
	for _, old := range s.order {
		v := s.versions[old]
		n := id(v)
		if _, seen := versions[n]; !seen {
			order = append(order, n)
		}
		versions[n] = v
	}
	s.versions, s.order = versions, order
}

// sweep removes what a writer stopped midway left in dir: the temporary
// files atomicfile names. The state's lock is held, so none is being
// written.
func sweep(dir string) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return
	}
	defer func() { _ = root.Close() }()
	des, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return
	}
	for _, d := range des {
		if strings.HasPrefix(d.Name(), atomicfile.TempPrefix) && d.Type().IsRegular() {
			_ = root.Remove(d.Name())
		}
	}
}

// state is the state the store's entries say, for machine.
func (s *store) state(dir, machine string) (*state, error) {
	var st state
	dec := json.NewDecoder(bytes.NewReader(s.head))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&st); err != nil {
		return nil, fmt.Errorf("reconcile: the workspace state in %s does not read: %w", dir, err)
	}
	switch {
	case st.Machine != machine:
		return nil, fmt.Errorf("reconcile: the state in %s belongs to machine %s, not to this machine's identity %s", dir, st.Machine, machine)
	case !st.Class.Stored():
		return nil, fmt.Errorf("reconcile: the workspace state in %s says it is of the %s", dir, className(st.Class))
	}
	if st.Members == nil {
		st.Members = map[string]memberKeys{}
	}
	if st.Logs == nil {
		st.Logs = map[string]position{}
	}
	if st.Left == nil {
		st.Left = map[string]departure{}
	}
	st.Local = maps.Clone(s.local)
	return &st, nil
}

// header is the first frame's payload.
func header() []byte {
	return binary.AppendUvarint([]byte(storeMagic), storeFormat)
}

// frame is payload with its length and their CRCs before it.
func frame(payload []byte) []byte {
	out := make([]byte, frameHead, frameHead+len(payload))
	binary.LittleEndian.PutUint32(out, uint32(len(payload))) //nolint:gosec // G115: a frame is far below 4 GiB (frameTarget, maxFrame)
	binary.LittleEndian.PutUint32(out[4:], crc32.Checksum(out[:4], castagnoli))
	binary.LittleEndian.PutUint32(out[8:], crc32.Checksum(payload, castagnoli))
	return append(out, payload...)
}

// read takes in the frames of r and returns where the last whole one ends.
// The first must be the header. For the owner, a frame that is all there
// and does not read must be followed by nothing but zeros, as a power cut
// leaves; anything else after it is damage no stop leaves, and an error. A
// reader without the lock stops at it, as at a frame being written.
func (s *store) read(r io.Reader, owner bool) (int64, error) {
	br := bufio.NewReaderSize(r, 1<<20)
	var head [frameHead]byte
	var buf []byte
	end := int64(0)
	for first := true; ; first = false {
		n, kind, err := nextFrame(br, head[:], &buf)
		switch {
		case err != nil:
			return 0, err
		case kind != frameWhole && first:
			return 0, errNotStore
		case kind == frameBad && owner:
			if err := onlyZeros(br); err != nil {
				return 0, fmt.Errorf("at byte %d: %w", end, err)
			}
			return end, nil
		case kind != frameWhole:
			return end, nil
		case first:
			if err := checkHeader(buf[:n]); err != nil {
				return 0, err
			}
		default:
			if err := s.apply(buf[:n]); err != nil {
				return 0, fmt.Errorf("at byte %d: %w", end, err)
			}
		}
		end += frameHead + int64(n)
	}
}

// What reading a frame finds.
type frameKind int

const (
	frameWhole frameKind = iota
	// frameCut is a frame the file ends inside: what a stop leaves.
	frameCut
	// frameBad is a frame all there that does not read: of no length, too
	// long, or not what its CRC says.
	frameBad
)

// nextFrame reads the next frame into buf and returns its length and what
// it is; only an error reading is an error.
func nextFrame(br *bufio.Reader, head []byte, buf *[]byte) (int, frameKind, error) {
	if _, err := io.ReadFull(br, head); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return 0, frameCut, nil
		}
		return 0, frameBad, err
	}
	// Found by a test of the independent review's: with one CRC over the
	// length and the entries, a length damaged to run past the end of the
	// file read as a frame a stop left part of, and what followed was cut.
	n := binary.LittleEndian.Uint32(head)
	if crc32.Checksum(head[:4], castagnoli) != binary.LittleEndian.Uint32(head[4:]) || n == 0 || n > maxFrame {
		return 0, frameBad, nil
	}
	if cap(*buf) < int(n) {
		*buf = make([]byte, n)
	}
	p := (*buf)[:n]
	if _, err := io.ReadFull(br, p); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return 0, frameCut, nil
		}
		return 0, frameBad, err
	}
	if crc32.Checksum(p, castagnoli) != binary.LittleEndian.Uint32(head[8:]) {
		return 0, frameBad, nil
	}
	return int(n), frameWhole, nil
}

// errDamaged reports a store with a frame that does not read followed by
// more than zeros: found by the independent review, a frame damaged in the
// middle of the file was taken for a stop's, and every frame committed after
// it cut off for good, saying nothing.
var errDamaged = errors.New("a frame that does not read is followed by more, which neither a stop nor a power cut leaves: the workspace state is damaged, and is left as it is")

// onlyZeros reads the rest of br, and is errDamaged unless it is zeros.
func onlyZeros(br *bufio.Reader) error {
	buf := make([]byte, 64<<10)
	for {
		n, err := br.Read(buf)
		if slices.ContainsFunc(buf[:n], func(b byte) bool { return b != 0 }) {
			return errDamaged
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func checkHeader(p []byte) error {
	rest, ok := bytes.CutPrefix(p, []byte(storeMagic))
	if !ok {
		return errNotStore
	}
	format, n := binary.Uvarint(rest)
	switch {
	case n <= 0 || n != len(rest):
		return errNotStore
	case format != storeFormat:
		return fmt.Errorf("reconcile: the workspace state is in format %d, and this program knows %d", format, storeFormat)
	}
	return nil
}

// apply takes in the entries of one frame.
func (s *store) apply(p []byte) error {
	r := opReader{b: p}
	for len(r.b) > 0 && r.err == nil {
		switch kind := r.byte(); kind {
		case opHead:
			head := r.bytes()
			s.live += int64(len(head) - len(s.head))
			s.head = head
		case opVersion:
			v := r.version()
			if r.err != nil {
				break
			}
			// The workspace's ids: the store's class is read after its
			// versions. A store of another stored class is keyed again by
			// its own (rekey) once read whole.
			id := workspaceID(v)
			if old, ok := s.versions[id]; ok {
				s.live -= versionSize(old)
			} else {
				s.order = append(s.order, id)
			}
			s.versions[id] = v
			s.live += versionSize(v)
		case opLocal:
			path, id := r.str(), r.str()
			if old, ok := s.local[path]; ok {
				s.live -= localSize(path, old)
				delete(s.local, path)
			}
			if id != "" {
				s.local[path] = id
				s.live += localSize(path, id)
			}
		case opFile:
			f := r.file()
			if old, ok := s.files[f.Path]; ok {
				s.live -= fileSize(old)
			}
			s.files[f.Path] = f
			s.live += fileSize(f)
		case opGone:
			path := r.str()
			if old, ok := s.files[path]; ok {
				s.live -= fileSize(old)
				delete(s.files, path)
			}
		case opStarted:
			s.started = r.int()
		case opBlob:
			sum, name := r.str(), r.str()
			if old, ok := s.blobs[sum]; ok {
				s.live -= blobSize(sum, old)
			}
			s.blobs[sum] = name
			s.live += blobSize(sum, name)
		case opHeld:
			path, h := r.str(), holdOf(r.int())
			if _, ok := s.held[path]; !ok {
				s.live += heldSize(path)
			}
			s.held[path] = h
		case opRules:
			name, text := r.str(), r.bytes()
			if old, ok := s.rules[name]; ok {
				s.live -= int64(len(name) + len(old))
			}
			s.rules[name] = text
			s.live += int64(len(name) + len(text))
		case opNoRules:
			name := r.str()
			if old, ok := s.rules[name]; ok {
				s.live -= int64(len(name) + len(old))
				delete(s.rules, name)
			}
		case opOrigin:
			id, machine, cycle := r.str(), r.str(), r.int()
			if r.err != nil {
				break
			}
			if _, ok := s.origins[id]; !ok {
				s.live += int64(len(id) + len(machine) + 4)
			}
			s.origins[id] = origin{Machine: machine, Cycle: uint64(cycle)} //nolint:gosec // G115: written from a uint64
		case opDone:
			key, removed, overwritten := r.str(), r.int(), r.int()
			if r.err != nil {
				break
			}
			old, ok := s.done[key]
			if !ok {
				s.live += int64(len(key) + 4)
			}
			s.done[key] = tally{removed: old.removed + int(removed), overwritten: old.overwritten + int(overwritten)}
		case opUndone:
			key := r.str()
			if _, ok := s.done[key]; ok {
				s.live -= int64(len(key) + 4)
				delete(s.done, key)
			}
		case opUnheld:
			path := r.str()
			if _, ok := s.held[path]; ok {
				s.live -= heldSize(path)
				delete(s.held, path)
			}
		case opRewrite:
			path, at, cycle, streak, from, seen, waited := r.str(), r.int(), r.int(), r.int(), r.int(), r.str(), r.str()
			if r.err != nil {
				break
			}
			if old, ok := s.rewrites[path]; ok {
				s.live -= rewriteSize(path, old)
			}
			e := rewrite{At: at, Cycle: uint64(cycle), Streak: int(streak), Here: from&1 != 0, There: from&2 != 0, Seen: seen, Waited: waited} //nolint:gosec // G115: written from a uint64 and an int
			s.rewrites[path] = e
			s.live += rewriteSize(path, e)
		case opNoRewrite:
			path := r.str()
			if old, ok := s.rewrites[path]; ok {
				s.live -= rewriteSize(path, old)
				delete(s.rewrites, path)
			}
		case opSend:
			n, path, content, size := r.int(), r.str(), r.str(), r.int()
			if r.err != nil {
				break
			}
			set, ok := sendSetOf(n)
			if !ok {
				return fmt.Errorf("a set of the sender's caps, %d, that this program does not know: a newer version of it wrote this machine's state; update it", n)
			}
			m := s.sendSet(set)
			if old, ok := m[path]; ok {
				s.live -= sendSize(path, old)
			}
			m[path] = sendEntry{Content: content, Size: size}
			s.live += sendSize(path, m[path])
		case opUnsend:
			n, path := r.int(), r.str()
			if r.err != nil {
				break
			}
			set, ok := sendSetOf(n)
			if !ok {
				return fmt.Errorf("a set of the sender's caps, %d, that this program does not know", n)
			}
			m := s.sendSet(set)
			if old, ok := m[path]; ok {
				s.live -= sendSize(path, old)
				delete(m, path)
			}
		default:
			return fmt.Errorf("an entry of kind %d, which this program does not know: is the state of a newer version?", kind)
		}
	}
	return r.err
}

// The bytes an entry takes, about: what live counts.
func versionSize(v Version) int64 {
	n := 1 + len(v.Path) + len(v.Content) + len(v.Blob) + 3*binary.MaxVarintLen64/2
	for _, p := range v.Parents {
		n += 1 + len(p)
	}
	return int64(n)
}

func localSize(path, id string) int64 { return int64(3 + len(path) + len(id)) }

func fileSize(f workspace.File) int64 { return int64(1 + len(f.Path) + len(f.Hash) + 16) }

func blobSize(sum, name string) int64 { return int64(3 + len(sum) + len(name)) }

func heldSize(path string) int64 { return int64(3 + len(path)) }

func sendSize(path string, e sendEntry) int64 { return int64(4 + len(path) + len(e.Content) + 8) }

func rewriteSize(path string, e rewrite) int64 {
	return int64(4 + len(path) + len(e.Seen) + len(e.Waited) + 24)
}

// writable says why nothing can be written to the store, if anything does.
func (s *store) writable() error {
	switch {
	case s.broken != nil:
		return fmt.Errorf("reconcile: an earlier write to the workspace state failed: %w", s.broken)
	case s.f == nil:
		return errors.New("reconcile: the workspace state was opened only to be read")
	}
	return nil
}

// append writes the entries w holds, in frames, after the last, and takes
// them in. Nothing is flushed to disk.
func (s *store) append(w *opWriter) error {
	if err := s.writable(); err != nil {
		return err
	}
	payloads := w.frames()
	if len(payloads) == 0 {
		return nil
	}
	var data bytes.Buffer
	for _, p := range payloads {
		data.Write(frame(p))
	}
	if _, err := s.f.Write(data.Bytes()); err != nil {
		s.broken = err
		return fmt.Errorf("reconcile: writing the workspace state: %w", err)
	}
	s.size += int64(data.Len())
	for _, p := range payloads {
		if err := s.apply(p); err != nil {
			panic(fmt.Sprintf("reconcile: an entry this program wrote does not read: %v", err))
		}
	}
	return nil
}

// flush appends what st and g hold that the store does not: the versions
// the graph notes new or changed, each after its parents, then the paths
// whose version here changed, then the rest of the state. Nothing is
// flushed to disk. Every version the graph holds is written: one made here
// must not be added to it before its record is stored (design, durable
// order).
//
// Found by the independent review: comparing every version the graph held
// with the store's, each flush took 0.1 s at 100,000 versions and 2 s at
// 1,000,000, with nothing new; only the versions noted are looked at now.
func (s *store) flush(st *state, g *Graph) error {
	var w opWriter
	for _, v := range parentsFirst(g, slices.Sorted(maps.Keys(g.fresh))) {
		w.version(v)
	}
	var paths []string
	for path, id := range st.Local {
		if s.local[path] != id {
			paths = append(paths, path)
		}
	}
	for path := range s.local {
		if _, ok := st.Local[path]; !ok {
			paths = append(paths, path)
		}
	}
	slices.Sort(paths)
	for _, path := range paths {
		w.local(path, st.Local[path])
	}
	head, err := headOf(st)
	if err != nil {
		return err
	}
	for _, id := range slices.Sorted(maps.Keys(s.noted)) {
		w.origin(id, s.noted[id])
	}
	if !bytes.Equal(head, s.head) {
		w.headBytes(head)
	}
	if err := s.append(&w); err != nil {
		return err
	}
	clear(g.fresh)
	clear(s.noted)
	return nil
}

// parentsFirst returns the versions of g with ids, those among them that
// are parents of others before them, so that the order the store keeps
// builds a graph with none waiting: a record may hold a path's edits one
// after another. Found by the independent review: a walk that took a
// parent on its stack for written wrote a merge's second parent before the
// first, its own parent. An id is a digest of its parents' ids, so none is
// its own ancestor; were one, it would go last, never loop.
func parentsFirst(g *Graph, ids []string) []Version {
	in := make(map[string]Version, len(ids))
	for _, id := range ids {
		if v, ok := g.lookup(id); ok {
			in[id] = v
		}
	}
	missing := map[string]int{}
	children := map[string][]string{}
	var ready []string
	for _, id := range ids {
		v, ok := in[id]
		if !ok {
			continue
		}
		for _, p := range v.Parents {
			if _, ok := in[p]; ok {
				missing[id]++
				children[p] = append(children[p], id)
			}
		}
		if missing[id] == 0 {
			ready = append(ready, id)
		}
	}
	out := make([]Version, 0, len(in))
	done := make(map[string]bool, len(in))
	for len(ready) > 0 {
		id := ready[0]
		ready = ready[1:]
		out = append(out, in[id])
		done[id] = true
		for _, c := range children[id] {
			if missing[c]--; missing[c] == 0 {
				ready = append(ready, c)
			}
		}
	}
	for _, id := range ids {
		if _, ok := in[id]; ok && !done[id] {
			out = append(out, in[id])
		}
	}
	return out
}

// headOf is st as the store keeps it: without its versions, which are
// entries of their own, nor Local, nor a format, which the store has.
func headOf(st *state) ([]byte, error) {
	h := *st
	h.Format, h.Versions, h.Local = 0, nil, nil
	data, err := json.Marshal(h)
	if err != nil {
		return nil, fmt.Errorf("reconcile: %w", err)
	}
	return data, nil
}

// commit flushes the store to disk, and writes it anew when it holds more
// than twice what stands.
func (s *store) commit() error {
	if err := s.writable(); err != nil {
		return err
	}
	if err := s.f.Sync(); err != nil {
		s.broken = err
		return fmt.Errorf("reconcile: flushing the workspace state: %w", err)
	}
	if s.unsettled == nil && s.size > 2*s.live+s.slack {
		if err := s.compact(); err != nil {
			if s.broken != nil {
				return err
			}
			// What was committed stands, flushed, in a whole file: found by
			// the independent review, a store that could not be written anew
			// failed every commit, and tried again at each. The next session
			// tries again.
			s.unsettled = err
		}
	}
	return nil
}

// compact writes the store anew with only the entries that stand, and puts
// it in place of the old in one step.
func (s *store) compact() error {
	if err := s.f.Close(); err != nil {
		s.broken = err
		return fmt.Errorf("reconcile: %w", err)
	}
	s.f = nil
	p, err := s.prepare(s.path, s.writeAll)
	if err == nil {
		err = p.Commit()
	}
	// Whether or not it was put in place (a folder that could not be
	// flushed after the rename says an error), the file there is whole.
	if reopen := s.reopen(true); reopen != nil {
		s.broken = reopen
		return fmt.Errorf("reconcile: reopening the workspace state: %w", reopen)
	}
	if err != nil {
		return fmt.Errorf("reconcile: writing the workspace state anew: %w", err)
	}
	return nil
}

// writeAll writes every entry that stands to out, as a store of its own.
func (s *store) writeAll(out io.Writer) error {
	bw := bufio.NewWriterSize(out, 1<<20)
	put := func(payload []byte) error {
		_, err := bw.Write(frame(payload))
		return err
	}
	if err := put(header()); err != nil {
		return err
	}
	var w opWriter
	flushFull := func() error {
		for _, p := range w.full() {
			if err := put(p); err != nil {
				return err
			}
		}
		return nil
	}
	for _, id := range s.order {
		w.version(s.versions[id])
		if o, ok := s.origins[id]; ok {
			w.origin(id, o)
		}
		if err := flushFull(); err != nil {
			return err
		}
	}
	for _, path := range slices.Sorted(maps.Keys(s.local)) {
		w.local(path, s.local[path])
		if err := flushFull(); err != nil {
			return err
		}
	}
	for _, path := range slices.Sorted(maps.Keys(s.files)) {
		w.file(s.files[path])
		if err := flushFull(); err != nil {
			return err
		}
	}
	if s.started != 0 {
		w.started(s.started)
	}
	for _, sum := range slices.Sorted(maps.Keys(s.blobs)) {
		w.blob(sum, s.blobs[sum])
		if err := flushFull(); err != nil {
			return err
		}
	}
	for _, path := range slices.Sorted(maps.Keys(s.held)) {
		w.held(path, s.held[path])
		if err := flushFull(); err != nil {
			return err
		}
	}
	for _, name := range slices.Sorted(maps.Keys(s.rules)) {
		w.rules(name, s.rules[name])
		if err := flushFull(); err != nil {
			return err
		}
	}
	for _, key := range slices.Sorted(maps.Keys(s.done)) {
		w.counted(key, s.done[key])
	}
	for _, set := range []byte{sendGoing, sendSaid, sendApproved} {
		m := s.sendSet(set)
		for _, path := range slices.Sorted(maps.Keys(m)) {
			w.send(set, path, m[path])
			if err := flushFull(); err != nil {
				return err
			}
		}
	}
	for _, path := range slices.Sorted(maps.Keys(s.rewrites)) {
		w.rewrite(path, s.rewrites[path])
		if err := flushFull(); err != nil {
			return err
		}
	}
	w.headBytes(s.head)
	for _, p := range w.frames() {
		if err := put(p); err != nil {
			return err
		}
	}
	return bw.Flush()
}

// graph is the graph of the versions the store holds, built in the order
// they were written.
func (s *store) graph(c ledger.Class) (*Graph, error) {
	g := newGraph(c)
	for _, id := range s.order {
		if err := g.addAs(id, s.versions[id]); err != nil {
			return nil, fmt.Errorf("reconcile: the state holds a version that does not fit: %w", err)
		}
	}
	clear(g.fresh)
	return g, nil
}

func (s *store) close() {
	if s.f != nil {
		_ = s.f.Close()
		s.f = nil
	}
}

// lastScan is the scan the store keeps: what the next scan is given, so
// that it reads only what changed.
func (s *store) lastScan() workspace.Scan {
	var scan workspace.Scan
	if s.started != 0 {
		scan.Started = time.Unix(0, s.started)
	}
	scan.Files = make([]workspace.File, 0, len(s.files))
	for _, path := range slices.Sorted(maps.Keys(s.files)) {
		scan.Files = append(scan.Files, s.files[path])
	}
	return scan
}

// keepSend makes the store's sets of the sender's caps going and said: an
// entry for each path that changed. A stop between them leaves some of
// them, which the next cycle judges again.
func (s *store) keepSend(going, said map[string]sendEntry) error {
	var w opWriter
	for _, set := range []byte{sendGoing, sendSaid} {
		now, was := going, s.going
		if set == sendSaid {
			now, was = said, s.said
		}
		for _, path := range slices.Sorted(maps.Keys(now)) {
			if old, ok := was[path]; !ok || old != now[path] {
				w.send(set, path, now[path])
			}
		}
		for _, path := range slices.Sorted(maps.Keys(was)) {
			if _, ok := now[path]; !ok {
				w.unsend(set, path)
			}
		}
	}
	return s.append(&w)
}

// keepApproved makes the store's set of what an approval admits m: an
// entry for each path that changed (design, step 12, R8).
func (s *store) keepApproved(m map[string]sendEntry) error {
	var w opWriter
	for _, path := range slices.Sorted(maps.Keys(m)) {
		if old, ok := s.approved[path]; !ok || old != m[path] {
			w.send(sendApproved, path, m[path])
		}
	}
	for _, path := range slices.Sorted(maps.Keys(s.approved)) {
		if _, ok := m[path]; !ok {
			w.unsend(sendApproved, path)
		}
	}
	return s.append(&w)
}

// keepRewrites makes the store's paths changed lately m: an entry for each
// that changed.
func (s *store) keepRewrites(m map[string]rewrite) error {
	var w opWriter
	for _, path := range slices.Sorted(maps.Keys(m)) {
		if old, ok := s.rewrites[path]; !ok || old != m[path] {
			w.rewrite(path, m[path])
		}
	}
	for _, path := range slices.Sorted(maps.Keys(s.rewrites)) {
		if _, ok := m[path]; !ok {
			w.noRewrite(path)
		}
	}
	return s.append(&w)
}

// lastHolds returns what the last scan held, and why.
func (s *store) lastHolds() map[string]hold { return maps.Clone(s.held) }

// lastRules returns the texts of the ignore file's versions the last scan
// was judged by, by content name.
func (s *store) lastRules() map[string][]byte { return maps.Clone(s.rules) }

// saveScan keeps scan's files as the scan cache, held as what the scan
// held, and rules as the ignore file's versions the next is judged by too,
// and commits: a cycle stopped after its scan does not scan again what it
// read.
func (s *store) saveScan(scan workspace.Scan, held map[string]hold, rules map[string][]byte) error {
	var w opWriter
	for _, path := range slices.Sorted(maps.Keys(held)) {
		if old, ok := s.held[path]; !ok || old != held[path] {
			w.held(path, held[path])
		}
	}
	for _, path := range slices.Sorted(maps.Keys(s.held)) {
		if _, ok := held[path]; !ok {
			w.unheld(path)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(rules)) {
		if old, ok := s.rules[name]; !ok || !bytes.Equal(old, rules[name]) {
			w.rules(name, rules[name])
		}
	}
	for _, name := range slices.Sorted(maps.Keys(s.rules)) {
		if _, ok := rules[name]; !ok {
			w.noRules(name)
		}
	}
	seen := make(map[string]bool, len(scan.Files))
	for _, f := range scan.Files {
		seen[f.Path] = true
		if old, ok := s.files[f.Path]; !ok || old != f {
			w.file(f)
		}
	}
	for _, path := range slices.Sorted(maps.Keys(s.files)) {
		if !seen[path] {
			w.gone(path)
		}
	}
	started := int64(0)
	if !scan.Started.IsZero() {
		started = scan.Started.UnixNano()
	}
	if started != s.started {
		w.started(started)
	}
	if err := s.append(&w); err != nil {
		return err
	}
	return s.commit()
}

// wrote keeps, in one frame, that path is now version id here (none for
// "") and what its file is (nil for no file): a file written, or removed.
// st's Local says it too: found by the independent review, a store told
// alone had the next flush write the path back to what st said.
func (s *store) wrote(st *state, path, id string, f *workspace.File) error {
	return s.wroteFor(st, path, id, f, "", tally{})
}

// wroteFor keeps what wrote keeps and, in the same entry, that the write
// was a removal or an overwrite of sender cycle key (counted, one of the
// tally's): a stop never keeps the one without the other.
func (s *store) wroteFor(st *state, path, id string, f *workspace.File, key string, counted tally) error {
	var w opWriter
	w.local(path, id)
	if f != nil {
		w.file(*f)
	} else {
		w.gone(path)
	}
	if counted != (tally{}) {
		w.counted(key, counted)
	}
	if err := s.append(&w); err != nil {
		return err
	}
	if id == "" {
		delete(st.Local, path)
	} else {
		st.Local[path] = id
	}
	return nil
}

// storedBlob keeps that this machine stored the content of SHA-256 sum
// (hex) under name.
func (s *store) storedBlob(sum, name string) error {
	var w opWriter
	w.blob(sum, name)
	return s.append(&w)
}

// blob returns where this machine stored the content of SHA-256 sum.
func (s *store) blob(sum string) (string, bool) {
	name, ok := s.blobs[sum]
	return name, ok
}

// opWriter encodes entries, closing a frame once it passes frameTarget.
type opWriter struct {
	done [][]byte
	b    []byte
}

func (w *opWriter) next() {
	if len(w.b) >= frameTarget {
		w.done = append(w.done, w.b)
		w.b = nil
	}
}

// full returns the frames closed so far, and forgets them.
func (w *opWriter) full() [][]byte {
	out := w.done
	w.done = nil
	return out
}

// frames returns every frame, the last one open included.
func (w *opWriter) frames() [][]byte {
	out := w.full()
	if len(w.b) > 0 {
		out = append(out, w.b)
		w.b = nil
	}
	return out
}

func (w *opWriter) str(s string) {
	w.b = binary.AppendUvarint(w.b, uint64(len(s)))
	w.b = append(w.b, s...)
}

func (w *opWriter) int(n int64) { w.b = binary.AppendVarint(w.b, n) }

// headBytes is the rest of the state, as headOf encodes it.
func (w *opWriter) headBytes(data []byte) {
	w.b = append(w.b, opHead)
	w.str(string(data))
	w.next()
}

func (w *opWriter) head(st *state) error {
	data, err := headOf(st)
	if err != nil {
		return err
	}
	w.headBytes(data)
	return nil
}

func (w *opWriter) version(v Version) {
	w.b = append(w.b, opVersion)
	w.str(v.Path)
	w.b = binary.AppendUvarint(w.b, uint64(len(v.Parents)))
	for _, p := range v.Parents {
		w.str(p)
	}
	w.str(v.Content)
	w.str(v.Blob)
	w.int(v.Size)
	w.int(int64(v.Zone))
	w.int(v.Time)
	w.next()
}

func (w *opWriter) local(path, id string) {
	w.b = append(w.b, opLocal)
	w.str(path)
	w.str(id)
	w.next()
}

func (w *opWriter) file(f workspace.File) {
	w.b = append(w.b, opFile)
	w.str(f.Path)
	w.int(f.Size)
	w.int(f.ModTime)
	w.str(f.Hash)
	w.int(int64(f.Zone))
	w.next()
}

func (w *opWriter) gone(path string) {
	w.b = append(w.b, opGone)
	w.str(path)
	w.next()
}

func (w *opWriter) started(t int64) {
	w.b = append(w.b, opStarted)
	w.int(t)
	w.next()
}

func (w *opWriter) held(path string, h hold) {
	w.b = append(w.b, opHeld)
	w.str(path)
	w.int(h.code())
	w.next()
}

func (w *opWriter) origin(id string, o origin) {
	w.b = append(w.b, opOrigin)
	w.str(id)
	w.str(o.Machine)
	w.int(int64(o.Cycle)) //nolint:gosec // G115: a cycle counts from 1, far below 2^63
	w.next()
}

func (w *opWriter) counted(key string, t tally) {
	w.b = append(w.b, opDone)
	w.str(key)
	w.int(int64(t.removed))
	w.int(int64(t.overwritten))
	w.next()
}

func (w *opWriter) undone(key string) {
	w.b = append(w.b, opUndone)
	w.str(key)
	w.next()
}

// forget stops counting the sender cycles keys.
func (s *store) forget(keys []string) error {
	var w opWriter
	for _, key := range keys {
		w.undone(key)
	}
	return s.append(&w)
}

func (w *opWriter) rules(name string, text []byte) {
	w.b = append(w.b, opRules)
	w.str(name)
	w.str(string(text))
	w.next()
}

func (w *opWriter) noRules(name string) {
	w.b = append(w.b, opNoRules)
	w.str(name)
	w.next()
}

func (w *opWriter) send(set byte, path string, e sendEntry) {
	w.b = append(w.b, opSend)
	w.int(int64(set))
	w.str(path)
	w.str(e.Content)
	w.int(e.Size)
	w.next()
}

func (w *opWriter) rewrite(path string, e rewrite) {
	w.b = append(w.b, opRewrite)
	w.str(path)
	w.int(e.At)
	w.int(int64(e.Cycle)) //nolint:gosec // G115: a cycle's number, far below
	w.int(int64(e.Streak))
	var from int64
	if e.Here {
		from |= 1
	}
	if e.There {
		from |= 2
	}
	w.int(from)
	w.str(e.Seen)
	w.str(e.Waited)
	w.next()
}

func (w *opWriter) noRewrite(path string) {
	w.b = append(w.b, opNoRewrite)
	w.str(path)
	w.next()
}

func (w *opWriter) unsend(set byte, path string) {
	w.b = append(w.b, opUnsend)
	w.int(int64(set))
	w.str(path)
	w.next()
}

func (w *opWriter) unheld(path string) {
	w.b = append(w.b, opUnheld)
	w.str(path)
	w.next()
}

func (w *opWriter) blob(sum, name string) {
	w.b = append(w.b, opBlob)
	w.str(sum)
	w.str(name)
	w.next()
}

// opReader decodes entries; the first error stops it, and every read after
// it gives zero values.
type opReader struct {
	b   []byte
	err error
}

var errEntryCut = errors.New("an entry is cut short")

func (r *opReader) byte() byte {
	if r.err != nil || len(r.b) == 0 {
		r.err = cmpOr(r.err, errEntryCut)
		return 0
	}
	c := r.b[0]
	r.b = r.b[1:]
	return c
}

func (r *opReader) uvarint() uint64 {
	if r.err != nil {
		return 0
	}
	n, k := binary.Uvarint(r.b)
	if k <= 0 {
		r.err = errEntryCut
		return 0
	}
	r.b = r.b[k:]
	return n
}

func (r *opReader) int() int64 {
	if r.err != nil {
		return 0
	}
	n, k := binary.Varint(r.b)
	if k <= 0 {
		r.err = errEntryCut
		return 0
	}
	r.b = r.b[k:]
	return n
}

func (r *opReader) bytes() []byte {
	n := r.uvarint()
	if r.err != nil {
		return nil
	}
	if uint64(len(r.b)) < n {
		r.err = errEntryCut
		return nil
	}
	out := slices.Clone(r.b[:n])
	r.b = r.b[n:]
	return out
}

func (r *opReader) str() string {
	n := r.uvarint()
	if r.err != nil {
		return ""
	}
	if uint64(len(r.b)) < n {
		r.err = errEntryCut
		return ""
	}
	out := string(r.b[:n])
	r.b = r.b[n:]
	return out
}

func (r *opReader) version() Version {
	var v Version
	v.Path = r.str()
	n := r.uvarint()
	if n > uint64(len(r.b)) {
		r.err = cmpOr(r.err, errEntryCut)
		return v
	}
	for range n {
		v.Parents = append(v.Parents, r.str())
	}
	v.Content = r.str()
	v.Blob = r.str()
	v.Size = r.int()
	v.Zone = int(r.int())
	v.Time = r.int()
	return v
}

func (r *opReader) file() workspace.File {
	var f workspace.File
	f.Path = r.str()
	f.Size = r.int()
	f.ModTime = r.int()
	f.Hash = r.str()
	f.Zone = int(r.int())
	return f
}

func cmpOr(err, otherwise error) error {
	if err != nil {
		return err
	}
	return otherwise
}
