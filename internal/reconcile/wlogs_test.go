package reconcile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/ledger"
	"github.com/Danielrp551/ruki-station/internal/remote"
)

// asking is a folder remote that counts what is asked of each name, and
// may answer Stat as an older server does.
type asking struct {
	*remote.Folder
	mu          sync.Mutex
	gets, stats map[string]int
	noStat      bool
}

func askingOn(t *testing.T, m Machine) (Machine, *asking) {
	t.Helper()
	f, ok := m.Remote.(*remote.Folder)
	if !ok {
		t.Fatalf("the machine's remote is a %T", m.Remote)
	}
	c := &asking{Folder: f, gets: map[string]int{}, stats: map[string]int{}}
	m.Remote = c
	return m, c
}

func (c *asking) count(m map[string]int, name string) {
	c.mu.Lock()
	m[name]++
	c.mu.Unlock()
}

func (c *asking) Get(ctx context.Context, name string, limit int64) ([]byte, error) {
	c.count(c.gets, name)
	return c.Folder.Get(ctx, name, limit)
}

func (c *asking) GetTo(ctx context.Context, name string, limit int64, sink remote.Sink) (remote.Info, error) {
	c.count(c.gets, name)
	return c.Folder.GetTo(ctx, name, limit, sink)
}

func (c *asking) Stat(ctx context.Context, name string) (remote.Info, error) {
	c.count(c.stats, name)
	if c.noStat {
		return remote.Info{}, fmt.Errorf("an older server: %w", errors.ErrUnsupported)
	}
	return c.Folder.Stat(ctx, name)
}

func (c *asking) reset() {
	c.mu.Lock()
	c.gets, c.stats = map[string]int{}, map[string]int{}
	c.mu.Unlock()
}

// notStreaming hides that a remote streams.
type notStreaming struct{ remote.Remote }

// workspacePair makes a workspace group of two members on one remote.
func workspacePair(t *testing.T) (laptop, pc Machine, root string) {
	t.Helper()
	root = t.TempDir()
	laptop, pc = workspaceMachine(t, root), workspaceMachine(t, root)
	if err := Init(ctx, laptop); err != nil {
		t.Fatal(err)
	}
	enroll(t, laptop, pc)
	return laptop, pc, root
}

// readAndSave reads m's logs and saves what it took in.
func readAndSave(t *testing.T, m Machine) error {
	t.Helper()
	s, err := open(m)
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	if err := s.readLogs(ctx); err != nil {
		return err
	}
	return s.save()
}

// publishOn publishes groups from m, in cycle, after reading its logs.
func publishOn(t *testing.T, m Machine, cycle uint64, groups ...[]Version) error {
	t.Helper()
	s, err := open(m)
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	if err := s.readLogs(ctx); err != nil {
		return err
	}
	if err := s.publish(ctx, groups, cycle, true); err != nil {
		return err
	}
	return s.save()
}

// file is a workspace version of a new file at path.
func file(m Machine, path, content string) Version {
	return Version{Path: path, Content: content, Blob: "blobs/" + m.Identity.Machine + "/" + content, Size: int64(len(content)), Time: 1e18}
}

// changeRecords returns the versions of each change record of m's log.
func changeRecords(t *testing.T, m Machine) [][]Version {
	t.Helper()
	s := openSession(t, m)
	defer s.close()
	var out [][]Version
	me := m.Identity.Machine
	for seq := uint64(1); ; seq++ {
		object, err := m.Remote.Get(ctx, ledger.Name(me, seq), workspaceMaxRecord)
		if errors.Is(err, fs.ErrNotExist) {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		r, err := m.Class.Open(object, me, seq, m.Identity.Public().Signing)
		if err != nil {
			t.Fatal(err)
		}
		if r.Kind != ledger.Change {
			continue
		}
		plain, err := m.Class.OpenBody(s.key, r)
		if err != nil {
			t.Fatal(err)
		}
		body, err := decodeWorkspaceBody(plain)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, body.Versions)
	}
}

