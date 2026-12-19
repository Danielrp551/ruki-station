package skills

import (
	"context"
	"crypto/sha1" //nolint:gosec // as git
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/github"
	"github.com/Danielrp551/ruki-station/internal/link"
)

// author is a GitHub of one repository, as the updater asks it: its versions
// by commit, each its files by path, and which one is its default branch's.
type author struct {
	t        *testing.T
	mu       sync.Mutex
	versions map[string]tree
	head     string
	moved    bool
	// truncated makes a whole tree come cut, as GitHub's of a large one.
	truncated bool
	// lies are what raw serves of some paths, whatever the tree says.
	lies  map[string]string
	left  int
	modes map[string]string
	// asked are the requests of the API answered, or cut; resetIn is how long
	// the hour of left goes on, as the API says it; down cuts every request.
	asked   int
	resetIn time.Duration
	down    bool
	// fetched are the files served; rawDown cuts each request of one, and slow
	// is the path, as the URL has it, that is never answered.
	fetched int
	rawDown bool
	slow    string
	// tooMany makes the API answer that it was asked too much, for ten minutes;
	// odd is the tree whose answer never reads.
	tooMany bool
	odd     string
	turns   int
}

const repo = "acme/skills"

// turn puts what the test wrote of a, or is to read, in order with the server's
// requests: one that was cut says nothing back to the test by itself. It goes
// before and after what asks.
func (a *author) turn() {
	a.mu.Lock()
	a.turns++
	a.mu.Unlock()
}

func newAuthor(t *testing.T) *author {
	return &author{t: t, versions: map[string]tree{}, left: 5000, modes: map[string]string{}}
}

// push makes files the default branch's, and returns its commit.
func (a *author) push(files tree) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	keys := slices.Sorted(maps.Keys(files))
	h := sha1.New() //nolint:gosec // as git
	for _, k := range keys {
		fmt.Fprintf(h, "%s\x00%s\x00", k, files[k])
	}
	c := hex.EncodeToString(h.Sum(nil))
	a.versions[c], a.head = maps.Clone(files), c
	return c
}

// hashOfFolder is the tree hash of dir in files, "" for none.
func hashOfFolder(files tree, dir string) string {
	h := sha1.New() //nolint:gosec // as git
	n := 0
	for _, k := range slices.Sorted(maps.Keys(files)) {
		if dir == "" || strings.HasPrefix(k, dir+"/") {
			fmt.Fprintf(h, "%s %s\n", strings.TrimPrefix(k, dir+"/"), blobOf([]byte(files[k])))
			n++
		}
	}
	if n == 0 {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))
}

// entries is what GitHub's tree says below dir.
func (a *author) entries(files tree, dir string) []github.Entry {
	var out []github.Entry
	folders := map[string]bool{}
	for _, k := range slices.Sorted(maps.Keys(files)) {
		rel, ok := strings.CutPrefix(k, dir+"/")
		if dir == "" {
			rel, ok = k, true
		}
		if !ok {
			continue
		}
		mode := a.modes[k]
		if mode == "" {
			mode = "100644"
		}
		out = append(out, github.Entry{Path: rel, Mode: mode, Type: "blob", SHA: blobOf([]byte(files[k])), Size: int64(len(files[k]))})
		for d := filepath.ToSlash(filepath.Dir(rel)); d != "."; d = filepath.ToSlash(filepath.Dir(d)) {
			if !folders[d] {
				folders[d] = true
				full := d
				if dir != "" {
					full = dir + "/" + d
				}
				out = append(out, github.Entry{Path: d, Mode: "040000", Type: "tree", SHA: hashOfFolder(files, full)})
			}
		}
	}
	return out
}

