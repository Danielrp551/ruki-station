package skills

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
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
)

// hub is a GitHub of several repositories, each with its versions, whose
// hour of 60 requests follows the clock of the test.
type hub struct {
	t         *testing.T
	mu        sync.Mutex
	repos     map[string]*hubRepo
	clock     func() time.Time
	limit     int // of an hour, 0 for none
	used      int
	ends      time.Time
	lowest    int
	api, raw  int
	rawDown   bool
	most      int // files served in a cycle, after which its time is over; 0 for no end
	served    int // in this cycle
	time      *cycleTime
	cut       string // an API path that is cut
	large     string // a file that takes longer than a cycle
	lie       string // a file that is not what its tree says
	fail      string // an API path that answers 502
	truncated map[string]bool
	partial   bool // a truncated tree has its folders, and the first file alone
}

type hubRepo struct {
	head     string
	versions map[string]tree
}

func newHub(t *testing.T) *hub {
	return &hub{t: t, repos: map[string]*hubRepo{}, truncated: map[string]bool{}, lowest: 1 << 30}
}

func (h *hub) push(name string, files tree) {
	a := &author{versions: map[string]tree{}}
	c := a.push(files)
	h.mu.Lock()
	defer h.mu.Unlock()
	r := h.repos[name]
	if r == nil {
		r = &hubRepo{versions: map[string]tree{}}
		h.repos[name] = r
	}
	r.head, r.versions[c] = c, maps.Clone(files)
}

func (h *hub) serve() *github.Client {
	helper := &author{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		if h.most > 0 && strings.HasPrefix(r.URL.Path, "/raw/") {
			if h.served++; h.served > h.most || h.large != "" && strings.HasSuffix(r.URL.Path, h.large) {
				h.time.end()
				h.mu.Unlock()
				<-r.Context().Done()
				return
			}
		}
		defer h.mu.Unlock()
		if rest, ok := strings.CutPrefix(r.URL.Path, "/raw/"); ok {
			h.raw++
			if h.rawDown {
				panic(http.ErrAbortHandler)
			}
			parts := strings.SplitN(rest, "/", 4)
			repo := h.repos[parts[0]+"/"+parts[1]]
			s, ok := repo.versions[parts[2]][parts[3]]
			if !ok {
				http.NotFound(w, r)
				return
			}
			if h.lie != "" && strings.HasSuffix(parts[3], h.lie) {
				s = "a lie"
			}
			_, _ = w.Write([]byte(s))
			return
		}
		h.api++
		if h.limit > 0 {
			now := h.clock()
			if !now.Before(h.ends) {
				h.used, h.ends = 0, now.Add(time.Hour)
			}
			h.used++
			left := max(h.limit-h.used, 0)
			h.lowest = min(h.lowest, left)
			w.Header().Set("X-RateLimit-Remaining", fmt.Sprint(left))
			w.Header().Set("X-RateLimit-Reset", fmt.Sprint(time.Now().Add(h.ends.Sub(now)).Unix()))
			if h.used > h.limit {
				w.WriteHeader(http.StatusForbidden)
				return
			}
		}
		if h.cut != "" && strings.Contains(r.URL.Path, h.cut) {
			panic(http.ErrAbortHandler)
		}
		if h.fail != "" && strings.Contains(r.URL.Path, h.fail) {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		parts := strings.SplitN(strings.TrimPrefix(r.URL.Path, "/repos/"), "/", 3)
		name := parts[0] + "/" + parts[1]
		repo := h.repos[name]
		if repo == nil {
			http.NotFound(w, r)
			return
		}
		if strings.HasPrefix(parts[2], "commits/") { // of any branch: there is one
			_, _ = w.Write([]byte(repo.head))
			return
		}
		at := strings.TrimPrefix(parts[2], "git/trees/")
		commit, dir, _ := strings.Cut(at, ":")
		var t github.Tree
		if files, ok := repo.versions[commit]; ok {
			t = github.Tree{SHA: hashOfFolder(files, dir), Entries: helper.entries(files, dir), Truncated: h.truncated[name] && dir == ""}
			if t.Truncated && h.partial {
				files := 0
				t.Entries = slices.DeleteFunc(t.Entries, func(e github.Entry) bool {
					if e.Type != "tree" {
						files++
					}
					return e.Type != "tree" && files > 1
				})
			} else if t.Truncated {
				t.Entries = nil
			}
		} else {
			for _, files := range repo.versions {
				for _, d := range append([]string{""}, folderNames(files)...) {
					if t.SHA == "" && hashOfFolder(files, d) == commit {
						t = github.Tree{SHA: commit, Entries: helper.entries(files, d)}
					}
				}
			}
		}
		if t.SHA == "" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(t)
	}))
	srv.Config.SetKeepAlivesEnabled(false)
	h.t.Cleanup(srv.Close)
	c := github.New()
	c.API, c.Raw = srv.URL, srv.URL+"/raw"
	return c
}

// hubWorld is a laptop with skills, of repos each with per skills, judged.
func hubWorld(t *testing.T, repos, per int) (h *hub, b *box, u *Updater, v1 map[string]tree) {
	t.Helper()
	h, v1 = newHub(t), map[string]tree{}
	here, versions := tree{}, map[string]Version{}
	for i := range repos {
		name, files := fmt.Sprintf("r%02d/x", i), tree{}
		for k := range per {
			s := fmt.Sprintf("r%02ds%02d", i, k)
			files[s+"/SKILL.md"] = "one " + s
			here[s+"/SKILL.md"] = "one " + s
		}
		for k := range per {
			s := fmt.Sprintf("r%02ds%02d", i, k)
			versions[s] = Version{Source: name, Path: s, Tree: hashOfFolder(files, s)}
		}
		v1[name] = files
		h.push(name, files)
	}
	b, pc := two(t)
	b.write(here)
	settleAll(2, b, pc)
	h.clock = func() time.Time { return b.clock }
	u = b.updater(nil, h.serve(), versions)
	u.Trusted = nil
	return h, b, u, v1
}

// cycleTime is the time of a cycle, which ends when the hub says, and not by a
// clock: a loaded machine changes nothing.
type cycleTime struct {
	context.Context
	once sync.Once
	over chan struct{}
}

func (c *cycleTime) end()                  { c.once.Do(func() { close(c.over) }) }
func (c *cycleTime) Done() <-chan struct{} { return c.over }
func (c *cycleTime) Err() error {
	select {
	case <-c.over:
		return context.DeadlineExceeded
	default:
		return nil
	}
}

