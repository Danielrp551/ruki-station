package station

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/claudestate"
	"github.com/Danielrp551/ruki-station/internal/reconcile"
)

const talkConv = "0f40c9db-1111-4222-8333-944445555666"

// talkPair sets up the conversations group on two machines through a folder,
// each machine's first preview approved as a person does: cut first, then
// looked at, then approved.
func talkPair(t *testing.T) (laptop, pc Station) {
	t.Helper()
	laptop, pc = machineAt(t), machineAt(t)
	remote := t.TempDir()
	laptopFP, err := laptop.Talk().InitWorkspace(ctx, Folder(remote), "")
	if err != nil {
		t.Fatal(err)
	}
	id, pcFP, err := pc.Talk().RequestWorkspace(ctx, Folder(remote), "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := laptop.Talk().Enroll(ctx, id, pcFP); err != nil {
		t.Fatal(err)
	}
	st, err := laptop.Talk().Status()
	if err != nil {
		t.Fatal(err)
	}
	if err := pc.Talk().JoinWorkspace(ctx, laptopFP, st.Group); err != nil {
		t.Fatal(err)
	}
	return laptop, pc
}

// approveTalk previews g's next cycle, cutting first, and approves it.
func approveTalk(t *testing.T, g Station) reconcile.WorkspacePlan {
	t.Helper()
	plan, err := g.WorkspacePreview(ctx, WorkspaceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	m, err := g.member()
	if err != nil {
		t.Fatal(err)
	}
	root, err := g.Root()
	if err != nil {
		t.Fatal(err)
	}
	if err := reconcile.Approve(m, root, plan.Manifest, plan.Manifest.Code()); err != nil {
		t.Fatal(err)
	}
	return plan
}

func conversation(t *testing.T, s Station, project, rel string, b []byte) string {
	t.Helper()
	p := filepath.Join(projects(s), project, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(b); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return p
}

// A conversation of the laptop is cut, carried, and put together on the PC
// in the shadow's folder, with the same bytes; what it adds comes after; and
// nothing is written into the PC's Claude Code folder.
func TestAConversationReachesTheOtherMachinesShadow(t *testing.T) {
	t.Parallel()
	laptop, pc := talkPair(t)
	first := []byte(`{"type":"user","uuid":"u1","parentUuid":null,"origin":{"kind":"human"},"message":{"content":"hello"},"timestamp":"t1"}` + "\n")
	p := conversation(t, laptop, "C--src-demo", talkConv+".jsonl", first)
	conversation(t, laptop, "C--src-demo", talkConv+"/tool-results/toolu_1.txt", []byte("a result"))
	conversation(t, laptop, "C--src-demo", "memory/MEMORY.md", []byte("memory's own"))
	plan := approveTalk(t, laptop.Talk())
	if len(plan.Manifest.Entries) != 2 {
		t.Fatalf("the laptop's first preview names %d pieces", len(plan.Manifest.Entries))
	}
	if r, err := laptop.Talk().WorkspaceSync(ctx, WorkspaceOptions{}); err != nil || r.Published != 2 {
		t.Fatalf("the laptop published %d: %v %v", r.Published, err, r.Notes)
	}
	approveTalk(t, pc.Talk())
	if r, err := pc.Talk().WorkspaceSync(ctx, WorkspaceOptions{}); err != nil || len(r.Written) != 2 {
		t.Fatalf("the PC wrote %v: %v %v", r.Written, err, r.Notes)
	}
	shadow := filepath.Join(pc.Home, "talk", "shadow", "C--src-demo")
	if got, err := os.ReadFile(filepath.Join(shadow, talkConv+".jsonl")); err != nil || !bytes.Equal(got, first) {
		t.Fatalf("the PC's shadow holds %q, %v", got, err)
	}
	if got, err := os.ReadFile(filepath.Join(shadow, talkConv, "tool-results", "toolu_1.txt")); err != nil || string(got) != "a result" {
		t.Fatalf("the tool's result: %q, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(shadow, "memory")); err == nil {
		t.Fatal("memory's files went with the conversations")
	}
	if _, err := os.Stat(filepath.Join(projects(pc), "C--src-demo")); err == nil {
		t.Fatal("the PC's Claude Code folder was written to")
	}
	// What the laptop's conversation adds comes after it.
	more := []byte(`{"type":"assistant","uuid":"a1","parentUuid":"u1","message":{"model":"m","content":[]},"timestamp":"t2"}` + "\n")
	conversation(t, laptop, "C--src-demo", talkConv+".jsonl", more)
	if r, err := laptop.Talk().WorkspaceSync(ctx, WorkspaceOptions{}); err != nil || r.Published != 1 {
		t.Fatalf("the laptop published %d: %v %v", r.Published, err, r.Notes)
	}
	if _, err := pc.Talk().WorkspaceSync(ctx, WorkspaceOptions{}); err != nil {
		t.Fatal(err)
	}
	want, _ := os.ReadFile(p)
	if got, err := os.ReadFile(filepath.Join(shadow, talkConv+".jsonl")); err != nil || !bytes.Equal(got, want) {
		t.Fatalf("after it grew the PC's shadow holds %q, %v", got, err)
	}
	c, sh := pc.LastTalk()
	if c.At.IsZero() || sh.At.IsZero() || sh.Report.Foreign != 2 || sh.Report.Written != 1 {
		t.Fatalf("what was kept of the last turn: %+v %+v", c, sh)
	}
}

// The group's root takes only pieces: a file of another kind put there goes
// nowhere, and a piece taken out of the root is deleted on no machine.
func TestTheConversationsRootSendsPiecesAloneAndDeletesNone(t *testing.T) {
	t.Parallel()
	laptop, pc := talkPair(t)
	conversation(t, laptop, "C--src-demo", talkConv+".jsonl", []byte(`{"type":"user","uuid":"u1"}`+"\n"))
	approveTalk(t, laptop.Talk())
	if _, err := laptop.Talk().WorkspaceSync(ctx, WorkspaceOptions{}); err != nil {
		t.Fatal(err)
	}
	conversation(t, laptop, "C--src-demo", talkConv+".jsonl", []byte(`{"type":"assistant","uuid":"a1"}`+"\n"))
	if r, err := laptop.Talk().WorkspaceSync(ctx, WorkspaceOptions{}); err != nil || r.Published != 1 {
		t.Fatalf("the laptop published %d: %v", r.Published, err)
	}
	approveTalk(t, pc.Talk())
	if _, err := pc.Talk().WorkspaceSync(ctx, WorkspaceOptions{}); err != nil {
		t.Fatal(err)
	}
	root, _ := laptop.Talk().Root()
	writeOld(t, filepath.Join(root, "stray.txt"), "not a piece")
	var piece string
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err == nil && strings.HasSuffix(p, ".piece") {
			piece = p
		}
		return nil
	})
	if err := os.Remove(piece); err != nil {
		t.Fatal(err)
	}
	if r, err := laptop.Talk().WorkspaceSync(ctx, WorkspaceOptions{}); err != nil || r.Published != 0 {
		t.Fatalf("the laptop published %d: %v %v", r.Published, err, r.Notes)
	}
	if _, err := pc.Talk().WorkspaceSync(ctx, WorkspaceOptions{}); err != nil {
		t.Fatal(err)
	}
	pcRoot, _ := pc.Talk().Root()
	n := 0
	_ = filepath.WalkDir(pcRoot, func(p string, d os.DirEntry, err error) error {
		if err == nil && strings.HasSuffix(p, ".piece") {
			n++
		}
		if err == nil && strings.HasSuffix(p, "stray.txt") {
			t.Error("a file that is no piece reached the PC")
		}
		return nil
	})
	if n != 2 {
		t.Fatalf("the PC has %d pieces: one taken out of the laptop's root was deleted there", n)
	}
}

// A machine whose profiles keep conversations in two folders is told to join
// them first, and cuts nothing.
func TestProfilesWithTwoProjectsFoldersAreRefused(t *testing.T) {
	t.Parallel()
	s := machineAt(t)
	other := filepath.Join(s.UserHome, ".claude-work")
	if err := os.MkdirAll(filepath.Join(other, "projects"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, "settings.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.projectsFolder(); err == nil || !strings.Contains(err.Error(), "join them first") {
		t.Fatalf("two folders: %v", err)
	}
}

// A piece damaged in the root is sent as no edit: the other machine keeps its
// good copy (found by the independent review, 69).
func TestADamagedPieceIsNotSent(t *testing.T) {
	t.Parallel()
	laptop, pc := talkPair(t)
	conversation(t, laptop, "C--src-demo", talkConv+".jsonl", []byte(`{"type":"user","uuid":"u1"}`+"\n"))
	approveTalk(t, laptop.Talk())
	if _, err := laptop.Talk().WorkspaceSync(ctx, WorkspaceOptions{}); err != nil {
		t.Fatal(err)
	}
	approveTalk(t, pc.Talk())
	if _, err := pc.Talk().WorkspaceSync(ctx, WorkspaceOptions{}); err != nil {
		t.Fatal(err)
	}
	root, _ := laptop.Talk().Root()
	var piece string
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err == nil && strings.HasSuffix(p, ".piece") {
			piece = p
		}
		return nil
	})
	b, _ := os.ReadFile(piece)
	b[len(b)-2] ^= 0xff
	writeOld(t, piece, string(b))
	if r, err := laptop.Talk().WorkspaceSync(ctx, WorkspaceOptions{}); err != nil || r.Published != 0 {
		t.Fatalf("the laptop published %d: %v %v", r.Published, err, r.Notes)
	}
	if _, err := pc.Talk().WorkspaceSync(ctx, WorkspaceOptions{}); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(pc.Home, "talk", "shadow", "C--src-demo", talkConv+".jsonl")); err != nil || string(got) != `{"type":"user","uuid":"u1"}`+"\n" {
		t.Fatalf("the PC's shadow: %q, %v", got, err)
	}
}