func (a *author) serve() *github.Client {
	mux := http.NewServeMux()
	mute := func(r *http.Request) bool {
		a.mu.Lock()
		slow := a.slow != "" && strings.Contains(r.URL.Path, a.slow)
		if slow {
			a.asked++
		}
		a.mu.Unlock()
		if slow {
			<-r.Context().Done()
		}
		return slow
	}
	answer := func(w http.ResponseWriter) bool {
		a.asked++
		if a.down {
			panic(http.ErrAbortHandler)
		}
		if a.tooMany {
			w.Header().Set("Retry-After", "600")
			w.WriteHeader(http.StatusTooManyRequests)
			return false
		}
		a.left--
		w.Header().Set("X-RateLimit-Remaining", fmt.Sprint(a.left))
		w.Header().Set("X-RateLimit-Reset", fmt.Sprint(time.Now().Add(a.resetIn).Unix()))
		if a.moved {
			w.Header().Set("Location", "/repositories/1")
			w.WriteHeader(http.StatusMovedPermanently)
			return false
		}
		return true
	}
	mux.HandleFunc("/repos/moved/one/", func(w http.ResponseWriter, _ *http.Request) {
		a.mu.Lock()
		defer a.mu.Unlock()
		if answer(w) {
			w.Header().Set("Location", "/repositories/7")
			w.WriteHeader(http.StatusMovedPermanently)
		}
	})
	mux.HandleFunc("/repos/"+repo+"/commits/HEAD", func(w http.ResponseWriter, _ *http.Request) {
		a.mu.Lock()
		defer a.mu.Unlock()
		if answer(w) {
			_, _ = w.Write([]byte(a.head))
		}
	})
	mux.HandleFunc("/repos/"+repo+"/git/trees/", func(w http.ResponseWriter, r *http.Request) {
		if mute(r) {
			return
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		if !answer(w) {
			return
		}
		at := strings.TrimPrefix(r.URL.Path, "/repos/"+repo+"/git/trees/")
		if a.odd != "" && at == a.odd {
			_, _ = w.Write([]byte("no tree"))
			return
		}
		commit, dir, _ := strings.Cut(at, ":")
		var t github.Tree
		if files, ok := a.versions[commit]; ok {
			t = github.Tree{SHA: hashOfFolder(files, dir), Entries: a.entries(files, dir), Truncated: a.truncated && dir == ""}
			if t.Truncated {
				t.Entries = nil
			}
		} else {
			for _, files := range a.versions { // a folder's hash
				for _, d := range append([]string{""}, folderNames(files)...) {
					if hashOfFolder(files, d) == commit && t.SHA == "" {
						t = github.Tree{SHA: commit, Entries: a.entries(files, d)}
					}
				}
			}
		}
		if t.SHA == "" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(t)
	})
	mux.HandleFunc("/raw/"+repo+"/", func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		defer a.mu.Unlock()
		a.fetched++
		if a.rawDown {
			panic(http.ErrAbortHandler)
		}
		commit, p, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/raw/"+repo+"/"), "/")
		files, ok := a.versions[commit]
		if !ok {
			http.NotFound(w, r)
			return
		}
		s, ok := files[p]
		if lie, lies := a.lies[p]; lies {
			s = lie
		}
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(s))
	})
	srv := httptest.NewServer(mux)
	// One that is cut on a connection used before is asked again by net/http.
	srv.Config.SetKeepAlivesEnabled(false)
	a.t.Cleanup(srv.Close)
	c := github.New()
	c.API, c.Raw = srv.URL, srv.URL+"/raw"
	return c
}

func folderNames(files tree) []string {
	set := map[string]bool{}
	for k := range files {
		for d := filepath.ToSlash(filepath.Dir(k)); d != "."; d = filepath.ToSlash(filepath.Dir(d)) {
			set[d] = true
		}
	}
	return slices.Sorted(maps.Keys(set))
}

// in is files below dir of the author's, for a skill's folder.
func below(files tree, dir string) tree {
	out := tree{}
	for k, v := range files {
		if rel, ok := strings.CutPrefix(k, dir+"/"); ok {
			out[rel] = v
		}
	}
	return out
}