// cycle is one scheduled cycle, five minutes after the one before.
func (h *hub) cycle(b *box, u *Updater) UpdateReport {
	b.t.Helper()
	b.clock = b.clock.Add(5 * time.Minute)
	ctx := &cycleTime{Context: b.t.Context(), over: make(chan struct{})}
	h.mu.Lock()
	h.served, h.time = 0, ctx
	h.mu.Unlock()
	r, err := u.Run(ctx, b.newTurn())
	h.mu.Lock() // in order with the requests that were cut, which say nothing back
	defer h.mu.Unlock()
	if err != nil && ctx.Err() == nil {
		b.t.Fatal(err)
	}
	maps.Copy(u.Versions, r.Records)
	return r
}

// day ends the day: what was looked at is due again, and the hour is new.
func (h *hub) day(b *box) { b.clock = b.clock.Add(checkEvery) }

func newerOf(v1 map[string]tree) map[string]tree {
	out := map[string]tree{}
	for name, files := range v1 {
		out[name] = tree{}
		for k, s := range files {
			out[name][k] = s + " newer"
		}
	}
	return out
}

func pushAll(h *hub, v map[string]tree) {
	for _, name := range slices.Sorted(maps.Keys(v)) {
		h.push(name, v[name])
	}
}

// When the cycle's time ends within a look, the next cycle goes on where it was.
func TestTheTimeEndsWithinALook(t *testing.T) {
	t.Parallel()
	const repos, per = 6, 2
	h, b, u, v1 := hubWorld(t, repos, per)
	h.cycle(b, u)
	pushAll(h, newerOf(v1))
	h.day(b)
	h.most, h.api, h.raw = 3, 0, 0
	newer, n := map[string]Newer{}, 0
	for ; len(newer) < repos*per && n < 30; n++ {
		maps.Copy(newer, h.cycle(b, u).Newer)
	}
	if n > 5 || h.api > 2*repos || h.raw != repos*per {
		t.Errorf("found %d of %d in %d cycles, with %d requests and %d files", len(newer), repos*per, n, h.api, h.raw)
	}
	h.most = 0
	if r := h.cycle(b, u); r.Failed != "" || len(u.loadState().Off) != 0 {
		t.Errorf("still put off: %+v, %+v", r, u.loadState().Off)
	}
}

// With the files' host blocked, the API says once what each author has.
func TestTheFilesHostIsBlocked(t *testing.T) {
	t.Parallel()
	const repos = 10
	h, b, u, v1 := hubWorld(t, repos, 1)
	h.cycle(b, u)
	pushAll(h, newerOf(v1))
	h.day(b)
	h.rawDown, h.limit, h.lowest, h.api, h.raw = true, 60, 60, 0, 0
	for range 6 * 12 {
		h.cycle(b, u)
	}
	if h.api != 2*repos || h.lowest != 60-2*repos || h.raw > 12 {
		t.Errorf("in six hours: %d requests, %d left at the least, %d files tried", h.api, h.lowest, h.raw)
	}
}

// The reserve is not eaten one by one by cycles that ask once; nor does the
// owner's word, with one request, end the pause of the limit.
func TestTheReserveIsLeft(t *testing.T) {
	t.Parallel()
	const repos = 8
	h, b, u, _ := hubWorld(t, repos, 1)
	h.cycle(b, u)
	st := u.loadState()
	for i, k := range slices.Sorted(maps.Keys(st.Repos)) { // each due five minutes after the other
		s := st.Repos[k]
		s.Checked = b.clock.Add(time.Duration(i+1)*5*time.Minute - checkEvery)
		st.Repos[k] = s
	}
	if err := u.saveState(st, b.clock); err != nil {
		t.Fatal(err)
	}
	h.limit, h.used, h.ends, h.lowest, h.api = 60, 39, b.clock.Add(58*time.Minute), 60, 0 // others used 39
	for range repos {
		h.cycle(b, u)
	}
	if h.api != 1 || h.lowest != github.Reserve {
		t.Errorf("asked %d, %d left at the least", h.api, h.lowest)
	}
	u.Asked = []string{"r07s00"}
	h.cycle(b, u)
	u.Asked = nil
	if h.cycle(b, u); h.api != 2 || len(u.loadState().Pause) != 1 {
		t.Errorf("after the owner's word: asked %d, %+v", h.api, u.loadState().Pause)
	}
	b.clock = h.ends
	if r := h.cycle(b, u); len(r.Looked) != repos-2 || r.Failed != "" { // but the first, and the one of the word
		t.Errorf("the next hour: %+v", r)
	}
}

// A repository whose tree does not come whole, with more skills than an hour's
// requests and a commit in each hour, is looked at whole.
func TestATruncatedOneWithManySkills(t *testing.T) {
	t.Parallel()
	const per = 45
	h, b, u, v1 := hubWorld(t, 1, per)
	h.cycle(b, u)
	h.day(b)
	h.truncated["r00/x"], h.limit, h.lowest, h.api = true, 60, 60, 0
	looked, files := map[string]bool{}, maps.Clone(v1["r00/x"])
	for i := range 2*12 + 2 {
		if i%12 == 0 {
			files["README.md"] = fmt.Sprint(i)
			h.push("r00/x", files)
		}
		for _, n := range h.cycle(b, u).Looked {
			looked[n] = true
		}
	}
	if len(looked) != per || h.api != per+2 || h.lowest != github.Reserve {
		t.Errorf("looked at %d of %d with %d requests, %d left at the least", len(looked), per, h.api, h.lowest)
	}
}