// A workspace change record's body is read strictly: of its format, from a
// cycle, every field one this program knows, every version whole. A body of
// a newer format says so; any other refusal is the remote's logs tampered
// with.
func TestAWorkspaceBodyIsReadStrictly(t *testing.T) {
	t.Parallel()
	v := `{"path":"a","content":"c","blob":"b","size":1,"zone":3,"time":5}`
	cases := []struct {
		name, body string
		newer      bool
	}{
		{"a field not known", `{"format":1,"cycle":1,"versions":[],"detach":true}`, false},
		{"a version's field not known", `{"format":1,"cycle":1,"versions":[{"path":"a","detached":true}]}`, false},
		{"a newer format", `{"format":3,"cycle":1,"versions":[]}`, true},
		{"format 2 with no time", `{"format":2,"cycle":1,"release":"v1","versions":[]}`, false},
		{"format 2 with no release", `{"format":2,"cycle":1,"time":5,"versions":[]}`, false},
		{"format 2 with a release of a space", `{"format":2,"cycle":1,"time":5,"release":"v 1","versions":[]}`, false},
		{"format 1 with a time", `{"format":1,"cycle":1,"time":5,"versions":[]}`, false},
		{"no format", `{"cycle":1,"versions":[` + v + `]}`, false},
		{"no cycle", `{"format":1,"versions":[` + v + `]}`, false},
		{"two values", `{"format":1,"cycle":1,"versions":[]} {}`, false},
		{"a size below nothing", `{"format":1,"cycle":1,"versions":[{"path":"a","content":"c","blob":"b","size":-1}]}`, false},
		{"a zone that is none", `{"format":1,"cycle":1,"versions":[{"path":"a","content":"c","blob":"b","zone":5}]}`, false},
		{"a deletion of a size", `{"format":1,"cycle":1,"versions":[{"path":"a","size":3}]}`, false},
		{"a deletion of a zone", `{"format":1,"cycle":1,"versions":[{"path":"a","zone":3}]}`, false},
		{"a content with no blob", `{"format":1,"cycle":1,"versions":[{"path":"a","content":"c"}]}`, false},
	}
	if b, err := decodeWorkspaceBody([]byte(`{"format":1,"cycle":7,"versions":[` + v + `]}`)); err != nil ||
		b.Cycle != 7 || len(b.Versions) != 1 || b.Versions[0].Zone != 3 {
		t.Fatalf("a whole body = %+v, %v", b, err)
	}
	if b, err := decodeWorkspaceBody([]byte(`{"format":2,"cycle":7,"time":1765000000,"release":"10cde48","versions":[` + v + `]}`)); err != nil ||
		b.Time != 1765000000 || b.Release != "10cde48" || len(b.Versions) != 1 {
		t.Fatalf("a whole body of format 2 = %+v, %v", b, err)
	}
	for _, c := range cases {
		_, err := decodeWorkspaceBody([]byte(c.body))
		if err == nil || errors.Is(err, errNewerBody) != c.newer {
			t.Errorf("%s: %v", c.name, err)
		}
	}

	// As a member reads them: a body tampered with stops it, a newer one
	// says so, and neither is taken past.
	for _, c := range []struct {
		body   string
		reason error
		newer  bool
	}{
		{`{"format":3,"cycle":1,"versions":[]}`, errNewerBody, true},
		{`{"format":1,"cycle":1,"versions":[],"detach":true}`, ErrTampered, false},
	} {
		laptop, pc, _ := workspacePair(t)
		if err := readAndSave(t, pc); err != nil {
			t.Fatal(err)
		}
		before := logSeq(t, pc, laptop.Identity.Machine)
		s := openSession(t, laptop)
		if err := s.readLogs(ctx); err != nil {
			t.Fatal(err)
		}
		if err := s.append(ctx, ledger.Change, []byte(c.body)); err != nil {
			t.Fatal(err)
		}
		if err := s.save(); err != nil {
			t.Fatal(err)
		}
		s.close()
		err := readAndSave(t, pc)
		if !errors.Is(err, c.reason) || c.newer == errors.Is(err, ErrTampered) {
			t.Errorf("the PC reading %s = %v, want %v", c.body, err, c.reason)
		}
		// Nothing of the spool is left, the reading stopped or not (looked
		// at before the state is opened again, which would sweep it).
		des, err := os.ReadDir(pc.State)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range des {
			if strings.Contains(d.Name(), "spool") {
				t.Errorf("the PC reading %s left %s", c.body, d.Name())
			}
		}
		if got := logSeq(t, pc, laptop.Identity.Machine); got != before {
			t.Errorf("the PC reading %s took the laptop's log to %d, from %d", c.body, got, before)
		}
	}
}