// A leave puts back under its name a conversation that a note renamed aside,
// before anything that cannot be undone; one it cannot put back refuses it,
// said by where it is, before the leave is marked (found by the second and
// third reviews of 15b2a).
func TestALeavePutsBackAConversationSetAside(t *testing.T) {
	t.Parallel()
	_, pc := talkPair(t)
	rel := "C--src-demo/" + talkConv + ".jsonl"
	name := filepath.Join(projects(pc), filepath.FromSlash(rel))
	conversation(t, pc, "C--src-demo", talkConv+".jsonl.ruki-aside", []byte(`{"type":"user","uuid":"u1"}`+"\n"))
	note := fmt.Sprintf(`{"files":[{"kind":"aside","file":%q,"end":"x"}]}`, rel)
	if err := os.WriteFile(pc.talkPath("writing.json"), []byte(note), 0o600); err != nil {
		t.Fatal(err)
	}
	// Its name taken: the leave is refused before anything is done, said with
	// where it is; no leave is marked, so turns go on and may finish it.
	conversation(t, pc, "C--src-demo", talkConv+".jsonl", []byte("{}\n"))
	// Said by its real path, which may be written otherwise than the test's
	// (a short name, a link): what is below the projects folder is the same.
	if _, _, err := pc.Talk().Leave(ctx, nil, "", true); err == nil || !strings.Contains(err.Error(), filepath.FromSlash(rel)+".ruki-aside") || !strings.Contains(err.Error(), "a turn must finish") {
		t.Fatalf("%v", err)
	}
	if !present(pc.talkPath("writing.json")) || present(pc.Talk().leavingPath()) {
		t.Fatal("the leave went on")
	}
	if _, err := pc.Talk().recorded(); err != nil {
		t.Fatalf("the group is no more: %v", err)
	}
	if err := os.Remove(name); err != nil {
		t.Fatal(err)
	}
	if _, _, err := pc.Talk().Leave(ctx, nil, "", true); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(name); err != nil || string(got) != `{"type":"user","uuid":"u1"}`+"\n" || present(name+".ruki-aside") {
		t.Fatalf("not put back: %q %v", got, err)
	}
}