// A version whose files take longer than a cycle comes in some, each file once,
// and nothing is kept of it after; one that never comes is said in a week.
func TestAVersionLongerThanACycle(t *testing.T) {
	t.Parallel()
	h, b, u, v1 := hubWorld(t, 1, 1)
	h.cycle(b, u)
	v2 := maps.Clone(v1["r00/x"])
	for i := range 12 {
		v2[fmt.Sprintf("r00s00/ref/%02d.md", i)] = fmt.Sprint(i)
	}
	h.push("r00/x", v2)
	h.day(b)
	h.most, h.raw = 5, 0
	var r UpdateReport
	for n := 0; len(r.Newer) == 0; n++ {
		if n == 3 {
			t.Fatalf("not found in %d cycles: %+v", n, r)
		}
		r = h.cycle(b, u)
	}
	if h.raw != 12 || r.Newer["r00s00"].Come != 12 || r.Failed != "" {
		t.Errorf("fetched %d: %+v", h.raw, r)
	}
	if left, err := os.ReadDir(filepath.Join(filepath.Dir(u.State), "came")); err != nil || len(left) != 0 {
		t.Errorf("kept after it came: %v, %v", left, err)
	}

	v2["r00s00/large.bin"] = "it takes longer than a cycle alone"
	h.push("r00/x", v2)
	h.large = "large.bin"
	first, told := b.clock, time.Duration(0)
	for range 24 * 9 {
		b.clock = b.clock.Add(55 * time.Minute)
		if r = h.cycle(b, u); r.Newer["r00s00"].Come == 13 {
			told = b.clock.Sub(first)
			break
		}
	}
	if told < sayAfter || told > sayAfter+2*checkEvery || !strings.HasPrefix(r.Newer["r00s00"].Waits, "its files did not come in a week: ") {
		t.Errorf("said after %v: %+v", told, r.Newer)
	}
	u.Asked, h.large, h.most = []string{"r00s00"}, "", 0 // as a person's cycle has no end
	if r := h.cycle(b, u); !slices.Equal(r.Brought, []string{"r00s00"}) {
		t.Errorf("at the owner's word: %+v", r)
	}
}

// An update that a file here keeps from ending goes on once it can, at the next
// cycle however long it took, and downloads its files once.
func TestAnUpdateInTheWayHere(t *testing.T) {
	t.Parallel()
	h, b, u, v1 := hubWorld(t, 1, 1)
	h.cycle(b, u)
	u.Trusted = []string{"r00/x"}
	main := filepath.Join(b.folder, "r00s00", "SKILL.md")
	if err := os.Chmod(main, 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(main, 0o600) })
	pushAll(h, newerOf(v1))
	for range 2 {
		h.day(b)
		h.cycle(b, u)
	}
	h.day(b)
	h.raw = 0
	r := h.cycle(b, u)
	if len(r.Brought) == 1 {
		t.Skip("a read-only file is written over here")
	}
	for range 8 {
		b.clock = b.clock.Add(55 * time.Minute)
		r = h.cycle(b, u)
	}
	if h.raw != 1 || r.Failed == "" {
		t.Errorf("while in the way: %d files fetched: %+v", h.raw, r)
	}
	if err := os.Chmod(main, 0o600); err != nil {
		t.Fatal(err)
	}
	if r := h.cycle(b, u); !slices.Equal(r.Brought, []string{"r00s00"}) {
		t.Errorf("once free: %+v", r)
	}
	if left, err := os.ReadDir(filepath.Join(filepath.Dir(u.State), "came")); err != nil || len(left) != 0 {
		t.Errorf("kept after it was brought: %v, %v", left, err)
	}
}

// At the owner's word, one that is never answered does not hide the others, and
// trying often does not put the scheduled look off for longer.
func TestTheWordWithOneThatIsSilent(t *testing.T) {
	t.Parallel()
	h, b, u, v1 := hubWorld(t, 4, 1)
	h.cycle(b, u)
	pushAll(h, newerOf(v1))
	h.cut, u.Check = "/repos/r00/x/commits", true
	for range 6 {
		if r := h.cycle(b, u); len(r.Newer) != 3 || r.Failed != "GitHub did not answer" {
			t.Errorf("%+v", r)
		}
	}
	h.cut, u.Check = "", false
	h.day(b)
	if r := h.cycle(b, u); len(r.Looked) != 4 || r.Failed != "" {
		t.Errorf("the day after: %+v", r)
	}
	h.fail, u.Check = "/commits/HEAD", true
	for range 6 {
		h.cycle(b, u)
	}
	off := u.loadState().Off
	for _, o := range off {
		if o.Wait >= time.Hour {
			t.Errorf("put off for longer by the word: %+v", o)
		}
	}
	if len(off) != 4 {
		t.Errorf("%+v", off)
	}
}

// A repository that does not read is said once that goes on for a week, and
// not for some days twice.
func TestARepositoryThatDoesNotRead(t *testing.T) {
	t.Parallel()
	h, b, u, v1 := hubWorld(t, 1, 1)
	files := maps.Clone(v1["r00/x"])
	for day := range 17 {
		files["README.md"] = fmt.Sprint(day)
		h.push("r00/x", files)
		if h.fail = "/git/trees/"; day == 0 || day == 5 {
			h.fail = "" // it reads
		}
		r := h.cycle(b, u)
		if said := r.Failed != ""; said != (day >= 13) {
			t.Errorf("day %d: %+v", day, r)
		}
		h.day(b)
	}
}

// A version first seen with the clock a year ahead waits its two days from now.
func TestFirstSeenWithTheClockAhead(t *testing.T) {
	t.Parallel()
	h, b, u, v1 := hubWorld(t, 1, 1)
	h.cycle(b, u)
	u.Trusted = []string{"r00/x"}
	pushAll(h, newerOf(v1))
	was := b.clock
	b.clock = was.Add(365 * checkEvery)
	h.cycle(b, u)
	b.clock = was.Add(checkEvery)
	for day := range 4 {
		h.api = 0
		if r := h.cycle(b, u); (len(r.Brought) == 1) != (day == 2) {
			t.Errorf("day %d: %+v", day, r)
		}
		if day == 2 && h.api != 1 {
			t.Errorf("asked %d times for a commit that was just asked for", h.api)
		}
		h.day(b)
	}
}

