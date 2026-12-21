package talk

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
)

// Piece is a piece found in the root.
type Piece struct {
	Header
	// Path is the piece file's path below the root, with slashes.
	Path string `json:"path"`
	// Seen is when this machine first found it in its root, in seconds since
	// 1970 by its own clock; zero is not known (found before it was kept).
	// The time of the file itself is the time of the machine that cut it:
	// the group gives a file the time it had there.
	Seen int64 `json:"seen,omitempty"`
}

// Index is every piece of the root, by file, as the headers say: the bytes are
// read only when they are wanted.
type Index struct {
	// Pieces are by the file they are of.
	Pieces map[string][]Piece
	// Problems are piece files that do not read, or that are not where their
	// header says.
	Problems []string
}

// indexCache is what is remembered of the headers read, by the piece file's
// path, size and time: a piece never changes, so a header read once is read.
type indexCache struct {
	Files map[string]cachedHeader `json:"files"`
}

type cachedHeader struct {
	Size   int64  `json:"size"`
	Mtime  int64  `json:"mtime"`
	Header Header `json:"header"`
	// Seen is when the header was first read here (Piece.Seen).
	Seen int64 `json:"seen,omitempty"`
}

// LoadIndex reads every piece file of root, with the headers remembered at
// cache, and remembers the new ones there.
func LoadIndex(root, cache string) (Index, error) {
	ix := Index{Pieces: map[string][]Piece{}}
	var c indexCache
	if b, err := os.ReadFile(cache); err == nil {
		_ = json.Unmarshal(b, &c)
	}
	// A piece first read where no headers were kept came at a time nobody
	// knows: a machine that lost what it kept must not take every piece for
	// one that came now.
	now := time.Now().Unix()
	if c.Files == nil {
		c.Files = map[string]cachedHeader{}
		now = 0
	}
	seen := map[string]bool{}
	changed := false
	// Each piece is opened below the root itself, never through a link that
	// a folder of it became since it was listed.
	dir, err := os.OpenRoot(root)
	if errors.Is(err, fs.ErrNotExist) {
		return ix, nil
	}
	if err != nil {
		return ix, err
	}
	defer func() { _ = dir.Close() }()
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == root {
				return err
			}
			ix.Problems = append(ix.Problems, fmt.Sprintf("%s: %v", p, err))
			return nil
		}
		if d.IsDir() || !strings.HasSuffix(d.Name(), Extension) || !d.Type().IsRegular() {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		info, err := d.Info()
		if err != nil {
			ix.Problems = append(ix.Problems, fmt.Sprintf("%s: %v", rel, err))
			return nil //nolint:nilerr // one piece that cannot be looked at is said, and the rest are read
		}
		seen[rel] = true
		got, ok := c.Files[rel]
		if !ok || got.Size != info.Size() || got.Mtime != info.ModTime().UnixNano() {
			f, err := dir.Open(filepath.FromSlash(rel))
			if err != nil {
				ix.Problems = append(ix.Problems, fmt.Sprintf("%s: %v", rel, err))
				return nil
			}
			h, err := ReadHeader(f)
			_ = f.Close()
			if err != nil {
				ix.Problems = append(ix.Problems, fmt.Sprintf("%s: %v", rel, err))
				return nil
			}
			seen := now
			if ok {
				seen = got.Seen // read again, it was here before
			}
			got = cachedHeader{Size: info.Size(), Mtime: info.ModTime().UnixNano(), Header: h, Seen: seen}
			c.Files[rel] = got
			changed = true
		}
		if got.Header.Name() != rel {
			ix.Problems = append(ix.Problems, fmt.Sprintf("%s: its header says it is %s", rel, got.Header.Name()))
			return nil
		}
		ix.Pieces[got.Header.File] = append(ix.Pieces[got.Header.File], Piece{Header: got.Header, Path: rel, Seen: got.Seen})
		return nil
	})
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return ix, err
	}
	for rel := range c.Files {
		if !seen[rel] {
			delete(c.Files, rel)
			changed = true
		}
	}
	if changed {
		if b, err := json.Marshal(c); err == nil {
			_ = os.MkdirAll(filepath.Dir(cache), 0o700)
			_ = atomicfile.Replace(cache, b)
		}
	}
	for f := range ix.Pieces {
		sort.Slice(ix.Pieces[f], func(i, j int) bool { return ix.Pieces[f][i].Path < ix.Pieces[f][j].Path })
	}
	return ix, nil
}

