package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// Why the names CheckPath refuses are refused, shown on Windows itself.

// Windows drops a final dot or space: the file written is another name.
func TestWindowsDropsAFinalDotOrSpace(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	for _, name := range []string{"trailing.", "trailing "} {
		if CheckPath(name) == nil {
			t.Fatalf("CheckPath took %q", name)
		}
		if err := os.WriteFile(filepath.Join(root, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "trailing" {
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Errorf("Windows kept %q; want the one file \"trailing\" both names became", names)
	}
}

// A short 8.3 name opens the file of the long name: a path written with it
// would land in another folder than it says.
func TestAShortNameOpensTheLongOne(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	// The second and third keep a "~" of their own in their aliases: found
	// by the independent review, the first CheckPath took those.
	for _, name := range []string{"Program Files Of Some Length", "a~b long name.txt", "~q long collision 1.txt"} {
		long := filepath.Join(root, name)
		if err := os.WriteFile(long, []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
		p, err := syscall.UTF16PtrFromString(long)
		if err != nil {
			t.Fatal(err)
		}
		buf := make([]uint16, 1024)
		n, err := syscall.GetShortPathName(p, &buf[0], uint32(len(buf)))
		if err != nil || n == 0 {
			t.Skipf("no short name here: %v", err)
		}
		short := filepath.Base(syscall.UTF16ToString(buf[:n]))
		if strings.EqualFold(short, name) {
			t.Skip("this volume keeps no 8.3 names")
		}
		if CheckPath(short) == nil {
			t.Errorf("CheckPath took the short name %q of %q", short, name)
		}
		a, errA := os.Lstat(filepath.Join(root, short))
		b, errB := os.Lstat(long)
		if errA != nil || errB != nil || !os.SameFile(a, b) {
			t.Errorf("the short name %q did not open %q: %v %v", short, long, errA, errB)
		}
	}
}

// Windows takes names differing only in case for one file, as Fold does.
func TestWindowsTakesCaseForOneFile(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "Data.csv"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	a, errA := os.Lstat(filepath.Join(root, "Data.csv"))
	b, errB := os.Lstat(filepath.Join(root, "dATA.CSV"))
	if errA != nil || errB != nil || !os.SameFile(a, b) || Fold("Data.csv") != Fold("dATA.CSV") {
		t.Errorf("Data.csv and dATA.CSV: %v %v, same file %v", errA, errB, errA == nil && errB == nil && os.SameFile(a, b))
	}
}