// What comes by itself is what the author has then, though the look that found
// it began hours before.
func TestWhatItsAuthorTookBackDoesNotCome(t *testing.T) {
	t.Parallel()
	h, b, u, v1 := hubWorld(t, 1, 3)
	h.cycle(b, u)
	u.Trusted = []string{"r00/x"}
	pushAll(h, newerOf(v1))
	h.lie = "r00s01/SKILL.md" // so that the look does not end
	h.day(b)
	h.cycle(b, u)
	first := b.clock
	h.day(b)
	b.clock = b.clock.Add(30 * time.Minute)
	h.cycle(b, u)
	if seen := u.loadState(); seen.Repos["r00/x\n"].Began.IsZero() || !seen.Seen["r00s00"].First.Equal(first) {
		t.Fatalf("%+v", seen)
	}
	pushAll(h, v1) // taken back, a day before it would come
	b.clock = first.Add(trustAfter)
	if r := h.cycle(b, u); len(r.Brought) != 0 {
		t.Errorf("what was taken back came: %+v", r)
	}
	if r := h.cycle(b, u); len(r.Brought) != 0 || len(r.Looked) != 3 {
		t.Errorf("the next cycle: %+v", r)
	}
	// A folder that is gone by then is as one taken back, and is said to be gone.
	pushAll(h, newerOf(v1))
	h.day(b)
	h.cycle(b, u)
	first = b.clock
	h.day(b)
	b.clock = b.clock.Add(30 * time.Minute)
	h.cycle(b, u)
	without := maps.Clone(newerOf(v1)["r00/x"])
	delete(without, "r00s00/SKILL.md")
	delete(without, "r00s02/SKILL.md")
	h.push("r00/x", without)
	b.clock = first.Add(trustAfter)
	if r := h.cycle(b, u); len(r.Brought) != 0 {
		t.Errorf("what is gone came: %+v", r)
	}
	if r := h.cycle(b, u); r.Gone["r00s00"] == "" || r.Gone["r00s02"] == "" {
		t.Errorf("the next cycle does not say that they are gone: %+v", r)
	}
	// And there again, their two days begin then.
	pushAll(h, newerOf(v1))
	h.day(b)
	if r := h.cycle(b, u); len(r.Brought) != 0 || len(r.Newer) != 2 {
		t.Errorf("there again: %+v", r)
	}
	// At the owner's word, what comes is what the author has at that moment.
	v3 := newerOf(newerOf(v1))
	pushAll(h, newerOf(v1))
	h.day(b)
	h.cycle(b, u)
	pushAll(h, v3)
	u.Asked = []string{"r00s00"}
	if r := h.cycle(b, u); !slices.Equal(r.Brought, u.Asked) || u.Versions["r00s00"].Tree != hashOfFolder(v3["r00/x"], "r00s00") {
		t.Errorf("at the owner's word: %+v", r)
	}
	settleAll(2, b) // it is sent
	u.Asked, v1 = nil, v3
	// And one that the author has still comes, by a look that began before.
	pushAll(h, newerOf(v1))
	h.day(b)
	h.cycle(b, u)
	first = b.clock
	h.day(b)
	b.clock = b.clock.Add(30 * time.Minute)
	h.cycle(b, u)
	b.clock, h.api = first.Add(trustAfter), 0
	if r := h.cycle(b, u); !slices.Equal(r.Brought, []string{"r00s00", "r00s02"}) || h.api != 1 {
		t.Errorf("what the author has still, asked %d times: %+v", h.api, r)
	}
}

// The state that the release before wrote is gone on with: a version comes two
// days after that one first saw it.
func TestTheStateOfTheReleaseBefore(t *testing.T) {
	t.Parallel()
	h, b, u, v1 := hubWorld(t, 1, 2)
	h.cycle(b, u)
	pushAll(h, newerOf(v1))
	h.day(b)
	h.cycle(b, u)
	first := b.clock
	st := u.loadState()
	old := map[string]any{"repos": map[string]any{"r00/x\n": map[string]any{"commit": st.Repos["r00/x\n"].Commit, "checked": first}},
		"seen": map[string]any{"r00s00": map[string]any{"tree": st.Seen["r00s00"].Tree, "first": first}, "r00s01": map[string]any{"tree": st.Seen["r00s01"].Tree, "first": first}}}
	data, err := json.Marshal(old)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(u.State, data, 0o600); err != nil {
		t.Fatal(err)
	}
	u.Trusted = []string{"r00/x"}
	for day := 1; day <= 2; day++ {
		h.day(b)
		if r := h.cycle(b, u); (len(r.Brought) == 2) != (day == 2) {
			t.Errorf("day %d: %+v", day, r)
		}
	}
}

// A kept answer is not a new one: what moved is asked about a day after it was,
// and not two.
func TestAKeptAnswerIsNotNew(t *testing.T) {
	t.Parallel()
	h, b, u, _ := hubWorld(t, 1, 1)
	h.cycle(b, u)
	h.mu.Lock()
	was := h.repos["r00/x"]
	delete(h.repos, "r00/x")
	h.mu.Unlock()
	h.day(b)
	h.cycle(b, u)
	st := u.loadState()
	for k, off := range st.Off { // the answer came some seconds after the look began
		off.Until = off.Until.Add(3 * time.Minute)
		st.Off[k] = off
	}
	if err := u.saveState(st, b.clock.Add(3*time.Minute)); err != nil {
		t.Fatal(err)
	}
	b.clock = b.clock.Add(checkEvery - 5*time.Minute + time.Minute)
	if r := h.cycle(b, u); r.Gone["r00s00"] == "" {
		t.Errorf("%+v", r)
	}
	h.mu.Lock()
	h.repos["r00/x"] = was
	h.mu.Unlock()
	if r := h.cycle(b, u); len(r.Looked) != 1 {
		t.Errorf("the cycle after: %+v", r)
	}
}

