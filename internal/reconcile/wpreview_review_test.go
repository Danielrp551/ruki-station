package reconcile

import (
	"errors"
	"fmt"
	"testing"
	"time"
)

// Tests of the independent review of step 12b, taken in: each showed a
// defect, fixed since, and its comment says it as it was.

// An edit made here is said "edit" in the preview's Send list. kindMade runs
// after the preview's dry publish put the version into the copy's graph, so
// restoredVersion finds the version itself (same content, same time) and an
// ordinary edit is listed as a file "restored" by a backup.
func TestPreviewCallsAnEditAnEdit(t *testing.T) {
	t.Parallel()
	laptop, pc := workspaceStations(t)
	laptop.put(t, "a.md", "one\n")
	laptop.cycle(t)
	pc.cycle(t)
	pc.put(t, "a.md", "one, edited on the PC\n")
	plan := pc.preview(t, pc.policy())
	kinds := map[string]string{}
	for _, v := range plan.Send {
		kinds[v.Path] = v.Kind
	}
	if kinds["a.md"] != "edit" {
		t.Errorf("an edit is listed as %q in the preview's Send (want \"edit\"); sends %+v", kinds["a.md"], plan.Send)
	}
}

// A preview whose scan was cut (a deadline given) lists part of the root;
// its manifest says nothing of the cut, Approve takes it, the gate opens,
// and what the preview never listed goes up through the caps, unseen.
func TestACutPreviewOpensTheGate(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	for i := range 30 {
		laptop.put(t, fmt.Sprintf("f%02d.md", i), fmt.Sprintf("file %d\n", i))
	}
	p := laptop.gated()
	p.Deadline, p.scanBy = time.Hour, -time.Second
	plan := laptop.preview(t, p)
	if !plan.Report.Cut {
		t.Fatalf("the preview's scan was not cut")
	}
	// Taken in with the answer: a cut preview is not approved, and the gate
	// stays shut.
	if err := Approve(laptop.Machine, laptop.root, plan.Manifest, plan.Manifest.Code()); !errors.Is(err, ErrApproval) {
		t.Errorf("a cut preview approved: %v", err)
	}
	if _, err := WorkspaceCycle(ctx, laptop.Machine, laptop.gated()); !errors.Is(err, ErrNotApproved) {
		t.Errorf("a cycle after a cut preview: %v", err)
	}
}

// CapsHold is said to be what the caps would hold without an approval; a
// preview taken while an earlier approval still names the same versions
// says the caps hold nothing, and the person may let that approval lapse.
func TestCapsHoldCountsAnEarlierApproval(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	for i := range 10 {
		laptop.put(t, fmt.Sprintf("f%02d.md", i), fmt.Sprintf("file %d\n", i))
	}
	caps := laptop.gated()
	caps.MaxNewFiles = 5
	first := laptop.approve(t, caps)
	second := laptop.preview(t, caps)
	if len(first.CapsHold) != 10 || len(second.CapsHold) != 10 {
		t.Errorf("the caps would hold %d at the first preview, %d at the second of the same files", len(first.CapsHold), len(second.CapsHold))
	}
}

// A preview takes no lock, so a scheduled cycle may run while it does; that
// cycle writes the root's marker (every cycle does), and the preview's own
// rootStill, before its dry publish and its write plan, then refuses the
// root: the preview fails with ErrRoot, "its marker changed while the cycle
// ran", though nothing is wrong with the root.
func TestAPreviewBesideACycleFailsWithErrRoot(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	for i := range 800 {
		laptop.put(t, fmt.Sprintf("d%02d/f%04d.md", i%50, i), fmt.Sprintf("file %d\n", i))
	}
	laptop.cycle(t)
	laptop.put(t, "changed.md", "a change to preview\n")
	done := make(chan struct{})
	cycles := make(chan error, 1)
	go func() {
		var first error
		for {
			select {
			case <-done:
				cycles <- first
				return
			default:
			}
			if _, err := WorkspaceCycle(ctx, laptop.Machine, laptop.policy()); err != nil && first == nil {
				first = err
			}
		}
	}()
	var rootErrs, ok int
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) && rootErrs == 0 {
		_, err := WorkspacePreview(ctx, laptop.Machine, laptop.policy())
		switch {
		case err == nil:
			ok++
		case errors.Is(err, ErrRoot):
			rootErrs++
			t.Logf("preview: %v", err)
		default:
			t.Logf("preview: other error: %v", err)
		}
	}
	close(done)
	if err := <-cycles; err != nil {
		t.Logf("a cycle beside the previews: %v", err)
	}
	if rootErrs > 0 {
		t.Errorf("%d previews failed with ErrRoot while cycles ran beside them (%d succeeded)", rootErrs, ok)
	}
}

// Two previews at once share one copy folder (the state's name and
// ".preview"): each removes it at its start and at its end, with no lock
// over the copy until it is opened. What each says, or why it fails.
func TestTwoPreviewsAtOnce(t *testing.T) {
	t.Parallel()
	laptop, _ := workspaceStations(t)
	for i := range 300 {
		laptop.put(t, fmt.Sprintf("d%02d/f%04d.md", i%20, i), fmt.Sprintf("file %d\n", i))
	}
	laptop.cycle(t)
	for i := range 40 {
		laptop.put(t, fmt.Sprintf("new/n%02d.md", i), fmt.Sprintf("new %d\n", i))
	}
	alone := laptop.preview(t, laptop.policy())
	// Taken in comparing what each would send: a manifest's code holds when
	// it was made.
	entries := func(m Manifest) string { return fmt.Sprint(m.Entries) }
	want := entries(alone.Manifest)
	errs, wrong, fine := map[string]int{}, 0, 0
	for range 15 {
		type result struct {
			plan WorkspacePlan
			err  error
		}
		out := make(chan result, 2)
		for range 2 {
			go func() {
				plan, err := WorkspacePreview(ctx, laptop.Machine, laptop.policy())
				out <- result{plan, err}
			}()
		}
		for range 2 {
			r := <-out
			switch {
			case r.err != nil:
				msg := r.err.Error()
				if len(msg) > 120 {
					msg = msg[:120]
				}
				errs[msg]++
			case entries(r.plan.Manifest) != want:
				wrong++
				t.Logf("a preview beside another says %d to send (alone: %d)", len(r.plan.Manifest.Entries), len(alone.Manifest.Entries))
			default:
				fine++
			}
		}
	}
	for msg, n := range errs {
		t.Logf("%d previews failed: %s", n, msg)
	}
	t.Logf("%d previews said what one alone says, %d said otherwise", fine, wrong)
	if wrong > 0 || len(errs) > 0 {
		t.Errorf("of previews run two at once, %d gave another manifest than one run alone, %d failed", wrong, len(errs))
	}
}
