package reconcile

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// fingerprintOfDir returns a digest of every file below dir, names and bytes,
// so that any change below it shows.
func fingerprintOfDir(t *testing.T, dir string) string {
	t.Helper()
	h := sha256.New()
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || d.Name() == lockFile {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, path)
		fmt.Fprintf(h, "%s\x00%x\x00", rel, sha256.Sum256(data))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

// A preview reports what the cycle then does, and changes nothing: not the
// state, not this machine's store, not the remote, not the files.
func TestAPreviewReportsTheCycleAndChangesNothing(t *testing.T) {
	t.Parallel()
	l, p, root := pair(t)
	laptop, pc := station{l, tree{t.TempDir()}}, station{p, tree{t.TempDir()}}
	laptop.write(t, fileA, memoryText("2026-11-29T10:00:00Z", threeParagraphs))
	laptop.write(t, fileB, memoryText("2026-11-29T10:00:00Z", "Bee.\n"))
	laptop.cycle(t)
	pc.cycle(t)
	laptop.write(t, fileA, memoryText("2026-11-29T12:00:00Z", strings.Replace(threeParagraphs, "First", "First, laptop,", 1)))
	laptop.remove(t, fileB)
	laptop.write(t, fileC, memoryText("2026-11-29T12:00:00Z", "Sea.\n"))
	laptop.cycle(t)
	pc.write(t, fileA, memoryText("2026-11-29T11:00:00Z", strings.Replace(threeParagraphs, "Third", "Third, PC,", 1)))

	before := []string{fingerprintOfDir(t, pc.State), fingerprintOfDir(t, root), fingerprintOfDir(t, pc.tree.projects)}
	preview, err := Preview(ctx, pc.Machine, pc.tree, policy())
	if err != nil {
		t.Fatal(err)
	}
	after := []string{fingerprintOfDir(t, pc.State), fingerprintOfDir(t, root), fingerprintOfDir(t, pc.tree.projects)}
	for i, what := range []string{"this machine's state", "the remote", "the files"} {
		if before[i] != after[i] {
			t.Errorf("the preview changed %s", what)
		}
	}
	if !preview.Preview {
		t.Error("the preview's report does not say it is one")
	}

	real := pc.cycle(t)
	if real.Preview {
		t.Error("a cycle's report says it is a preview")
	}
	for name, pair := range map[string][2][]string{
		"written": {preview.Written, real.Written},
		"removed": {preview.Removed, real.Removed},
		"merged":  {preview.Merged, real.Merged},
	} {
		if !slices.Equal(pair[0], pair[1]) {
			t.Errorf("%s: the preview said %v, the cycle did %v", name, pair[0], pair[1])
		}
	}
	if preview.Published != real.Published || preview.Read != real.Read {
		t.Errorf("the preview said %d published and %d read, the cycle %d and %d", preview.Published, preview.Read, real.Published, real.Read)
	}
	if !slices.Contains(real.Merged, fileA) || !slices.Contains(real.Removed, fileB) || !slices.Contains(real.Written, fileC) {
		t.Errorf("the scenario did not merge a, remove b and write c: %+v", real)
	}
}

// A preview stops for too many changes just as the cycle would.
func TestAPreviewStopsForTooManyChanges(t *testing.T) {
	t.Parallel()
	laptop, _ := stations(t)
	var paths []string
	for i := range 30 {
		p := fmt.Sprintf("C--src-acme-billing/memory/note-%02d.md", i)
		paths = append(paths, p)
		laptop.write(t, p, memoryText("2026-11-29T10:00:00Z", fmt.Sprintf("Note %d.\n", i)))
	}
	laptop.cycle(t)
	for _, p := range paths {
		laptop.remove(t, p)
	}
	if _, err := Preview(ctx, laptop.Machine, laptop.tree, policy()); !errors.Is(err, ErrTooManyChanges) {
		t.Errorf("a preview deleting every file = %v, want ErrTooManyChanges", err)
	}
}

func TestInspectSaysWhatAMachineKnows(t *testing.T) {
	t.Parallel()
	laptop, pc := stations(t)
	laptop.write(t, notesPath, memoryText("2026-11-29T10:00:00Z", threeParagraphs))
	laptop.write(t, laterPath, "- a note\n")
	laptop.cycle(t)
	pc.cycle(t)
	st, err := Inspect(pc.Identity, pc.State)
	if err != nil {
		t.Fatal(err)
	}
	if st.Machine != pc.Identity.Machine || st.Fingerprint != fingerprintOf(pc.Machine) || st.Epoch != 1 {
		t.Errorf("status names %s %s epoch %d", st.Machine, st.Fingerprint, st.Epoch)
	}
	if len(st.Members) != 2 || st.Files != 2 || st.Versions != 2 || st.Waiting != 0 || len(st.Unmerged) != 0 {
		t.Errorf("status = %+v", st)
	}
	for _, m := range st.Members {
		if m.Self != (m.Machine == pc.Identity.Machine) {
			t.Errorf("member %s marked self %v", m.Machine, m.Self)
		}
		if m.Machine == laptop.Identity.Machine && (m.Read != 3 || m.Fingerprint != fingerprintOf(laptop.Machine)) {
			t.Errorf("the laptop is known as %+v", m)
		}
	}

	// Edits made apart whose merge is waiting for content show as unmerged.
	laptop.write(t, notesPath, memoryText("2026-11-29T12:00:00Z", threeParagraphs+"\nLaptop.\n"))
	laptop.cycle(t)
	pc.write(t, notesPath, memoryText("2026-11-29T11:00:00Z", "PC.\n"+threeParagraphs))
	h := &hiding{}
	view := behind(pc, h)
	h.set(func(name string) bool { return strings.HasPrefix(name, "blobs/"+laptop.Identity.Machine+"/") })
	view.cycle(t)
	st, err = Inspect(pc.Identity, pc.State)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(st.Unmerged, []string{notesPath}) {
		t.Errorf("unmerged = %v, want [%s]", st.Unmerged, notesPath)
	}
}