// What is kept of a version that never came whole goes in a week, and nothing
// else of the folder beside it does.
func TestWhatCameIsCleaned(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	c := &treeCache{dir: filepath.Join(dir, "trees")}
	c.dropOld() // with no folder
	old, lately := []byte("old"), []byte("lately")
	if err := c.put([]UFile{{Path: "a", Blob: blobOf(old)}, {Path: "b", Blob: blobOf(lately)}, {Path: "c", Blob: "../../x"}}, map[string][]byte{"a": old, "b": lately, "c": old}); err != nil {
		t.Fatal(err)
	}
	month := time.Now().Add(-30 * checkEvery)
	for _, p := range []string{"state.json", "said.json", filepath.Join("came", "what a cut write left"), filepath.Join("came", blobOf(old))} {
		if _, err := os.Stat(filepath.Join(dir, p)); err != nil {
			if err := os.WriteFile(filepath.Join(dir, p), []byte("{}"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Chtimes(filepath.Join(dir, p), month, month); err != nil {
			t.Fatal(err)
		}
	}
	h, b, u, _ := hubWorld(t, 1, 1)
	u.State = filepath.Join(dir, "state.json")
	h.cycle(b, u) // each cycle cleans
	if err := os.RemoveAll(filepath.Join(dir, "trees")); err != nil {
		t.Fatal(err)
	}
	left := slices.Sorted(maps.Keys(treeOf(t, dir)))
	if want := []string{"came/" + blobOf(lately), "said.json", "state.json"}; !slices.Equal(left, want) {
		t.Errorf("left %q, want %q", left, want)
	}
	if err := os.WriteFile(filepath.Join(dir, "came", blobOf(lately)), old, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := c.get(UFile{Blob: blobOf(lately)}); ok {
		t.Error("a content that is not its hash's was taken")
	}
}

// A look whose commit came and whose tree the limit kept goes on with the tree.
func TestTheLimitBetweenTheCommitAndItsTree(t *testing.T) {
	t.Parallel()
	h, b, u, v1 := hubWorld(t, 1, 1)
	h.cycle(b, u)
	pushAll(h, newerOf(v1))
	h.day(b)
	h.limit, h.used, h.ends, h.lowest, h.api = 60, 39, b.clock.Add(50*time.Minute), 60, 0
	if r := h.cycle(b, u); h.api != 1 || len(r.Looked) != 0 || r.Failed == "" {
		t.Fatalf("asked %d: %+v", h.api, r)
	}
	b.clock = h.ends
	if r := h.cycle(b, u); h.api != 2 || len(r.Newer) != 1 {
		t.Errorf("asked %d: %+v", h.api, r)
	}
}

// A tree that comes cut says the folders that it has, and is never taken for
// all the files of one.
func TestATreeThatComesCut(t *testing.T) {
	t.Parallel()
	h, b, u, v1 := hubWorld(t, 1, 2)
	h.cycle(b, u)
	v2 := newerOf(v1)
	v2["r00/x"]["r00s00/a.md"], v2["r00/x"]["r00s00/b.md"] = "a", "b"
	pushAll(h, v2)
	h.truncated["r00/x"], h.partial = true, true
	h.day(b)
	if r := h.cycle(b, u); r.Newer["r00s00"].Come != 2 || r.Newer["r00s00"].Change != 1 || r.Newer["r00s01"].Change != 1 {
		t.Errorf("%+v", r)
	}
}

// A skill whose folder is gone from its repository was looked at as much as any
// other: the look ends, and nothing failed.
func TestAFolderThatIsGone(t *testing.T) {
	t.Parallel()
	h, b, u, v1 := hubWorld(t, 1, 2)
	h.cycle(b, u)
	v2 := maps.Clone(v1["r00/x"])
	delete(v2, "r00s00/SKILL.md")
	h.push("r00/x", v2)
	h.day(b)
	if r := h.cycle(b, u); r.Gone["r00s00"] == "" || len(r.Gone) != 1 || r.Failed != "" || len(r.Looked) != 2 || !u.loadState().Repos["r00/x\n"].Began.IsZero() {
		t.Errorf("%+v", r)
	}
}

// What a version was found to change is of the version that is here: with
// another one here, it is looked at again.
func TestWhatWasFoundIsOfTheVersionHere(t *testing.T) {
	t.Parallel()
	h, b, u, v1 := hubWorld(t, 1, 1)
	h.cycle(b, u)
	v2 := maps.Clone(v1["r00/x"])
	v2["r00s00/a.md"] = "a"
	v3 := maps.Clone(v2)
	v3["r00s00/b.md"] = "b"
	h.push("r00/x", v2)
	h.push("r00/x", v3)
	h.day(b)
	if r := h.cycle(b, u); r.Newer["r00s00"].Come != 2 {
		t.Fatalf("%+v", r)
	}
	b.write(v2) // the owner's other machine brought the one between
	settleAll(2, b)
	u.Versions["r00s00"] = Version{Source: "r00/x", Path: "r00s00", Tree: hashOfFolder(v2, "r00s00")}
	h.day(b)
	h.rawDown = true
	if r := h.cycle(b, u); len(r.Newer) != 0 || r.Failed == "" {
		t.Errorf("what was found of another is said: %+v", r)
	}
	h.rawDown = false
	h.day(b)
	if r := h.cycle(b, u); r.Newer["r00s00"].Come != 1 {
		t.Errorf("%+v", r)
	}
}

// What is put off is so for what was asked: with the time over nothing is, and
// what it was is said as it was then.
func TestAskWithTheTimeOver(t *testing.T) {
	t.Parallel()
	now := time.Now()
	c := &treeCache{dir: filepath.Join(t.TempDir(), "trees"), gh: github.New(), st: (&Updater{State: filepath.Join(t.TempDir(), "s.json")}).loadState(), now: func() time.Time { return now }}
	over := &cycleTime{Context: t.Context(), over: make(chan struct{})}
	over.end()
	if err := c.ask(over, "k", func() error { t.Error("done with the time over"); return nil }); !errors.Is(err, context.DeadlineExceeded) || len(c.st.Off) != 0 {
		t.Errorf("%v, %+v", err, c.st.Off)
	}
	c.st.Off["k"] = newPutOff(now, time.Hour, os.ErrDeadlineExceeded)
	off := c.st.Off["k"]
	off.Why = "as it was said then"
	c.st.Off["k"] = off
	if err := c.ask(t.Context(), "k", func() error { t.Error("asked"); return nil }); why(err) != "as it was said then" {
		t.Errorf("%v", err)
	}
}

// What holds a version is said still when its files do not come to be judged
// anew, a week later.
func TestWhatHoldsItIsSaidStill(t *testing.T) {
	t.Parallel()
	for _, cause := range []string{"silent", "time"} {
		h, b, u, v1 := hubWorld(t, 1, 2)
		h.cycle(b, u)
		v2 := maps.Clone(v1["r00/x"])
		v2["r00s00/a.md"], v2["r00s00/run.sh"], v2["r00s01/b.md"], v2["r00s01/run.sh"] = "a", "echo", "b", "echo"
		h.push("r00/x", v2)
		for day := range 12 {
			h.day(b)
			if h.rawDown = cause == "silent" && day >= 3; cause == "time" && day >= 3 {
				h.most = 1
			}
			if r := h.cycle(b, u); len(r.Newer["r00s01"].Held) != 1 || !strings.HasPrefix(r.Newer["r00s01"].Waits, "held: ") {
				t.Errorf("%s, day %d: %+v", cause, day, r.Newer["r00s01"])
			}
		}
	}
}

// Of a truncated repository with many skills and a push in each hour, a version
// that is due comes, as what was pushed is nothing of it; and the commit is
// asked for once, however many are due.
func TestWhatElseWasPushedKeepsNothing(t *testing.T) {
	t.Parallel()
	const per = 45
	h, b, u, v1 := hubWorld(t, 1, per)
	h.cycle(b, u)
	u.Trusted = []string{"r00/x"}
	h.truncated["r00/x"], h.limit, h.lowest = true, 60, 60
	files := maps.Clone(v1["r00/x"])
	files["r00s44/SKILL.md"], files["r00s43/SKILL.md"] = "newer", "newer too"
	var came []string
	for hour := range 24 * 4 {
		files["README.md"] = fmt.Sprint(hour)
		h.push("r00/x", files)
		for range 2 {
			b.clock = b.clock.Add(25 * time.Minute)
			came = append(came, h.cycle(b, u).Brought...)
		}
	}
	if slices.Sort(came); !slices.Equal(came, []string{"r00s43", "r00s44"}) || h.api > 5*(per+4) || h.lowest < github.Reserve {
		t.Errorf("came %q, with %d requests, %d left at the least", came, h.api, h.lowest)
	}
}

// With many due in a look that began before, and another commit by then, that
// is asked for once, and all of them come.
func TestAnotherCommitIsAskedForOnce(t *testing.T) {
	t.Parallel()
	const per = 8
	h, b, u, v1 := hubWorld(t, 1, per)
	h.cycle(b, u)
	u.Trusted = []string{"r00/x"}
	v2 := newerOf(v1)["r00/x"]
	h.push("r00/x", v2)
	h.lie = "r00s07/SKILL.md" // so that the look does not end
	h.day(b)
	h.cycle(b, u)
	first := b.clock
	h.day(b)
	b.clock = b.clock.Add(30 * time.Minute)
	h.cycle(b, u)
	v2["README.md"] = "another commit"
	h.push("r00/x", v2)
	b.clock, h.api = first.Add(trustAfter), 0
	if r := h.cycle(b, u); h.api != 2 || len(r.Brought) != per-1 {
		t.Errorf("%d requests: %+v", h.api, r)
	}
	if kept, err := filepath.Glob(filepath.Join(filepath.Dir(u.State), "trees", "*.folders.json")); err != nil || len(kept) != 1 {
		t.Errorf("the folders of other commits are kept: %q, %v", kept, err)
	}
}

// An update that a file here kept from writing anything is dropped in a day, so
// that what its author took back meanwhile does not come; one of the owner's
// word is not.
func TestAMarkThatWroteNothing(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ word, back bool }{{false, true}, {false, false}, {true, true}} {
		h, b, u, v1 := hubWorld(t, 1, 1)
		h.cycle(b, u)
		main := filepath.Join(b.folder, "r00s00", "SKILL.md")
		if err := os.Chmod(main, 0o444); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(main, 0o600) })
		pushAll(h, newerOf(v1))
		if c.word {
			u.Asked = []string{"r00s00"}
			h.cycle(b, u)
			u.Asked = nil
		} else {
			u.Trusted = []string{"r00/x"}
			for range 3 {
				h.day(b)
				h.cycle(b, u)
			}
		}
		if mine, err := os.ReadFile(main); err != nil || string(mine) != v1["r00/x"]["r00s00/SKILL.md"] {
			t.Skip("a read-only file is written over here")
		}
		if c.back {
			pushAll(h, v1)
		}
		for range 3 {
			h.day(b)
			h.cycle(b, u)
			h.cycle(b, u)
		}
		if err := os.Chmod(main, 0o600); err != nil {
			t.Fatal(err)
		}
		came := len(h.cycle(b, u).Brought)
		if c.word != (came == 1) && c.word {
			t.Errorf("%+v: the owner's word was forgotten", c)
		}
		h.day(b) // the next look makes another mark, if the author has it still
		came += len(h.cycle(b, u).Brought)
		if comes := c.word || !c.back; (came == 1) != comes {
			t.Errorf("%+v: came %d times", c, came)
		}
	}
}

// One that did write something ends at its own version, however long that
// takes: what is here is half of it. So does one that only takes files away.
func TestAMarkThatWroteSomething(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		one   tree // beside its SKILL.md
		two   tree
		stuck string // the file in the way
	}{
		{"writes", tree{"r00s00/a.md": "a"}, tree{"r00s00/a.md": "a2", "r00s00/SKILL.md": "two"}, "SKILL.md"},
		{"takes away", tree{"r00s00/a.md": "a", "r00s00/b.md": "b"}, tree{}, "b.md"},
	} {
		h, b, u, v1 := hubWorld(t, 1, 1)
		one, two := maps.Clone(v1["r00/x"]), maps.Clone(v1["r00/x"])
		maps.Copy(one, c.one)
		maps.Copy(two, c.two)
		h.push("r00/x", one)
		b.write(one)
		settleAll(2, b)
		u.Versions["r00s00"] = Version{Source: "r00/x", Path: "r00s00", Tree: hashOfFolder(one, "r00s00")}
		u.Trusted = []string{"r00/x"}
		h.cycle(b, u)
		h.push("r00/x", two)
		stuck := filepath.Join(b.folder, "r00s00", c.stuck)
		if err := os.Chmod(stuck, 0o444); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(stuck, 0o600) })
		for day := 0; b.newMark("r00s00") == nil; day++ {
			if day == 4 {
				t.Fatalf("%s: no mark", c.name)
			}
			h.day(b)
			h.cycle(b, u)
		}
		// Half of it, as a cut leaves it.
		half := filepath.Join(b.folder, "r00s00", "a.md")
		if s, writes := c.two["r00s00/a.md"]; writes {
			if err := os.WriteFile(half, []byte(s), 0o600); err != nil {
				t.Fatal(err)
			}
		} else if err := os.Remove(half); err != nil {
			t.Fatal(err)
		}
		for range 3 {
			h.day(b)
			if r := h.cycle(b, u); len(r.Brought)+len(r.Changed) != 0 {
				t.Errorf("%s, in the way: %+v", c.name, r)
			}
		}
		if err := os.Chmod(stuck, 0o600); err != nil {
			t.Fatal(err)
		}
		if r := h.cycle(b, u); !slices.Equal(r.Brought, []string{"r00s00"}) || len(r.Changed) != 0 {
			t.Errorf("%s: %+v", c.name, r)
		}
		b.want(c.name, two)
	}
}