// updater is one for b, whose records say that x comes from the author's
// skills/x at the version of v.
func (b *box) updater(a *author, gh *github.Client, versions map[string]Version) *Updater {
	return &Updater{GitHub: gh, Versions: versions, Trusted: []string{repo}, Brings: true, State: filepath.Join(b.root, "..", "updates", "state.json")}
}

func (b *box) update(u *Updater) UpdateReport {
	b.t.Helper()
	b.clock = b.clock.Add(time.Minute)
	r, err := u.Run(context.Background(), b.newTurn())
	if err != nil {
		b.t.Fatal(err)
	}
	return r
}

// A trusted author's version comes by itself two days after it was first seen,
// to both machines, and the record follows the zip.
func TestATrustedVersionComes(t *testing.T) {
	t.Parallel()
	a := newAuthor(t)
	v1 := tree{"skills/x/SKILL.md": "---\nname: x\n---\none", "skills/x/ref/a.md": "a", "README.md": "r"}
	a.push(v1)
	gh := a.serve()
	laptop, pc := two(t)
	mine := below(v1, "skills/x")
	mine["ref/a.md"] = "a" // as the CLI wrote it
	for p, s := range mine {
		laptop.write(tree{"x/" + p: strings.ReplaceAll(s, "\n", "\r\n")})
	}
	settleAll(1, laptop, pc)
	versions := map[string]Version{"x": {Source: repo, Path: "skills/x", Tree: hashOfFolder(v1, "skills/x")}}
	u := laptop.updater(a, gh, versions)
	if r := laptop.update(u); len(r.Changed) != 0 || r.Records["x"].Sum == "" || r.Failed != "" {
		t.Fatalf("judged: %+v", r)
	}
	maps.Copy(u.Versions, map[string]Version{"x": laptop.update(u).Records["x"]})
	v2 := maps.Clone(v1)
	v2["skills/x/SKILL.md"], v2["skills/x/ref/b.md"] = "---\nname: x\n---\ntwo", "b"
	delete(v2, "skills/x/ref/a.md")
	a.push(v2)
	laptop.clock = laptop.clock.Add(checkEvery) // the daily look is due
	if r := laptop.update(u); len(r.Brought) != 0 || r.Newer["x"].Waits == "" || r.Newer["x"].Come != 1 || r.Newer["x"].Change != 1 || r.Newer["x"].Gone != 1 {
		t.Fatalf("at once: %+v", r)
	}
	laptop.clock = laptop.clock.Add(trustAfter)
	r := laptop.update(u)
	if !slices.Equal(r.Brought, []string{"x"}) || r.Records["x"].Tree != hashOfFolder(v2, "skills/x") {
		t.Fatalf("two days later: %+v", r)
	}
	laptop.want("brought", tree{"x/SKILL.md": "---\nname: x\n---\ntwo", "x/ref/b.md": "b"})
	laptop.clock = laptop.clock.Add(5 * time.Minute) // its files are young
	out, _ := laptop.run()
	if out.Versions["x"].Tree != hashOfFolder(v2, "skills/x") || out.Versions["x"].Sum == "" || out.Sent["x"] != 2 {
		t.Errorf("sent: %+v", out)
	}
	pc.run()
	pc.want("the pc", tree{"x/SKILL.md": "---\nname: x\n---\ntwo", "x/ref/b.md": "b"})
}

// A skill changed here waits for a word, whoever its author is; and so does
// one that the update itself would find changed.
func TestAChangedSkillIsNotWrittenOver(t *testing.T) {
	t.Parallel()
	a := newAuthor(t)
	v1 := tree{"x/SKILL.md": "one", "x/a.md": "a"}
	a.push(v1)
	gh := a.serve()
	laptop, pc := two(t)
	laptop.write(v1) // the skill is the repository's x
	settleAll(1, laptop, pc)
	laptop.write(tree{"x/a.md": "mine"})
	settleAll(2, laptop, pc)
	u := laptop.updater(a, gh, map[string]Version{"x": {Source: repo, Path: "x", Tree: hashOfFolder(v1, "x")}})
	if r := laptop.update(u); !slices.Equal(r.Changed, []string{"x"}) || len(r.Records) != 0 {
		t.Errorf("%+v", r)
	}
	laptop.write(tree{"x/a.md": "a"})
	laptop.write(tree{"x/out.txt": "what its script made"}) // its own output
	settleAll(2, laptop, pc)
	if r := laptop.update(u); len(r.Changed) != 0 || r.Records["x"].Sum == "" {
		t.Errorf("as brought: %+v", r)
	}
}

