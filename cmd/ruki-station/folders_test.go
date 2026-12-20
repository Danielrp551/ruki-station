package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/link"
	"github.com/Danielrp551/ruki-station/internal/station"
)

// The histories of the profiles joined at the owner's word, as the command and
// the scheduled cycle say it, and put back.
func TestTheProfilesFoldersAreJoined(t *testing.T) {
	p := newLooped(t)
	open := true
	t.Cleanup(station.ClaudeRuns(func() bool { return open }))
	at := func(rel string) string { return filepath.Join(p.home, filepath.FromSlash(rel)) }
	for _, args := range [][]string{{"--join", "--create", "x"}, {"--join", "--json"}, {"--join", "--apart", "work"}, {"--apart", "work", "--preview"}, {"--join", "x"}} {
		if _, errs, code := p.cli(t, append([]string{"config", "profiles"}, args...)...); code != 2 || !strings.Contains(errs, "--join [--preview] | --apart <id>") {
			t.Errorf("%v: %d %s", args, code, errs)
		}
	}
	does := func(args ...string) string {
		t.Helper()
		out, errs, code := p.cli(t, append([]string{"config", "profiles"}, args...)...)
		if code != 0 {
			t.Fatalf("%v: %d %s\n%s", args, code, errs, out)
		}
		return out
	}

	// The profile test was made with links; work has a history of its own, with one
	// session that the store has otherwise, and one whose conversation is gone.
	store := at(".claude/file-history")
	writeFile(t, at(".claude/projects/C--x/both.jsonl"), "{}")
	writeFile(t, filepath.Join(store, "both", "a@v1"), "the store's")
	writeFile(t, at(".claude-work/file-history/both/a@v1"), "work's")
	writeFile(t, at(".claude-work/file-history/both/b@v1"), "b")
	writeFile(t, at(".claude-work/file-history/gone/c@v1"), "c")
	out := does("--join", "--preview")
	has(t, "the preview", out, "file-history of work: 2 files would be brought, 0 there already, the same",
		"1 files of 1 sessions have other content there and stay in the profile's own folder", "the other's: both\n",
		"1 sessions have no conversation any more", "Nothing is written over, and nothing is deleted", "at the owner's word, config profiles --join")
	if _, is := link.Read(at(".claude-work/file-history")); is {
		t.Fatal("a preview joined it")
	}
	if _, logged := p.cycle(); strings.Contains(logged, "folders of the profiles") {
		t.Errorf("with no yes the cycle says: %s", logged)
	}

	// With Claude Code open it waits, said once in the log, and then is done.
	has(t, "--join with Claude Code open", does("--join"), "the first scheduled cycle that finds none open does the rest")
	_, logged := p.cycle()
	has(t, "the log", logged, "folders of the profiles", "they wait for a moment with no Claude Code open")
	if _, logged = p.cycle(); strings.Contains(logged, "folders of the profiles") {
		t.Errorf("said again: %s", logged)
	}
	open = false
	_, logged = p.cycle()
	has(t, "the log", logged, "file-history of work: 2 files brought", "the profile's own folder is kept at "+at(".claude-work/file-history.apart-"))
	if data, err := os.ReadFile(at(".claude-work/file-history/both/a@v1")); err != nil || string(data) != "the store's" {
		t.Errorf("%s, %v", data, err)
	}
	if _, logged = p.cycle(); strings.Contains(logged, "file-history of work") {
		t.Errorf("done again: %s", logged)
	}
	has(t, "--join again", does("--join"), "there is nothing to join")

	has(t, "--apart", does("--apart", "work"), "file-history of work is its own again, with the files that it had", "as a point made since to go back to")
	if data, err := os.ReadFile(at(".claude-work/file-history/both/a@v1")); err != nil || string(data) != "work's" {
		t.Errorf("%s, %v", data, err)
	}
	has(t, "--apart of one that had none", does("--apart", "test"), "tasks of test: it had none of its own, and has none again")
	has(t, "--apart again", does("--apart", "test"), "No folder of test was joined")
	// A yes is for each time: the folders are apart until another.
	if _, logged = p.cycle(); strings.Contains(logged, "folders of the profiles") {
		t.Errorf("joined again with no yes: %s", logged)
	}
}