// A version that never comes is said in a week, though its author makes another
// every few days.
func TestOneThatNeverComesIsSaid(t *testing.T) {
	t.Parallel()
	h, b, u, v1 := hubWorld(t, 1, 1)
	h.cycle(b, u)
	v2 := maps.Clone(v1["r00/x"])
	v2["r00s00/large.bin"] = "it takes longer than a cycle"
	h.large, h.most = "large.bin", 50
	said := -1
	for day := 0; day < 20 && said < 0; day++ {
		if day%5 == 0 {
			v2["r00s00/SKILL.md"] = fmt.Sprint("version ", day)
			h.push("r00/x", v2)
		}
		for range 4 {
			b.clock = b.clock.Add(6 * time.Hour)
			if len(h.cycle(b, u).Newer) > 0 && said < 0 {
				said = day
			}
		}
	}
	if said < 7 || said > 9 {
		t.Errorf("said on day %d", said)
	}
}

// The week is of failures with none that came between, by a clock that goes on.
func TestTheWeekBeginsAgain(t *testing.T) {
	t.Parallel()
	for _, ahead := range []bool{false, true} {
		h, b, u, v1 := hubWorld(t, 1, 1)
		h.cycle(b, u)
		was := b.clock
		look := func(i int, down bool) UpdateReport {
			h.push("r00/x", tree{"r00s00/SKILL.md": fmt.Sprint("version ", i)})
			h.day(b)
			h.rawDown = down
			return h.cycle(b, u)
		}
		if ahead {
			b.clock = was.Add(365 * checkEvery)
		}
		look(0, true)
		look(1, true)
		if ahead {
			b.clock = was.Add(checkEvery)
		} else {
			look(2, false) // it came
			for range 8 {
				h.day(b)
			}
		}
		said := -1
		for i := range 10 {
			if r := look(3+i, true); len(r.Newer) > 0 && said < 0 {
				said = i
			}
		}
		if said < 6 || said > 8 {
			t.Errorf("ahead %v: said on day %d of the week that began last, of %v", ahead, said, v1)
		}
	}
}

