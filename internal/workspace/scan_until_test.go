package workspace

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// A scan past its Until returns what it has: the files its cache vouches
// for, and Unknown for every folder it had not listed and every file it had
// not read, so none of them is taken for deleted. The root is listed all
// the same.
func TestAScanPastItsTimeLeavesTheRestUnknown(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	old := time.Now().Add(-time.Hour)
	for _, p := range []string{"a.md", "d1/x.md", "d2/y.md"} {
		full := put(t, root, p, p+"\n")
		if err := os.Chtimes(full, time.Time{}, old); err != nil {
			t.Fatal(err)
		}
	}
	s := Scanner{Root: root, MaxSize: 1 << 20}
	last, err := s.Scan(t.Context(), Scan{})
	if err != nil {
		t.Fatal(err)
	}
	if last.Cut {
		t.Fatal("a scan with no Until says it was cut")
	}
	put(t, root, "b.md", "new\n")
	if err := os.Remove(filepath.Join(root, "d1", "x.md")); err != nil {
		t.Fatal(err)
	}
	s.Until = time.Now().Add(-time.Second)
	got, err := s.Scan(t.Context(), last)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Cut {
		t.Error("a scan past its Until does not say it was cut")
	}
	if len(got.Files) != 1 || got.Files[0] != last.Files[0] || got.Files[0].Path != "a.md" {
		t.Errorf("a scan past its Until holds %+v, want a.md as last held it", got.Files)
	}
	if want := []string{"b.md", "d1/", "d2/"}; !slices.Equal(got.Unknown, want) {
		t.Errorf("Unknown = %q, want %q", got.Unknown, want)
	}
	if len(got.Gone) != 0 || len(got.Read) != 0 {
		t.Errorf("a scan past its Until read %q and took %q for gone", got.Read, got.Gone)
	}
	// Not read for want of time is no problem to say of each file: a first
	// scan cut short would say it of tens of thousands.
	if len(got.Problems) != 0 {
		t.Errorf("a scan past its Until says problems: %+v", got.Problems)
	}

	s.Until = time.Now().Add(time.Hour)
	all, err := s.Scan(t.Context(), last)
	if err != nil {
		t.Fatal(err)
	}
	if all.Cut || !slices.Equal(all.Gone, []string{"d1/x.md"}) || !slices.Equal(all.Read, []string{"b.md"}) || len(all.Unknown) != 0 {
		t.Errorf("a scan within its Until: cut %v, gone %q, read %q, unknown %q", all.Cut, all.Gone, all.Read, all.Unknown)
	}
}

// A scan told to stop stops as at its Until: what it had not listed or read
// is Unknown, never gone; told nothing, it reads all.
func TestAScanToldToStopLeavesTheRestUnknown(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	old := time.Now().Add(-time.Hour)
	for _, p := range []string{"a.md", "d1/x.md"} {
		full := put(t, root, p, p+"\n")
		if err := os.Chtimes(full, time.Time{}, old); err != nil {
			t.Fatal(err)
		}
	}
	s := Scanner{Root: root, MaxSize: 1 << 20, Stop: func() bool { return false }}
	last, err := s.Scan(t.Context(), Scan{})
	if err != nil || last.Cut || len(last.Files) != 2 {
		t.Fatalf("a scan told nothing: %+v, %v", last, err)
	}
	if err := os.Remove(filepath.Join(root, "d1", "x.md")); err != nil {
		t.Fatal(err)
	}
	put(t, root, "b.md", "new\n")
	s.Stop = func() bool { return true }
	got, err := s.Scan(t.Context(), last)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Cut || !slices.Equal(got.Unknown, []string{"b.md", "d1/"}) || len(got.Gone) != 0 || len(got.Read) != 0 {
		t.Errorf("a scan told to stop: cut %v, unknown %q, gone %q, read %q", got.Cut, got.Unknown, got.Gone, got.Read)
	}
}
