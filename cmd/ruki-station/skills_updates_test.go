package main

import (
	"strings"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/skills"
)

// A version that nothing can bring is said with why, and no command is offered
// for it; one that waits for a word is, with the command.
func TestWhatIsOfferedOfTheUpdates(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	sayUpdates(&b, skills.UpdateReport{Newer: map[string]skills.Newer{
		"never": {Waits: "its new version has no SKILL.md", Never: true},
		"soon":  {Trusted: true, Waits: "brought by itself once its author has had it two days"},
		"word":  {Waits: "brought at the owner's word"},
	}})
	for _, line := range strings.Split(strings.TrimSpace(b.String()), "\n") {
		name, _, _ := strings.Cut(strings.TrimPrefix(line, "Newer from its author: "), " ")
		if offered := strings.Contains(line, "config skills --update"); offered != (name == "word") {
			t.Errorf("offered %v: %s", offered, line)
		}
		if name == "never" && !strings.Contains(line, "no SKILL.md") {
			t.Errorf("not said why: %s", line)
		}
	}
	if n := strings.Count(b.String(), "\n"); n != 3 {
		t.Errorf("%d lines:\n%s", n, b.String())
	}
}
