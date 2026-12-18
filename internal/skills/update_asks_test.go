package skills

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// What GitHub is asked over many cycles, counted. Found on the first evening of
// the real thing (design 50, "Once it was on"): the cycle runs every five
// minutes, and what no test looked at was the second of them.

// many is a laptop with the skills s0 to s(n-1) as the author's first version
// has them, none judged yet.
func many(t *testing.T, n int) (a *author, laptop *box, u *Updater, v1 tree) {
	t.Helper()
	a, v1 = newAuthor(t), tree{}
	versions := map[string]Version{}
	for i := range n {
		v1[fmt.Sprintf("s%d/SKILL.md", i)] = fmt.Sprint("one ", i)
	}
	a.push(v1)
	for i := range n {
		name := fmt.Sprintf("s%d", i)
		versions[name] = Version{Source: repo, Path: name, Tree: hashOfFolder(v1, name)}
	}
	a.resetIn = time.Hour
	laptop, pc := two(t)
	laptop.write(v1)
	settleAll(2, laptop, pc)
	u = laptop.updater(a, a.serve(), versions)
	return a, laptop, u, v1
}

// cycles runs the updater as the scheduled task does, every five minutes, and
// returns the last report and how many requests each cycle made.
func cycles(laptop *box, a *author, u *Updater, n int) (last UpdateReport, asked []int) {
	for range n {
		was := a.asked
		laptop.clock = laptop.clock.Add(4 * time.Minute) // and one that update adds
		a.turn()
		last = laptop.update(u)
		a.turn()
		for name, v := range last.Records {
			u.Versions[name] = v
		}
		asked = append(asked, a.asked-was)
	}
	return last, asked
}

func sum(ns []int) (out int) {
	for _, n := range ns {
		out += n
	}
	return out
}

// A day of cycles asks for each thing once: a skill whose repository moved, or
// whose version is gone, as much as any other.
func TestADayOfCyclesAsksOnce(t *testing.T) {
	t.Parallel()
	a, laptop, u, v1 := many(t, 2)
	laptop.write(tree{"m/SKILL.md": "moved", "g/SKILL.md": "gone"})
	settleAll(2, laptop)
	u.Versions["m"] = Version{Source: "moved/one", Path: "m", Tree: strings.Repeat("a", 40)}
	u.Versions["g"] = Version{Source: repo, Path: "g", Tree: strings.Repeat("b", 40)}
	a.asked = 0
	r, asked := cycles(laptop, a, u, 12*24-1)
	// Four versions, the repository's commit and its tree.
	if n := sum(asked); n != 6 || asked[0] != 6 {
		t.Errorf("a day asked %d times, %d in the first cycle", n, asked[0])
	}
	if r.Gone["m"] == "" || r.Gone["g"] == "" || r.Failed != "" {
		t.Errorf("what is gone is said in every cycle: %+v", r)
	}
	a.push(v1)
	if _, asked := cycles(laptop, a, u, 12); sum(asked) != 3 {
		t.Errorf("the next day asked %v: the two that are gone and the commit", asked)
	}
	u.Asked = []string{"m"}
	if _, asked := cycles(laptop, a, u, 1); asked[0] != 1 {
		t.Errorf("at the owner's word: %v", asked)
	}
}

// One look at a repository says all of its skills: the tree that comes whole has
// the files of each.
func TestOneLookSaysEverySkill(t *testing.T) {
	t.Parallel()
	const n = 8
	a, laptop, u, v1 := many(t, n)
	v2 := tree{}
	for k := range v1 {
		v2[k] = "two"
	}
	a.push(v2)
	a.asked = 0
	r, asked := cycles(laptop, a, u, 1)
	if len(r.Newer) != n || r.Failed != "" {
		t.Errorf("%+v", r)
	}
	if asked[0] != n+2 { // the versions here, the commit and its tree
		t.Errorf("asked %d times", asked[0])
	}
}

