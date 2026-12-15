package workspace

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
)

// File is a file a scan keeps: where it is and what it held when read.
type File struct {
	// Path is below the root, with "/".
	Path string `json:"path"`
	// Size and ModTime (Unix nanoseconds) are what the scan saw.
	Size    int64 `json:"size"`
	ModTime int64 `json:"mtime"`
	// Hash is the SHA-256 of the content, in hex.
	Hash string `json:"hash"`
	// Zone is the Mark of the Web the file had when read, 0 for none
	// (zone.go). A mark added or taken away later, the content the same,
	// is seen when the file is next read.
	Zone int `json:"zone,omitempty"`
}

// Note is a path a scan says something of: why it is left out, or why it
// could not be taken now.
type Note struct {
	Path string
	// Why is set for what the rules leave out: Repository, Derived...
	Why Reason
	// Problem is set for what cannot be taken as it is: a link, a name
	// some machine cannot hold, a file too large, or changing while read.
	Problem string
}

// Scan is what a scan of a root found. Every file of the scan it was given
// is in exactly one of Files, Held (or below a folder held), Unknown (or
// below a folder unknown) and Gone: a file is taken for deleted only when
// the scan saw it is not there.
type Scan struct {
	// Started is when the scan began, as far as this machine's clock can
	// say: a file changed later than shortly before it is read again by the
	// next scan, whatever it says.
	Started time.Time
	// Files are the files kept, sorted by path.
	Files []File
	// Read are the paths whose content this scan read: new, or changed
	// since the scan it was given, or not to be trusted by their time.
	Read []string
	// Held are what the rules leave out: folders whole, and files.
	Held []Note
	// Problems are what cannot be taken as it is now, said.
	Problems []Note
	// Unknown are the paths, and the folders (ending in "/"), whose state
	// could not be told now: whatever a machine knew of them stands, and
	// nothing at or below them is taken for deleted.
	Unknown []string
	// Gone are the files of the scan given that are not there now.
	Gone []string
	// Cut is set when the scan stopped at its Scanner's Until: what it had
	// not listed or read by then is Unknown, never Gone.
	Cut bool
}

// Scanner scans a workspace root.
type Scanner struct {
	// Root is the workspace root: an absolute path, C:\src.
	Root string
	// Rules are the owner's ignore file's.
	Rules Rules
	// Own tells that the caller answers for Root: neither it nor what is
	// above it is judged, so it may be a repository, be in one, or be in
	// Claude Code's folder, as a skill's may (design 46). All that is below
	// it is judged as ever.
	Own bool
	// MaxSize is the largest file kept; a larger one is a problem said.
	MaxSize int64
	// Deep asks every file its size and time, not trusting its folder's
	// listing: a deep scan from time to time finds what a listing hides (see
	// walk.file), at some tens of seconds for C:\src.
	Deep bool
	// Until, when set, is when the scan stops reading: a folder not yet
	// listed then, and a file not yet read, is Unknown, and the scan
	// returns what it has. A cycle that must end before the system stops it
	// (design, finding 5) keeps what its scan read, and reads the rest
	// next time. The root is always listed.
	Until time.Time
	// Stop, when set, tells the scan to stop reading as at its Until: a
	// person's command asked the cycle to stop (design, step 12, R6).
	Stop func() bool
}

// racy is how long before a scan a file's time must be for the scan's hash
// of it to be trusted later: a file written twice within one tick of its
// clock keeps its time, and is read again until it is older than this.
const racy = 2 * time.Second

// Racy is racy, for a caller that keeps a scan's files beside a later
// scan's: a file whose time is not older than this before the scan that
// read it is not to be trusted by its time.
const Racy = racy

// sniffSize is how much of a file Sniff reads.
const sniffSize = 8 << 10

// markerSize is how much of a marker file a folder is told by.
const markerSize = 512