// What would run with no question waits for the owner, trusted or not; and
// what is not trusted waits too, until it is asked for.
func TestWhatWaitsForAWord(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		change  tree
		trusted bool
		why     string
	}{
		"a script":       {tree{"x/run.py": "print(1)"}, true, "held"},
		"its hooks":      {tree{"x/SKILL.md": "---\nname: x\nhooks:\n  Stop: [a]\n---\ntwo"}, true, "held"},
		"not trusted":    {tree{"x/SKILL.md": "two"}, false, "word"},
		"another skill":  {tree{"x/SKILL.md": "---\nname: y\n---\ntwo"}, true, "another skill"},
		"with no SKILLM": {tree{"x/SKILL.md": ""}, true, "no SKILL.md"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a := newAuthor(t)
			v1 := tree{"x/SKILL.md": "one"}
			a.push(v1)
			gh := a.serve()
			laptop, pc := two(t)
			laptop.write(v1)
			settleAll(1, laptop, pc)
			u := laptop.updater(a, gh, map[string]Version{"x": {Source: repo, Path: "x", Tree: hashOfFolder(v1, "x")}})
			if !c.trusted {
				u.Trusted = nil
			}
			v2 := maps.Clone(v1)
			maps.Copy(v2, c.change)
			if v2["x/SKILL.md"] == "" {
				delete(v2, "x/SKILL.md")
				v2["x/other.md"] = "o"
			}
			a.push(v2)
			laptop.clock = laptop.clock.Add(checkEvery) // the daily look is due
			laptop.update(u)
			laptop.clock = laptop.clock.Add(trustAfter)
			r := laptop.update(u)
			if len(r.Brought) != 0 || !strings.Contains(r.Newer["x"].Waits, c.why) {
				t.Fatalf("%+v", r)
			}
			laptop.want("as it was", v1)
			never := c.why == "another skill" || c.why == "no SKILL.md"
			if r.Newer["x"].Never != never {
				t.Errorf("nothing brings it: %v, want %v", r.Newer["x"].Never, never)
			}
			u.Asked = []string{"X"}
			if never {
				if r := laptop.update(u); len(r.Brought) != 0 || !r.Newer["x"].Never || !strings.Contains(r.Newer["x"].Waits, c.why) {
					t.Errorf("asked: %+v", r)
				}
				laptop.want("asked", v1)
				return
			}
			if r := laptop.update(u); !slices.Equal(r.Brought, []string{"x"}) {
				t.Errorf("asked: %+v", r)
			}
			laptop.want("asked", v2)
		})
	}
}

