package reconcile

// The tests of the independent review of the workspace's logs (step 7e),
// each failing against the change as it was reviewed, taken in.

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/ledger"
	"github.com/Danielrp551/ruki-station/internal/remote"
)

// flaky is a remote whose gets of the names fail says fail, while set, as a
// connection reset or a deadline would: not "not there", an error.
type flaky struct {
	remote.Remote
	mu   sync.Mutex
	fail func(string) bool
}

var errReset = errors.New("connection reset by peer")

func (f *flaky) Get(ctx context.Context, name string, limit int64) ([]byte, error) {
	f.mu.Lock()
	fail := f.fail
	f.mu.Unlock()
	if fail != nil && fail(name) {
		return nil, errReset
	}
	return f.Remote.Get(ctx, name, limit)
}

// limits is a remote that keeps the largest limit each name was read with.
type limits struct {
	remote.Remote
	mu  sync.Mutex
	max map[string]int64
}

func (l *limits) Get(ctx context.Context, name string, limit int64) ([]byte, error) {
	l.mu.Lock()
	l.max[name] = max(l.max[name], limit)
	l.mu.Unlock()
	return l.Remote.Get(ctx, name, limit)
}

// Found by the independent review: a machine joining a workspace group read
// every object of the logs with memory's 64 MiB limit, the whole history of
// changes, looking for its enrollment. It looks with an enrollment's size,
// skipping what is larger, and checks the enroller's log within the
// workspace's cap; an enrollment past a large change record is found all
// the same.
func TestAWorkspaceJoinReadsWithinTheWorkspacesCaps(t *testing.T) {
	t.Parallel()
	laptop, _, root := workspacePair(t)
	s := openSession(t, laptop)
	if err := s.readLogs(ctx); err != nil {
		t.Fatal(err)
	}
	big := file(laptop, strings.Repeat("p", maxGenesis), "big")
	if err := s.publish(ctx, [][]Version{{big}}, 1, true); err != nil {
		t.Fatal(err)
	}
	if err := s.save(); err != nil {
		t.Fatal(err)
	}
	s.close()
	work := workspaceMachine(t, root)
	l := &limits{Remote: work.Remote, max: map[string]int64{}}
	work.Remote = l
	enroll(t, laptop, work)
	for name, limit := range l.max {
		if strings.HasPrefix(name, "logs/") && limit > workspaceMaxRecord {
			t.Errorf("joining read %s with a limit of %d bytes", name, limit)
		}
	}
	if !Joined(work.State) {
		t.Error("the machine did not join")
	}
}

