package main

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/reconcile"
)

// A conflict copy's line says the machine that first published its content
// and that version's time, and only the time where the machine is not known.
func TestACopysOriginIsSaid(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 6, 10, 22, 0, 0, time.Local)
	c := reconcile.CopyStatus{Path: "a.conflict-1a2b3c4d.md", Of: "a.md", Machine: "m1", Time: at.UnixNano()}
	if got, want := copyOrigin(c), "from machine m1, of 2026-12-06 10:22:00"; got != want {
		t.Errorf("copyOrigin = %q, want %q", got, want)
	}
	c.Machine = ""
	if got, want := copyOrigin(c), "of 2026-12-06 10:22:00"; got != want {
		t.Errorf("copyOrigin of no machine = %q, want %q", got, want)
	}
}

// Every conflict copy and every file with conflict markers is listed, none
// left out past a count: each is a person's to do. Nothing is said of what
// there is none of.
func TestEveryCopyAndMarkedFileIsListed(t *testing.T) {
	t.Parallel()
	var copies []reconcile.CopyStatus
	var marked []string
	for i := range 12 {
		copies = append(copies, reconcile.CopyStatus{Path: fmt.Sprintf("f%02d.conflict-1a2b3c4d.md", i), Of: fmt.Sprintf("f%02d.md", i)})
		marked = append(marked, fmt.Sprintf("m%02d.md", i))
	}
	var out strings.Builder
	printUnresolved(&out, copies, marked)
	got := out.String()
	for _, want := range []string{"Conflict copies to resolve (12)", "f11.conflict-1a2b3c4d.md  (of f11.md, of ", "Files with conflict markers to resolve (12)", "  m11.md\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("the list lacks %q:\n%s", want, got)
		}
	}
	out.Reset()
	printUnresolved(&out, nil, nil)
	if out.Len() != 0 {
		t.Errorf("with nothing to resolve it says %q", out.String())
	}
}
