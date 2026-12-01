package reconcile

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/ledger"
	"github.com/Danielrp551/ruki-station/internal/remote"
)

// moved returns s on the remote kept in root: its identity and its memory,
// and a state folder of its own there.
func moved(t *testing.T, s station, root string) station {
	t.Helper()
	f, err := remote.OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	return station{Machine{Remote: f, Identity: s.Identity, State: t.TempDir()}, s.tree}
}

// edited is threeParagraphs with the paragraph that begins with which
// rewritten as said.
func edited(which, said string) string {
	return strings.Replace(threeParagraphs, which+" paragraph.", which+" paragraph, "+said+".", 1)
}

// mustLeave makes s leave its remote, taking nobody away.
func mustLeave(t *testing.T, s station) {
	t.Helper()
	if _, err := Leave(ctx, s.Machine, nil, ""); err != nil {
		t.Fatal(err)
	}
}

// cycleLeft runs a cycle on a remote every other member left: it must say
// so, and is to have written what they published.
func cycleLeft(t *testing.T, s station) Report {
	t.Helper()
	r, err := Cycle(ctx, s.Machine, s.tree, policy())
	if !errors.Is(err, ErrLeft) || !strings.Contains(err.Error(), "every other machine left it") {
		t.Fatalf("cycle on %s = %v, want ErrLeft for every other machine leaving", s.Identity.Machine[:8], err)
	}
	return r
}

// start makes s start the remote kept in root and run its first cycle there.
func start(t *testing.T, s station, root string) station {
	t.Helper()
	m := moved(t, s, root)
	if err := Init(ctx, m.Machine); err != nil {
		t.Fatal(err)
	}
	m.cycle(t)
	return m
}

// joinAfter moves s, which leaves its remote, to the remote first started
// in root, first letting it in.
func joinAfter(t *testing.T, first, s station, root string) station {
	t.Helper()
	mustLeave(t, s)
	m := moved(t, s, root)
	enroll(t, first.Machine, m.Machine)
	return m
}

// The machine every other member left writes what they published before
// leaving, where it changed nothing, and nothing else: an edit, a new file
// and a deletion made here are neither published nor written over, and they
// wait for the remote it moves to. Found in the move to the bucket: it
// stopped before writing anything.
func TestTheLastMachineWritesWhatTheOthersPublishedBeforeLeaving(t *testing.T) {
	t.Parallel()
	laptop, pc := stations(t)
	both := "C--src-acme-billing/memory/both.md"
	gone := "C--src-acme-billing/memory/gone.md"
	fresh := "C--src-acme-billing/memory/fresh.md"
	original := memoryText("2026-12-01T09:00:00Z", threeParagraphs)
	for _, p := range []string{notesPath, both, gone} {
		laptop.write(t, p, original)
	}
	laptop.cycle(t)
	pc.cycle(t)
	theirs := memoryText("2026-12-01T09:00:00Z", edited("First", "by the laptop"))
	for _, p := range []string{notesPath, both, gone} {
		laptop.write(t, p, theirs)
	}
	laptop.cycle(t)
	mine := memoryText("2026-12-01T09:00:00Z", edited("Third", "by the PC"))
	pc.write(t, both, mine)
	pc.remove(t, gone)
	mustLeave(t, laptop)
	pc.write(t, fresh, mine)
	published := logSeq(t, pc.Machine, pc.Identity.Machine)

	r := cycleLeft(t, pc)
	if !slices.Equal(r.Written, []string{notesPath}) || len(r.Removed) != 0 || r.Published != 0 || len(r.Merged) != 0 {
		t.Errorf("written %v, removed %v, published %d, merged %v", r.Written, r.Removed, r.Published, r.Merged)
	}
	if r.Read != 2 {
		t.Errorf("read %d records, want the laptop's change and its leave", r.Read)
	}
	for path, want := range map[string]string{notesPath: theirs, both: mine, fresh: mine} {
		if got, _ := pc.read(t, path); got != want {
			t.Errorf("%s holds:\n%s", path, got)
		}
	}
	if _, here := pc.read(t, gone); here {
		t.Error("a file deleted here came back")
	}
	if got := logSeq(t, pc.Machine, pc.Identity.Machine); got != published {
		t.Errorf("the PC's log went from %d to %d records", published, got)
	}
	for _, n := range r.Notes {
		if strings.Contains(n, "left this remote for another") {
			t.Errorf("a remote every other member left notes a departure: %q", n)
		}
	}

	// The edit made here is undone: the next cycle, which reads nothing,
	// writes the laptop's.
	pc.write(t, both, original)
	r = cycleLeft(t, pc)
	if got, _ := pc.read(t, both); got != theirs || r.Read != 0 || !slices.Equal(r.Written, []string{both}) {
		t.Errorf("read %d, written %v; the file holds:\n%s", r.Read, r.Written, got)
	}
	if r := cycleLeft(t, pc); len(r.Written) != 0 {
		t.Errorf("an idle cycle wrote %v", r.Written)
	}
}