// Within the reserve nothing is asked until the hour ends, though each cycle is
// a process of its own; then it goes on where it was.
func TestNothingIsAskedUntilTheHourEnds(t *testing.T) {
	t.Parallel()
	const n = 6
	a, laptop, u, _ := many(t, n)
	a.asked, a.left, a.resetIn = 0, 23, 22*time.Minute
	client := func() { c := a.serve(); u.GitHub = c }
	var asked []int
	for i := range 6 {
		client()
		if i == 5 {
			a.left, a.resetIn = 60, time.Hour
		}
		r, now := cycles(laptop, a, u, 1)
		asked = append(asked, now...)
		if i < 5 && (r.Failed == "" || len(r.Looked) != 0) || i == 5 && (r.Failed != "" || len(r.Looked) != n) {
			t.Errorf("cycle %d: %+v", i, r)
		}
	}
	// 23 to 20 in the first cycle, and nothing more for 22 minutes.
	if fmt.Sprint(asked) != "[3 0 0 0 0 5]" {
		t.Errorf("asked %v", asked)
	}
}

// With GitHub out of reach one request tells it, and no other is made for a
// while; but the owner's word is tried at once.
func TestGitHubOutOfReachIsLeftAlone(t *testing.T) {
	t.Parallel()
	a, laptop, u, _ := many(t, 4)
	a.asked, a.down = 0, true
	r, asked := cycles(laptop, a, u, 4)
	if sum(asked) != 1 || !strings.Contains(r.Failed, "did not answer") {
		t.Errorf("asked %v: %+v", asked, r)
	}
	u.Asked = []string{"s1"}
	if _, asked := cycles(laptop, a, u, 1); asked[0] != 1 {
		t.Errorf("at the owner's word: %v", asked)
	}
	// What answers at the owner's word answers the next cycle too.
	a.down, u.Asked = false, []string{"s2"}
	if r, _ := cycles(laptop, a, u, 1); len(r.Judged) != 1 || r.Failed == "" {
		t.Errorf("the one that was asked for: %+v", r)
	}
	u.Asked = nil
	if r, _ := cycles(laptop, a, u, 1); !slices.Equal(r.Judged, []string{"s2", "s3"}) {
		t.Errorf("the next cycle: %+v", r)
	}
	a.down, u.Asked = false, nil
	if r, _ := cycles(laptop, a, u, 9); len(r.Judged) != 4 || r.Failed != "" {
		t.Errorf("once it answers: %+v", r)
	}
	if st := u.loadState(); len(st.Pause)+len(st.Off) != 0 {
		t.Errorf("still put off: %+v", st)
	}
}

// A look that the limit cuts goes on once the hour ends, and not a day later.
func TestALookThatIsCutGoesOn(t *testing.T) {
	t.Parallel()
	const n = 4
	a, laptop, u, v1 := many(t, n)
	cycles(laptop, a, u, 1)
	v2 := tree{}
	for k := range v1 {
		v2[k] = "two"
	}
	a.push(v2)
	a.truncated = true // so that each skill is a request
	laptop.clock = laptop.clock.Add(checkEvery)
	a.asked, a.left, a.resetIn = 0, 24, 8*time.Minute
	r, _ := cycles(laptop, a, u, 1)
	if len(r.Newer) == n || r.Failed == "" {
		t.Fatalf("not cut: %+v", r)
	}
	a.left, a.resetIn = 60, time.Hour
	if r, _ = cycles(laptop, a, u, 2); r.Failed != "" {
		t.Errorf("%+v", r)
	}
	st := u.loadState()
	if len(st.Seen) != n {
		t.Errorf("seen %d of %d", len(st.Seen), n)
	}
	if a.asked != 2+n { // the commit, its tree, and each folder, once
		t.Errorf("asked %d times", a.asked)
	}
}

