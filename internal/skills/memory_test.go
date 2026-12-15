package skills

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
)

// held is an error that atomicfile takes for a file held by another program,
// nil where there is none such.
func held() error {
	for _, e := range []syscall.Errno{5, 32} { // access denied, a sharing violation
		if err := error(&os.LinkError{Op: "rename", Err: e}); atomicfile.InUse(err) {
			return err
		}
	}
	return nil
}

// What cannot be replaced, as another program has it, is put aside first; and
// when that does not help either, it is put back.
func TestAMemoryThatCannotBeReplaced(t *testing.T) {
	t.Parallel()
	inUse := held()
	if inUse == nil {
		t.Skip("no such refusal on this system")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "skills.json")
	want := func(when, text string, files int) {
		t.Helper()
		b, err := os.ReadFile(path)
		des, _ := os.ReadDir(dir)
		if err != nil || string(b) != text || len(des) != files {
			t.Errorf("%s: %q, %v, %d files", when, b, err, len(des))
		}
	}
	if err := place(path, []byte("1"), atomicfile.Replace); err != nil {
		t.Fatal(err)
	}
	want("the first", "1", 1)
	// Replaced only where there is none.
	onto := func(p string, data []byte) error {
		if _, err := os.Lstat(p); err == nil {
			return inUse
		}
		return atomicfile.Replace(p, data)
	}
	if err := os.WriteFile(path+aside+"x", []byte("from before"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := place(path, []byte("2"), onto); err != nil {
		t.Fatal(err)
	}
	want("put aside", "2", 1)
	if err := place(path, []byte("3"), func(string, []byte) error { return inUse }); !errors.Is(err, inUse) {
		t.Errorf("%v", err)
	}
	want("put back", "2", 1)
	if err := place(path, []byte("3"), func(string, []byte) error { return fs.ErrPermission }); err == nil || strings.Contains(err.Error(), "rename") {
		t.Errorf("another error: %v", err)
	}
	want("another error", "2", 1)
}

// What is remembered of another folder, or in another form, is begun again: it
// deletes nothing on either side, and is said once.
func TestAMemoryOfSomethingElse(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(*memory){
		"another folder": func(m *memory) { m.Folder += "-before" },
		"another form":   func(m *memory) { m.Format++ },
	} {
		laptop, pc := two(t)
		files := tree{"x/SKILL.md": "1", "y/SKILL.md": "y"}
		laptop.write(files)
		settleAll(1, laptop, pc)
		m, err := loadMemory(pc.memory, pc.folder)
		if err != nil || len(m.Skills) != 2 {
			t.Fatal(m, err)
		}
		change(m)
		if err := m.save(); err != nil {
			t.Fatal(err)
		}
		pc.delete("x")
		if out, _ := pc.run(); out.Again == "" || len(out.Dropped) != 0 {
			t.Errorf("%s: %+v", name, out)
		}
		if out, _ := pc.run(); out.Again != "" {
			t.Errorf("%s, again: %+v", name, out)
		}
		laptop.run()
		for _, b := range []*box{laptop, pc} {
			b.want(name, files)
		}
	}
}

// A group that knows nothing of this machine's zips, as another one joined since,
// takes no skill from here: they go to it.
func TestAnotherGroup(t *testing.T) {
	t.Parallel()
	laptop, pc := two(t)
	files := tree{"x/SKILL.md": "1", "y/SKILL.md": "y"}
	laptop.write(files)
	settleAll(1, laptop, pc)
	laptop.heads, laptop.before, laptop.nodes = map[string][]byte{}, map[string][]byte{}, map[string]*node{}
	for _, b := range []*box{laptop, pc} {
		b.taken, b.at = map[string][]byte{}, map[string]*node{}
		for p := range treeOf(t, b.root) {
			if err := os.Remove(filepath.Join(b.root, filepath.FromSlash(p))); err != nil {
				t.Fatal(err)
			}
		}
	}
	if out, in := pc.run(); len(out.Sent) != 2 || len(in.News) != 0 {
		t.Errorf("%+v, %+v", out, in)
	}
	laptop.run()
	for _, b := range []*box{laptop, pc} {
		b.want("after", files)
	}
}

// What is remembered is no more than it has to be: of a skill that is nowhere,
// nothing; and of news, the last.
func TestWhatIsForgotten(t *testing.T) {
	t.Parallel()
	laptop, pc := two(t)
	laptop.write(tree{"x/SKILL.md": "1", "y/SKILL.md": "y"})
	settleAll(1, laptop, pc)
	laptop.delete("x")
	settleAll(3, laptop, pc)
	for _, b := range []*box{laptop, pc} {
		m, err := loadMemory(b.memory, b.folder)
		if err != nil || len(m.Skills) != 1 || m.Skills["y"] == nil {
			t.Errorf("%s remembers %v, %v", b.name, m.Skills, err)
		}
	}
	m, err := loadMemory(pc.memory, pc.folder)
	if err != nil {
		t.Fatal(err)
	}
	for range maxNews + 50 {
		m.News = append(m.News, News{Name: "z"})
	}
	m.News = append(m.News, News{Name: "the last"})
	if err := m.save(); err != nil {
		t.Fatal(err)
	}
	pc.run()
	if m, err = loadMemory(pc.memory, pc.folder); err != nil || len(m.News) != maxNews || m.News[maxNews-1].Name != "the last" {
		t.Errorf("%d news, %v", len(m.News), err)
	}
}
