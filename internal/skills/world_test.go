package skills

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/reconcile"
	"github.com/Danielrp551/ruki-station/internal/workspace"
)

// world is a group of machines with a fake of the engine: what is said of each
// path by every one, as the real one says it of a file that it merges whole.
// (The real one is in station's tests.)
type world struct {
	t *testing.T
	// heads are the last version of each path, nil for a deletion; before, the
	// last with a content.
	heads, before map[string][]byte
	// nodes are the versions of heads, each with those that it came from.
	nodes map[string]*node
	// ever are the hashes of all that a version ever held.
	ever  map[string]bool
	clock time.Time
	// lists are those of the zips that a version ever held, by their hashes.
	lists map[string]List
}

// read notes the lists of the zips in the root.
func (b *box) read() {
	b.t.Helper()
	for p := range treeOf(b.t, b.root) {
		if !strings.HasSuffix(p, zipExt) {
			continue
		}
		data, err := os.ReadFile(filepath.Join(b.root, filepath.FromSlash(p)))
		if err != nil {
			b.t.Fatal(err)
		}
		h := hashBytes(data)
		if b.lists[h] != nil {
			continue
		}
		if z, err := OpenZip(filepath.Join(b.root, filepath.FromSlash(p))); err == nil {
			b.lists[h] = z.List
			_ = z.Close()
		}
	}
}

// node is a version of a path, by the hash of what it holds, "" for a deletion.
type node struct {
	hash string
	from []*node
}

// above are n and all that it came from.
func (n *node) above() map[*node]bool {
	out := map[*node]bool{n: true}
	for _, f := range n.from {
		maps.Copy(out, f.above())
	}
	return out
}

// asBefore tells whether n holds what it and o come from held, at their nearest.
func (n *node) asBefore(o *node) bool {
	common := o.above()
	maps.DeleteFunc(common, func(c *node, _ bool) bool { return !n.above()[c] })
	for c := range common {
		nearest := true
		for d := range common {
			nearest = nearest && (d == c || !d.above()[c])
		}
		if nearest && c.hash == n.hash {
			return true
		}
	}
	return false
}

// overruled is what the engine says of it (reconcile.Stand).
func (n *node) overruled(hash string) bool {
	if n == nil || n.hash == hash {
		return false
	}
	for _, f := range n.from {
		lost := f.hash == hash && len(n.from) > 1
		for _, o := range n.from {
			lost = lost && (o == f || !f.asBefore(o))
		}
		if lost || f.overruled(hash) {
			return true
		}
	}
	return false
}

func newWorld(t *testing.T) *world {
	return &world{nodes: map[string]*node{}, t: t, heads: map[string][]byte{}, before: map[string][]byte{}, ever: map[string]bool{}, lists: map[string]List{}, clock: time.Now().Add(time.Hour)}
}

// box is one machine.
type box struct {
	*world
	name                 string
	folder, root, memory string
	// taken are the versions that this machine has, nil for a deletion.
	taken map[string][]byte
	at    map[string]*node
	// turn, when set, changes each turn before it is run.
	turn func(*Turn)
}

func (w *world) box(name string) *box {
	w.t.Helper()
	dir := w.t.TempDir()
	b := &box{world: w, name: name, folder: filepath.Join(dir, "skills"), root: filepath.Join(dir, "root"), memory: filepath.Join(dir, "skills.json"), taken: map[string][]byte{}, at: map[string]*node{}}
	for _, d := range []string{b.folder, b.root} {
		if err := os.Mkdir(d, 0o755); err != nil {
			w.t.Fatal(err)
		}
	}
	return b
}

func hashBytes(b []byte) string { sum := sha256.Sum256(b); return hex.EncodeToString(sum[:]) }

func (b *box) Stands(disk map[string]string, known map[string]reconcile.Known) (map[string]reconcile.Stand, error) {
	out := map[string]reconcile.Stand{}
	for p, v := range b.taken {
		if v == nil {
			out[p] = reconcile.Stand{Taken: reconcile.TakenGone, Settled: disk[p] == ""}
		} else {
			out[p] = reconcile.Stand{Taken: reconcile.TakenFile, Settled: disk[p] == hashBytes(v), Overruled: known[p].Alike != "" && b.at[p].overruled(known[p].Alike), Deleting: slices.Contains(known[p].Deleting, hashBytes(v))}
		}
	}
	for p := range disk {
		if _, ok := b.taken[p]; !ok {
			out[p] = reconcile.Stand{}
		}
	}
	return out, nil
}

func (b *box) PutBack(_ context.Context, p string) error {
	v := b.taken[p]
	if v == nil {
		if v = b.before[p]; v == nil {
			return errors.New("the group has none")
		}
	}
	return b.put(p, v)
}

func (b *box) put(p string, v []byte) error {
	full := filepath.Join(b.root, filepath.FromSlash(p))
	if v == nil {
		if err := os.Remove(full); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return err
	}
	return os.WriteFile(full, v, 0o600)
}

