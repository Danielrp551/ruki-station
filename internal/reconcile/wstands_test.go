package reconcile

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"
)

// standsOn is how the zips stand on w, and only those; had is what each held
// when it was last alike, by path.
func standsOn(t *testing.T, w wstation, had ...map[string]string) map[string]Stand {
	t.Helper()
	was := map[string]Known{}
	for _, m := range had {
		for p, text := range m {
			sum := sha256.Sum256([]byte(text))
			was[p] = Known{Alike: hex.EncodeToString(sum[:])}
		}
	}
	disk := map[string]string{}
	for p, text := range w.files(t) {
		if strings.HasPrefix(p, "skills/packed/") {
			sum := sha256.Sum256([]byte(text))
			disk[p] = hex.EncodeToString(sum[:])
		}
	}
	got, err := Stands(w.Identity, w.State, "skills/packed", disk, was)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func wantStands(t *testing.T, when string, w wstation, want map[string]Stand) {
	t.Helper()
	if got := standsOn(t, w); !maps.Equal(got, want) {
		t.Errorf("%s: %v, want %v", when, got, want)
	}
}

const packedX = "skills/packed/x.zip"

// skillStations are two machines of a config group that has a declaration, as
// every one does: one whose every file went would wait for that alone.
func skillStations(t *testing.T) (laptop, pc wstation) {
	t.Helper()
	laptop, pc = configStations(t)
	laptop.put(t, "skills/locked.json", "{}\n")
	laptop.cycle(t)
	pc.cycle(t)
	return laptop, pc
}

// What the group says of a path, through all that can become of it, is told
// apart from what the disk holds.
func TestHowAPathStands(t *testing.T) {
	t.Parallel()
	laptop, pc := skillStations(t)
	laptop.put(t, "skills/packed-not/a.zip", "another folder's")
	laptop.cycle(t)
	wantStands(t, "nothing there", laptop, map[string]Stand{})

	laptop.put(t, packedX, "one")
	wantStands(t, "made, not sent", laptop, map[string]Stand{packedX: {}})
	laptop.cycle(t)
	wantStands(t, "sent", laptop, map[string]Stand{packedX: {Taken: TakenFile, Settled: true}})
	wantStands(t, "sent, not arrived", pc, map[string]Stand{})
	pc.cycle(t)
	wantStands(t, "arrived", pc, map[string]Stand{packedX: {Taken: TakenFile, Settled: true}})

	pc.put(t, packedX, "two")
	wantStands(t, "changed, not sent", pc, map[string]Stand{packedX: {Taken: TakenFile}})
	pc.cycle(t)
	wantStands(t, "changed and sent", pc, map[string]Stand{packedX: {Taken: TakenFile, Settled: true}})
	laptop.cycle(t)

	laptop.remove(t, packedX)
	wantStands(t, "gone, not sent", laptop, map[string]Stand{packedX: {Taken: TakenFile}})
	laptop.cycle(t)
	wantStands(t, "deleted", laptop, map[string]Stand{packedX: {Taken: TakenGone, Settled: true}})
	pc.cycle(t)
	wantStands(t, "deleted there", pc, map[string]Stand{packedX: {Taken: TakenGone, Settled: true}})

	pc.put(t, packedX, "again")
	wantStands(t, "made again, not sent", pc, map[string]Stand{packedX: {Taken: TakenGone}})

	if _, err := Stands(pc.Identity, pc.State, "skills/packed", map[string]string{packedX: "abc"}, nil); err == nil {
		t.Error("a hash that is none was taken")
	}
	if _, err := Stands(pc.Identity, t.TempDir(), "skills/packed", nil, nil); err == nil {
		t.Error("with no state, all was said to be new")
	}
}

// A path gone from the root that nobody answers for is not deleted: it stays
// on every machine, is said, and is put back as it was.
func TestWhatIsLostInTheRootIsNotDeleted(t *testing.T) {
	t.Parallel()
	laptop, pc := skillStations(t)
	y := "skills/packed/y.zip"
	laptop.put(t, packedX, "x")
	laptop.put(t, y, "y")
	laptop.cycle(t)
	pc.cycle(t)

	laptop.remove(t, packedX)
	laptop.remove(t, y)
	p := laptop.policy()
	var asked []string
	p.Deletes = func(path string, _ func([sha256.Size]byte) bool) bool { asked = append(asked, path); return path == y }
	for i := range 2 {
		r, err := WorkspaceCycle(ctx, laptop.Machine, p)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(r.Lost, []string{packedX}) || !slices.Contains(r.Frozen, packedX) || r.Published != 1-i {
			t.Errorf("cycle %d: lost %v, frozen %v, published %d", i, r.Lost, r.Frozen, r.Published)
		}
	}
	if !slices.Equal(asked, []string{packedX, y, packedX}) {
		t.Errorf("asked of %v", asked)
	}
	pc.cycle(t)
	if got := pc.files(t); got[packedX] != "x" || got[y] != "" {
		t.Errorf("the PC holds %v", got)
	}

	if err := PutBack(ctx, laptop.Machine, restorePolicy(laptop), packedX); err != nil {
		t.Fatal(err)
	}
	wantStands(t, "put back", laptop, map[string]Stand{packedX: {Taken: TakenFile, Settled: true}, y: {Taken: TakenGone, Settled: true}})
	if r, err := WorkspaceCycle(ctx, laptop.Machine, p); err != nil || r.Published != 0 || len(r.Lost) != 0 {
		t.Errorf("after it: %+v, %v", r, err)
	}
	if err := PutBack(ctx, laptop.Machine, restorePolicy(laptop), packedX); !errors.Is(err, ErrRestore) {
		t.Errorf("over a file that is there: %v", err)
	}
}

// A deletion that another machine published is taken in, whoever lost the
// file here: nobody is asked of it.
func TestADeletionThatArrivesIsNotAsked(t *testing.T) {
	t.Parallel()
	laptop, pc := skillStations(t)
	laptop.put(t, packedX, "x")
	laptop.cycle(t)
	pc.cycle(t)
	laptop.remove(t, packedX)
	laptop.cycle(t)
	pc.remove(t, packedX)
	p := pc.policy()
	p.Deletes = func(path string, _ func([sha256.Size]byte) bool) bool { t.Errorf("asked of %s", path); return false }
	if r, err := WorkspaceCycle(ctx, pc.Machine, p); err != nil || len(r.Lost) != 0 {
		t.Errorf("%+v, %v", r, err)
	}
	wantStands(t, "deleted", pc, map[string]Stand{packedX: {Taken: TakenGone, Settled: true}})
}

// The half of a rename is asked of as any: two skills of one content are no
// rename.
func TestALostPathIsNoRename(t *testing.T) {
	t.Parallel()
	laptop, pc := skillStations(t)
	laptop.put(t, packedX, "same")
	laptop.cycle(t)
	pc.cycle(t)
	laptop.remove(t, packedX)
	laptop.put(t, "skills/packed/z.zip", "same")
	p := laptop.policy()
	p.Deletes = func(string, func([sha256.Size]byte) bool) bool { return false }
	if r, err := WorkspaceCycle(ctx, laptop.Machine, p); err != nil || !slices.Equal(r.Lost, []string{packedX}) {
		t.Errorf("%+v, %v", r, err)
	}
	pc.cycle(t)
	if got := pc.files(t); got[packedX] != "same" || got["skills/packed/z.zip"] != "same" {
		t.Errorf("the PC holds %v", got)
	}
}

// What was deleted comes back as it last was, on every machine, and what the
// group never had does not.
func TestADeletedPathIsPutBack(t *testing.T) {
	t.Parallel()
	laptop, pc := skillStations(t)
	laptop.put(t, packedX, "one")
	laptop.cycle(t)
	laptop.put(t, packedX, "two")
	laptop.cycle(t)
	laptop.remove(t, packedX)
	laptop.cycle(t)
	pc.cycle(t)
	if err := PutBack(ctx, pc.Machine, restorePolicy(pc), packedX); err != nil {
		t.Fatal(err)
	}
	pc.cycle(t)
	laptop.cycle(t)
	for name, w := range map[string]wstation{"laptop": laptop, "pc": pc} {
		if got := w.files(t)[packedX]; got != "two" {
			t.Errorf("%s holds %q", name, got)
		}
	}
	if err := PutBack(ctx, pc.Machine, restorePolicy(pc), "skills/packed/none.zip"); !errors.Is(err, ErrRestore) {
		t.Errorf("one that never was: %v", err)
	}
	if err := PutBack(ctx, pc.Machine, restorePolicy(pc), "skills/.env"); !errors.Is(err, ErrRestore) {
		t.Errorf("one that is held here: %v", err)
	}
}

// A file that was damaged in the root is not published: every machine keeps
// what the group has, and it is put back. One that is as it should be goes.
func TestWhatIsDamagedInTheRootIsNotPublished(t *testing.T) {
	t.Parallel()
	laptop, pc := skillStations(t)
	y := "skills/packed/y.zip"
	laptop.put(t, packedX, "x")
	laptop.put(t, y, "y")
	laptop.cycle(t)
	pc.cycle(t)
	laptop.put(t, packedX, "\x00\x00\x00")
	laptop.put(t, y, "y2")
	laptop.put(t, "skills/packed/new.zip", "\x00")
	p := laptop.policy()
	p.Puts = func(path string) bool { return laptop.files(t)[path][0] != 0 }
	r, err := WorkspaceCycle(ctx, laptop.Machine, p)
	if err != nil || !slices.Equal(r.Lost, []string{"skills/packed/new.zip", packedX}) || r.Published != 1 {
		t.Errorf("%+v, %v", r, err)
	}
	pc.cycle(t)
	if got := pc.files(t); got[packedX] != "x" || got[y] != "y2" || got["skills/packed/new.zip"] != "" {
		t.Errorf("the PC holds %v", got)
	}
	laptop.remove(t, packedX)
	if err := PutBack(ctx, laptop.Machine, restorePolicy(laptop), packedX); err != nil || laptop.files(t)[packedX] != "x" {
		t.Errorf("put back: %v", err)
	}
}

// The question before a deletion says which version it is of: an answer for one
// is none for a later one.
func TestADeletionIsOfOneVersion(t *testing.T) {
	t.Parallel()
	laptop, _ := skillStations(t)
	laptop.put(t, packedX, "one")
	laptop.cycle(t)
	laptop.put(t, packedX, "two")
	laptop.cycle(t)
	laptop.remove(t, packedX)
	p := laptop.policy()
	p.Deletes = func(_ string, holds func([sha256.Size]byte) bool) bool { return holds(sha256.Sum256([]byte("one"))) }
	if r, err := WorkspaceCycle(ctx, laptop.Machine, p); err != nil || r.Published != 0 || len(r.Lost) != 1 {
		t.Errorf("answering for one before: %+v, %v", r, err)
	}
	p.Deletes = func(_ string, holds func([sha256.Size]byte) bool) bool { return holds(sha256.Sum256([]byte("two"))) }
	if r, err := WorkspaceCycle(ctx, laptop.Machine, p); err != nil || r.Published != 1 || len(r.Lost) != 0 {
		t.Errorf("answering for the last: %+v, %v", r, err)
	}
}

// What lost to a change made apart is told by the group, whatever became of the
// copy; and no more once it is the group's again, or was never against another.
func TestWhatWasOverruled(t *testing.T) {
	t.Parallel()
	laptop, pc := skillStations(t)
	laptop.put(t, packedX, "base")
	laptop.cycle(t)
	pc.cycle(t)
	laptop.put(t, packedX, "from the laptop")
	pc.put(t, packedX, "from the pc")
	laptop.cycle(t)
	pc.cycle(t)
	laptop.cycle(t)
	pc.cycle(t)
	kept := laptop.files(t)[packedX]
	mine := map[string]string{"from the laptop": "from the pc", "from the pc": "from the laptop"}
	lost := mine[kept]
	if lost == "" || pc.files(t)[packedX] != kept {
		t.Fatalf("the laptop has %q, the pc %q", kept, pc.files(t)[packedX])
	}
	want := func(when string, w wstation, had string, overruled bool) {
		t.Helper()
		if got := standsOn(t, w, map[string]string{packedX: had})[packedX]; got.Overruled != overruled {
			t.Errorf("%s: %+v", when, got)
		}
	}
	for _, w := range []wstation{laptop, pc} {
		want("what lost", w, lost, true)
		want("what was kept", w, kept, false)
		want("what was before", w, "base", false)
		want("what nobody had", w, "another", false)
	}
	// Changed again since, the copy deleted: it lost all the same.
	for p := range pc.files(t) {
		if strings.Contains(p, ".conflict-") {
			pc.remove(t, p)
		}
	}
	pc.put(t, packedX, "later")
	pc.cycle(t)
	laptop.cycle(t)
	want("later", laptop, lost, true)
	want("later, what was kept", laptop, kept, false)
	// Chosen after all: it is the group's, and what comes after it is over it.
	laptop.put(t, packedX, lost)
	laptop.cycle(t)
	pc.cycle(t)
	want("chosen", laptop, lost, false)
	pc.put(t, packedX, "after it")
	pc.cycle(t)
	laptop.cycle(t)
	want("after it was chosen", laptop, lost, false)
	if _, err := Stands(pc.Identity, pc.State, "skills/packed", nil, map[string]Known{packedX: {Alike: "abc"}}); err == nil {
		t.Error("a hash that is none was taken")
	}
}

// What the machine says that it deletes is told from what came after it.
func TestWhatIsBeingDeleted(t *testing.T) {
	t.Parallel()
	laptop, _ := skillStations(t)
	laptop.put(t, packedX, "one")
	laptop.cycle(t)
	laptop.remove(t, packedX)
	hash := func(text string) string {
		sum := sha256.Sum256([]byte(text))
		return hex.EncodeToString(sum[:])
	}
	for _, c := range []struct {
		deleting []string
		want     bool
	}{{nil, false}, {[]string{hash("one")}, true}, {[]string{hash("two"), hash("one")}, true}, {[]string{hash("one"), hash("two")}, true}, {[]string{hash("two")}, false}} {
		got, err := Stands(laptop.Identity, laptop.State, "skills/packed", nil, map[string]Known{packedX: {Deleting: c.deleting}})
		if err != nil || got[packedX].Deleting != c.want || got[packedX].Taken != TakenFile {
			t.Errorf("%v: %+v, %v", c, got[packedX], err)
		}
	}
	if _, err := Stands(laptop.Identity, laptop.State, "skills/packed", nil, map[string]Known{packedX: {Deleting: []string{"zz"}}}); err == nil {
		t.Error("a hash that is none was taken")
	}
}

// A merge that joined two changes overrules neither: what each had is in it.
func TestWhatAMergeJoinedIsNotOverruled(t *testing.T) {
	t.Parallel()
	laptop, pc := skillStations(t)
	const p = "global/files/a.md"
	base, one, two := "a\nb\nc\nd\ne\n", "A\nb\nc\nd\ne\n", "a\nb\nc\nd\nE\n"
	laptop.put(t, p, base)
	laptop.cycle(t)
	pc.cycle(t)
	laptop.put(t, p, one)
	pc.put(t, p, two)
	for range 2 {
		laptop.cycle(t)
		pc.cycle(t)
	}
	if got := laptop.files(t)[p]; got != "A\nb\nc\nd\nE\n" || pc.files(t)[p] != got {
		t.Fatalf("%q, %q", got, pc.files(t)[p])
	}
	hash := func(text string) string { sum := sha256.Sum256([]byte(text)); return hex.EncodeToString(sum[:]) }
	for _, w := range []wstation{laptop, pc} {
		for _, had := range []string{one, two, base} {
			got, err := Stands(w.Identity, w.State, "global/files", map[string]string{p: hash(w.files(t)[p])}, map[string]Known{p: {Alike: hash(had)}})
			if err != nil || got[p].Overruled || !got[p].Settled {
				t.Errorf("%q: %+v, %v", had, got[p], err)
			}
		}
	}
}
