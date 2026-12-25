package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/reconcile"
	"github.com/Danielrp551/ruki-station/internal/repos"
	"github.com/Danielrp551/ruki-station/internal/station"
)

const (
	reposHere  = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	reposThere = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

// reposMachine is a machine whose other machine's record names three
// repositories of two owners. No git runs here, and the disk is full: nothing
// can be cloned, so nothing is ever asked of a real remote.
func reposMachine(t *testing.T) repos.Machine {
	t.Helper()
	croot := t.TempDir()
	data, err := repos.Record{Machine: reposThere, At: 1766570400, Repos: []repos.Repo{
		{Path: "work/api", URL: "https://github.com/example-org/api", By: repos.ByOwner, Git: 1 << 20, NoPush: true},
		{Path: "work/web", URL: "https://github.com/example-org/web", By: repos.ByOwner, Git: 2 << 20},
		{Path: "clients/x", URL: "https://github.com/client-org/x", By: repos.ByOwner, Git: 3 << 20},
	}}.Encode()
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(croot, filepath.FromSlash(repos.RecordFile(reposThere)))
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return repos.Machine{ID: reposHere, Root: t.TempDir(), Dir: t.TempDir(), ConfigRoot: croot, Others: []string{reposThere},
		Git: repos.Git{Program: "no-git-here"}, Floor: 1 << 30, Free: func(string) (uint64, error) { return 0, nil }}
}

func stateOf(t *testing.T, m repos.Machine) repos.State {
	t.Helper()
	st, err := repos.LoadState(m.Dir)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// repos clone shows each owner's repositories, asks for the account that
// reads them, remembers a yes, leaves an owner given nothing, and stops at
// the disk's floor, saying how much to free.
func TestReposCloneAsksOwnerByOwner(t *testing.T) {
	m := reposMachine(t)
	var out, errs bytes.Buffer
	code := cloneIn(context.Background(), m, false, nil, nil, strings.NewReader("not an account!\nlab-reader\n\n"), &out, &errs)
	text := out.String()
	for _, want := range []string{"3 repositories that are not here, of 2 owners", "client-org: 1 repository", "example-org: 2 repositories",
		"work/api (1.0 MiB); pushing off", "is not an account's name", "Yes to client-org, read by lab-reader", "example-org is left",
		"Cloning clients/x", "the disk's floor keeps it out", "free "} {
		if !strings.Contains(text, want) {
			t.Errorf("repos clone said nothing of %q:\n%s", want, text)
		}
	}
	if code != 1 {
		t.Errorf("a clone stopped by the floor ended %d", code)
	}
	if _, ok := stateOf(t, m).Approved("client-org"); !ok {
		t.Error("the yes was not remembered")
	}
	if _, ok := stateOf(t, m).Approved("example-org"); ok {
		t.Error("an owner left was said yes to")
	}
	if strings.Contains(text, "Cloning work/") {
		t.Errorf("an owner left was cloned:\n%s", text)
	}
}

// A preview asks nothing and says yes to nobody, whatever it is given.
func TestReposClonePreviewChangesNothing(t *testing.T) {
	m := reposMachine(t)
	var out, errs bytes.Buffer
	if code := cloneIn(context.Background(), m, true, []string{"example-org"}, []string{"lab-reader"}, strings.NewReader("lab-reader\n"), &out, &errs); code != 0 {
		t.Fatalf("the preview ended %d: %s", code, errs.String())
	}
	if len(stateOf(t, m).Owners) != 0 || strings.Contains(out.String(), "Cloning") || strings.Contains(out.String(), "Clone them?") {
		t.Errorf("the preview said yes, cloned or asked:\n%s", out.String())
	}
}

// The owners and accounts given say yes without a question.
func TestReposCloneGivenOwners(t *testing.T) {
	m := reposMachine(t)
	var out, errs bytes.Buffer
	cloneIn(context.Background(), m, false, []string{"Example-Org"}, []string{"lab-reader"}, strings.NewReader(""), &out, &errs)
	if _, ok := stateOf(t, m).Approved("example-org"); !ok || strings.Contains(out.String(), "Clone them?") {
		t.Errorf("the owner given was not said yes to, or a question was asked:\n%s", out.String())
	}
	if _, ok := stateOf(t, m).Approved("client-org"); ok {
		t.Error("an owner not given was said yes to")
	}
}

func TestReposUsage(t *testing.T) {
	for _, args := range [][]string{{"extra"}, {"clone", "--owner", "a"}, {"clone", "--stop", "a", "--preview"},
		{"clone", "--owner", "-bad", "--account", "a"}} {
		var out, errs bytes.Buffer
		if code := run(append([]string{"repos"}, args...), &out, &errs); code != 2 {
			t.Errorf("repos %v ended %d", args, code)
		}
	}
}

// The session's folder is read from the hook's input: what is not pushed in a
// repository it holds is said there.
func TestHookInputHasTheFolder(t *testing.T) {
	in, err := readTalkInput(strings.NewReader(`{"session_id":"s","cwd":"C:\\src\\work\\api","hook_event_name":"SessionStart","source":"startup"}`))
	if err != nil || in.Cwd != `C:\src\work\api` || in.Source != "startup" {
		t.Errorf("the hook's input reads as %+v, %v", in, err)
	}
}

// "never" leaves an owner for good: remembered, not asked again, said as
// such, until --owner and --account say yes (found by the independent review
// of 16a, C2).
func TestReposCloneNever(t *testing.T) {
	m := reposMachine(t)
	var out, errs bytes.Buffer
	cloneIn(context.Background(), m, false, nil, nil, strings.NewReader("never\n\n"), &out, &errs)
	if !stateOf(t, m).Declines("client-org") || !strings.Contains(out.String(), "Never client-org here") {
		t.Fatalf("never was not remembered:\n%s", out.String())
	}
	out.Reset()
	cloneIn(context.Background(), m, false, nil, nil, strings.NewReader("\n"), &out, &errs)
	if strings.Contains(out.String(), "A yes covers what of client-org") || !strings.Contains(out.String(), "client-org: 1 repository, never cloned here") {
		t.Errorf("an owner said never to was asked again, or not said so:\n%s", out.String())
	}
	out.Reset()
	cloneIn(context.Background(), m, false, []string{"client-org"}, []string{"lab-reader"}, strings.NewReader(""), &out, &errs)
	if !strings.Contains(out.String(), "the never said before is taken back, and its repository comes") {
		t.Errorf("the yes over a never is not said so:\n%s", out.String())
	}
	if st := stateOf(t, m); st.Declines("client-org") {
		t.Errorf("a yes given did not take the never back:\n%s", out.String())
	} else if _, ok := st.Approved("client-org"); !ok {
		t.Errorf("the yes was not remembered:\n%s", out.String())
	}
}

// Ctrl-C at a question stops the command, remembers nothing of what was
// answered then, and says what of the yeses said before stays (C3).
func TestReposCloneStopsAtAQuestion(t *testing.T) {
	m := reposMachine(t)
	s, err := repos.Open(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Approve("other-org", "lab-reader"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	in, feed := io.Pipe()
	defer feed.Close()
	ctx, stop := context.WithCancel(context.Background())
	go func() {
		_, _ = feed.Write([]byte("lab-reader\n")) // client-org: yes
		time.Sleep(500 * time.Millisecond)
		stop() // at example-org's question
	}()
	var out, errs bytes.Buffer
	if code := cloneIn(ctx, m, false, nil, nil, in, &out, &errs); code != 1 {
		t.Errorf("a stop ended %d", code)
	}
	text := out.String()
	if !strings.Contains(text, "Stopped: what you answered now is not remembered") || !strings.Contains(text, "The yes to other-org stays") {
		t.Errorf("the stop says:\n%s", text)
	}
	if _, ok := stateOf(t, m).Approved("client-org"); ok || strings.Contains(text, "Cloning") {
		t.Errorf("an answer of the stopped run was remembered, or a clone began:\n%s", text)
	}
}

// An owner and an account given for an owner with nothing waiting are a yes,
// said so (C4).
func TestReposCloneOwnerWithNothingWaiting(t *testing.T) {
	m := reposMachine(t)
	var out, errs bytes.Buffer
	cloneIn(context.Background(), m, false, []string{"other-org"}, []string{"lab-reader"}, strings.NewReader(""), &out, &errs)
	if _, ok := stateOf(t, m).Approved("other-org"); !ok || !strings.Contains(out.String(), "other-org has nothing that waits here now") {
		t.Errorf("the yes given was dropped:\n%s", out.String())
	}
}

// What the disk would be left with is said, also when it cannot be read; a
// preview says what would be, never that it is; the question says that a yes
// covers what comes later (C5).
func TestReposCloneSaysTheDisk(t *testing.T) {
	m := reposMachine(t)
	m.Free = func(string) (uint64, error) { return 0, errors.New("no disk") }
	var out, errs bytes.Buffer
	cloneIn(context.Background(), m, false, nil, nil, strings.NewReader("\n\n"), &out, &errs)
	for _, want := range []string{"could not be read here", "A yes covers what of client-org appears later"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("repos clone said nothing of %q:\n%s", want, out.String())
		}
	}
	m.Free = func(string) (uint64, error) { return 1<<30 + 4<<20, nil }
	s, err := repos.Open(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Approve("example-org", "lab-reader"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	out.Reset()
	cloneIn(context.Background(), m, true, nil, nil, strings.NewReader(""), &out, &errs)
	text := out.String()
	for _, want := range []string{"only part of them fits", "they would be cloned"} {
		if !strings.Contains(text, want) {
			t.Errorf("the preview said nothing of %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "they are cloned") {
		t.Errorf("the preview says they are cloned:\n%s", text)
	}
}

// The repositories' turn runs only after a scheduled config cycle that ended
// well and was not cut (C6, B-F7).
func TestReposTurnOnlyAfterAGoodCycle(t *testing.T) {
	o := station.WorkspaceOptions{Unattended: true}
	ctx := context.Background()
	if !reposTurnDue(ctx, configCmd, o, reconcile.WorkspaceReport{}, nil) {
		t.Error("not after a good cycle")
	}
	for name, due := range map[string]bool{
		"failed":     reposTurnDue(ctx, configCmd, o, reconcile.WorkspaceReport{}, errors.New("stopped")),
		"cut":        reposTurnDue(ctx, configCmd, o, reconcile.WorkspaceReport{Cut: true}, nil),
		"a person's": reposTurnDue(ctx, configCmd, station.WorkspaceOptions{}, reconcile.WorkspaceReport{}, nil),
		"workspace":  reposTurnDue(ctx, workspaceCmd, o, reconcile.WorkspaceReport{}, nil),
	} {
		if due {
			t.Errorf("the turn runs after a cycle %s", name)
		}
	}
}

// An end of input at a question stops the command: what was answered in
// that run is not remembered (N3).
func TestReposCloneAnEndOfInputStops(t *testing.T) {
	m := reposMachine(t)
	var out, errs bytes.Buffer
	if code := cloneIn(context.Background(), m, false, nil, nil, strings.NewReader("lab-reader\n"), &out, &errs); code != 1 {
		t.Errorf("ended %d", code)
	}
	if !strings.Contains(out.String(), "The input ended at a question") || strings.Contains(out.String(), "Cloning") {
		t.Errorf("an end of input:\n%s", out.String())
	}
	if _, ok := stateOf(t, m).Approved("client-org"); ok {
		t.Error("a yes of a stopped run was remembered")
	}
}

// readCounter counts the reads of the console.
type readCounter struct{ reads int }

func (r *readCounter) Read([]byte) (int, error) { r.reads++; return 0, io.EOF }

// With no question asked, the console is never read: what is typed goes to
// git's own prompt (N4).
func TestReposCloneReadsOnlyWhenItAsks(t *testing.T) {
	m := reposMachine(t)
	in := &readCounter{}
	var out, errs bytes.Buffer
	cloneIn(context.Background(), m, false, []string{"example-org", "client-org"}, []string{"lab-reader", "lab-reader"}, in, &out, &errs)
	if in.reads != 0 {
		t.Errorf("the console was read %d times with no question:\n%s", in.reads, out.String())
	}
}

// An account given for an owner said yes to before is the one from now on,
// said so (N5).
func TestReposCloneANewAccount(t *testing.T) {
	m := reposMachine(t)
	s, err := repos.Open(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Approve("example-org", "old-account"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	var out, errs bytes.Buffer
	cloneIn(context.Background(), m, false, []string{"example-org"}, []string{"new-account"}, strings.NewReader(""), &out, &errs)
	if o, _ := stateOf(t, m).Approved("example-org"); o.Account != "new-account" || !strings.Contains(out.String(), "read by new-account from now on, not by old-account") {
		t.Errorf("the account is %q:\n%s", o.Account, out.String())
	}
}

// Below the floor, what to free is the floor's lack and all of them (N6); a
// preview over a never says what a yes would do, in its number (N7).
func TestReposClonePreviewArithmeticAndWords(t *testing.T) {
	m := reposMachine(t)
	m.Free = func(string) (uint64, error) { return 1<<30 - 2<<20, nil } // 2 MiB below the floor of 1 GiB
	s, err := repos.Open(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Decline("client-org"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	var out, errs bytes.Buffer
	cloneIn(context.Background(), m, true, []string{"client-org"}, []string{"lab-reader"}, strings.NewReader(""), &out, &errs)
	text := out.String()
	for _, want := range []string{"none of them fits now; free 5.0 MiB more", "would take back the never said before, and its repository would come"} {
		if !strings.Contains(text, want) {
			t.Errorf("the preview said nothing of %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "is taken back") || !stateOf(t, m).Declines("client-org") {
		t.Errorf("the preview took the never back:\n%s", text)
	}
}

// While a turn holds the repositories, the answers wait for it, and are said
// not kept when it does not end in time (N8).
func TestReposCloneWaitsForTheTurn(t *testing.T) {
	m := reposMachine(t)
	held, err := repos.Open(m)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	wait := lockWait
	lockWait = 3 * time.Second
	defer func() { lockWait = wait }()
	var out, errs bytes.Buffer
	cloneIn(context.Background(), m, false, nil, nil, strings.NewReader("lab-reader\nnever\n"), &out, &errs)
	text := out.String()
	if !strings.Contains(text, "this waits for it to end") || !strings.Contains(text, "What you answered now is not remembered") {
		t.Errorf("with the lock held:\n%s", text)
	}
}

// A new account for an owner with nothing waiting ends its sentence (F5);
// with nothing answered and nothing to clone, the lock is not waited for,
// and a lock held is not said as the scheduled turn's alone (F6).
func TestReposCloneRound3Words(t *testing.T) {
	m := reposMachine(t)
	s, err := repos.Open(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Approve("other-org", "old-account"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	var out, errs bytes.Buffer
	cloneIn(context.Background(), m, false, []string{"other-org"}, []string{"new-account"}, strings.NewReader(""), &out, &errs)
	if !strings.Contains(out.String(), "not by old-account.\n") {
		t.Errorf("the sentence:\n%s", out.String())
	}
	held, err := repos.Open(m)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	out.Reset()
	began := time.Now()
	cloneIn(context.Background(), m, false, nil, nil, strings.NewReader("\n\n"), &out, &errs)
	if took := time.Since(began); took > 5*time.Second || strings.Contains(out.String(), "this waits") || !strings.Contains(out.String(), "Nothing is cloned now") {
		t.Errorf("with nothing to do, after %v:\n%s", took, out.String())
	}
}