// A machine publishes what a cycle made in as many records as the caps
// take: at most the versions a record holds, each record within the bytes
// any machine reads, and a rename's deletion and arrival always in one
// record. Once a record is stored its versions are in the graph and the
// store, and their paths on them; the other machine reads them all, in
// order.
func TestAWorkspaceMachinePublishesInRecordsTheCapsTake(t *testing.T) {
	t.Parallel()
	laptop, pc, _ := workspacePair(t)
	b := file(laptop, "b.md", "bb")
	if err := publishOn(t, laptop, 1, []Version{b}); err != nil {
		t.Fatal(err)
	}
	moved := file(laptop, "moved/b.md", "bb")
	gone := Version{Path: "b.md", Parents: []string{workspaceID(b)}}
	groups := [][]Version{
		{file(laptop, "a.md", "a1")},
		{gone, moved},
		{file(laptop, "c.md", "c1")},
		{file(laptop, "d.md", "d1")},
		{file(laptop, "e.md", "e1"), file(laptop, "f.md", "f1")},
		{file(laptop, "g.md", "g1")},
	}
	s := openSession(t, laptop)
	if err := s.readLogs(ctx); err != nil {
		t.Fatal(err)
	}
	if s.maxVersions != workspaceMaxVersions || s.maxRecord != workspaceMaxStored {
		t.Errorf("a workspace session writes records of %d versions and %d bytes", s.maxVersions, s.maxRecord)
	}
	s.maxVersions = 3
	if err := s.publish(ctx, groups, 2, true); err != nil {
		t.Fatal(err)
	}
	for _, g := range groups {
		for _, v := range g {
			if id := workspaceID(v); s.state.Local[v.Path] != id || s.store.local[v.Path] != id {
				t.Errorf("%s is on %q here, %q in the store, want %q", v.Path, s.state.Local[v.Path], s.store.local[v.Path], id)
			}
			if _, ok := s.store.versions[workspaceID(v)]; !ok {
				t.Errorf("the version of %s published is not in the store", v.Path)
			}
		}
	}
	s.close()
	records := changeRecords(t, laptop)
	var sizes []int
	for _, r := range records[1:] {
		sizes = append(sizes, len(r))
	}
	// a and the rename; c and d, as e and f, two that go together, would
	// pass three; then e, f and g.
	if !slices.Equal(sizes, []int{3, 2, 3}) {
		t.Errorf("the records hold %v versions, want [3 2 3]", sizes)
	}
	if got := records[1]; got[1].Path != "b.md" || got[2].Path != "moved/b.md" {
		t.Errorf("the rename is not in one record: %+v", got)
	}
	if got := records[3]; got[0].Path != "e.md" || got[1].Path != "f.md" {
		t.Errorf("two versions that go together are not in one record: %+v", got)
	}
	if err := readAndSave(t, pc); err != nil {
		t.Fatal(err)
	}
	other := openSession(t, pc)
	for _, g := range groups {
		for _, v := range g {
			if _, ok := other.graph.Version(workspaceID(v)); !ok {
				t.Errorf("the PC did not read %s", v.Path)
			}
		}
	}
}