// Scan walks the root and returns what it holds, reading only files that
// are new or changed since last: a file whose size and modification time,
// as the file itself says them now, are what last saw, and older than a
// moment before last began, keeps last's hash. Nothing is followed that is
// not a folder: a link or a junction is said, never entered. A root that
// the rules leave out, or that cannot be listed, is an error, never a scan
// of nothing. last may be the zero Scan.
func (s Scanner) Scan(ctx context.Context, last Scan) (Scan, error) {
	if !filepath.IsAbs(s.Root) {
		return Scan{}, fmt.Errorf("workspace: the root must be an absolute path, got %q", s.Root)
	}
	if s.MaxSize <= 0 {
		return Scan{}, errors.New("workspace: no largest file size to keep")
	}
	// The root and every folder above it, each scan: a folder above it may
	// have become a repository since the last (design, step 8, revision 3).
	if !s.Own {
		if err := CheckRoot(s.Root); err != nil {
			return Scan{}, err
		}
	}
	known := make(map[string]File, len(last.Files))
	for _, f := range last.Files {
		known[f.Path] = f
	}
	began := time.Now()
	w := walk{s: s, ctx: ctx, known: known, trustBefore: last.Started.Add(-racy).UnixNano(), until: s.Until}
	if err := w.folder(""); err != nil {
		return Scan{}, err
	}
	if err := w.readPending(); err != nil {
		return Scan{}, err
	}
	w.confirmGone(last)
	ended := time.Now()
	w.out.Started = startedFor(began.Round(0), ended.Round(0), ended.Sub(began))
	slices.SortFunc(w.out.Files, func(a, b File) int { return strings.Compare(a.Path, b.Path) })
	byPath := func(a, b Note) int { return strings.Compare(a.Path, b.Path) }
	slices.SortFunc(w.out.Held, byPath)
	slices.SortFunc(w.out.Problems, byPath)
	slices.Sort(w.out.Read)
	slices.Sort(w.out.Unknown)
	slices.Sort(w.out.Gone)
	return w.out, nil
}

// startedFor is when a scan began as the next scan must take it: the wall
// clock's time at its start, set back by as much as the clock was set back
// while it ran. A file written after the clock went back carries a time
// before the start the wall clock said; found by the independent review, the
// next scan would have trusted it. The monotonic clock tells the step.
func startedFor(began, ended time.Time, elapsed time.Duration) time.Time {
	if back := elapsed - ended.Sub(began); back > time.Second {
		return began.Add(-back)
	}
	return began
}

type walk struct {
	s           Scanner
	until       time.Time
	ctx         context.Context
	known       map[string]File
	trustBefore int64
	out         Scan
	pending     []pending
	// listing, when set, runs between a folder's first look and its
	// listing: a test's way to swap it meanwhile.
	listing func(dir string)
}

func (w *walk) disk(path string) string {
	return filepath.Join(w.s.Root, filepath.FromSlash(path))
}

func (w *walk) problem(path, problem string) {
	w.out.Problems = append(w.out.Problems, Note{Path: path, Problem: problem})
}

func (w *walk) unknown(path, problem string) {
	w.problem(path, problem)
	w.out.Unknown = append(w.out.Unknown, path)
}

// unknownFolder says a folder whose state cannot be told: nothing below it
// is taken for deleted.
func (w *walk) unknownFolder(dir, problem string) {
	w.problem(dir, problem)
	w.out.Unknown = append(w.out.Unknown, dir+"/")
}