// A leave moves aside what the cutter and the shadow remember, the shadow,
// and the tails set aside, so that a group made after starts from none (69,
// 5).
func TestALeaveMovesAsideWhatTheConversationsRemember(t *testing.T) {
	t.Parallel()
	s := machineAt(t).Talk()
	parts := s.leftParts()
	for _, n := range []string{"cut.json", "pieces.json", "shadow.json", "shadow", "place.json", "writing.json", "aside"} {
		if !slices.Contains(parts, s.talkPath(n)) {
			t.Errorf("a leave leaves %s", n)
		}
	}
	if slices.Contains(machineAt(t).Config().leftParts(), s.talkPath("cut.json")) {
		t.Error("the config group's leave moves the conversations' state")
	}
	if f := floorOf(t.TempDir()); f < talkFloor || f > talkCeiling {
		t.Errorf("the floor is %d GB", f>>30)
	}
	// A twentieth of the disk, between 20 GB and 50 GB (the owner's decision
	// of 2026-12-23).
	for size, want := range map[uint64]uint64{100 << 30: 20 << 30, 500 << 30: 25 << 30, 1900 << 30: 50 << 30, 0: 20 << 30} {
		if got := floorFor(size); got != want {
			t.Errorf("a disk of %d GB keeps %d GB, not %d", size>>30, got>>30, want>>30)
		}
	}
}