// A dry run on a remote every other member left says what it would write,
// and writes and keeps nothing.
func TestADryRunOnARemoteEveryOtherMemberLeftWritesNothing(t *testing.T) {
	t.Parallel()
	laptop, pc := stations(t)
	laptop.write(t, notesPath, memoryText("2026-12-01T09:00:00Z", threeParagraphs))
	laptop.cycle(t)
	pc.cycle(t)
	theirs := memoryText("2026-12-01T09:00:00Z", edited("First", "by the laptop"))
	laptop.write(t, notesPath, theirs)
	laptop.cycle(t)
	mustLeave(t, laptop)
	state := filepath.Join(pc.State, stateFile)
	before, err := os.ReadFile(state)
	if err != nil {
		t.Fatal(err)
	}
	r, err := Preview(ctx, pc.Machine, pc.tree, policy())
	if !errors.Is(err, ErrLeft) || !r.Preview || !slices.Equal(r.Written, []string{notesPath}) {
		t.Errorf("Preview = %v, preview %v, written %v", err, r.Preview, r.Written)
	}
	if got, _ := pc.read(t, notesPath); got == theirs {
		t.Error("a dry run wrote the file")
	}
	if after, _ := os.ReadFile(state); !bytes.Equal(after, before) {
		t.Error("a dry run saved the state")
	}
}

// A machine that made a remote of its own in the folder is not said on a
// remote every other member left: nothing synchronizes there any more.
func TestARemoteEveryOtherMemberLeftLooksForNoOtherGenesis(t *testing.T) {
	t.Parallel()
	laptop, pc := stations(t)
	mustLeave(t, laptop)
	id := machine(t, t.TempDir()).Identity
	object, err := ledger.Sign(ledger.Record{Machine: id.Machine, Seq: 1, Epoch: 1, Kind: ledger.Genesis, Body: []byte("{}")}, id.Signing)
	if err != nil {
		t.Fatal(err)
	}
	if err := pc.Remote.Put(ctx, ledger.Name(id.Machine, 1), object); err != nil {
		t.Fatal(err)
	}
	for _, n := range cycleLeft(t, pc).Notes {
		if strings.Contains(n, "made a remote of its own") {
			t.Errorf("said: %q", n)
		}
	}
}

// On a remote every other member left, versions made apart are not merged:
// a merge is a version made here, which nobody would read.
func TestTheLastMachineMergesNothing(t *testing.T) {
	t.Parallel()
	laptop, pc := stations(t)
	laptop.write(t, notesPath, memoryText("2026-12-01T09:00:00Z", threeParagraphs))
	laptop.cycle(t)
	pc.cycle(t)
	next := logSeq(t, pc.Machine, pc.Identity.Machine) + 1
	mine := memoryText("2026-12-01T10:00:00Z", edited("Third", "by the PC"))
	pc.write(t, notesPath, mine)
	pc.cycle(t)
	// The laptop edits and publishes without having read the PC's edit.
	blind := staleView(laptop, pc, next)
	blind.write(t, notesPath, memoryText("2026-12-01T10:00:00Z", edited("First", "by the laptop")))
	blind.cycle(t)
	mustLeave(t, laptop)
	published := logSeq(t, pc.Machine, pc.Identity.Machine)
	r := cycleLeft(t, pc)
	if len(r.Merged) != 0 || r.Published != 0 || len(r.Written) != 0 {
		t.Errorf("merged %v, published %d, written %v", r.Merged, r.Published, r.Written)
	}
	if got := logSeq(t, pc.Machine, pc.Identity.Machine); got != published {
		t.Errorf("the PC's log went from %d to %d records", published, got)
	}
	if got, _ := pc.read(t, notesPath); got != mine {
		t.Errorf("the PC holds:\n%s", got)
	}
}

