package workspace

import (
	"strings"
	"testing"
)

// folderLink makes link lead to the folder target: a junction, as Windows
// makes them without privileges.
func folderLink(t *testing.T, link, target string) {
	t.Helper()
	junction(t, link, target)
}

// A marker above the root that another program holds, so that it cannot be
// read, says nothing of its folder: the root is refused until it can be
// told, never taken as if the folder were plain.
func TestAMarkerAboveTheRootThatCannotBeReadRefusesIt(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	root := mkdir(t, base, "src")
	hold(t, put(t, base, "CACHEDIR.TAG", "Signature: 8a477f597d28d172789f06886806bc55\n"))
	if err := CheckRoot(root); err == nil || !strings.Contains(err.Error(), "could not be read") {
		t.Errorf("a root below a held marker: %v", err)
	}
}