// readHead reads the start of a file, once, sharing delete.
func readHead(path string, n int64) ([]byte, error) {
	f, err := atomicfile.OpenNow(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return io.ReadAll(io.LimitReader(f, n))
}

// late tells whether the scan is past its Until, and notes it cut.
func (w *walk) late() bool {
	stopped := w.s.Stop != nil && w.s.Stop()
	if !stopped && (w.until.IsZero() || time.Now().Before(w.until)) {
		return false
	}
	w.out.Cut = true
	return true
}

func (w *walk) folder(dir string) error {
	if err := w.ctx.Err(); err != nil {
		return err
	}
	if dir != "" && w.late() {
		w.out.Unknown = append(w.out.Unknown, dir+"/")
		return nil
	}
	full := w.disk(dir)
	var before fs.FileInfo
	if dir != "" {
		// Found by the independent review: a folder swapped for a junction
		// after its parent was listed was entered. It must be the same
		// plain folder before and after it is listed.
		var err error
		if before, err = os.Lstat(full); err != nil || !before.Mode().IsDir() {
			w.unknownFolder(dir, "is no longer a plain folder")
			return nil //nolint:nilerr // a folder that is no longer one is unknown: the scan goes on
		}
		// On Windows os.Lstat leaves a file's identity to be read by its
		// path when first compared: before and after were then both read
		// after the listing, and always agreed (found by the second review
		// of the writer). It is read now.
		os.SameFile(before, before)
	}
	if w.listing != nil {
		w.listing(dir)
	}
	des, err := os.ReadDir(full)
	if err != nil {
		if dir == "" {
			return fmt.Errorf("workspace: the root %s cannot be listed: %w", w.s.Root, err)
		}
		w.unknownFolder(dir, "could not be listed: "+err.Error())
		return nil
	}
	if dir != "" {
		if after, err := os.Lstat(full); err != nil || !after.Mode().IsDir() || !os.SameFile(before, after) {
			w.unknownFolder(dir, "changed while it was listed")
			return nil //nolint:nilerr // a folder that changed while listed is unknown: the scan goes on
		}
	}
	entries := make([]Entry, 0, len(des))
	for _, d := range des {
		entries = append(entries, Entry{Name: d.Name(), Dir: d.IsDir()})
	}
	var unread error
	read := func(name string) ([]byte, error) {
		data, err := readHead(filepath.Join(full, name), markerSize)
		if err != nil && unread == nil { // even gone since listed: the next scan judges it again
			unread = fmt.Errorf("its %s could not be read: %w", name, err)
		}
		return data, err
	}
	why := Kept
	if dir != "" || !w.s.Own {
		why = w.s.Rules.Folder(dir, entries, read)
	}
	switch {
	case dir == "" && why != Kept:
		return fmt.Errorf("workspace: the root %s is %v: nothing below it would be synchronized", w.s.Root, why)
	case dir == "" && unread != nil:
		return fmt.Errorf("workspace: the root %s: %w", w.s.Root, unread)
	case why != Kept:
		w.out.Held = append(w.out.Held, Note{Path: dir, Why: why})
		return nil
	case unread != nil:
		// A marker that cannot be read says nothing of its folder: found by
		// the independent review, the folder flipped from left out to kept
		// and back, and what it held was published, then taken for gone.
		w.unknownFolder(dir, unread.Error())
		return nil //nolint:nilerr // unread is said as unknown: the scan goes on
	}
	// Names that are one file to Windows or macOS, by case or Unicode form,
	// are all unknown: none is kept over the others (found by the
	// independent review, a new name in NFD pushed out a kept one in NFC).
	groups := map[string][]fs.DirEntry{}
	for _, d := range des {
		groups[Fold(d.Name())] = append(groups[Fold(d.Name())], d)
	}
	for _, d := range des {
		path := d.Name()
		if dir != "" {
			path = dir + "/" + d.Name()
		}
		if group := groups[Fold(d.Name())]; len(group) > 1 {
			var names []string
			for _, g := range group {
				names = append(names, g.Name())
			}
			problem := fmt.Sprintf("is one of %q, one file to Windows or macOS by case or Unicode form", names)
			if d.IsDir() {
				w.unknownFolder(path, problem)
			} else {
				w.unknown(path, problem)
			}
			continue
		}
		bad := CheckPath(path)
		switch t := d.Type(); {
		case t&(fs.ModeSymlink|fs.ModeIrregular) != 0:
			// Go reports a symbolic link as ModeSymlink and a junction as
			// ModeIrregular (checked, Go 1.26 on Windows 11): neither is
			// followed.
			// Neither it nor anything below it is taken for deleted: found
			// by the independent review of the workspace cycle, a folder
			// moved to another drive and linked back had the files its link
			// lacks published as deleted, told gone through the link.
			w.unknownFolder(path, "is a link or a junction, which is never followed")
			w.out.Unknown = append(w.out.Unknown, path)
		case bad != nil:
			w.problem(path, bad.Error())
		case t.IsDir():
			if err := w.folder(path); err != nil {
				return err
			}
		case t.IsRegular():
			w.file(path, d)
		default:
			w.problem(path, "is neither a file nor a folder")
		}
	}
	return nil
}

func (w *walk) file(path string, d fs.DirEntry) {
	if why := w.s.Rules.File(path); why != Kept {
		w.out.Held = append(w.out.Held, Note{Path: path, Why: why})
		return
	}
	// The listing says what a file was; a scan trusts it, unless deep, for a
	// file it would not read: what NTFS lists of a file another program has
	// open for writing, or of a file changed through another hard link, is
	// what it was (found by the independent review). Such a file keeps its
	// last hash, never a hash of what was not read: a writer's file is read
	// once closed, when its listing catches up; a hard link's, by a deep scan.
	// Asking each file costs: 100 to 700 µs a file on the laptop (Defender),
	// 10 to 50 s for C:\src every cycle against 4.5 s trusting the listing.
	if !w.s.Deep {
		if listed, err := d.Info(); err == nil && listed.Mode().IsRegular() && listed.Size() <= w.s.MaxSize {
			k, ok := w.known[path]
			if ok && k.Hash != "" && k.Size == listed.Size() && k.ModTime == listed.ModTime().UnixNano() && k.ModTime < w.trustBefore {
				w.out.Files = append(w.out.Files, k)
				return
			}
		}
	}
	// What is read, the file's own size and time say: not its folder's.
	info, err := os.Lstat(w.disk(path))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return // gone since listed: confirmGone tells
	case err != nil:
		w.unknown(path, "could not be read: "+err.Error())
		return
	case !info.Mode().IsRegular():
		w.unknown(path, "changed while it was listed: the next scan looks again")
		return
	case info.Size() > w.s.MaxSize:
		// Held, as the rules hold: found by the independent review of step
		// 9's design, a file grown past the size was unknown for ever.
		w.out.Held = append(w.out.Held, Note{Path: path, Why: TooLarge})
		return
	}
	f := File{Path: path, Size: info.Size(), ModTime: info.ModTime().UnixNano()}
	// A file known with no hash is read: found by the independent review of
	// the writer's times, an entry it returned with none was trusted by its
	// size and time.
	if k, ok := w.known[path]; ok && k.Hash != "" && k.Size == f.Size && k.ModTime == f.ModTime && f.ModTime < w.trustBefore {
		// Found by the review of the writer: the zone was dropped here.
		f.Hash, f.Zone = k.Hash, k.Zone
		w.out.Files = append(w.out.Files, f)
		return
	}
	w.pending = append(w.pending, pending{f, info})
}

