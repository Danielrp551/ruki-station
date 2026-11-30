package reconcile

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Found by the independent review: two memory files whose names differ only
// in case, as a Linux machine holds them (here, a folder made case-sensitive),
// reached a Windows machine, where the second can never be written; every
// idle cycle said it had changed while the cycle ran, which nothing had. It
// now says why it is not written, and the file the system takes it for is
// left as it is.
func TestNamesThatDifferOnlyInCaseAreSaidToBeSo(t *testing.T) {
	t.Parallel()
	laptop, pc := stations(t)
	if out, err := exec.CommandContext(t.Context(), "fsutil.exe", "file", "setCaseSensitiveInfo", laptop.tree.projects, "enable").CombinedOutput(); err != nil {
		t.Skipf("no case-sensitive folder here: %v %s", err, out)
	}
	upper := "C--src-acme-billing/memory/Notes.md"
	lower := "C--src-acme-billing/memory/notes.md"
	laptop.write(t, upper, "- upper\n")
	laptop.write(t, lower, "- lower\n")
	if entries, _ := os.ReadDir(filepath.Join(laptop.tree.projects, "C--src-acme-billing", "memory")); len(entries) != 2 {
		t.Skipf("the folder did not keep both names: %d", len(entries))
	}
	laptop.cycle(t)
	for i := range 3 {
		r := pc.cycle(t)
		for _, n := range r.Notes {
			if strings.Contains(n, "changed while this cycle ran") {
				t.Errorf("cycle %d: an idle cycle says a file changed while it ran: %s", i+1, n)
			}
		}
		if i > 0 && (len(r.Written) != 0 || !slices.ContainsFunc(r.Notes, func(n string) bool {
			return strings.Contains(n, "takes its name for") && strings.Contains(n, "cannot hold both")
		})) {
			t.Errorf("cycle %d: written %v, notes %v; want nothing written and the reason said", i+1, r.Written, r.Notes)
		}
	}
	entries, err := os.ReadDir(filepath.Join(pc.tree.projects, "C--src-acme-billing", "memory"))
	if err != nil || len(entries) != 1 {
		t.Fatalf("the PC holds %v, %v", entries, err)
	}
	data, err := os.ReadFile(filepath.Join(pc.tree.projects, "C--src-acme-billing", "memory", entries[0].Name()))
	want := map[string]string{"Notes.md": "- upper\n", "notes.md": "- lower\n"}[entries[0].Name()]
	if err != nil || string(data) != want {
		t.Errorf("the PC's %s holds %q, want %q", entries[0].Name(), data, want)
	}

	// Found by the second independent review: once the laptop deletes the
	// name the PC could not hold, the deletion is done, and said no more;
	// the PC's own file stays.
	held := "C--src-acme-billing/memory/" + entries[0].Name()
	other := upper
	if held == upper {
		other = lower
	}
	laptop.remove(t, other)
	if r := laptop.cycle(t); r.Published != 1 {
		t.Fatalf("the laptop's deletion: %+v", r)
	}
	for i := range 3 {
		r := pc.cycle(t)
		if len(r.Removed) != 0 || len(r.Notes) != 0 {
			t.Errorf("cycle %d after the deletion: removed %v, notes %v", i+1, r.Removed, r.Notes)
		}
	}
	if got, ok := pc.read(t, held); !ok || got != want {
		t.Errorf("the PC's %s holds %q, %v", held, got, ok)
	}
}
