package reconcile

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/ledger"
)

var errCrash = errors.New("crashed here")

// crashAt returns a hook that stops a cycle at its n-th durable step, as a
// crash would, and records the steps it saw; 0 never stops.
func crashAt(n int, steps *[]string) func(string) error {
	return func(step string) error {
		*steps = append(*steps, step)
		if len(*steps) == n {
			return errCrash
		}
		return nil
	}
}

const (
	fileA = "C--src-acme-billing/memory/a.md"
	fileB = "C--src-acme-billing/memory/b.md"
	fileC = "C--src-acme-billing/memory/c.md"
	fileD = "C--src-acme-other/memory/d.md"
)

// scenario sets two machines up with three files agreed on, then changes
// them on both: the laptop edits a, deletes b and makes c; the PC edits a
// elsewhere and makes d. crashing says which machine's cycle stops at step n.
func scenario(t *testing.T, crashing string, n int) ([]string, int) {
	t.Helper()
	laptop, pc := stations(t)
	laptop.write(t, fileA, memoryText("2026-11-29T10:00:00Z", threeParagraphs))
	laptop.write(t, fileB, memoryText("2026-11-29T10:00:00Z", "Bee.\n"))
	laptop.cycle(t)
	pc.cycle(t)

	laptop.write(t, fileA, memoryText("2026-11-29T12:00:00Z", strings.Replace(threeParagraphs, "First", "First, laptop,", 1)))
	laptop.remove(t, fileB)
	laptop.write(t, fileC, memoryText("2026-11-29T12:00:00Z", "Sea.\n"))
	pc.write(t, fileA, memoryText("2026-11-29T11:00:00Z", strings.Replace(threeParagraphs, "Third", "Third, PC,", 1)))
	pc.write(t, fileD, memoryText("2026-11-29T11:00:00Z", "Dee.\n"))

	var steps []string
	run := func(s station, crash bool) {
		hook := func(string) error { return nil }
		if crash {
			hook = crashAt(n, &steps)
		}
		_, err := cycle(ctx, s.Machine, s.tree, policy(), hook)
		if err != nil && !errors.Is(err, errCrash) {
			t.Fatalf("n=%d: cycle on the %s: %v", n, map[bool]string{true: "crashing machine", false: "other machine"}[crash], err)
		}
	}
	run(laptop, crashing == "laptop")
	run(pc, crashing == "pc")
	// Recovery: every machine runs on, with no crash.
	for _, s := range []station{laptop, pc, laptop, pc} {
		s.cycle(t)
	}

	sameTrees(t, laptop, pc)
	a, _ := laptop.read(t, fileA)
	for _, want := range []string{"First, laptop,", "Third, PC,", "2026-11-29T12:00:00Z"} {
		if !strings.Contains(a, want) {
			t.Fatalf("n=%d: a lost %q:\n%s", n, want, a)
		}
	}
	if _, ok := laptop.read(t, fileB); ok {
		t.Fatalf("n=%d: the deletion of b was lost", n)
	}
	for _, p := range []string{fileC, fileD} {
		if _, ok := laptop.read(t, p); !ok {
			t.Fatalf("n=%d: %s was lost", n, p)
		}
	}
	for _, s := range []station{laptop, pc} {
		if r := s.cycle(t); r.Published != 0 || len(r.Written) != 0 || len(r.Removed) != 0 || len(r.Merged) != 0 {
			t.Fatalf("n=%d: after recovering, a cycle still did %+v", n, r)
		}
	}
	return steps, publishedOnce(t, laptop)
}

// publishedOnce reads every change record on the remote and returns how many
// versions they list, failing if any version is listed twice: a cycle that
// stopped must not make its successor publish again what it published.
func publishedOnce(t *testing.T, s station) int {
	t.Helper()
	ses := openSession(t, s.Machine)
	defer ses.close()
	seen := map[string]bool{}
	for machine := range ses.state.Members {
		for seq := uint64(1); ; seq++ {
			object, err := ses.m.Remote.Get(ctx, ledger.Name(machine, seq), ledger.MaxRecord)
			if err != nil {
				break
			}
			r, err := ledger.Open(object, machine, seq, ses.state.Members[machine].Signing)
			if err != nil {
				t.Fatal(err)
			}
			if r.Kind != ledger.Change {
				continue
			}
			plain, err := ledger.OpenBody(ses.key, r)
			if err != nil {
				t.Fatal(err)
			}
			var body changeBody
			if err := json.Unmarshal(plain, &body); err != nil {
				t.Fatal(err)
			}
			for _, v := range body.Versions {
				if seen[v.ID()] {
					t.Fatalf("version %s of %s is published twice", short(v.ID()), v.Path)
				}
				seen[v.ID()] = true
			}
		}
	}
	return len(seen)
}

// A cycle stopped at any of its durable steps, on either machine, is
// recovered by the cycles that follow: both machines end the same, with
// every edit made on either, and nothing is published twice in conflict.
func TestACycleStoppedAnywhereRecovers(t *testing.T) {
	t.Parallel()
	for _, crashing := range []string{"laptop", "pc"} {
		steps, versions := scenario(t, crashing, 0)
		if len(steps) < 4 {
			t.Fatalf("the %s's cycle has only %d durable steps: %v", crashing, len(steps), steps)
		}
		t.Logf("%s's cycle: %d steps %v", crashing, len(steps), steps)
		for n := 1; n <= len(steps); n++ {
			t.Run(crashing+"/"+steps[n-1], func(t *testing.T) {
				// A stop makes no version a run without one would not make.
				if _, got := scenario(t, crashing, n); got != versions {
					t.Errorf("stopped at step %d, the machines published %d versions; without stopping, %d", n, got, versions)
				}
			})
		}
	}
}
