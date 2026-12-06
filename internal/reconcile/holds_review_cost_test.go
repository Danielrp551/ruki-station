package reconcile

import (
	"fmt"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/workspace"
)

// The reason of each held path is looked up in a map of the scan's holds
// built once per scan: found by the independent review of step 9a, the map
// was built again for each held path, a cost of holds times held paths
// every cycle (11.5 s for 10,000 held paths and 5,000 holds).
func TestTheReasonOfAHoldCostsOneLookupPerHeldPath(t *testing.T) {
	why := map[string]string{}
	for i := range 5000 {
		why[workspace.Fold(fmt.Sprintf("litter/f%05d.tmp", i))] = workspace.Litter.String()
	}
	why[workspace.Fold("archive")] = workspace.Ignored.String()
	// The quickest of three: one took 1.2 s, 16 ms alone, while the whole
	// suite ran on the machine.
	took := time.Hour
	for range 3 {
		held := map[string]string{}
		start := time.Now()
		heldBy := map[string]string{} // as the scan builds it, once
		for f := range why {
			heldBy[f] = f
		}
		for i := range 10000 {
			path := fmt.Sprintf("archive/x%05d.md", i)
			held[path] = "held here as " + why[workspace.Fold(coveringHold(path, heldBy))]
		}
		took = min(took, time.Since(start))
	}
	if took > time.Second {
		t.Errorf("the reasons of 10,000 held paths took %v", took)
	} else {
		t.Logf("took %v", took)
	}
}
