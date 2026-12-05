package workspace

import (
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// shortPath returns path by its 8.3 short name, as Windows gives it.
func shortPath(t *testing.T, path string) string {
	t.Helper()
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n, err := windows.GetShortPathName(p, &buf[0], uint32(len(buf)))
	if err != nil {
		t.Fatal(err)
	}
	short := windows.UTF16ToString(buf[:n])
	if strings.EqualFold(filepath.Base(short), filepath.Base(path)) {
		t.Skipf("the volume of %s makes no short names", path)
	}
	return short
}

// Found by the independent review of step 8b, fixed since: A root named by a short name (NODE_M~1 for node_modules,
// CREDEN~1 for credentials, as Windows gives them, and as some tools print
// paths) is judged by that name: the root's own name and its ancestors' are
// never taken to their long form, so a root in node_modules, or a secrets
// folder itself, is taken.
func TestARootByItsShortNameIsJudgedByItsLongOne(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	put(t, base, "app/node_modules/pkg/index.js", "made by npm\n")
	put(t, base, "credentials/prod.txt", "user: admin\n")
	for name, root := range map[string]string{
		"in node_modules":       filepath.Join(shortPath(t, filepath.Join(base, "app", "node_modules")), "pkg"),
		"a credentials folder":  shortPath(t, filepath.Join(base, "credentials")),
		"its long name, for us": filepath.Join(base, "credentials"),
	} {
		err := CheckRoot(root)
		if err == nil {
			t.Errorf("%s: CheckRoot(%s) = nil", name, root)
			if s, err := (Scanner{Root: root, MaxSize: 1 << 20}).Scan(ctx, Scan{}); err == nil {
				t.Logf("  and a scan keeps %v", paths(s.Files))
			}
		}
	}
}