// changeOf is a change record's body of class c holding v.
func changeOf(t *testing.T, c ledger.Class, v Version) []byte {
	t.Helper()
	var body any = changeBody{Versions: []Version{v}}
	if c == ledger.Workspace {
		body = workspaceBody{Format: workspaceBodyFormat, Cycle: 1, Versions: []Version{v}}
	}
	b, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Finding 1 of the design's review holds only while every log was fetched:
// the leave that takes a machine away may sit past a record that could not be
// fetched this time. Memory's reading then takes in nothing (no save after an
// error); the workspace's, which keeps each record it takes in, took in the
// logs sorted before the one that stopped, so what the machine taken away
// wrote after the leave stayed in the store for good. A log stopped short
// now stops the reading before anything is taken in. Memory is the control.
func TestAReadingStoppedShortKeepsNothingAMachineTakenAwayWrote(t *testing.T) {
	t.Parallel()
	for _, c := range []ledger.Class{ledger.Memory, ledger.Workspace} {
		t.Run(className(c), func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			ms := make([]Machine, 3)
			for i := range ms {
				ms[i] = machine(t, root)
				ms[i].Class = c
			}
			if err := Init(ctx, ms[0]); err != nil {
				t.Fatal(err)
			}
			enroll(t, ms[0], ms[1])
			enroll(t, ms[0], ms[2])
			slices.SortFunc(ms, func(a, b Machine) int { return strings.Compare(a.Identity.Machine, b.Identity.Machine) })
			taken, leaver, stayer := ms[0], ms[1], ms[2]
			if err := readAndSave(t, stayer); err != nil {
				t.Fatal(err)
			}
			if _, err := Leave(ctx, leaver, []string{taken.Identity.Machine}, "stolen"); err != nil {
				t.Fatal(err)
			}
			leaveName := ledger.Name(leaver.Identity.Machine, logSeq(t, leaver, leaver.Identity.Machine))

			// The machine taken away has not seen the leave, and writes on.
			h := &hiding{Remote: taken.Remote}
			h.set(func(n string) bool { return n == leaveName })
			stale := taken
			stale.Remote = h
			s, err := open(stale)
			if err != nil {
				t.Fatal(err)
			}
			if err := s.readLogs(ctx); err != nil {
				t.Fatal(err)
			}
			me := taken.Identity.Machine
			after := Version{Path: "after.md", Content: "x1", Blob: "blobs/" + me + "/x1"}
			if c == ledger.Workspace {
				after.Size = 2
			}
			if err := s.append(ctx, ledger.Change, changeOf(t, c, after)); err != nil {
				t.Fatal(err)
			}
			if err := s.save(); err != nil {
				t.Fatal(err)
			}
			s.close()

			// The stayer reads while the leave cannot be fetched: an error.
			f := &flaky{Remote: stayer.Remote}
			f.fail = func(n string) bool { return n == leaveName }
			cut := stayer
			cut.Remote = f
			if err := readAndSave(t, cut); err == nil {
				t.Fatal("a reading with a log that could not be fetched = nil")
			}
			// Back in reach: the leave is found.
			if err := readAndSave(t, stayer); err != nil {
				t.Fatal(err)
			}
			r := openSession(t, stayer)
			if _, ok := r.state.Left[leaver.Identity.Machine]; !ok {
				t.Fatal("the leave was not taken in")
			}
			if _, ok := r.graph.Version(r.graph.ID(after)); ok {
				t.Error("what the machine taken away wrote after the leave is in the stayer's state: a reading that stopped short kept it")
			}
		})
	}
}