// Chain is the pieces of one content of a file, from its first byte.
type Chain []Piece

// End is the chain's last piece.
func (c Chain) End() Piece { return c[len(c)-1] }

// Size is the content's size.
func (c Chain) Size() int64 { e := c.End(); return e.Offset + e.Size }

// Tree is every content the pieces of one file make.
type Tree struct {
	// File and Kind are the file's.
	File, Kind string
	// bySum are the pieces that end each content: two machines that cut the
	// same bytes, or one that cut the same content twice from other points,
	// made the same content, and every way to it is kept.
	bySum map[string][]Piece
	// children are the contents that follow each, by its digest; the first
	// pieces follow "".
	children map[string]map[string]bool
	// best is, of each content that can be made whole from the first byte,
	// the piece that ends it on the way chosen: the same on every machine.
	best map[string]Piece
}

// TreeOf makes the tree of one file's pieces.
func TreeOf(file string, pieces []Piece) Tree {
	t := Tree{File: file, bySum: map[string][]Piece{}, children: map[string]map[string]bool{}, best: map[string]Piece{}}
	sorted := slices.Clone(pieces)
	// By where they end, so that what a piece follows is judged before it;
	// then by machine and name, so that every machine chooses alike.
	slices.SortFunc(sorted, func(a, b Piece) int {
		if c := cmp.Compare(a.Offset+a.Size, b.Offset+b.Size); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Machine, b.Machine); c != 0 {
			return c
		}
		return cmp.Compare(a.Path, b.Path)
	})
	for _, p := range sorted {
		if t.Kind == "" {
			t.Kind = p.Kind
		}
		t.bySum[p.Sum] = append(t.bySum[p.Sum], p)
		if t.children[p.After] == nil {
			t.children[p.After] = map[string]bool{}
		}
		if p.After != p.Sum {
			t.children[p.After][p.Sum] = true
		}
		if _, done := t.best[p.Sum]; done {
			continue
		}
		if p.After == "" {
			t.best[p.Sum] = p
		} else if prev, ok := t.best[p.After]; ok && prev.Offset+prev.Size == p.Offset {
			t.best[p.Sum] = p
		}
	}
	return t
}

// Heads are the contents nothing follows, each as its chain from the first
// byte when all of it is here; incomplete counts those that cannot be made
// whole here yet.
func (t Tree) Heads() (heads []Chain, incomplete int) {
	for sum := range t.bySum {
		if len(t.children[sum]) > 0 {
			continue
		}
		if c := t.Chain(sum); c != nil {
			heads = append(heads, c)
		} else {
			incomplete++
		}
	}
	sort.Slice(heads, func(i, j int) bool { return heads[i].End().Sum < heads[j].End().Sum })
	return heads, incomplete
}

// Chain is the content sum from its first byte, on the way chosen, or nil
// when a piece of every way is missing here.
func (t Tree) Chain(sum string) Chain {
	p, ok := t.best[sum]
	if !ok {
		return nil
	}
	var c Chain
	for {
		c = append(c, p)
		if p.After == "" {
			break
		}
		p = t.best[p.After]
	}
	slices.Reverse(c)
	return c
}

// Latest is the latest time of the pieces that end content sum: of a whole
// file, when it was last made that.
func (t Tree) Latest(sum string) int64 {
	var m int64
	for _, p := range t.bySum[sum] {
		m = max(m, p.Mtime)
	}
	return m
}

// Has tells whether sum is a content of the tree.
func (t Tree) Has(sum string) bool { _, ok := t.bySum[sum]; return ok }

// Leads tells whether the content from is where content to begins: a way of
// pieces goes from one to the other. Contents cut at other points may hold one
// another with no way between them; Leads says no to those.
func (t Tree) Leads(from, to string) bool {
	seen := map[string]bool{}
	next := []string{to}
	for len(next) > 0 {
		sum := next[len(next)-1]
		next = next[:len(next)-1]
		if sum == from {
			return true
		}
		if seen[sum] {
			continue
		}
		seen[sum] = true
		for _, p := range t.bySum[sum] {
			next = append(next, p.After)
		}
	}
	return false
}