// A cycle of the conversations group takes five minutes at most, so that its
// turn ends before the scheduled task is stopped (69, 4); only pieces go, and
// none is deleted.
func TestTheConversationsCycleIsBoundedAndTakesPiecesAlone(t *testing.T) {
	t.Parallel()
	s := machineAt(t).Talk()
	root := t.TempDir()
	p := s.policy(root, WorkspaceOptions{})
	if p.Deadline <= 0 || p.Deadline > talkCycleTime {
		t.Errorf("the cycle's deadline is %v", p.Deadline)
	}
	if p.Puts == nil || p.Puts("x.txt") || p.Deletes == nil || p.Deletes("a/b.piece", nil) {
		t.Error("the policy takes what is no piece, or deletes one")
	}
	if talkCutTime+talkCycleTime+time.Minute > talkShadowTime || talkShadowTime >= 10*time.Minute {
		t.Error("a turn's parts do not end before the task is stopped")
	}
}

// With placing on, a conversation of the laptop goes into the PC's Claude Code
// folder, as it is there; the PC sends nothing of it back. Off, nothing does.
func TestAConversationIsPlacedOnTheOtherMachineOnlyWhenOn(t *testing.T) {
	t.Parallel()
	laptop, pc := talkPair(t)
	first := []byte(`{"type":"user","uuid":"u1","parentUuid":null,"origin":{"kind":"human"},"message":{"content":"hello"},"timestamp":"t1"}` + "\n")
	p := conversation(t, laptop, "C--src-demo", talkConv+".jsonl", first)
	approveTalk(t, laptop.Talk())
	if _, err := laptop.Talk().WorkspaceSync(ctx, WorkspaceOptions{}); err != nil {
		t.Fatal(err)
	}
	approveTalk(t, pc.Talk())
	if on, err := pc.Placing(); err != nil || on {
		t.Fatalf("placing is on before a person turned it on: %v", err)
	}
	if _, err := pc.Talk().WorkspaceSync(ctx, WorkspaceOptions{}); err != nil {
		t.Fatal(err)
	}
	placed := filepath.Join(projects(pc), "C--src-demo", talkConv+".jsonl")
	if _, err := os.Stat(placed); err == nil {
		t.Fatal("placed with placing off")
	}
	if err := pc.SetPlacing(true); err != nil {
		t.Fatal(err)
	}
	if _, err := pc.Talk().WorkspaceSync(ctx, WorkspaceOptions{}); err != nil {
		t.Fatal(err)
	}
	want, _ := os.ReadFile(p)
	if got, err := os.ReadFile(placed); err != nil || !bytes.Equal(got, want) {
		t.Fatalf("the PC's Claude Code folder holds %q, %v", got, err)
	}
	if r, err := pc.Talk().WorkspaceSync(ctx, WorkspaceOptions{}); err != nil || r.Published != 0 {
		t.Fatalf("the PC sent back what was placed: %d, %v", r.Published, err)
	}
	_, sh := pc.LastTalk()
	if sh.Report.Alike != 1 {
		t.Fatalf("after placing, the file here: %+v", sh.Report)
	}
}

// The days a machine keeps conversations are the most of its profiles'.
func TestTheDaysKeptAreTheMostOfTheProfiles(t *testing.T) {
	t.Parallel()
	s := machineAt(t)
	profiles, _ := claudestate.Profiles(s.UserHome)
	if got := keepDays(profiles); got != 30 {
		t.Errorf("with none said: %d", got)
	}
	work := filepath.Join(s.UserHome, ".claude-work")
	if err := os.MkdirAll(work, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "settings.json"), []byte(`{"cleanupPeriodDays":90}`), 0o600); err != nil {
		t.Fatal(err)
	}
	profiles, _ = claudestate.Profiles(s.UserHome)
	if got := keepDays(profiles); got != 90 {
		t.Errorf("with 90 in one: %d", got)
	}
}