// Records are kept within the bytes any machine reads: a record that would
// pass them is made of fewer versions, and a single version that no record
// holds is not published.
func TestAWorkspaceRecordStaysWithinTheBytesAnyMachineReads(t *testing.T) {
	t.Parallel()
	laptop, _, root := workspacePair(t)
	var groups [][]Version
	for i := range 12 {
		groups = append(groups, []Version{file(laptop, fmt.Sprintf("notes/%02d-%s.md", i, strings.Repeat("x", 120)), fmt.Sprintf("c%02d", i))})
	}
	s := openSession(t, laptop)
	if err := s.readLogs(ctx); err != nil {
		t.Fatal(err)
	}
	me := laptop.Identity.Machine
	first := s.state.Logs[me].Seq + 1
	s.maxRecord = 3000
	if err := s.publish(ctx, groups, 1, true); err != nil {
		t.Fatal(err)
	}
	s.close()
	total, records := 0, 0
	for seq := first; ; seq++ {
		info, err := os.Stat(filepath.Join(root, filepath.FromSlash(ledger.Name(me, seq))))
		if errors.Is(err, fs.ErrNotExist) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if info.Size() > 3000 {
			t.Errorf("record %d holds %d bytes, more than 3000", seq, info.Size())
		}
	}
	for _, r := range changeRecords(t, laptop) {
		total += len(r)
		records++
	}
	if total != 12 || records < 3 {
		t.Errorf("%d versions in %d records, want 12 in several", total, records)
	}

	s = openSession(t, laptop)
	if err := s.readLogs(ctx); err != nil {
		t.Fatal(err)
	}
	s.maxRecord = 200
	before := s.state.Logs[me].Seq
	if err := s.publish(ctx, [][]Version{{file(laptop, "big.md", "big")}}, 2, true); !errors.Is(err, errRecordTooLarge) {
		t.Errorf("a version no record holds, published = %v", err)
	}
	if s.state.Logs[me].Seq != before {
		t.Error("a record was published all the same")
	}
	if _, ok := s.state.Local["big.md"]; ok {
		t.Error("the version no record holds is on its path all the same")
	}
}