// cycle is one of the engine's: what changed in the root is published, what
// changed elsewhere comes, and of two contents made apart one is kept and the
// other put beside it.
func (b *box) cycle() {
	b.t.Helper()
	deletes, puts := Deletes(b.memory), Puts(b.root)
	disk := map[string][]byte{}
	for p, s := range treeOf(b.t, b.root) {
		if !strings.HasSuffix(p, "/") && !strings.Contains(p, ".tmp-") {
			disk[p] = []byte(s)
		}
	}
	paths := map[string]bool{}
	for _, m := range []map[string][]byte{disk, b.taken, b.heads} {
		for p := range m {
			paths[p] = true
		}
	}
	for _, p := range slices.Sorted(maps.Keys(paths)) {
		was, had := b.taken[p]
		now, there := disk[p]
		head, known := b.heads[p]
		crossed := known && (!had || !bytes.Equal(was, head) || (was == nil) != (head == nil))
		keep := func(v []byte) {
			from := []*node{}
			if b.at[p] != nil {
				from = append(from, b.at[p])
			}
			if crossed {
				from = append(from, b.nodes[p])
			}
			b.publish(p, v, from...)
			b.taken[p], b.at[p] = v, b.nodes[p]
		}
		take := func() {
			if err := b.put(p, head); err != nil {
				b.t.Fatal(err)
			}
			b.taken[p], b.at[p] = head, b.nodes[p]
		}
		holds := func(sum [sha256.Size]byte) bool { return hex.EncodeToString(sum[:]) == hashBytes(was) }
		switch {
		case there && (was == nil || !bytes.Equal(now, was)) && !puts(p):
		case there && (was == nil || !bytes.Equal(now, was)): // made or changed here
			switch {
			case !crossed || head == nil:
				keep(now)
			case bytes.Equal(now, head):
				b.taken[p], b.at[p] = head, b.nodes[p]
			default:
				win, lose := now, head
				if hashBytes(now) < hashBytes(head) {
					win, lose = head, now
				}
				c := workspace.CopyName(p, hashBytes(lose))
				b.publish(c, lose)
				b.taken[c], b.at[c] = lose, b.nodes[c]
				if err := b.put(c, lose); err != nil {
					b.t.Fatal(err)
				}
				mine := &node{hash: hashBytes(now)}
				if b.at[p] != nil {
					mine.from = []*node{b.at[p]}
				}
				head = win
				b.publish(p, win, mine, b.nodes[p])
				take()
			}
		case !there && was != nil: // gone here
			switch {
			case crossed && head == nil:
				b.taken[p], b.at[p] = nil, b.nodes[p]
			case !deletes(p, holds):
			case crossed:
				take()
			default:
				keep(nil)
			}
		case crossed:
			take()
		}
	}
}

func (w *world) publish(p string, v []byte, from ...*node) {
	n := &node{from: from}
	if v != nil {
		n.hash = hashBytes(v)
	}
	w.heads[p], w.nodes[p] = v, n
	if v != nil {
		w.before[p] = v
		w.ever[hashBytes(v)] = true
	}
}

func (b *box) newTurn() *Turn {
	t := &Turn{Folder: b.folder, Root: b.root, Memory: b.memory, Group: b, Reader: Reader{Git: realGit, Empty: filepath.Join(b.root, "..", "empty.git"), Now: func() time.Time { return b.clock }}, Kept: filepath.Join(b.root, "..", "kept")}
	if b.turn != nil {
		b.turn(t)
	}
	return t
}

// both halves of a turn, with the cycle between them, some minutes later than
// the one before.
func (b *box) run() (out, in Report) {
	b.t.Helper()
	b.clock = b.clock.Add(5 * time.Minute)
	ctx := context.Background()
	out, err := b.newTurn().Out(ctx)
	if err != nil {
		b.t.Fatalf("%s, out: %v", b.name, err)
	}
	b.cycle()
	in, err = b.newTurn().In(ctx)
	if err != nil {
		b.t.Fatalf("%s, in: %v", b.name, err)
	}
	return out, in
}

// all runs the turns of every machine a few times.
func settleAll(times int, bs ...*box) {
	for range times {
		for _, b := range bs {
			b.run()
		}
	}
}

func (b *box) has() tree { b.t.Helper(); return treeOf(b.t, b.folder) }

func (b *box) want(when string, want tree) {
	b.t.Helper()
	wantTree(b.t, b.name+", "+when, b.folder, want)
}

func (b *box) write(files tree) { b.t.Helper(); files.in(b.t, b.folder) }

func (b *box) delete(paths ...string) {
	b.t.Helper()
	for _, p := range paths {
		if err := os.RemoveAll(filepath.Join(b.folder, filepath.FromSlash(p))); err != nil {
			b.t.Fatal(err)
		}
	}
}