// Only the last machine every other member left writes what they
// published: a machine that left too, or that a leave took away, writes
// nothing more, not even what it read before and has not written yet.
func TestAMachineThatLeftOrWasTakenAwayWritesNothing(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		go_  func(t *testing.T, laptop, pc station)
		says string
	}{
		{"it left too", func(t *testing.T, laptop, pc station) {
			mustLeave(t, laptop)
			mustLeave(t, pc)
		}, "this machine left it"},
		{"taken away", func(t *testing.T, laptop, pc station) {
			if _, err := Leave(ctx, laptop.Machine, []string{pc.Identity.Machine}, ""); err != nil {
				t.Fatal(err)
			}
		}, "took this machine away"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			laptop, pc := stations(t)
			original := memoryText("2026-12-01T09:00:00Z", threeParagraphs)
			laptop.write(t, notesPath, original)
			laptop.cycle(t)
			pc.cycle(t)
			laptop.write(t, notesPath, memoryText("2026-12-01T09:00:00Z", edited("First", "by the laptop")))
			laptop.cycle(t)
			// The PC reads the laptop's edit, whose content has not arrived.
			h := &hiding{}
			h.set(func(name string) bool { return strings.HasPrefix(name, "blobs/") })
			if r := behind(pc, h).cycle(t); len(r.Written) != 0 {
				t.Fatalf("written %v with the content hidden", r.Written)
			}
			tc.go_(t, laptop, pc)
			cycleFails(t, pc, tc.says)
			if got, _ := pc.read(t, notesPath); got != original {
				t.Errorf("the PC wrote:\n%s", got)
			}
		})
	}
}

// The move of the first two machines to a bucket, as it went: the laptop
// published an edit and left a minute later; the PC's next cycle, now the
// last machine there, writes it. On the new remote, which starts from that
// edit, the PC's file is the same version, and it takes the laptop's next
// one with no merge. It was a conflict over the whole file: the PC's cycle
// stopped before writing anything, and its file had no ancestor there.
func TestTheMoveAsItWentHasNoConflict(t *testing.T) {
	t.Parallel()
	laptop, pc := stations(t)
	laptop.write(t, notesPath, memoryText("2026-12-01T07:47:40Z", threeParagraphs))
	laptop.cycle(t)
	pc.cycle(t)
	laptop.write(t, notesPath, memoryText("2026-12-01T07:47:40Z", edited("Second", "at 02:53")))
	laptop.cycle(t)
	mustLeave(t, laptop)
	root := t.TempDir()
	if r := cycleLeft(t, pc); !slices.Equal(r.Written, []string{notesPath}) {
		t.Errorf("the PC's last cycle there wrote %v", r.Written)
	}
	lap := start(t, laptop, root)
	last := memoryText("2026-12-01T07:47:40Z", edited("Second", "at 02:57"))
	lap.write(t, notesPath, last)
	lap.cycle(t)
	moving := joinAfter(t, lap, pc, root)
	r := moving.cycle(t)
	if got, _ := moving.read(t, notesPath); got != last || r.Published != 0 || len(r.Merged) != 0 || len(r.Conflicts) != 0 {
		t.Errorf("published %d, merged %v, conflicts %v; the PC holds:\n%s", r.Published, r.Merged, r.Conflicts, got)
	}
}

// An edit one machine published just before the other left, which the
// other never wrote, is not lost when the first moves after: the first to
// move started the new remote with what came before the edit, and the two
// meet in a conflict that keeps both.
func TestAnEditTheFirstToMoveNeverWroteIsKept(t *testing.T) {
	t.Parallel()
	laptop, pc := stations(t)
	laptop.write(t, notesPath, memoryText("2026-12-01T09:00:00Z", threeParagraphs))
	laptop.cycle(t)
	pc.cycle(t)
	mine := memoryText("2026-12-01T10:00:00Z", edited("Third", "by the PC"))
	pc.write(t, notesPath, mine)
	pc.cycle(t)
	mustLeave(t, laptop)
	root := t.TempDir()
	lap := start(t, laptop, root)
	cycleLeft(t, pc)
	moving := joinAfter(t, lap, pc, root)
	if r := moving.cycle(t); !slices.Equal(r.Conflicts, []string{notesPath}) {
		t.Errorf("the PC's conflicts = %v", r.Conflicts)
	}
	lap.cycle(t)
	for _, s := range []station{lap, moving} {
		if got, _ := s.read(t, notesPath); !strings.Contains(got, "Third paragraph, by the PC.") || !strings.Contains(got, "Third paragraph.\n") {
			t.Errorf("%s holds:\n%s", s.Identity.Machine[:8], got)
		}
	}
}