// Two looks at one repository, by its default branch and by that branch's name,
// are at one commit: the end of one takes nothing from the other.
func TestTwoLooksAtOneCommit(t *testing.T) {
	t.Parallel()
	const per = 12
	h, b, u, v1 := hubWorld(t, 1, per)
	for i := range per / 2 {
		s := fmt.Sprintf("r00s%02d", i)
		v := u.Versions[s]
		v.Ref = "main"
		u.Versions[s] = v
	}
	h.cycle(b, u)
	h.truncated["r00/x"] = true
	files := maps.Clone(v1["r00/x"])
	files["r00s00/SKILL.md"] = "newer" // of "main", whose look goes on as its file does not come
	h.push("r00/x", files)
	h.rawDown = true
	h.day(b)
	h.cycle(b, u)
	st := u.loadState()
	s := st.Repos["r00/x\n"]
	s.Checked = b.clock.Add(-checkEvery) // and the other's is due before it ends
	st.Repos["r00/x\n"] = s
	if err := u.saveState(st, b.clock); err != nil {
		t.Fatal(err)
	}
	files["README.md"] = "another"
	h.push("r00/x", files)
	h.api = 0
	h.cycle(b, u)
	h.cycle(b, u)
	if h.api != 2+per/2 {
		t.Errorf("asked %d times", h.api)
	}
}

// Days of cycles with every fault mixed, and the rules held after each: what
// comes by itself is whole, is what its author has at that moment, has been the
// author's for two days and is not held; the reserve is left; a folder is one
// version or has a mark; and once the faults end every look ends, what may come
// came, and nothing is asked over and over. Each repository has a skill whose
// version often does not come (s01), so that its looks stay open, and one whose
// author makes versions and takes them back (s00).
func TestDaysWithEveryFault(t *testing.T) {
	t.Parallel()
	seeds := 3
	if v := os.Getenv("RUKI_SEEDS"); v != "" { // for more of them, by hand
		_, _ = fmt.Sscan(v, &seeds)
	}
	for seed := range seeds {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			everyFault(t, uint64(seed))
		})
	}
}