// The record last read of each log is checked by what the remote tells of
// it, not read again; and whatever it tells, what counts is whether the
// record is still the one read: changed or gone, the logs were tampered
// with; gone with the remote out of reach, nothing is done.
func TestAWorkspaceLogIsCheckedByWhatTheRemoteTellsOfItsLastRecord(t *testing.T) {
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
	if last.Tag == "" || last.Size == 0 {
		t.Fatalf("the place read in the laptop's log keeps no size or tag: %+v", last)
	}
	lastName := ledger.Name(laptop.Identity.Machine, last.Seq)

	c.reset()
	if err := readAndSave(t, pc); err != nil {
		t.Fatal(err)
	}
	if c.gets[lastName] != 0 || c.stats[lastName] != 1 {
		t.Errorf("the record last read was read %d times and asked of %d, want 0 and 1", c.gets[lastName], c.stats[lastName])
	}

	// A server that cannot tell: read whole.
	c.reset()
	c.noStat = true
	if err := readAndSave(t, pc); err != nil {
		t.Fatal(err)
	}
	if c.gets[lastName] != 1 {
		t.Errorf("with a server that cannot tell, the record last read was read %d times, want 1", c.gets[lastName])
	}
	c.noStat = false
	// Read whole, the record's tag was kept from that reading: asked of
	// again, it is not read.
	c.reset()
	if err := readAndSave(t, pc); err != nil {
		t.Fatal(err)
	}
	if c.gets[lastName] != 0 {
		t.Errorf("after a reading whole, the record last read was read %d times again", c.gets[lastName])
	}

	// A remote that does not stream: read whole, and the logs read on; a
	// reading through the folder again keeps the tag again.
	plain := pc
	plain.Remote = notStreaming{c.Folder}
	if err := readAndSave(t, plain); err != nil {
		t.Errorf("reading through a remote that does not stream = %v", err)
	}
	if err := readAndSave(t, pc); err != nil {
		t.Fatal(err)
	}
	if s := openSession(t, pc); s.state.Logs[laptop.Identity.Machine].Tag == "" {
		t.Fatal("no tag kept after a reading through the folder")
	} else {
		s.close()
	}

	// The record changed behind the remote's back, of the same size or not:
	// tampered with.
	path := filepath.Join(root, filepath.FromSlash(lastName))
	object, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	same := slices.Clone(object)
	same[len(same)/2] ^= 1
	if err := os.WriteFile(path, same, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := readAndSave(t, pc); !errors.Is(err, ErrTampered) {
		t.Errorf("reading with the last record changed, its size kept = %v", err)
	}
	if err := os.WriteFile(path, append(slices.Clone(object), ' '), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := readAndSave(t, pc); !errors.Is(err, ErrTampered) {
		t.Errorf("reading with the last record changed = %v", err)
	}
	// Gone: tampered with; gone with the remote's mark, out of reach.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := readAndSave(t, pc); !errors.Is(err, ErrTampered) || !strings.Contains(err.Error(), "is gone") {
		t.Errorf("reading with the last record gone = %v", err)
	}
	if err := os.Remove(filepath.Join(root, formatObject)); err != nil {
		t.Fatal(err)
	}
	if err := readAndSave(t, pc); errors.Is(err, ErrTampered) || !strings.Contains(err.Error(), "cannot be read now") {
		t.Errorf("reading with the remote out of reach = %v", err)
	}
}

// A reading that lets nobody in reads each log once: no second pass.
func TestAWorkspaceReadingThatLetsNobodyInReadsTheLogsOnce(t *testing.T) {
	t.Parallel()
	laptop, pc, _ := workspacePair(t)
	if err := readAndSave(t, pc); err != nil {
		t.Fatal(err)
	}
	if err := publishOn(t, laptop, 1, []Version{file(laptop, "a.md", "a1")}); err != nil {
		t.Fatal(err)
	}
	pc, c := askingOn(t, pc)
	if err := readAndSave(t, pc); err != nil {
		t.Fatal(err)
	}
	s := openSession(t, pc)
	next := ledger.Name(laptop.Identity.Machine, s.state.Logs[laptop.Identity.Machine].Seq+1)
	s.close()
	if c.gets[next] != 1 {
		t.Errorf("the end of the laptop's log was asked for %d times, want once", c.gets[next])
	}
}

// Found by the design's review (finding 1), for the workspace: a leave in a
// log read later, taking away a machine whose log is read first, is taken
// in before anything that machine wrote after it, whatever the record caps
// make of its records; what it wrote before stands.
func TestAWorkspaceLeaveTakesAwayAMachineWhoseLogIsReadFirst(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	ms := []Machine{workspaceMachine(t, root), workspaceMachine(t, root), workspaceMachine(t, root)}
	if err := Init(ctx, ms[0]); err != nil {
		t.Fatal(err)
	}
	enroll(t, ms[0], ms[1])
	enroll(t, ms[0], ms[2])
	slices.SortFunc(ms, func(a, b Machine) int { return strings.Compare(a.Identity.Machine, b.Identity.Machine) })
	taken, leaver, stayer := ms[0], ms[1], ms[2]
	before := file(taken, "before.md", "b1")
	if err := publishOn(t, taken, 1, []Version{before}); err != nil {
		t.Fatal(err)
	}
	if err := readAndSave(t, stayer); err != nil {
		t.Fatal(err)
	}
	if _, err := Leave(ctx, leaver, []string{taken.Identity.Machine}, "lost"); err != nil {
		t.Fatal(err)
	}
	// The machine taken away has not read the leave, and writes on, in
	// records of one version each.
	leaveSeq := logSeq(t, leaver, leaver.Identity.Machine)
	h := &hiding{Remote: taken.Remote}
	h.set(logFrom(leaver.Identity.Machine, leaveSeq))
	stale := taken
	stale.Remote = h
	s, err := open(stale)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.readLogs(ctx); err != nil {
		t.Fatal(err)
	}
	s.maxVersions = 1
	after := [][]Version{{file(taken, "after1.md", "x1")}, {file(taken, "after2.md", "x2")}, {file(taken, "after3.md", "x3")}}
	if err := s.publish(ctx, after, 2, true); err != nil {
		t.Fatal(err)
	}
	if err := s.save(); err != nil {
		t.Fatal(err)
	}
	s.close()

	if err := readAndSave(t, stayer); err != nil {
		t.Fatalf("the machine that stays, reading = %v", err)
	}
	r := openSession(t, stayer)
	if _, ok := r.graph.Version(workspaceID(before)); !ok {
		t.Error("what the machine taken away wrote before the leave is lost")
	}
	for _, g := range after {
		if _, ok := r.graph.Version(workspaceID(g[0])); ok {
			t.Errorf("%s, written after the leave by the machine it took away, was taken in", g[0].Path)
		}
	}
	if _, ok := r.state.Left[leaver.Identity.Machine]; !ok {
		t.Error("the leave was not taken in")
	}
}

// Every record read is taken into the store as it is applied, versions and
// the log's place together, with nothing left of the spool: a reading
// stopped before its save keeps what it read.
func TestAWorkspaceRecordReadIsKeptAsItIsTakenIn(t *testing.T) {
	t.Parallel()
	laptop, pc, _ := workspacePair(t)
	v := file(laptop, "a.md", "a1")
	if err := publishOn(t, laptop, 1, []Version{v}); err != nil {
		t.Fatal(err)
	}
	s := openSession(t, pc)
	if err := s.readLogs(ctx); err != nil {
		t.Fatal(err)
	}
	s.close() // no save
	again := openSession(t, pc)
	if _, ok := again.graph.Version(workspaceID(v)); !ok {
		t.Error("a version read, the session stopped before its save, is lost")
	}
	if got, want := again.state.Logs[laptop.Identity.Machine].Seq, logSeq(t, laptop, laptop.Identity.Machine); got != want {
		t.Errorf("the laptop's log is read to %d after the stop, want %d", got, want)
	}
	des, err := os.ReadDir(pc.State)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range des {
		if strings.Contains(d.Name(), "spool") {
			t.Errorf("%s left in the state folder", d.Name())
		}
	}
}

// What a record holds in its body is read whole: the body as published.
func TestAWorkspaceBodyCarriesItsCycle(t *testing.T) {
	t.Parallel()
	laptop, _, _ := workspacePair(t)
	if err := publishOn(t, laptop, 42, []Version{file(laptop, "a.md", "a1")}); err != nil {
		t.Fatal(err)
	}
	s := openSession(t, laptop)
	me := laptop.Identity.Machine
	seq := s.state.Logs[me].Seq
	object, err := laptop.Remote.Get(ctx, ledger.Name(me, seq), workspaceMaxRecord)
	if err != nil {
		t.Fatal(err)
	}
	r, err := laptop.Class.Open(object, me, seq, laptop.Identity.Public().Signing)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := laptop.Class.OpenBody(s.key, r)
	if err != nil {
		t.Fatal(err)
	}
	var body map[string]json.RawMessage
	if err := json.Unmarshal(plain, &body); err != nil {
		t.Fatal(err)
	}
	// Format 2: when it was published and by which release (design, step
	// 12, R12).
	var at int64
	if err := json.Unmarshal(body["time"], &at); err != nil || time.Since(time.Unix(at, 0)).Abs() > time.Hour ||
		string(body["format"]) != "2" || string(body["cycle"]) != "42" || string(body["release"]) != `"dev"` {
		t.Errorf("the body holds format %s, cycle %s, time %s, release %s", body["format"], body["cycle"], body["time"], body["release"])
	}
}

// A version that is not whole is published in no record, nor any version
// with it.
func TestAMalformedVersionIsNotPublished(t *testing.T) {
	t.Parallel()
	laptop, _, _ := workspacePair(t)
	ok := file(laptop, "ok.md", "ok")
	parent := file(laptop, "x.md", "x1")
	elsewhere := file(laptop, "y.md", "y1")
	elsewhere.Parents = []string{workspaceID(parent)}
	for name, bad := range map[string][][]Version{
		"a deletion of a size": {{Version{Path: "gone.md", Size: 3}}},
		// Its parent, another file's, is in the same publishing, not yet in
		// any graph.
		"a version of another file's parent": {{parent}, {elsewhere}},
	} {
		before := logSeq(t, laptop, laptop.Identity.Machine)
		s, err := open(laptop)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.readLogs(ctx); err != nil {
			t.Fatal(err)
		}
		// A record a version: what goes first would be published before
		// the malformed one's record, were it not all checked first.
		s.maxVersions = 1
		err = s.publish(ctx, append([][]Version{{ok}}, bad...), 1, true)
		s.close()
		if err == nil {
			t.Errorf("%s: published", name)
		}
		if got := logSeq(t, laptop, laptop.Identity.Machine); got != before {
			t.Errorf("%s: the laptop's log went from %d to %d", name, before, got)
		}
		again := openSession(t, laptop)
		if _, on := again.state.Local["ok.md"]; on {
			t.Errorf("%s: the whole version beside the malformed one is on its path", name)
		}
		again.close()
	}
}

// A reading that lets a member in reads its log in the same reading: a
// machine enrolled since this one last read is read at once.
func TestAWorkspaceReadingThatLetsAMemberInReadsItsLog(t *testing.T) {
	t.Parallel()
	laptop, pc, root := workspacePair(t)
	if err := readAndSave(t, pc); err != nil {
		t.Fatal(err)
	}
	work := workspaceMachine(t, root)
	enroll(t, laptop, work)
	v := file(work, "work.md", "w1")
	if err := publishOn(t, work, 1, []Version{v}); err != nil {
		t.Fatal(err)
	}
	if err := readAndSave(t, pc); err != nil {
		t.Fatal(err)
	}
	s := openSession(t, pc)
	if _, member := s.state.Members[work.Identity.Machine]; !member {
		t.Fatal("the machine enrolled was not let in")
	}
	if _, ok := s.graph.Version(workspaceID(v)); !ok {
		t.Error("the log of the machine let in was not read in the same reading")
	}
}

// A record changed here between the two passes, as anything on this disk
// could, is not taken in, nor anything after it.
func TestAWorkspaceRecordChangedBetweenThePassesIsRefused(t *testing.T) {
	t.Parallel()
	laptop, pc, _ := workspacePair(t)
	v := file(laptop, "a.md", "a1")
	if err := publishOn(t, laptop, 1, []Version{v}); err != nil {
		t.Fatal(err)
	}
	before := logSeq(t, pc, laptop.Identity.Machine)
	s := openSession(t, pc)
	s.spooled = func(sp *spool) {
		for _, rec := range sp.logs[laptop.Identity.Machine] {
			if err := os.WriteFile(rec.file, []byte("changed"), 0o600); err != nil {
				t.Error(err)
			}
		}
	}
	if err := s.readLogs(ctx); err == nil || !strings.Contains(err.Error(), "changed here") {
		t.Errorf("reading a spool changed between the passes = %v", err)
	}
	if got := s.state.Logs[laptop.Identity.Machine].Seq; got != before {
		t.Errorf("the laptop's log was read to %d, from %d", got, before)
	}
	if _, ok := s.graph.Version(workspaceID(v)); ok {
		t.Error("a version of a record changed here was taken in")
	}
}

// A record larger than any workspace machine writes is the logs tampered
// with, signed and whole as it may be: a reader holds no more than the cap.
func TestAWorkspaceRecordOverTheCapIsTamperedWith(t *testing.T) {
	t.Parallel()
	laptop, pc, _ := workspacePair(t)
	if err := readAndSave(t, pc); err != nil {
		t.Fatal(err)
	}
	s := openSession(t, laptop)
	if err := s.readLogs(ctx); err != nil {
		t.Fatal(err)
	}
	s.maxRecord = 4 * workspaceMaxRecord
	long := file(laptop, strings.Repeat("p", 6<<20), "long")
	if err := s.publish(ctx, [][]Version{{long}}, 1, true); err != nil {
		t.Fatal(err)
	}
	s.close()
	if err := readAndSave(t, pc); !errors.Is(err, ErrTampered) {
		t.Errorf("reading a record over the cap = %v", err)
	}
}

// Found by mutation: a leave written by a machine let in by a record of the
// same reading, taking away a member, is taken in before that member's
// records, as memory's are: the logs of machines an enroll names are
// fetched in the first pass.
func TestAWorkspaceLeaveByAMachineJustLetInIsTakenInFirst(t *testing.T) {
	t.Parallel()
	laptop, pc, root := workspacePair(t)
	x := workspaceMachine(t, root)
	enroll(t, laptop, x)
	if err := readAndSave(t, pc); err != nil {
		t.Fatal(err)
	}
	// While the PC does not read, the laptop lets work in, and work leaves
	// taking x away; x, not knowing it, writes on.
	work := workspaceMachine(t, root)
	enroll(t, laptop, work)
	if _, err := Leave(ctx, work, []string{x.Identity.Machine}, "lost"); err != nil {
		t.Fatal(err)
	}
	leaveSeq := logSeq(t, work, work.Identity.Machine)
	h := &hiding{Remote: x.Remote}
	h.set(logFrom(work.Identity.Machine, leaveSeq))
	stale := x
	stale.Remote = h
	after := file(x, "after.md", "x1")
	if err := publishOn(t, stale, 1, []Version{after}); err != nil {
		t.Fatal(err)
	}
	if err := readAndSave(t, pc); err != nil {
		t.Fatalf("the PC, reading = %v", err)
	}
	s := openSession(t, pc)
	if _, ok := s.graph.Version(workspaceID(after)); ok {
		t.Error("what x wrote after it was taken away was taken in")
	}
	if _, ok := s.state.Left[work.Identity.Machine]; !ok {
		t.Error("the leave of the machine just let in was not taken in")
	}
}