// A version that waits is fetched once, and not at each look while it waits.
func TestWhatWaitsIsFetchedOnce(t *testing.T) {
	t.Parallel()
	a, laptop, u, v1 := many(t, 3)
	u.Trusted = nil
	v2 := tree{}
	for k := range v1 {
		v2[k] = "two " + k
	}
	a.push(v2)
	for day := range 7 {
		r, _ := cycles(laptop, a, u, 1)
		if len(r.Newer) != 3 || r.Newer["s1"].Change != 1 || r.Newer["s1"].Waits != "brought at the owner's word" {
			t.Errorf("day %d: %+v", day, r)
		}
		laptop.clock = laptop.clock.Add(checkEvery)
	}
	if a.fetched != 3 {
		t.Errorf("fetched %d files", a.fetched)
	}
	// A week later it is judged anew: this program may judge otherwise by then.
	if cycles(laptop, a, u, 1); a.fetched != 6 {
		t.Errorf("fetched %d files in a week", a.fetched)
	}
	// Trusted from now on, it comes, judged anew too.
	u.Trusted, laptop.clock = []string{repo}, laptop.clock.Add(checkEvery)
	if r, _ := cycles(laptop, a, u, 1); len(r.Brought) != 3 || a.fetched < 9 {
		t.Errorf("fetched %d: %+v", a.fetched, r)
	}
}

// A limit of the files' host alone, or its silence, does not keep the
// repositories from being looked at.
func TestTheFilesHostAlone(t *testing.T) {
	t.Parallel()
	const n = 6
	a, laptop, u, v1 := many(t, n)
	cycles(laptop, a, u, 1)
	v2 := tree{}
	for k, s := range v1 {
		v2[k] = s
	}
	v2["s0/SKILL.md"], v2["s1/SKILL.md"] = "two", "two!"
	a.push(v2)
	laptop.clock = laptop.clock.Add(checkEvery)
	a.rawDown = true
	r, _ := cycles(laptop, a, u, 1)
	if len(r.Looked) != n-2 || r.Failed != "GitHub did not answer" || a.fetched != 1 {
		t.Errorf("fetched %d: %+v", a.fetched, r)
	}
	a.asked = 0
	cycles(laptop, a, u, 24) // two hours
	if a.asked > 8 || a.fetched > 8 {
		t.Errorf("in two hours: asked %d, fetched %d", a.asked, a.fetched)
	}
	a.rawDown = false
	laptop.clock = laptop.clock.Add(checkEvery)
	if r, _ := cycles(laptop, a, u, 1); len(r.Newer) != 2 || r.Failed != "" {
		t.Errorf("once it answers: %+v", r)
	}
}

// A tree that GitHub never answers for takes one cycle's time, and not that of
// every cycle: the others are judged in the next.
func TestOneThatNeverAnswersIsPutOff(t *testing.T) {
	t.Parallel()
	a, laptop, u, v1 := many(t, 4)
	a.slow = hashOfFolder(v1, "s0")
	cycle := func(most time.Duration) (r UpdateReport) {
		laptop.clock = laptop.clock.Add(5 * time.Minute)
		ctx, stop := context.WithTimeout(t.Context(), most)
		defer stop()
		a.turn()
		r, err := u.Run(ctx, laptop.newTurn())
		a.turn()
		if err != nil && ctx.Err() == nil {
			t.Fatal(err)
		}
		for name, v := range r.Records {
			u.Versions[name] = v
		}
		return r
	}
	if r := cycle(3 * time.Second); len(r.Judged) != 0 || r.Failed == "" {
		t.Errorf("the first: %+v", r)
	}
	if r := cycle(time.Minute); len(r.Judged) != 3 || len(r.Looked) != 3 {
		t.Errorf("the second: %+v", r)
	}
	waits := u.loadState().Off[repo+"\n"+a.slow].Wait
	laptop.clock = laptop.clock.Add(waits)
	cycle(3 * time.Second)
	if again := u.loadState().Off[repo+"\n"+a.slow].Wait; again != 2*waits || waits < retryAfter {
		t.Errorf("put off %v, then %v", waits, again)
	}
	a.slow = ""
	laptop.clock = laptop.clock.Add(2 * waits)
	if r := cycle(time.Minute); u.Versions["s0"].Sum == "" || r.Failed != "" {
		t.Errorf("once it answers: %+v", r)
	}
}