// Found by the independent review: edits made apart and never merged before
// both machines moved are both kept, in a conflict, since nothing either
// knew says which came first.
func TestEditsNeverMergedBeforeMovingAreBothKept(t *testing.T) {
	t.Parallel()
	laptop, pc := stations(t)
	laptop.write(t, notesPath, memoryText("2026-12-01T09:00:00Z", threeParagraphs))
	laptop.cycle(t)
	pc.cycle(t)
	next := logSeq(t, pc.Machine, pc.Identity.Machine) + 1
	pc.write(t, notesPath, memoryText("2026-12-01T10:00:00Z", edited("Third", "by the PC")))
	pc.cycle(t)
	blind := staleView(laptop, pc, next)
	blind.write(t, notesPath, memoryText("2026-12-01T10:00:00Z", edited("First", "by the laptop")))
	blind.cycle(t)
	mustLeave(t, laptop)
	root := t.TempDir()
	lap := start(t, laptop, root)
	moving := joinAfter(t, lap, pc, root)
	moving.cycle(t)
	got, _ := moving.read(t, notesPath)
	if !strings.Contains(got, "First paragraph, by the laptop.") || !strings.Contains(got, "Third paragraph, by the PC.") {
		t.Errorf("the PC holds:\n%s", got)
	}
}

// Found by the independent review: a machine that moves to the remote of
// another group, which holds a file of the same name, keeps its own in a
// conflict with theirs.
func TestMovingToAnotherGroupsRemoteKeepsBoth(t *testing.T) {
	t.Parallel()
	laptop, pc := stations(t)
	laptop.write(t, notesPath, memoryText("2026-12-01T09:00:00Z", "Ours.\n"))
	laptop.cycle(t)
	pc.cycle(t)
	root := t.TempDir()
	other := station{machine(t, root), tree{t.TempDir()}}
	if err := Init(ctx, other.Machine); err != nil {
		t.Fatal(err)
	}
	other.write(t, notesPath, memoryText("2026-12-01T09:00:00Z", "Theirs.\n"))
	other.cycle(t)
	moving := joinAfter(t, other, pc, root)
	moving.cycle(t)
	if got, _ := moving.read(t, notesPath); !strings.Contains(got, "Ours.") || !strings.Contains(got, "Theirs.") {
		t.Errorf("the PC holds:\n%s", got)
	}
}

// A conflict is said on every machine that writes it, not only on the one
// that merged. Found in the move to the bucket: the laptop wrote the PC's
// merge, markers and all, and said there was no conflict.
func TestAConflictIsSaidWhereverItIsWritten(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		laptop, pc   string
		wantConflict bool
	}{
		{"in the body", edited("Second", "by the laptop"), edited("Second", "by the PC"), true},
		{"merged cleanly", edited("First", "by the laptop"), edited("Third", "by the PC"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			laptop, pc := stations(t)
			laptop.write(t, notesPath, memoryText("2026-12-01T09:00:00Z", threeParagraphs))
			laptop.cycle(t)
			pc.cycle(t)
			laptop.write(t, notesPath, memoryText("2026-12-01T10:00:00Z", tc.laptop))
			pc.write(t, notesPath, memoryText("2026-12-01T10:00:00Z", tc.pc))
			laptop.cycle(t)
			if r := pc.cycle(t); !slices.Equal(r.Merged, []string{notesPath}) || (len(r.Conflicts) != 0) != tc.wantConflict || len(r.Conflicts) > 1 {
				t.Errorf("the PC merged %v, conflicts %v", r.Merged, r.Conflicts)
			}
			if r, err := Preview(ctx, laptop.Machine, laptop.tree, policy()); err != nil || (len(r.Conflicts) != 0) != tc.wantConflict {
				t.Errorf("the laptop's dry run: conflicts %v, %v", r.Conflicts, err)
			}
			r := laptop.cycle(t)
			if !slices.Equal(r.Written, []string{notesPath}) || (len(r.Conflicts) != 0) != tc.wantConflict || len(r.Conflicts) > 1 || len(r.Merged) != 0 {
				t.Errorf("the laptop wrote %v, merged %v, conflicts %v", r.Written, r.Merged, r.Conflicts)
			}
			if !tc.wantConflict {
				return
			}
			// An edit that leaves the markers in is still a conflict where
			// it is written.
			got, _ := laptop.read(t, notesPath)
			laptop.write(t, notesPath, strings.Replace(got, "First paragraph.", "First paragraph, by the laptop again.", 1))
			laptop.cycle(t)
			if r := pc.cycle(t); !slices.Equal(r.Written, []string{notesPath}) || !slices.Equal(r.Conflicts, []string{notesPath}) {
				t.Errorf("the PC wrote %v, conflicts %v", r.Written, r.Conflicts)
			}
		})
	}
}