// pending is a file the walk found new or changed, to be read.
type pending struct {
	f    File
	info fs.FileInfo
}

// errLate is a file not read before the scan's Until.
var errLate = errors.New("not read before the scan's time ran out")

// readers is how many files a scan reads at once. Opening a file costs more
// than reading it on Windows, where Defender looks at each opened: a first
// scan of the laptop's C:\src, reading 70,676 files one after another, took
// 17 minutes, about 11 MB/s. A first scan of 6.1 GB in 47,000 files, the
// system's cache warm, took 109 s one at a time and 42 s eight at once.
const readers = 8

// readPending reads the files the walk found new or changed, several at
// once, and takes in what each held.
func (w *walk) readPending() error {
	type result struct {
		read
		err error
	}
	results := make([]result, len(w.pending))
	slots := make(chan struct{}, readers)
	var wg sync.WaitGroup
	for i, p := range w.pending {
		if err := w.ctx.Err(); err != nil {
			wg.Wait()
			return err
		}
		if w.late() {
			results[i] = result{err: errLate}
			continue
		}
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			r, err := w.hash(p.f.Path, p.info)
			results[i] = result{r, err}
		})
	}
	wg.Wait()
	for i, p := range w.pending {
		r := results[i]
		switch {
		case errors.Is(r.err, errLate):
			w.out.Unknown = append(w.out.Unknown, p.f.Path)
		case r.err != nil:
			w.unknown(p.f.Path, r.err.Error())
		case r.secret && !IsIgnoreFile(p.f.Path):
			// The ignore file is never held for what it holds: found by the
			// independent review of step 9's design, an example key in one
			// of its comments held it, and the rules stopped travelling.
			w.out.Held = append(w.out.Held, Note{Path: p.f.Path, Why: Secret})
		default:
			p.f.Hash, p.f.Zone = r.hash, r.zone
			w.out.Files = append(w.out.Files, p.f)
			w.out.Read = append(w.out.Read, p.f.Path)
		}
	}
	return nil
}