// A clock that went back does not keep GitHub from being asked for as long as
// it had gone ahead.
func TestAClockThatWentBackAsksAgain(t *testing.T) {
	t.Parallel()
	a, laptop, u, _ := many(t, 2)
	was := laptop.clock
	laptop.clock = was.Add(3 * 365 * 24 * time.Hour)
	u.Versions["s1"] = Version{Source: repo, Path: "s1", Tree: strings.Repeat("b", 40)}
	a.left = 23 // two versions, the commit, and the limit
	if r, _ := cycles(laptop, a, u, 1); r.Failed == "" || r.Gone["s1"] == "" {
		t.Fatalf("not limited: %+v", r)
	}
	a.left, a.asked, laptop.clock = 60, 0, was
	if r, asked := cycles(laptop, a, u, 1); r.Failed != "" || len(r.Looked) != 1 || asked[0] < 3 {
		t.Errorf("asked %v: %+v", asked, r)
	}
}

// When the API says that it was asked too much, it is left alone for as long as
// it says, and what was asked is not put off for longer.
func TestAskedTooMuch(t *testing.T) {
	t.Parallel()
	a, laptop, u, _ := many(t, 3)
	a.asked, a.tooMany = 0, true
	if _, asked := cycles(laptop, a, u, 2); sum(asked) != 1 {
		t.Errorf("asked %v", asked)
	}
	if st := u.loadState(); len(st.Off) != 0 || len(st.Pause) != 1 {
		t.Errorf("%+v", st)
	}
	a.tooMany = false
	if r, _ := cycles(laptop, a, u, 1); len(r.Judged) != 3 || len(r.Looked) != 3 || r.Failed != "" {
		t.Errorf("once it may: %+v", r)
	}
}

// A look that cannot end for a while, as the files' host is silent or the
// repository's tree never reads, does not ask in each cycle what the author has.
func TestALookThatCannotEndAsksOnce(t *testing.T) {
	t.Parallel()
	for _, cause := range []string{"files", "tree"} {
		t.Run(cause, func(t *testing.T) {
			t.Parallel()
			const n = 12
			a, laptop, u, v1 := many(t, n)
			cycles(laptop, a, u, 1)
			v2 := tree{}
			for k := range v1 {
				v2[k] = "two " + k
			}
			a.push(v2)
			laptop.clock = laptop.clock.Add(checkEvery)
			if a.asked, a.fetched = 0, 0; cause == "files" {
				a.rawDown = true
			} else {
				a.odd = a.head
			}
			cycles(laptop, a, u, 6*12)
			// The commit and its tree; or the commit and the tree tried again, after
			// 40 minutes, 80 and 160.
			if most := map[string]int{"files": 2, "tree": 5}[cause]; a.asked > most || a.fetched > 12 {
				t.Errorf("in six hours: asked %d, fetched %d", a.asked, a.fetched)
			}
			a.rawDown, a.odd = false, ""
			var r UpdateReport
			for range 19 {
				laptop.clock = laptop.clock.Add(55 * time.Minute)
				r, _ = cycles(laptop, a, u, 1)
			}
			if len(u.loadState().Seen) != n || r.Failed != "" {
				t.Errorf("a day later: %d seen: %+v", len(u.loadState().Seen), r)
			}
		})
	}
}

// An update that was cut half way and cannot end is tried in each cycle for an
// hour, as a file in use is free again before long, and then less and less.
func TestAnUpdateThatCannotEndIsTriedLess(t *testing.T) {
	t.Parallel()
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
	u.Asked, a.lies = nil, map[string]string{"x/SKILL.md": "not what its tree says"}
	a.fetched = 0
	if r, _ := cycles(laptop, a, u, 11); a.fetched < 11 || r.Failed == "" {
		t.Errorf("in the first hour: fetched %d: %+v", a.fetched, r)
	}
	a.fetched = 0
	if r, _ := cycles(laptop, a, u, 6*12); a.fetched > 5*3 || a.fetched == 0 || r.Failed != "GitHub's answer did not read" {
		t.Errorf("in six hours more: fetched %d: %+v", a.fetched, r)
	}
	a.lies = nil
	laptop.clock = laptop.clock.Add(6 * time.Hour)
	if r, _ := cycles(laptop, a, u, 1); !slices.Equal(r.Brought, []string{"x"}) {
		t.Errorf("once it can: %+v", r)
	}
	laptop.want("whole", v2)
}

