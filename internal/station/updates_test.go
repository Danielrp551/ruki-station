package station

import (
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
	"github.com/Danielrp551/ruki-station/internal/lockfile"
	"github.com/Danielrp551/ruki-station/internal/skills"
)

// gitAuthor is a GitHub of one repository: its versions by commit.
type gitAuthor struct {
	mu       sync.Mutex
	versions map[string]map[string]string
	head     string
}

func blob(s string) string {
	h := sha1.New() //nolint:gosec // as git
	fmt.Fprintf(h, "blob %d\x00%s", len(s), s)
	return hex.EncodeToString(h.Sum(nil))
}

func folderOf(files map[string]string, dir string) string {
	h := sha1.New() //nolint:gosec // as git
	n := 0
	for _, k := range slices.Sorted(maps.Keys(files)) {
		if rel, ok := strings.CutPrefix(k, dir+"/"); ok || dir == "" {
			if dir == "" {
				rel = k
			}
			fmt.Fprintf(h, "%s %s\n", rel, blob(files[k]))
			n++
		}
	}
	if n == 0 {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (a *gitAuthor) push(files map[string]string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	h := sha1.New() //nolint:gosec // as git
	for _, k := range slices.Sorted(maps.Keys(files)) {
		fmt.Fprintf(h, "%s\x00%s\x00", k, files[k])
	}
	c := hex.EncodeToString(h.Sum(nil))
	if a.versions == nil {
		a.versions = map[string]map[string]string{}
	}
	a.versions[c], a.head = maps.Clone(files), c
}

func (a *gitAuthor) tree(files map[string]string, dir string) github.Tree {
	t := github.Tree{SHA: folderOf(files, dir)}
	folders := map[string]bool{}
	for _, k := range slices.Sorted(maps.Keys(files)) {
		rel, ok := strings.CutPrefix(k, dir+"/")
		if dir == "" {
			rel, ok = k, true
		}
		if !ok {
			continue
		}
		t.Entries = append(t.Entries, github.Entry{Path: rel, Mode: "100644", Type: "blob", SHA: blob(files[k]), Size: int64(len(files[k]))})
		for d := filepath.ToSlash(filepath.Dir(rel)); d != "."; d = filepath.ToSlash(filepath.Dir(d)) {
			full := d
			if dir != "" {
				full = dir + "/" + d
			}
			if !folders[d] {
				folders[d] = true
				t.Entries = append(t.Entries, github.Entry{Path: d, Mode: "040000", Type: "tree", SHA: folderOf(files, full)})
			}
		}
	}
	return t
}

func (a *gitAuthor) client(t *testing.T, repo string) *github.Client {
	mux := http.NewServeMux()
	mux.HandleFunc("/repos/"+repo+"/commits/HEAD", func(w http.ResponseWriter, _ *http.Request) {
		a.mu.Lock()
		defer a.mu.Unlock()
		w.Header().Set("X-RateLimit-Remaining", "4000")
		_, _ = w.Write([]byte(a.head))
	})
	mux.HandleFunc("/repos/"+repo+"/git/trees/", func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		defer a.mu.Unlock()
		w.Header().Set("X-RateLimit-Remaining", "4000")
		at := strings.TrimPrefix(r.URL.Path, "/repos/"+repo+"/git/trees/")
		if files, ok := a.versions[at]; ok {
			_ = json.NewEncoder(w).Encode(a.tree(files, ""))
			return
		}
		for _, files := range a.versions {
			dirs := map[string]bool{"": true}
			for k := range files {
				for d := filepath.ToSlash(filepath.Dir(k)); d != "."; d = filepath.ToSlash(filepath.Dir(d)) {
					dirs[d] = true
				}
			}
			for d := range dirs {
				if folderOf(files, d) == at {
					_ = json.NewEncoder(w).Encode(a.tree(files, d))
					return
				}
			}
		}
		http.NotFound(w, r)
	})
	mux.HandleFunc("/raw/"+repo+"/", func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		defer a.mu.Unlock()
		commit, p, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/raw/"+repo+"/"), "/")
		if s, ok := a.versions[commit][p]; ok {
			_, _ = w.Write([]byte(s))
			return
		}
		http.NotFound(w, r)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	c := github.New()
	c.API, c.Raw = srv.URL, srv.URL+"/raw"
	return c
}

// Over a real group: the laptop, which has the CLI's lock and store, brings a
// trusted author's version two days after it was seen; the pc has it in the
// cycle after; the records, the CLI's copy and its lock say it.
func TestUpdatesOverARealGroup(t *testing.T) {
	t.Parallel()
	const repo = "acme/skills"
	a := &gitAuthor{}
	v1 := map[string]string{"skills/x/SKILL.md": "---\nname: x\n---\none", "skills/x/ref.md": "r"}
	a.push(v1)
	laptop, pc := skillMachines(t)
	gh := a.client(t, repo)
	laptop.github, pc.github = gh, gh
	laptop.put(map[string]string{"x/SKILL.md": v1["skills/x/SKILL.md"], "x/ref.md": "r"})
	store := filepath.Join(laptop.UserHome, ".agents", "skills")
	writeAt(t, filepath.Join(store, "x", "SKILL.md"), v1["skills/x/SKILL.md"])
	writeAt(t, filepath.Join(store, "x", "ref.md"), "r")
	lock := filepath.Join(laptop.UserHome, ".agents", ".skill-lock.json")
	writeAt(t, lock, `{"version":3,"skills":{"x":{"source":"acme/skills","sourceType":"github","skillPath":"skills/x/SKILL.md","skillFolderHash":"`+folderOf(v1, "skills/x")+`","updatedAt":"2026-01-01T00:00:00.000Z"}}}`)
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(lock, past, past); err != nil {
		t.Fatal(err)
	}
	laptop.cycle()
	pc.cycle()
	if err := laptop.SetUpdates(ctx, "on"); err != nil {
		t.Fatal(err)
	}
	laptop.cycle()
	pc.cycle()
	if err := pc.SetUpdates(ctx, "on"); err == nil {
		t.Error("two machines bring")
	}
	if err := laptop.TrustSkills(ctx, repo, true); err != nil {
		t.Fatal(err)
	}
	laptop.cycle() // seeded and judged
	v2 := maps.Clone(v1)
	v2["skills/x/SKILL.md"] = "---\nname: x\n---\ntwo"
	a.push(v2)
	*laptop.by += 25 * time.Hour
	if did := laptop.cycle(); len(did.Updates.Brought) != 0 || did.Updates.Newer["x"].Waits == "" {
		t.Fatalf("seen: %+v %v", did.Updates, did.UpdatesErr)
	}
	*laptop.by += 49 * time.Hour
	did := laptop.cycle()
	if !slices.Equal(did.Updates.Brought, []string{"x"}) {
		t.Fatalf("brought: %+v %v", did.Updates, did.UpdatesErr)
	}
	if did.Out.Sent["x"] == 0 { // its files were young to the turn's clock
		if did = laptop.cycle(); did.Out.Sent["x"] == 0 {
			t.Errorf("sent: %+v", did.Out)
		}
	}
	pc.cycle()
	want := map[string]string{"x/SKILL.md": "---\nname: x\n---\ntwo", "x/ref.md": "r"}
	laptop.want("the laptop", want)
	pc.want("the pc", want)
	if b, _ := os.ReadFile(filepath.Join(store, "x", "SKILL.md")); string(b) != want["x/SKILL.md"] {
		t.Errorf("the CLI's copy: %q", b)
	}
	if b, _ := os.ReadFile(lock); !strings.Contains(string(b), folderOf(v2, "skills/x")) {
		t.Errorf("the CLI's lock: %s", b)
	}
	root, _, err := pc.ConfigDeclarations()
	if err != nil {
		t.Fatal(err)
	}
	recs, err := pc.versions(root)
	if err != nil || recs["x"].Tree != folderOf(v2, "skills/x") || recs["x"].Sum == "" || recs["x"].Source != repo {
		t.Errorf("the records: %+v, %v", recs, err)
	}
	if b, _ := os.ReadFile(laptop.skillsMemory()); strings.Contains(string(b), `"brought"`) {
		t.Error("what was brought is remembered after the group's record says it")
	}
	// The pc judges it as brought, and finds nothing to do.
	if did, err := pc.UpdateSkills(ctx, nil, true); err != nil || len(did.Updates.Changed)+len(did.Updates.Newer)+len(did.Updates.Brought) != 0 || did.Updates.Failed != "" {
		t.Errorf("the pc: %+v, %v", did.Updates, err)
	}
}

// A record that two machines wrote apart is settled by the one that brings, to
// what its skill was last alike with; the owner is never asked.
func TestRecordsInConflictAreSettled(t *testing.T) {
	t.Parallel()
	mine, theirs := `{"source":"a/b","path":"x","tree":"`+strings.Repeat("1", 40)+`","sum":"s1"}`, `{"source":"a/b","path":"x","tree":"`+strings.Repeat("2", 40)+`","sum":"s2"}`
	data := []byte(`{"$ruki":{"conflicts":{"/x":{"generation":0,"values":[{"value":` + theirs + `},{"value":` + mine + `}]}}}}`)
	out, err := settleVersions(data, map[string]string{"x": "s1"})
	if err != nil || !strings.Contains(string(out), `"sum": "s1"`) && !strings.Contains(string(out), `"sum":"s1"`) || strings.Contains(string(out), "conflicts") {
		t.Errorf("%s, %v", out, err)
	}
	if out, err := settleVersions(data, nil); err != nil || strings.Contains(string(out), "conflicts") {
		t.Errorf("with nothing alike: %s, %v", out, err)
	}
}

// A newer version that waits for a word is said once; one brought, once.
func TestWhatIsSaidOfTheUpdates(t *testing.T) {
	t.Parallel()
	laptop, _ := skillMachines(t)
	r := skills.UpdateReport{Brought: []string{"b"}, Newer: map[string]skills.Newer{
		"w": {Tree: "t1", Waits: "brought at the owner's word"}, "h": {Tree: "t1", Held: []string{"a script"}, Waits: "held"},
		"soon":  {Tree: "t1", Waits: "brought by itself once its author has had it two days"},
		"never": {Tree: "t1", Waits: "its new version has no SKILL.md", Never: true}}}
	if err := laptop.sayUpdates(r); err != nil {
		t.Fatal(err)
	}
	if w := laptop.told(); !slices.Equal(w.Updated, []string{"b"}) || !slices.Equal(w.ToUpdate, []string{"w"}) || !slices.Equal(w.Held, []string{"h"}) {
		t.Errorf("%+v", w)
	}
	if w := laptop.told(); len(w.Updated)+len(w.ToUpdate)+len(w.Held) != 0 {
		t.Errorf("said again: %+v", w)
	}
	r.Newer["w"] = skills.Newer{Tree: "t2", Waits: "brought at the owner's word"}
	r.Brought = nil
	if err := laptop.sayUpdates(r); err != nil {
		t.Fatal(err)
	}
	if w := laptop.told(); !slices.Equal(w.ToUpdate, []string{"w"}) || len(w.Held) != 0 {
		t.Errorf("another version: %+v", w)
	}
}

// Of a skill whose repository moved or is gone, the newer version found before
// is no longer said, as nothing can come of it; and a look that failed takes
// away nothing of what was found.
func TestWhatIsGoneHasNoNewerVersion(t *testing.T) {
	t.Parallel()
	laptop, _ := skillMachines(t)
	found := map[string]skills.Newer{"g": {Tree: "t1", Waits: "brought at the owner's word"}, "w": {Tree: "t1", Waits: "brought at the owner's word"}}
	for _, r := range []skills.UpdateReport{
		{Newer: found, Looked: []string{"g", "w"}},
		{Gone: map[string]string{"g": "its repository moved"}, Failed: "GitHub did not answer"},
	} {
		if err := laptop.sayUpdates(r); err != nil {
			t.Fatal(err)
		}
	}
	r, _ := laptop.LastUpdates()
	if _, still := r.Newer["w"]; !still || len(r.Newer) != 1 || len(r.Gone) != 1 || r.Failed == "" {
		t.Errorf("%+v", r)
	}
}

// What the mutations of this code showed no test held, in the station.

// A record waits on this machine while the group's lock is held, is read over
// the group's meanwhile, goes once the lock is free, and the turn's memory of it
// then goes.
func TestARecordWaitsForTheGroupsLock(t *testing.T) {
	t.Parallel()
	laptop, _ := skillMachines(t)
	root, machine, err := laptop.ConfigDeclarations()
	if err != nil {
		t.Fatal(err)
	}
	rec := skills.Version{Source: "a/b", Path: "x", Tree: strings.Repeat("1", 40), Sum: "s"}
	if err := laptop.note(root, nil, map[string]skills.Version{"x": rec}); err != nil {
		t.Fatal(err)
	}
	if got := laptop.pending()["x"]; got != rec {
		t.Errorf("the whole record: %+v", got)
	}
	held, err := lockfile.Acquire(filepath.Join(laptop.Config().stateDir(), "lock"))
	if err != nil {
		t.Fatal(err)
	}
	if err := laptop.flush(root, machine); err != nil {
		t.Fatal(err)
	}
	if recs, _ := laptop.versions(root); recs["x"] != rec || len(laptop.pending()) != 1 {
		t.Errorf("while held: %+v, %+v", recs, laptop.pending())
	}
	if l, _ := readDecl(root, versionsPath); len(l.Units) != 0 {
		t.Errorf("written while held: %+v", l.Units)
	}
	_ = held.Release()
	if err := laptop.flush(root, machine); err != nil {
		t.Fatal(err)
	}
	if l, _ := readDecl(root, versionsPath); len(l.Units) != 1 || len(laptop.pending()) != 0 {
		t.Errorf("after: %+v, %+v", l.Units, laptop.pending())
	}
}

// Only the machine that brings settles a record in conflict, and to what its
// skill was last alike with, whichever value comes first.
func TestOnlyTheMachineThatBringsSettles(t *testing.T) {
	t.Parallel()
	for _, mineFirst := range []bool{true, false} {
		mine, theirs := `{"source":"a/b","path":"x","tree":"`+strings.Repeat("1", 40)+`","sum":"s1"}`, `{"source":"a/b","path":"x","tree":"`+strings.Repeat("2", 40)+`","sum":"s2"}`
		values := `{"value":` + theirs + `},{"value":` + mine + `}`
		if mineFirst {
			values = `{"value":` + mine + `},{"value":` + theirs + `}`
		}
		for _, alike := range []string{"s1", "s2"} {
			out, err := settleVersions([]byte(`{"$ruki":{"conflicts":{"/x":{"generation":0,"values":[`+values+`]}}}}`), map[string]string{"x": alike})
			var got map[string]skills.Version
			if err != nil || json.Unmarshal(out, &got) != nil || got["x"].Sum != alike {
				t.Errorf("mine first %v, %s alike: %s, %v", mineFirst, alike, out, err)
			}
		}
	}
	laptop, pc := skillMachines(t)
	if err := laptop.SetUpdates(ctx, "on"); err != nil {
		t.Fatal(err)
	}
	for _, m := range []skilled{laptop, pc} {
		root, machine, _ := m.ConfigDeclarations()
		writeAt(t, filepath.Join(root, filepath.FromSlash(versionsPath)), `{"$ruki":{"conflicts":{"/x":{"generation":0,"values":[{"value":{"tree":"a"}},{"value":{"tree":"b"}}]}}}}`)
		if err := m.flush(root, machine); err != nil {
			t.Fatal(err)
		}
		if l, _ := readDecl(root, versionsPath); l.Undecided["/x"] == (m.folder == laptop.folder) {
			t.Errorf("the laptop settles, the pc not: %+v", l)
		}
	}
}

// Two machines that say they bring: none brings, and it is said.
func TestTwoThatBringBringNothing(t *testing.T) {
	t.Parallel()
	laptop, _ := skillMachines(t)
	root, machine, _ := laptop.ConfigDeclarations()
	writeAt(t, filepath.Join(root, filepath.FromSlash(updatesPath)), `{"$ruki":{"conflicts":{"/machine":{"generation":0,"values":[{"value":"`+machine+`"},{"value":"other"}]}}}}`)
	if u, run, err := laptop.updater(root, machine, skillsWords{}); err != nil || run || u != nil {
		t.Errorf("%+v, %v, %v", u, run, err)
	}
	if w := laptop.told(); !w.TwoBring {
		t.Errorf("%+v", w)
	}
}

// What the last look found is kept for what was not looked at now.
func TestTheLastLookIsKept(t *testing.T) {
	t.Parallel()
	laptop, _ := skillMachines(t)
	first := skills.UpdateReport{Newer: map[string]skills.Newer{"x": {Tree: "t"}, "y": {Tree: "t"}}, Gone: map[string]string{"g": "moved"}, Changed: []string{"c"}, Looked: []string{"x", "y", "g"}, Judged: []string{"c"}}
	if err := laptop.sayUpdates(first); err != nil {
		t.Fatal(err)
	}
	if err := laptop.sayUpdates(skills.UpdateReport{Looked: []string{"x"}, Judged: []string{"x"}}); err != nil {
		t.Fatal(err)
	}
	r, at := laptop.LastUpdates()
	if _, ok := r.Newer["x"]; ok || r.Newer["y"].Tree != "t" || r.Gone["g"] == "" || !slices.Equal(r.Changed, []string{"c"}) || at.IsZero() {
		t.Errorf("%+v", r)
	}
	if err := laptop.sayUpdates(skills.UpdateReport{Judged: []string{"c"}}); err != nil {
		t.Fatal(err)
	}
	if r, _ := laptop.LastUpdates(); len(r.Changed) != 0 {
		t.Errorf("judged again: %+v", r.Changed)
	}
}

// --trust and --off, as the setting says them.
func TestTheTrustedSetting(t *testing.T) {
	t.Parallel()
	laptop, _ := skillMachines(t)
	for _, c := range []struct {
		repo string
		on   bool
		want []string
	}{{"a/b", true, []string{"a/b"}}, {"c/d", true, []string{"a/b", "c/d"}}, {"a/b", false, []string{"c/d"}}} {
		if err := laptop.TrustSkills(ctx, c.repo, c.on); err != nil {
			t.Fatal(err)
		}
		if set, err := laptop.Updates(); err != nil || !slices.Equal(set.Trusted, c.want) {
			t.Errorf("%+v: %+v, %v", c, set, err)
		}
	}
	for _, bad := range []string{"a", "a/b/c", "../x", "a/..", "a b/c", "/x", "x/"} {
		if err := laptop.TrustSkills(ctx, bad, true); err == nil {
			t.Errorf("%q trusted", bad)
		}
	}
}