// read is what reading a file tells: its SHA-256, whether its start shows a
// credential, and its zone.
type read struct {
	hash   string
	secret bool
	zone   int
}

// hash reads the file at path, which was as before says. A file that is not
// what before says when read, or after, is changing: an error, and the next
// scan reads it again.
func (w *walk) hash(path string, before fs.FileInfo) (read, error) {
	full := w.disk(path)
	f, err := atomicfile.OpenNow(full)
	if err != nil {
		return read{}, fmt.Errorf("could not be read: %w", err)
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	head := make([]byte, sniffSize)
	n, err := io.ReadFull(f, head)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return read{}, fmt.Errorf("could not be read: %w", err)
	}
	head = head[:n]
	h.Write(head)
	copied, err := io.Copy(h, f)
	if err != nil {
		return read{}, fmt.Errorf("could not be read: %w", err)
	}
	zone, err := zoneOf(f)
	if err != nil {
		return read{}, err
	}
	after, err := os.Lstat(full)
	switch {
	case err != nil:
		return read{}, fmt.Errorf("could not be read: %w", err)
	case int64(n)+copied != before.Size() || after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()):
		return read{}, errors.New("changed while it was read: the next scan reads it again")
	}
	return read{hex.EncodeToString(h.Sum(nil)), w.s.Rules.sniff(head), zone}, nil
}

// confirmGone tells, of every file last kept that this scan did not account
// for, whether it is gone: only a file the scan sees is not there is Gone;
// one still there, as one grown too large or now a link, is Unknown.
//
// What the scan accounted for is told by its fold: found by the
// independent review of the workspace cycle, a file renamed by its case
// alone, as Explorer does, left its old name Unknown for good where case is
// folded (the old name's Lstat found the file) and Gone where it is not (a
// deletion published of a file on disk).
func (w *walk) confirmGone(last Scan) {
	accounted := make(map[string]bool, len(w.out.Files)+len(w.out.Held)+len(w.out.Unknown))
	for _, f := range w.out.Files {
		accounted[Fold(f.Path)] = true
	}
	folders := map[string]bool{} // held or unknown: what is below them is accounted for
	for _, n := range w.out.Held {
		accounted[Fold(n.Path)] = true
		folders[Fold(n.Path)] = true
	}
	for _, u := range w.out.Unknown {
		if dir, ok := strings.CutSuffix(u, "/"); ok {
			folders[Fold(dir)] = true
			continue
		}
		accounted[Fold(u)] = true
	}
	below := func(p string) bool {
		for i := strings.LastIndexByte(p, '/'); i > 0; i = strings.LastIndexByte(p[:i], '/') {
			if folders[p[:i]] {
				return true
			}
		}
		return false
	}
	for _, f := range last.Files {
		if folded := Fold(f.Path); accounted[folded] || below(folded) {
			continue
		}
		_, err := os.Lstat(w.disk(f.Path))
		switch {
		case errors.Is(err, fs.ErrNotExist):
			w.out.Gone = append(w.out.Gone, f.Path)
		case err != nil:
			w.unknown(f.Path, "could not be told gone: "+err.Error())
		default:
			w.out.Unknown = append(w.out.Unknown, f.Path) // still there, not taken: said above why
		}
	}
}