// Cut in the middle, it goes on from what is there, and nothing of it is sent
// meanwhile; with the group's change meanwhile, the group's comes.
func TestAnUpdateThatWasCut(t *testing.T) {
	t.Parallel()
	for _, groupChanges := range []bool{false, true} {
		a := newAuthor(t)
		v1 := tree{"x/SKILL.md": "one", "x/a.md": "a", "x/b.md": "b"}
		a.push(v1)
		gh := a.serve()
		laptop, pc := two(t)
		laptop.write(v1)
		settleAll(1, laptop, pc)
		u := laptop.updater(a, gh, map[string]Version{"x": {Source: repo, Path: "x", Tree: hashOfFolder(v1, "x")}})
		u.Asked = []string{"x"}
		v2 := tree{"x/SKILL.md": "two", "x/a.md": "a2", "x/b.md": "b2"}
		a.push(v2)
		cutAt(laptop, 2, func(t *Turn) (Report, error) { _, err := u.Run(context.Background(), t); return Report{}, err })
		if h := laptop.has(); h["x/a.md"] != "a2" || h["x/SKILL.md"] != "one" {
			t.Fatalf("cut elsewhere: %v", h)
		}
		for range 2 {
			if out, _ := laptop.run(); len(out.Sent) != 0 || out.Waits["x"] != updatingNow {
				t.Errorf("sent half: %+v", out)
			}
		}
		if groupChanges {
			pc.write(tree{"x/SKILL.md": "the pc's"})
			pc.run()
			laptop.run()
			laptop.want("the group's", tree{"x/SKILL.md": "the pc's", "x/a.md": "a", "x/b.md": "b"})
			continue
		}
		u.Asked = nil
		if r := laptop.update(u); !slices.Equal(r.Brought, []string{"x"}) {
			t.Errorf("resumed: %+v", r)
		}
		laptop.want("whole", v2)
	}
}

// Of a skill that is a folder of Claude's own, the CLI's copy is brought too
// where it was as the old version, and its lock says the new one, the rest of it
// byte for byte.
func TestTheCLIsCopyAndLock(t *testing.T) {
	t.Parallel()
	a := newAuthor(t)
	v1 := tree{"skills/x/SKILL.md": "one", "skills/y/SKILL.md": "y"}
	a.push(v1)
	gh := a.serve()
	laptop, pc := two(t)
	laptop.write(tree{"x/SKILL.md": "one"})
	settleAll(1, laptop, pc)
	store := t.TempDir()
	tree{"x/SKILL.md": "one"}.in(t, store)
	lock := filepath.Join(t.TempDir(), ".skill-lock.json")
	old := `{"version":3,"skills":{"x":{"source":"acme/skills","sourceType":"github","sourceUrl":"u","skillPath":"skills/x/SKILL.md","skillFolderHash":"` + hashOfFolder(v1, "skills/x") + `","installedAt":"2026-01-01T00:00:00.000Z","updatedAt":"2026-01-01T00:00:00.000Z"},"y":{"source":"a/b","sourceType":"github"}},"dismissed":{},"lastSelectedAgents":["codex"]}`
	if err := os.WriteFile(lock, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(lock, past, past); err != nil {
		t.Fatal(err)
	}
	u := laptop.updater(a, gh, map[string]Version{})
	u.Store, u.Lock = store, lock
	r := laptop.update(u)
	if r.Records["x"].Source != repo || r.Records["x"].Path != "skills/x" || len(r.Records) != 1 {
		t.Fatalf("seeded: %+v", r)
	}
	u.Versions = map[string]Version{"x": r.Records["x"]}
	v2 := maps.Clone(v1)
	v2["skills/x/SKILL.md"] = "two"
	a.push(v2)
	u.Asked = []string{"x"}
	if r := laptop.update(u); !slices.Equal(r.Brought, []string{"x"}) {
		t.Fatalf("%+v", r)
	}
	wantTree(t, "the CLI's copy", store, tree{"x/SKILL.md": "two"})
	got, err := os.ReadFile(lock)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), `"skillFolderHash":"`+hashOfFolder(v2, "skills/x")+`"`) || strings.Replace(string(got), hashOfFolder(v2, "skills/x"), hashOfFolder(v1, "skills/x"), 1)[:200] != old[:200] {
		t.Errorf("the lock: %s", got)
	}
	var check map[string]any
	if json.Unmarshal(got, &check) != nil || len(got) != len(old) {
		t.Errorf("the lock does not read, or grew: %s", got)
	}
}

