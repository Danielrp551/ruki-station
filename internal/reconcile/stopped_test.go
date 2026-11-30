package reconcile

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Found by the independent review: after a cycle stopped once it had
// published an edit, the next edit made here, to the file as it then was,
// was merged against its own earlier self: conflict markers, a line twice.
func TestAnEditAfterACycleStoppedOncePublishedIsAPlainEdit(t *testing.T) {
	t.Parallel()
	laptop, pc := stations(t)
	laptop.write(t, notesPath, memoryText("2026-11-29T10:00:00Z", threeParagraphs))
	laptop.cycle(t)
	pc.cycle(t)
	laptop.write(t, notesPath, memoryText("2026-11-29T12:00:00Z", threeParagraphs+"\nLine one.\n"))
	var steps []string
	if _, err := cycle(ctx, laptop.Machine, laptop.tree, policy(), crashAt(2, &steps)); !errors.Is(err, errCrash) || steps[1] != "record" {
		t.Fatalf("the cycle did not stop after its record: %v %v", err, steps)
	}
	want := memoryText("2026-11-29T13:00:00Z", threeParagraphs+"\nLine one.\n\nLine two.\n")
	laptop.write(t, notesPath, want)
	r := laptop.cycle(t)
	got, _ := laptop.read(t, notesPath)
	if len(r.Merged) != 0 || len(r.Conflicts) != 0 || got != want {
		t.Errorf("a plain edit after a stopped cycle was merged with itself: merged %v, conflicts %v\n%s", r.Merged, r.Conflicts, got)
	}
	pc.cycle(t)
	if got, _ := pc.read(t, notesPath); got != want {
		t.Errorf("the PC holds\n%s", got)
	}
}

// Found by the independent review: the same after a cycle stopped once it
// had written another machine's edit here.
func TestAnEditAfterACycleStoppedOnceWrittenIsAPlainEdit(t *testing.T) {
	t.Parallel()
	laptop, pc := stations(t)
	laptop.write(t, notesPath, memoryText("2026-11-29T10:00:00Z", threeParagraphs))
	laptop.cycle(t)
	pc.cycle(t)
	laptop.write(t, notesPath, memoryText("2026-11-29T12:00:00Z", threeParagraphs+"\nFrom the laptop.\n"))
	laptop.cycle(t)
	var steps []string
	if _, err := cycle(ctx, pc.Machine, pc.tree, policy(), crashAt(1, &steps)); !errors.Is(err, errCrash) || steps[0] != "write" {
		t.Fatalf("the cycle did not stop after its write: %v %v", err, steps)
	}
	written, _ := pc.read(t, notesPath)
	want := strings.Replace(written, "2026-11-29T12:00:00Z", "2026-11-29T13:00:00Z", 2) + "\nFrom the PC.\n"
	pc.write(t, notesPath, want)
	r := pc.cycle(t)
	if got, _ := pc.read(t, notesPath); len(r.Conflicts) != 0 || len(r.Merged) != 0 || got != want {
		t.Errorf("merged %v, conflicts %v:\n%s", r.Merged, r.Conflicts, got)
	}
}

// Found by the independent review: a cycle stopped after removing a file
// another machine deleted made this machine publish a deletion of its own
// and a merge of the two.
func TestAStopAfterARemovalPublishesNothingMore(t *testing.T) {
	t.Parallel()
	count := func(stop bool) int {
		laptop, pc := stations(t)
		laptop.write(t, notesPath, memoryText("2026-11-29T10:00:00Z", threeParagraphs))
		// A file that stays: a cycle never leaves a machine with none.
		laptop.write(t, laterPath, "- stays\n")
		laptop.cycle(t)
		pc.cycle(t)
		laptop.write(t, notesPath, memoryText("2026-11-29T12:00:00Z", threeParagraphs+"\nMore.\n"))
		laptop.cycle(t)
		laptop.remove(t, notesPath)
		laptop.cycle(t)
		if stop {
			var steps []string
			if _, err := cycle(ctx, pc.Machine, pc.tree, policy(), crashAt(1, &steps)); !errors.Is(err, errCrash) || steps[0] != "write" {
				t.Fatalf("the cycle did not stop after its removal: %v %v", err, steps)
			}
		}
		for _, s := range []station{pc, laptop, pc} {
			s.cycle(t)
		}
		return publishedOnce(t, laptop)
	}
	if without, with := count(false), count(true); with != without {
		t.Errorf("without a stop %d versions are published; stopped after removing the file, %d", without, with)
	}
}

// A journal left by a stopped cycle is replayed once and removed, so an
// older one never undoes a newer state.
func TestTheJournalIsReplayedOnceAndRemoved(t *testing.T) {
	t.Parallel()
	laptop, pc := stations(t)
	laptop.write(t, notesPath, memoryText("2026-11-29T10:00:00Z", threeParagraphs))
	laptop.cycle(t)
	var steps []string
	if _, err := cycle(ctx, pc.Machine, pc.tree, policy(), crashAt(1, &steps)); !errors.Is(err, errCrash) {
		t.Fatal(err)
	}
	if !journalExists(pc) {
		t.Fatal("the stopped cycle left no journal")
	}
	s := openSession(t, pc.Machine)
	head := s.graph.Heads(notesPath)
	local := s.state.Local[notesPath]
	s.close()
	if journalExists(pc) {
		t.Error("loading the state did not remove the journal it replayed")
	}
	if local == "" || (len(head) == 1 && local != head[0]) {
		t.Errorf("after the replay the PC's file is version %q", local)
	}
	// A cycle that finishes leaves no journal behind either.
	pc.write(t, notesPath, memoryText("2026-11-29T11:00:00Z", threeParagraphs+"\nFrom the PC.\n"))
	pc.cycle(t)
	if journalExists(pc) {
		t.Error("a cycle that finished left its journal")
	}
}

func journalExists(s station) bool {
	_, err := readFileIfAny(s.State, journalFile)
	return err == nil
}

func readFileIfAny(dir, name string) ([]byte, error) {
	return os.ReadFile(filepath.Join(dir, name))
}