// Neither the person's own stop nor having no connection puts off what was
// being asked: the next cycle asks for it.
func TestAStopPutsNothingOff(t *testing.T) {
	t.Parallel()
	a, laptop, u, v1 := many(t, 2)
	a.slow = hashOfFolder(v1, "s0")
	ctx, stop := context.WithCancel(t.Context())
	time.AfterFunc(300*time.Millisecond, stop)
	a.turn()
	if _, err := u.Run(ctx, laptop.newTurn()); err != nil {
		t.Fatal(err)
	}
	a.turn()
	if st := u.loadState(); len(st.Off)+len(st.Pause) != 0 {
		t.Errorf("stopped by the person: %+v", st)
	}
	nobody := httptest.NewServer(http.NotFoundHandler())
	nobody.Close()
	was := u.GitHub.API
	u.GitHub.API = nobody.URL
	r, _ := cycles(laptop, a, u, 1)
	if st := u.loadState(); len(st.Off) != 0 || len(st.Pause) != 1 || r.Failed != "GitHub did not answer" {
		t.Errorf("with no connection: %+v, %+v", st, r)
	}
	u.GitHub.API, a.slow = was, ""
	if r, _ := cycles(laptop, a, u, 7); len(r.Judged) != 2 || r.Failed != "" {
		t.Errorf("with one again: %+v", r)
	}
}

// What was put off is remembered for a day more, so that it is put off for
// longer if it fails again, and then forgotten.
func TestWhatWasPutOffIsForgotten(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC)
	u := &Updater{State: filepath.Join(t.TempDir(), "state.json")}
	st := u.loadState()
	for name, until := range map[string]time.Duration{"put off": time.Hour, "lately": -23 * time.Hour, "long ago": -25 * time.Hour, "by another clock": 25 * time.Hour} {
		st.Off[name] = putOff{Until: now.Add(until), Wait: time.Hour, Why: "it"}
	}
	if err := u.saveState(st, now); err != nil {
		t.Fatal(err)
	}
	if got := slices.Sorted(maps.Keys(u.loadState().Off)); !slices.Equal(got, []string{"lately", "put off"}) {
		t.Errorf("%q", got)
	}
}

// Nor does a look that ended, or that began, with the clock ahead keep the
// author from being looked at until that day comes.
func TestALookOfAnotherClockAsksAgain(t *testing.T) {
	t.Parallel()
	for _, whole := range []bool{true, false} {
		a, laptop, u, v1 := many(t, 2)
		cycles(laptop, a, u, 1)
		was := laptop.clock
		laptop.clock = was.Add(3 * 365 * 24 * time.Hour)
		a.rawDown = !whole
		v2 := tree{}
		for k := range v1 {
			v2[k] = "two " + k
		}
		a.push(v2)
		cycles(laptop, a, u, 1)
		if seen := u.loadState().Repos[repo+"\n"]; seen.Began.IsZero() != whole {
			t.Fatalf("whole %v: %+v", whole, seen)
		}
		v2["s0/SKILL.md"] = "three"
		a.push(v2)
		laptop.clock, a.rawDown = was, false
		if !whole {
			laptop.clock = was.Add(checkEvery) // the last that ended was of the day before
		}
		if r, _ := cycles(laptop, a, u, 1); r.Newer["s0"].Tree != hashOfFolder(v2, "s0") {
			t.Errorf("whole %v: %+v", whole, r)
		}
	}
}