// A repository that moved is followed nowhere, and is said; one that the hour's
// requests do not reach waits, and nothing is written.
func TestARepositoryThatMovedOrIsLimited(t *testing.T) {
	t.Parallel()
	for _, moved := range []bool{true, false} {
		a := newAuthor(t)
		v1 := tree{"x/SKILL.md": "one"}
		a.push(v1)
		gh := a.serve()
		laptop, pc := two(t)
		laptop.write(v1)
		settleAll(1, laptop, pc)
		u := laptop.updater(a, gh, map[string]Version{"x": {Source: repo, Path: "x", Tree: hashOfFolder(v1, "x")}})
		laptop.update(u) // judged
		a.push(tree{"x/SKILL.md": "two"})
		u.Asked = []string{"x"}
		a.moved, a.left = moved, map[bool]int{true: 5000, false: github.Reserve + 1}[moved]
		r := laptop.update(u)
		if moved && r.Gone["x"] != "its repository moved" || !moved && r.Failed == "" || len(r.Brought) != 0 {
			t.Errorf("moved %v: %+v", moved, r)
		}
		laptop.want("as it was", v1)
	}
}

// The CLI's lock is written in two values of one entry, or not at all.
func TestTheCLIsLockIsWrittenWithCare(t *testing.T) {
	t.Parallel()
	h1, h2 := strings.Repeat("a", 40), strings.Repeat("b", 40)
	good := "{\n  \"version\": 3,\n  \"skills\": {\n    \"x\": {\n      \"skillFolderHash\": \"" + h1 + "\",\n      \"updatedAt\": \"2026-01-01T00:00:00.000Z\",\n      \"other\": {\"updatedAt\": 1}\n    },\n    \"y\": {\"skillFolderHash\": \"" + h1 + "\", \"updatedAt\": \"z\"}\n  },\n  \"dismissed\": {}\n}"
	at := time.Date(2026, 12, 14, 1, 2, 3, 4000000, time.UTC)
	out, err := editCLILock([]byte(good), "y", h2, at)
	if err != nil || string(out) != strings.Replace(good, `"skillFolderHash": "`+h1+`", "updatedAt": "z"`, `"skillFolderHash": "`+h2+`", "updatedAt": "2026-12-14T01:02:03.004Z"`, 1) {
		t.Errorf("%s, %v", out, err)
	}
	for name, c := range map[string]struct{ data, skill string }{
		"no entry":      {good, "z"},
		"two hashes":    {strings.Replace(good, `"other": {"updatedAt": 1}`, `"skillFolderHash": "`+h1+`"`, 1), "x"},
		"not of skills": {`{"version":3,"x":{"skillFolderHash":"` + h1 + `","updatedAt":"a"}}`, "x"},
		"does not read": {good[:40], "x"},
	} {
		if _, err := editCLILock([]byte(c.data), c.skill, h2, at); err == nil {
			t.Errorf("%s: written", name)
		}
	}
	dir := t.TempDir()
	for name, data := range map[string]string{"bom": "\xef\xbb\xbf" + good, "version 2": strings.Replace(good, `"version": 3`, `"version": 2`, 1)} {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		past := time.Now().Add(-time.Hour)
		_ = os.Chtimes(p, past, past)
		if err := setCLILock(p, "x", h2, at); err == nil {
			t.Errorf("%s: written", name)
		}
	}
	young := filepath.Join(dir, "young")
	if err := os.WriteFile(young, []byte(good), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := setCLILock(young, "x", h2, at); err == nil {
		t.Error("written a minute after somebody else")
	}
}

// A folder behind a junction is the one that it leads to.
func TestSamePlace(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	real := filepath.Join(dir, "real")
	for _, d := range []string{filepath.Join(real, "a"), filepath.Join(dir, "another", "a")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := link.Dir(filepath.Join(dir, "store"), real); err != nil {
		t.Fatal(err)
	}
	for at, want := range map[string]bool{"store": true, "real": true, "another": false, "none": false} {
		if got := samePlace(filepath.Join(dir, at, "a"), filepath.Join(real, "a")); got != want {
			t.Errorf("%s: %v", at, got)
		}
	}
}