// A body of a newer format says so, whatever that format adds: the format
// number exists for exactly the body that carries a field this program does
// not know (the detach of step 9). The strict decode refused the unknown
// field before it looked at the format, so a newer writer's record read as
// the remote's logs tampered with.
func TestANewerBodyThatAddsAFieldIsReadAsNewer(t *testing.T) {
	t.Parallel()
	for _, body := range []string{
		`{"format":2,"cycle":1,"versions":[],"detach":["a"]}`,
		`{"format":2,"cycle":1,"versions":[{"path":"a","content":"c","blob":"b","mode":7}]}`,
		`{"detach":["a"],"format":2,"cycle":1,"versions":[]}`,
	} {
		if _, err := decodeWorkspaceBody([]byte(body)); !errors.Is(err, errNewerBody) {
			t.Errorf("%s = %v, want errNewerBody", body, err)
		}
	}

	// As a member reads it.
	laptop, pc, _ := workspacePair(t)
	if err := readAndSave(t, pc); err != nil {
		t.Fatal(err)
	}
	s := openSession(t, laptop)
	if err := s.readLogs(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.append(ctx, ledger.Change, []byte(`{"format":2,"cycle":1,"versions":[],"detach":["a.md"]}`)); err != nil {
		t.Fatal(err)
	}
	if err := s.save(); err != nil {
		t.Fatal(err)
	}
	s.close()
	if err := readAndSave(t, pc); !errors.Is(err, errNewerBody) || errors.Is(err, ErrTampered) {
		t.Errorf("the PC reading a newer writer's record = %v; want it told to update, not the remote tampered with", err)
	}
}

// publish checked each version as a reader does, but not the body: a cycle
// of 0 was stored, taken into the writer's own graph, store and Local, and
// refused by every other member as tampering, for good. Nothing a reader
// refuses is published.
func TestABodyOfNoCycleIsNotPublished(t *testing.T) {
	t.Parallel()
	laptop, pc, _ := workspacePair(t)
	if err := readAndSave(t, pc); err != nil {
		t.Fatal(err)
	}
	me := laptop.Identity.Machine
	before := logSeq(t, laptop, me)
	errPublish := publishOn(t, laptop, 0, []Version{file(laptop, "a.md", "a1")})
	if got := logSeq(t, laptop, me); errPublish == nil || got != before {
		t.Errorf("publishing in cycle 0 = %v, and took the laptop's log from %d to %d", errPublish, before, got)
	}
	if err := readAndSave(t, pc); err != nil {
		t.Errorf("the PC reading the laptop's log = %v", err)
	}
}

// publish stores the record before the graph takes its versions (design,
// durable order), where memory's cycle adds each version to the graph
// before its record is made. A version the graph refuses, one naming a
// parent of another file (as a fold lookup that found the parent under the
// other case would make), was therefore published, publish failed after the
// fact, and every member's reading of that log stopped as tampered for good.
// It is refused before anything is stored.
func TestAVersionTheGraphRefusesIsNotPublished(t *testing.T) {
	t.Parallel()
	laptop, pc, _ := workspacePair(t)
	x := file(laptop, "Notes.md", "x1")
	if err := publishOn(t, laptop, 1, []Version{x}); err != nil {
		t.Fatal(err)
	}
	if err := readAndSave(t, pc); err != nil {
		t.Fatal(err)
	}
	me := laptop.Identity.Machine
	before := logSeq(t, laptop, me)
	y := file(laptop, "notes.md", "x2")
	y.Parents = []string{workspaceID(x)}
	errPublish := publishOn(t, laptop, 2, []Version{y})
	if errPublish == nil {
		t.Fatal("publishing a version of a parent of another file = nil")
	}
	if s := openSession(t, laptop); s.state.Logs[me].Seq != before {
		t.Logf("(the laptop's state, not saved, still says %d)", s.state.Logs[me].Seq)
	}
	if err := readAndSave(t, pc); err != nil {
		t.Errorf("publish failed (%v), yet stored a record the PC now refuses: %v", errPublish, err)
	}
}

// The check by what the remote tells of the last record, tried with a
// record changed and one gone (a gap of the tests the review found: two
// mutations of that branch passed them).
func TestTheStatOfTheLastRecordTellsItChangedOrGone(t *testing.T) {
	t.Parallel()
	laptop, pc, root := workspacePair(t)
	if err := publishOn(t, laptop, 1, []Version{file(laptop, "a.md", "a1")}); err != nil {
		t.Fatal(err)
	}
	pc, c := askingOn(t, pc)
	if err := readAndSave(t, pc); err != nil {
		t.Fatal(err)
	}
	s := openSession(t, pc)
	last := s.state.Logs[laptop.Identity.Machine]
	s.close()
	if last.Tag == "" {
		t.Fatal("no tag kept")
	}
	path := root + "/" + ledger.Name(laptop.Identity.Machine, last.Seq)
	object, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// Changed, its size kept: the tag (its time) differs, so it is read.
	changed := slices.Clone(object)
	changed[len(changed)/2] ^= 1
	if err := os.WriteFile(path, changed, 0o600); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(time.Hour)
	if err := os.Chtimes(path, future, future); err != nil {
		t.Fatal(err)
	}
	c.reset()
	if err := readAndSave(t, pc); !errors.Is(err, ErrTampered) {
		t.Errorf("the last record changed, seen through Stat = %v", err)
	}
	if c.stats[ledger.Name(laptop.Identity.Machine, last.Seq)] == 0 {
		t.Error("Stat was not asked: the test does not try the branch")
	}
	// Gone, the remote in reach: tampered with.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := readAndSave(t, pc); !errors.Is(err, ErrTampered) || !strings.Contains(err.Error(), "is gone") {
		t.Errorf("the last record gone, seen through Stat = %v", err)
	}
}