// A conflict in the frontmatter alone is said where it is written too: its
// opening marker says where it is after the version's name.
func TestAConflictInTheFrontmatterIsSaidWhereverItIsWritten(t *testing.T) {
	t.Parallel()
	laptop, pc := stations(t)
	doc := func(description string) string {
		return "---\nname: notes\ndescription: " + description + "\nmetadata:\n  type: project\n---\nBody.\n"
	}
	laptop.write(t, notesPath, doc("billing notes"))
	laptop.cycle(t)
	pc.cycle(t)
	laptop.write(t, notesPath, doc("the laptop's notes"))
	pc.write(t, notesPath, doc("the PC's notes"))
	laptop.cycle(t)
	if r := pc.cycle(t); !slices.Equal(r.Conflicts, []string{notesPath}) {
		t.Fatalf("the PC's conflicts = %v", r.Conflicts)
	}
	got, _ := pc.read(t, notesPath)
	if !strings.Contains(got, ", in the frontmatter above") || strings.Contains(got, "|||||||") {
		t.Fatalf("not a conflict in the frontmatter alone:\n%s", got)
	}
	if r := laptop.cycle(t); !slices.Equal(r.Conflicts, []string{notesPath}) {
		t.Errorf("the laptop's conflicts = %v", r.Conflicts)
	}
}

// Text a person wrote that looks like markers is no conflict, in a merge
// that merged cleanly: only markers naming the merge's own history are.
func TestMarkersAPersonWroteAreNoConflict(t *testing.T) {
	t.Parallel()
	laptop, pc := stations(t)
	quoted := "<<<<<<< version 5564922c7a56\n=======\n>>>>>>> version 8ea43a18132e\n\n"
	laptop.write(t, notesPath, memoryText("2026-12-01T09:00:00Z", quoted+threeParagraphs))
	laptop.cycle(t)
	pc.cycle(t)
	laptop.write(t, notesPath, memoryText("2026-12-01T10:00:00Z", quoted+edited("First", "by the laptop")))
	pc.write(t, notesPath, memoryText("2026-12-01T10:00:00Z", quoted+edited("Third", "by the PC")))
	laptop.cycle(t)
	if r := pc.cycle(t); !slices.Equal(r.Merged, []string{notesPath}) || len(r.Conflicts) != 0 {
		t.Fatalf("the PC merged %v, conflicts %v", r.Merged, r.Conflicts)
	}
	if r := laptop.cycle(t); !slices.Equal(r.Written, []string{notesPath}) || len(r.Conflicts) != 0 {
		t.Errorf("the laptop wrote %v, conflicts %v", r.Written, r.Conflicts)
	}
}

// unreachable is a remote nothing can be read from, as a share switched off
// once every machine moved.
type unreachable struct{ remote.Remote }

func (unreachable) Get(context.Context, string, int64) ([]byte, error) {
	return nil, errors.New("the network path was not found")
}

func (unreachable) List(context.Context, string) ([]string, error) {
	return nil, errors.New("the network path was not found")
}

// A remote every other member left is not read again once this machine
// knows it: out of reach since, the cycle still says the remote was left,
// not that it cannot be reached.
func TestARemoteEveryOtherMemberLeftIsNotReadAgain(t *testing.T) {
	t.Parallel()
	laptop, pc := stations(t)
	laptop.write(t, notesPath, memoryText("2026-12-01T09:00:00Z", threeParagraphs))
	laptop.cycle(t)
	pc.cycle(t)
	mustLeave(t, laptop)
	cycleLeft(t, pc)
	off := pc
	off.Remote = unreachable{pc.Remote}
	cycleLeft(t, off)
}

// A cycle on a remote every other member left that cannot save its state
// says so, with the remote left.
func TestALastCycleThatCannotSaveSaysSo(t *testing.T) {
	t.Parallel()
	laptop, pc := stations(t)
	laptop.write(t, notesPath, memoryText("2026-12-01T09:00:00Z", threeParagraphs))
	laptop.cycle(t)
	pc.cycle(t)
	laptop.write(t, notesPath, memoryText("2026-12-01T10:00:00Z", edited("First", "by the laptop")))
	laptop.cycle(t)
	mustLeave(t, laptop)
	state := filepath.Join(pc.State, stateFile)
	block := func(step string) error {
		if step == "save" {
			if err := os.Remove(state); err != nil {
				return err
			}
			return os.Mkdir(state, 0o700)
		}
		return nil
	}
	_, err := cycle(ctx, pc.Machine, pc.tree, policy(), block)
	if !errors.Is(err, ErrLeft) || !strings.Contains(err.Error(), "saving the state") {
		t.Errorf("cycle = %v, want ErrLeft and the state not saved", err)
	}
}