func everyFault(t *testing.T, seed uint64) {
	rnd := rand.New(rand.NewPCG(seed, 53))
	h, b, u, v1 := hubWorld(t, 2, 2)
	u.Trusted = []string{"r00/x", "r01/x"}
	names := []string{"r00s00", "r00s01", "r01s00", "r01s01"}
	repoOf := func(s string) string { return s[:3] + "/x" }
	now, all, since := map[string]tree{}, map[string]map[string]tree{}, map[string]time.Time{}
	push := func(repo string, files tree) {
		now[repo] = files
		h.push(repo, files)
		for _, s := range names {
			if repoOf(s) != repo {
				continue
			}
			v := hashOfFolder(files, s)
			if all[s] == nil {
				all[s] = map[string]tree{}
			}
			all[s][v] = below(files, s)
			if k := s + v; since[k].IsZero() {
				since[k] = b.clock
			}
		}
	}
	for repo, files := range v1 {
		push(repo, maps.Clone(files))
	}
	h.cycle(b, u)
	h.limit, h.lowest = 60, 60
	ro := ""
	free := func() {
		if ro != "" {
			_ = os.Chmod(ro, 0o600)
			ro = ""
		}
	}
	t.Cleanup(free)
	brought, marked, kept, open, back := 0, 0, 0, 0, 0
	cycle := func(when string) UpdateReport {
		marks := map[string]bool{}
		for _, s := range names {
			marks[s] = b.newMark(s) != nil
		}
		r := h.cycle(b, u)
		for _, s := range r.Brought {
			brought++
			if marks[s] {
				back++
				continue // it ends at its own version: TestAMarkThatWroteNothing
			}
			v := r.Records[s].Tree
			if v != hashOfFolder(now[repoOf(s)], s) {
				t.Errorf("%s: %s came, and its author does not have it now", when, s)
			}
			if d := b.clock.Sub(since[s+v]); d < trustAfter {
				t.Errorf("%s: %s came %v after it was first pushed", when, s, d)
			}
			if _, runs := all[s][v]["run.sh"]; runs {
				t.Errorf("%s: %s came, and it is held", when, s)
			}
		}
		has := b.has()
		for _, s := range names {
			if b.newMark(s) != nil {
				marked++
				continue
			}
			mine := below(has, s)
			maps.DeleteFunc(mine, func(p, _ string) bool { return strings.HasSuffix(p, "/") })
			if !slices.ContainsFunc(slices.Collect(maps.Values(all[s])), func(f tree) bool { return maps.Equal(f, mine) }) {
				t.Errorf("%s: %s is no version, and has no mark: %v", when, s, mine)
			}
		}
		if h.lowest < 19 {
			t.Errorf("%s: %d left of the hour", when, h.lowest)
		}
		if in, _ := os.ReadDir(filepath.Join(filepath.Dir(u.State), "came")); len(in) > 0 {
			kept++
		}
		for _, s := range u.loadState().Repos {
			if !s.Began.IsZero() {
				open++
			}
		}
		if len(r.Brought) > 0 {
			b.run()
		}
		return r
	}
	for i := range 130 {
		for _, repo := range []string{"r00/x", "r01/x"} {
			next, s := maps.Clone(now[repo]), repo[:3]
			switch n := rnd.IntN(100); {
			case n < 5:
				next[s+"s00/SKILL.md"] = fmt.Sprint("version ", i)
				for k := range rnd.IntN(5) {
					next[fmt.Sprintf("%ss00/ref/%d.md", s, k)] = fmt.Sprint(i, k)
				}
			case n < 9: // taken back
				maps.DeleteFunc(next, func(p, _ string) bool { return strings.HasPrefix(p, s+"s00/") })
				next[s+"s00/SKILL.md"] = v1[repo][s+"s00/SKILL.md"]
			case n < 12:
				next[s+"s01/SKILL.md"] = fmt.Sprint("version ", i)
			case n < 14:
				next[s+"s00/run.sh"] = fmt.Sprint("echo ", i)
			case n < 22:
				next["README.md"] = fmt.Sprint(i)
			default:
				continue
			}
			push(repo, next)
		}
		if rnd.IntN(8) == 0 {
			h.mu.Lock()
			h.rawDown, h.cut, h.fail, h.lie, h.most = false, "", "", "s01/SKILL.md", 0
			switch rnd.IntN(12) {
			case 0:
				h.rawDown = true
			case 1:
				h.cut = "/repos/r00/x/commits"
			case 2:
				h.fail = "/git/trees/"
			case 3, 4, 5:
				h.most = 1 + rnd.IntN(3)
			case 6:
				h.truncated["r01/x"] = true
			case 7:
				h.lie = ""
			}
			h.mu.Unlock()
		}
		if n := rnd.IntN(12); n == 0 {
			free()
			ro = filepath.Join(b.folder, names[2*rnd.IntN(2)], "SKILL.md")
			_ = os.Chmod(ro, 0o444)
		} else if n < 3 {
			free()
		}
		b.clock = b.clock.Add(time.Duration(rnd.IntN(5*60)) * time.Minute)
		cycle(fmt.Sprintf("seed %d, cycle %d", seed, i))
	}
	free()
	h.mu.Lock()
	h.rawDown, h.cut, h.fail, h.lie, h.most = false, "", "", "", 0
	h.mu.Unlock()
	for range 48 { // the faults end: four days
		b.clock = b.clock.Add(115 * time.Minute)
		cycle(fmt.Sprintf("seed %d, after", seed))
	}
	h.mu.Lock()
	h.api, h.raw = 0, 0
	h.mu.Unlock()
	for range 24 { // and two quiet ones
		b.clock = b.clock.Add(115 * time.Minute)
		if r := cycle(fmt.Sprintf("seed %d, quiet", seed)); r.Failed != "" {
			t.Errorf("seed %d: failing still: %s", seed, r.Failed)
		}
	}
	if h.api > 2*2 {
		t.Errorf("seed %d: two quiet days asked %d", seed, h.api)
	}
	st := u.loadState()
	for k, s := range st.Repos {
		if !s.Began.IsZero() {
			t.Errorf("seed %d: a look that does not end: %q %+v", seed, k, s)
		}
	}
	if len(st.Off)+len(st.Pause) > 0 {
		t.Errorf("seed %d: put off for good: %+v %+v", seed, st.Off, st.Pause)
	}
	for _, s := range names {
		head := hashOfFolder(now[repoOf(s)], s)
		if _, runs := all[s][head]["run.sh"]; u.Versions[s].Tree != head && !runs {
			t.Errorf("seed %d: %s never came, though nothing holds it: %+v", seed, s, st.Seen[s])
		}
		if b.newMark(s) != nil {
			t.Errorf("seed %d: %s has a mark still", seed, s)
		}
	}
	t.Logf("seed %d: brought %d, of them %d by a mark that was there; cycles with a mark %d, with contents kept %d; looks left open %d", seed, brought, back, marked, kept, open)
}

// newMark is the mark of the update of a skill, nil for none.
func (b *box) newMark(name string) *Updating {
	data, err := os.ReadFile(b.memory)
	if err != nil {
		b.t.Fatal(err)
	}
	var m struct {
		Skills map[string]struct {
			Updating *Updating `json:"updating"`
		} `json:"skills"`
	}
	if err := json.Unmarshal(data, &m); err != nil {
		b.t.Fatal(err)
	}
	return m.Skills[name].Updating
}

// A file that the new version has no more, and that somebody wrote here while
// the update waited, is theirs: it stays.
func TestWhatSomebodyWroteMeanwhileStays(t *testing.T) {
	t.Parallel()
	h, b, u, v1 := hubWorld(t, 1, 1)
	one := maps.Clone(v1["r00/x"])
	one["r00s00/b.md"], one["r00s00/c.md"] = "b", "c"
	h.push("r00/x", one)
	b.write(one)
	settleAll(2, b)
	u.Versions["r00s00"] = Version{Source: "r00/x", Path: "r00s00", Tree: hashOfFolder(one, "r00s00")}
	u.Trusted = []string{"r00/x"}
	h.cycle(b, u)
	h.push("r00/x", tree{"r00s00/SKILL.md": "two"})
	main := filepath.Join(b.folder, "r00s00", "SKILL.md")
	if err := os.Chmod(main, 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(main, 0o600) })
	for day := 0; b.newMark("r00s00") == nil; day++ {
		if day == 4 {
			t.Fatal("no mark")
		}
		h.day(b)
		h.cycle(b, u)
	}
	b.write(tree{"r00s00/b.md": "mine by now"})
	if err := os.Chmod(main, 0o600); err != nil {
		t.Fatal(err)
	}
	if r := h.cycle(b, u); !slices.Equal(r.Brought, []string{"r00s00"}) {
		t.Errorf("%+v", r)
	}
	b.want("what somebody wrote", tree{"r00s00/SKILL.md": "two", "r00s00/b.md": "mine by now"})
}