// With placing on, what the laptop says in a conversation the PC has is added
// at the end of the PC's file, closed there, by the PC's cycle; nothing of it
// is sent back. A note of a writing that a turn left is taken forward before
// the cutter runs.
func TestWhatTheLaptopSaidIsAddedAtTheEndOnThePC(t *testing.T) {
	t.Parallel()
	laptop, pc := talkPair(t)
	first := []byte(`{"type":"user","uuid":"u1","parentUuid":null,"origin":{"kind":"human"},"message":{"content":"hello"},"timestamp":"2026-12-01T10:00:00Z"}` + "\n")
	p := conversation(t, laptop, "C--src-demo", talkConv+".jsonl", first)
	approveTalk(t, laptop.Talk())
	if _, err := laptop.Talk().WorkspaceSync(ctx, WorkspaceOptions{}); err != nil {
		t.Fatal(err)
	}
	approveTalk(t, pc.Talk())
	if err := pc.SetPlacing(true); err != nil {
		t.Fatal(err)
	}
	if _, err := pc.Talk().WorkspaceSync(ctx, WorkspaceOptions{}); err != nil {
		t.Fatal(err)
	}
	placed := filepath.Join(projects(pc), "C--src-demo", talkConv+".jsonl")
	if _, sh := pc.LastTalk(); sh.Report.Placed != 1 {
		t.Fatalf("not placed: %+v", sh.Report)
	}
	conversation(t, laptop, "C--src-demo", talkConv+".jsonl",
		[]byte(`{"type":"assistant","uuid":"a1","parentUuid":"u1","message":{"model":"m","content":[]},"timestamp":"2026-12-01T10:01:00Z"}`+"\n"))
	if r, err := laptop.Talk().WorkspaceSync(ctx, WorkspaceOptions{}); err != nil || r.Published != 1 {
		t.Fatalf("the laptop published %d: %v", r.Published, err)
	}
	if _, err := pc.Talk().WorkspaceSync(ctx, WorkspaceOptions{}); err != nil {
		t.Fatal(err)
	}
	want, _ := os.ReadFile(p)
	if got, err := os.ReadFile(placed); err != nil || !bytes.Equal(got, want) {
		t.Fatalf("the PC's file holds %q, %v", got, err)
	}
	if _, sh := pc.LastTalk(); sh.Report.Added != 1 || len(sh.Report.NotAdded) != 0 {
		t.Fatalf("%+v", sh.Report)
	}
	if r, err := pc.Talk().WorkspaceSync(ctx, WorkspaceOptions{}); err != nil || r.Published != 0 {
		t.Fatalf("the PC sent back what was added: %d, %v", r.Published, err)
	}
	// A note left by a turn whose cutter's state was kept: the next turn
	// finds it known, before it cuts, and takes it away.
	note := fmt.Sprintf(`{"files":[{"file":"C--src-demo/%s.jsonl","was":{"size":%d},"end":%q,"length":%d}]}`, talkConv, len(first), talkSumOf(t, pc), len(want)-len(first))
	if err := os.WriteFile(pc.talkPath("writing.json"), []byte(note), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := pc.Talk().WorkspaceSync(ctx, WorkspaceOptions{}); err != nil {
		t.Fatal(err)
	}
	c, _ := pc.LastTalk()
	if len(c.Forward.Kept) != 1 || c.ForwardErr != "" {
		t.Fatalf("%+v", c)
	}
	if _, err := os.Stat(pc.talkPath("writing.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the note stays: %v", err)
	}
}

// talkSumOf is the digest the PC's cutter knows its one conversation by.
func talkSumOf(t *testing.T, s Station) string {
	t.Helper()
	b, err := os.ReadFile(s.talkPath("cut.json"))
	if err != nil {
		t.Fatal(err)
	}
	var st struct {
		Files map[string]struct {
			Sum string `json:"sum"`
		} `json:"files"`
	}
	if err := json.Unmarshal(b, &st); err != nil {
		t.Fatal(err)
	}
	return st.Files["C--src-demo/"+talkConv+".jsonl"].Sum
}

// Claude Code's profiles that cannot be read refuse the turn: what is open
// here could not be told (research 73, condition 3).
func TestProfilesThatDoNotReadRefuseTheTurn(t *testing.T) {
	t.Parallel()
	s := machineAt(t)
	s.UserHome = filepath.Join(t.TempDir(), "none")
	if r, err := s.shadowTalk(t.TempDir(), "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", time.Time{}, time.Time{}, nil); err == nil || r.Placed+r.Added != 0 {
		t.Fatalf("a turn ran with no profiles read: %+v %v", r, err)
	}
}
