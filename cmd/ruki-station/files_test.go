package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// The files of a profile, from its owner's yes to their no more, as the command
// and the scheduled cycle say it.
func TestTheFilesOfAProfile(t *testing.T) {
	p := newLooped(t)
	folder := filepath.Dir(p.file)
	old := func(rel, text string) {
		t.Helper()
		full := filepath.Join(folder, filepath.FromSlash(rel))
		writeFile(t, full, text)
		at := time.Now().Add(-time.Hour)
		if err := os.Chtimes(full, at, at); err != nil {
			t.Fatal(err)
		}
	}
	files := func(code int, args ...string) string {
		t.Helper()
		out, errs, got := p.cli(t, append([]string{"config", "files"}, args...)...)
		if got != code {
			t.Fatalf("config files %v: %d, want %d\n%s\n%s", args, got, code, out, errs)
		}
		return out + errs
	}
	for _, args := range [][]string{{"x"}, {"--preview", "test", "--apply", "test"}, {"--take", "x"}, {"--take", "x=live"}, {"--take", "x=mine", "--take", "x=group"}, {"--json", "--disable", "test"}} {
		has(t, "usage", files(2, args...), "usage: ruki-station config files")
	}
	has(t, "with none", files(0, "--preview", "test"), "test: it carries no file, and the group has none for it.")
	has(t, "another profile", files(1, "--preview", "none"), "this machine has no such Claude Code profile")

	old("agents/r.md", "an agent\n")
	old("CLAUDE.md", "the token is Zk4Tq9Lw2Xc7Vb1NmP3rYs8HdJ5fGt6Ku0Wa\n") // of no known form, so the group would take it
	if out, logged := p.cycle(); strings.Contains(out+logged, "agents/r.md") {
		t.Errorf("with no yes: %s", logged)
	}
	preview := files(0, "--preview", "test")
	has(t, "--preview", preview, "test: its files are not kept alike. At a yes:", "  profiles/test/files/agents/r.md: goes to the group",
		"profiles/test/files/CLAUDE.md: waits: it holds what looks like a secret, and does not leave this machine unasked\n", "config files --apply test")
	if strings.Contains(preview, "--take") {
		t.Errorf("it gives an answer that is not taken before a yes: %s", preview)
	}
	has(t, "--apply", files(0, "--apply", "test"), "sent to the group: profiles/test/files/agents/r.md", "kept alike with the group's from now on")
	stands := files(0)
	has(t, "how they stand", stands, "unasked. config files --take", "=mine | group (it goes from here) | apart")
	code := regexp.MustCompile(`--take ([0-9a-f]{8})=`).FindStringSubmatch(stands)
	if code == nil {
		t.Fatal("no code is said")
	}
	out, logged := p.cycle()
	has(t, "the cycle", out+logged, "waits, profiles/test/files/CLAUDE.md: it holds what looks like a secret")
	has(t, "--take of none", files(1, "--take", "00000000=mine"), "nothing waits with that code")
	has(t, "--take", files(0, "--take", code[1]+"=apart"), "profiles/test/files/CLAUDE.md: left: each side keeps its own, at your word. config files --take "+code[1]+"=mine | group (it goes from here)")
	var said []filesJSON
	if err := json.Unmarshal([]byte(files(0, "--json")), &said); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, f := range said {
		found = found || f.Profile == "test" && f.On && f.Alike == 1 && len(f.Files) == 1 && f.Files[0].Does == "leave"
	}
	if !found {
		t.Errorf("--json: %+v", said)
	}
	// What the group has otherwise is written by the cycle, and said with where
	// the one from before is.
	writeFile(t, filepath.Join(p.root, "profiles", "test", "files", "agents", "r.md"), "an agent, changed there\n")
	p.cycle() // it goes to the group first
	_, logged = p.cycle()
	if logged == "" {
		_, logged = p.cycle()
	}
	if got := readAll(t, filepath.Join(folder, "agents", "r.md")); got != "an agent, changed there\n" {
		t.Errorf("%q; %s", got, logged)
	}
	has(t, "--disable", files(0, "--disable", "test"), "kept alike no more")
	has(t, "--disable again", files(0, "--disable", "test"), "were not kept alike")
}
