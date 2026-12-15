package skills

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/workspace"
)

const (
	// maxFiles and maxBytes bound what a zip may hold: it is another
	// machine's. The real skills have at most 1,270 files and 52 MB.
	maxFiles = 20000
	maxBytes = int64(512 << 20)
	// maxPath is the longest name an entry may give.
	maxPath = 4 << 10
)

// ErrPack reports a zip that is not what this program makes of a skill.
var ErrPack = errors.New("skills: not a skill's zip")

// ErrChanged reports a file that does not hold what its list says: it was
// changed since it was read.
var ErrChanged = errors.New("skills: a file changed while it was read")

// cloneMark is the comment of a zip of a skill that is a git clone somewhere:
// what its .gitignore names is made by whoever uses it, on every machine.
const cloneMark = "clone"

// Pack writes to w the zip of the files of l, each opened by open, and checks
// that each holds what l says; clone marks it as one of a git clone's. The same
// list gives the same bytes: no time is kept, which would make two machines'
// zips of one skill differ.
func Pack(w io.Writer, l List, clone bool, open func(File) (io.ReadCloser, error)) error {
	z := zip.NewWriter(w)
	if clone {
		if err := z.SetComment(cloneMark); err != nil {
			return fmt.Errorf("skills: %w", err)
		}
	}
	for _, f := range l {
		if err := packFile(z, f, open); err != nil {
			return inFile{f.Path, err}
		}
	}
	if err := z.Close(); err != nil {
		return fmt.Errorf("skills: %w", err)
	}
	return nil
}

func packFile(z *zip.Writer, f File, open func(File) (io.ReadCloser, error)) error {
	h := &zip.FileHeader{Name: f.Path, Method: zip.Deflate}
	if f.Zone != 0 {
		h.Comment = zoneMark + strconv.Itoa(f.Zone)
	}
	to, err := z.CreateHeader(h)
	if err != nil {
		return err
	}
	from, err := open(f)
	if err != nil {
		return err
	}
	defer func() { _ = from.Close() }()
	sum := sha256.New()
	if _, err := io.Copy(io.MultiWriter(to, sum), from); err != nil {
		return err
	}
	if sumOf(sum) != f.Hash {
		return ErrChanged
	}
	return nil
}

// zoneMark begins the comment of an entry that has a Mark of the Web.
const zoneMark = "zone="

func sumOf(h hash.Hash) string { return hex.EncodeToString(h.Sum(nil)) }

// Zip is a skill's zip, read whole and found to be one.
type Zip struct {
	// List are its files, with the hash of what each holds.
	List List
	// Clone tells that it was packed from a git clone, or from what came of one.
	Clone bool
	file  *os.File
	at    map[string]*zip.File
}

// OpenZip opens the zip at path and reads all of it once, as it is another
// machine's: every name is one that every machine can hold, none is twice,
// nor a folder of another, none is a folder or a link, and they are no more
// and no larger than a skill's may be. It has SKILL.md. What is not so is
// ErrPack. What of it may be written is the caller's to say (Travels).
func OpenZip(path string) (*Zip, error) { return openZip(path, maxFiles, maxBytes) }

func openZip(path string, files int, most int64) (_ *Zip, err error) {
	f, err := atomicfile.Open(path)
	if err != nil {
		return nil, fmt.Errorf("skills: %w", err)
	}
	defer func() {
		if err != nil {
			_ = f.Close()
		}
	}()
	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("skills: %w", err)
	}
	r, err := zip.NewReader(f, info.Size())
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrPack, err)
	}
	if len(r.File) > files {
		return nil, fmt.Errorf("%w: it has %d files, and %d at most are taken", ErrPack, len(r.File), files)
	}
	z := &Zip{Clone: r.Comment == cloneMark, file: f, at: make(map[string]*zip.File, len(r.File))}
	all, left := make([]File, 0, len(r.File)), most
	for _, e := range r.File {
		one, n, err := readEntry(e, left)
		if err != nil {
			return nil, err
		}
		left -= n
		all = append(all, one)
		z.at[one.Path] = e
	}
	if z.List, err = NewList(all); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrPack, err)
	}
	if err := noFileIsAFolder(z.List); err != nil {
		return nil, err
	}
	if !z.List.HasMain() {
		return nil, fmt.Errorf("%w: it has no %s", ErrPack, Main)
	}
	return z, nil
}

// readEntry reads an entry whole, at most left bytes of it, for its hash.
func readEntry(e *zip.File, left int64) (File, int64, error) {
	if len(e.Name) > maxPath {
		return File{}, 0, fmt.Errorf("%w: a name in it is %d bytes long", ErrPack, len(e.Name))
	}
	if err := workspace.CheckPath(e.Name); err != nil {
		return File{}, 0, fmt.Errorf("%w: %w", ErrPack, err)
	}
	if !e.Mode().IsRegular() {
		return File{}, 0, fmt.Errorf("%w: %q is no plain file", ErrPack, e.Name)
	}
	f := File{Path: e.Name}
	if mark, ok := strings.CutPrefix(e.Comment, zoneMark); ok {
		f.Zone = workspace.ZoneOf(mark)
	}
	from, err := e.Open()
	if err != nil {
		return File{}, 0, fmt.Errorf("%w: %q: %w", ErrPack, e.Name, err)
	}
	defer func() { _ = from.Close() }()
	sum := sha256.New()
	// What it says it holds is not to be trusted: read a byte past what may
	// be taken.
	n, err := io.Copy(sum, io.LimitReader(from, left+1))
	if err != nil {
		return File{}, 0, fmt.Errorf("%w: %q: %w", ErrPack, e.Name, err)
	}
	if n > left {
		return File{}, 0, fmt.Errorf("%w: it holds more than is taken", ErrPack)
	}
	f.Hash = sumOf(sum)
	return f, n, nil
}

// noFileIsAFolder finds a list where a file is at the path of a folder of
// another: one of the two could not be written.
func noFileIsAFolder(l List) error {
	files := l.byFold()
	for _, f := range l {
		for p := f.Path; ; {
			i := strings.LastIndexByte(p, '/')
			if i < 0 {
				break
			}
			p = p[:i]
			if _, ok := files[workspace.Fold(p)]; ok {
				return fmt.Errorf("%w: %q is a file and a folder", ErrPack, p)
			}
		}
	}
	return nil
}

// Open opens a file of the zip, as its list has it.
func (z *Zip) Open(f File) (io.ReadCloser, error) {
	e, ok := z.at[f.Path]
	if !ok {
		return nil, fmt.Errorf("skills: %q is not in the zip", f.Path)
	}
	return e.Open()
}

// Close closes the zip.
func (z *Zip) Close() error { return z.file.Close() }
