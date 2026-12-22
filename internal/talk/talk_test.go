package talk

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	machineA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	machineB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	conv     = "0f40c9db-1111-4222-8333-944445555666"
	project  = "C--src-demo"
)

// machine is one pretended machine: its projects folder, its program's
// folder, and the group's root it shares with the others.
type machine struct {
	id, projects, home, root string
	clock                    time.Time
}

func newMachine(t *testing.T, id, root string) *machine {
	t.Helper()
	d := t.TempDir()
	m := &machine{id: id, projects: filepath.Join(d, "projects"), home: filepath.Join(d, "home"), root: root, clock: time.Unix(1_800_000_000, 0)}
	if err := os.MkdirAll(filepath.Join(m.projects, project), 0o700); err != nil {
		t.Fatal(err)
	}
	return m
}

func (m *machine) path(rel string) string { return filepath.Join(m.projects, filepath.FromSlash(rel)) }

func (m *machine) cutter() Cutter {
	return Cutter{Projects: m.projects, Root: m.root, StatePath: filepath.Join(m.home, "cut.json"), Machine: m.id,
		IndexPath: filepath.Join(m.home, "index.json"), NotesPath: filepath.Join(m.home, "writing.json"), Now: func() time.Time { return m.clock }}
}

func (m *machine) cut(t *testing.T) CutReport {
	t.Helper()
	r, err := m.cutter().Cut(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range r.Problems {
		t.Errorf("cut on %s: %s", m.id[:1], p)
	}
	return r
}

func (m *machine) shadow(open ...string) Shadow {
	return Shadow{Root: m.root, IndexPath: filepath.Join(m.home, "index.json"), Dir: filepath.Join(m.home, "shadow"),
		StatePath: filepath.Join(m.home, "shadow.json"), MemoPath: filepath.Join(m.home, "found.json"), Projects: m.projects, Machine: m.id, CutPath: filepath.Join(m.home, "cut.json"),
		NotesPath: filepath.Join(m.home, "writing.json"), AsideDir: filepath.Join(m.home, "aside"),
		Open: func() (map[string]bool, error) {
			o := map[string]bool{}
			for _, id := range open {
				o[id] = true
			}
			return o, nil
		}}
}

func (m *machine) runShadow(t *testing.T, open ...string) ShadowReport {
	t.Helper()
	r, err := m.shadow(open...).Run()
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func write(t *testing.T, p string, b []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func appendTo(t *testing.T, p string, b []byte) {
	t.Helper()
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
}

func read(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// talkLine is a line of a conversation: kind is "user" (typed), "assistant",
// "meta", "tool", "control" (no message), "task" (a task's report).
func talkLine(kind, uuid, parent, at string) []byte {
	var o map[string]any
	switch kind {
	case "user":
		o = map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": "hello " + uuid}, "origin": map[string]any{"kind": "human"}}
	case "assistant":
		o = map[string]any{"type": "assistant", "message": map[string]any{"model": "claude-x", "content": []any{map[string]any{"type": "text", "text": "hi"}}}}
	case "synthetic":
		o = map[string]any{"type": "assistant", "message": map[string]any{"model": "<synthetic>", "content": []any{}}}
	case "meta":
		o = map[string]any{"type": "user", "isMeta": true, "message": map[string]any{"content": "<system-reminder>x</system-reminder>"}}
	case "command", "prompt":
		// A local command, followed by its output; a prompt command (a
		// skill), whose words go to the model.
		text := "<command-name>/rename</command-name>"
		if kind == "prompt" {
			text = "<command-message>review is running</command-message>\n<command-name>/review</command-name>\n<command-args>the words</command-args>"
		}
		o = map[string]any{"type": "user", "message": map[string]any{"content": text}}
	case "tool":
		o = map[string]any{"type": "user", "message": map[string]any{"content": []any{map[string]any{"type": "tool_result", "content": "x"}}}}
	case "task":
		o = map[string]any{"type": "user", "message": map[string]any{"content": "<task-notification>x"}, "origin": map[string]any{"kind": "task-notification"}}
	case "control":
		o = map[string]any{"type": "last-prompt", "lastPrompt": "x"}
	case "leaf":
		// The last prompt, naming the end of what its Claude Code had read.
		o = map[string]any{"type": "last-prompt", "lastPrompt": "x", "leafUuid": parent}
	case "title":
		o = map[string]any{"type": "custom-title", "customTitle": uuid}
	}
	if kind != "control" && kind != "leaf" && kind != "title" {
		o["uuid"] = uuid
		if parent == "" {
			o["parentUuid"] = nil
		} else {
			o["parentUuid"] = parent
		}
		o["timestamp"] = at
	}
	b, _ := json.Marshal(o)
	b = append(b, '\n')
	if kind == "command" {
		out, _ := json.Marshal(map[string]any{"type": "user", "uuid": uuid + "o", "parentUuid": uuid, "timestamp": at,
			"message": map[string]any{"content": "<local-command-stdout>Renamed</local-command-stdout>"}})
		b = append(append(b, out...), '\n')
	}
	return b
}

func TestAPieceReadsBackAsItWasWritten(t *testing.T) {
	content := []byte(strings.Repeat("a line\n", 1000))
	own := sha256.Sum256(content)
	h := Header{File: project + "/" + conv + ".jsonl", Kind: Grow, Offset: 0, Size: int64(len(content)), Own: hex.EncodeToString(own[:]),
		Sum: hex.EncodeToString(own[:]), Machine: machineA, Time: 1}
	b, err := Encode(h, content)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(b, []byte(Magic)) || len(b) > len(content)/5 {
		t.Fatalf("a piece of %d bytes is %d", len(content), len(b))
	}
	got, back, err := Decode(bytes.NewReader(b))
	if err != nil || !bytes.Equal(back, content) || got.Sum != h.Sum {
		t.Fatalf("read back: %v", err)
	}
	head, err := ReadHeader(bytes.NewReader(b))
	if err != nil || head.Name() != project+"/"+conv+".jsonl/"+h.Sum[:32]+"-00000000-aaaaaaaa.piece" {
		t.Fatalf("header: %v %q", err, head.Name())
	}
	// A byte changed in the content is told.
	b[len(b)-5] ^= 0xff
	if _, _, err := Decode(bytes.NewReader(b)); err == nil {
		t.Fatal("a piece whose bytes changed was read")
	}
}

func TestAHeaderThatLeadsOutIsRefused(t *testing.T) {
	for _, file := range []string{"../x/y.jsonl", "/abs/y.jsonl", "a\\b.jsonl", "only.jsonl", "a//b.jsonl", "a/b./c", "a/con:x", "a/nul.jsonl", "a/COM1", "Con/x.jsonl"} {
		if CheckFile(file) == nil {
			t.Errorf("%q passed", file)
		}
	}
	content := []byte("x\n")
	own := sha256.Sum256(content)
	h := Header{File: "../evil/" + conv + ".jsonl", Kind: Grow, Size: 2, Own: hex.EncodeToString(own[:]), Sum: hex.EncodeToString(own[:]), Machine: machineA}
	if _, err := Encode(h, content); err == nil {
		t.Fatal("a piece that leads out was written")
	}
}

func TestWhatWasSaidIsToldFromWhatWasWrittenByItself(t *testing.T) {
	cases := map[string]bool{"user": true, "assistant": true, "synthetic": false, "meta": false, "command": false, "prompt": true, "tool": false, "task": false, "control": false}
	for kind, want := range cases {
		r := Read(talkLine(kind, "u1", "", "2026-12-20T10:00:00Z"))
		if got := len(r.Said) > 0; got != want {
			t.Errorf("%s: said %v, want %v", kind, got, want)
		}
	}
	// A line written before origins existed, typed by a person, is said.
	old := []byte(`{"type":"user","uuid":"u","parentUuid":null,"message":{"content":"plain words"}}` + "\n")
	if r := Read(old); len(r.Said) != 1 {
		t.Fatal("an old typed line was not said")
	}
	// The chain: the first message's parent, and every message's id.
	b := slices.Concat(talkLine("control", "", "", ""), talkLine("user", "u2", "u1", "t1"), talkLine("assistant", "a2", "u2", "t2"))
	r := Read(b)
	if !r.FirstParentSet || r.Parent != "u1" || !r.UUIDs["u2"] || !r.UUIDs["a2"] || r.First != "t1" {
		t.Fatalf("%+v", r)
	}
}

func TestACutGoesOnWhereItWasAndTheOtherMachineGetsTheSameBytes(t *testing.T) {
	root := t.TempDir()
	a, b := newMachine(t, machineA, root), newMachine(t, machineB, root)
	rel := project + "/" + conv + ".jsonl"
	write(t, a.path(rel), slices.Concat(talkLine("user", "u1", "", "t1"), talkLine("assistant", "a1", "u1", "t2")))
	if r := a.cut(t); r.Pieces != 1 || r.Cut != 1 {
		t.Fatalf("first cut: %+v", r)
	}
	// Half a line is not cut: it is being written.
	appendTo(t, a.path(rel), slices.Concat(talkLine("user", "u2", "a1", "t3"), []byte(`{"type":"assis`)))
	if r := a.cut(t); r.Pieces != 1 {
		t.Fatalf("second cut: %+v", r)
	}
	appendTo(t, a.path(rel), []byte(`tant","uuid":"a2","parentUuid":"u2","message":{"model":"m"}}`+"\n"))
	if r := a.cut(t); r.Pieces != 1 {
		t.Fatalf("third cut: %+v", r)
	}
	if r := a.cut(t); r.Pieces != 0 {
		t.Fatalf("a cut with nothing new: %+v", r)
	}
	r := b.runShadow(t)
	if r.Foreign != 1 || r.Written != 1 || r.Incomplete != 0 || len(r.Problems) > 0 {
		t.Fatalf("shadow: %+v", r)
	}
	if got := read(t, filepath.Join(b.home, "shadow", filepath.FromSlash(rel))); !bytes.Equal(got, read(t, a.path(rel))) {
		t.Fatal("the shadow is not the laptop's file")
	}
	// What comes next is added at the end of what was put together.
	appendTo(t, a.path(rel), talkLine("user", "u3", "a2", "t4"))
	a.cut(t)
	r = b.runShadow(t)
	if r.Written != 1 || r.Bytes != int64(len(talkLine("user", "u3", "a2", "t4"))) {
		t.Fatalf("second shadow: %+v", r)
	}
	if got := read(t, filepath.Join(b.home, "shadow", filepath.FromSlash(rel))); !bytes.Equal(got, read(t, a.path(rel))) {
		t.Fatal("the shadow is not the laptop's file after it grew")
	}
	// The machine that cut them finds its own file where it cut it.
	if r := a.runShadow(t); r.OwnAlike != 1 || r.OwnOff != 0 || r.Foreign != 0 {
		t.Fatalf("own: %+v", r)
	}
}

func TestALargeFileIsCutInPiecesAndALongLineToo(t *testing.T) {
	root := t.TempDir()
	a, b := newMachine(t, machineA, root), newMachine(t, machineB, root)
	rel := project + "/" + conv + ".jsonl"
	var content []byte
	line := []byte(strings.Repeat("y", 1<<20) + "\n")
	for len(content) < MaxPiece*2+MaxPiece/2 {
		content = append(content, line...)
	}
	long := append(bytes.Repeat([]byte("z"), MaxPiece+100), '\n')
	content = append(content, long...)
	write(t, a.path(rel), content)
	r := a.cut(t)
	if r.Pieces < 4 || r.Bytes != int64(len(content)) {
		t.Fatalf("%+v", r)
	}
	b.runShadow(t)
	if got := read(t, filepath.Join(b.home, "shadow", filepath.FromSlash(rel))); !bytes.Equal(got, content) {
		t.Fatal("a large file did not come back as it was")
	}
}

func TestAFileWrittenAnewStartsAnotherChainAndReplacesNothing(t *testing.T) {
	root := t.TempDir()
	a, b := newMachine(t, machineA, root), newMachine(t, machineB, root)
	rel := project + "/" + conv + ".jsonl"
	first := slices.Concat(talkLine("user", "u1", "", "t1"), talkLine("assistant", "a1", "u1", "t2"))
	write(t, a.path(rel), first)
	a.cut(t)
	b.runShadow(t)
	// Rewritten to other bytes and longer, as migrate does, by a rename over it.
	next := slices.Concat(bytes.ReplaceAll(first, []byte("hello"), []byte("HELLO")), talkLine("user", "u2", "a1", "t3"))
	tmp := a.path(rel) + ".new"
	write(t, tmp, next)
	if err := os.Rename(tmp, a.path(rel)); err != nil {
		t.Fatal(err)
	}
	r := a.cut(t)
	if len(r.Anew) != 1 || r.Anew[0] != rel {
		t.Fatalf("not told written anew: %+v", r)
	}
	sr := b.runShadow(t)
	if len(sr.Forks) != 1 || sr.Forks[0].Heads != 2 || sr.Forks[0].Would != "two conversations" {
		t.Fatalf("the rewritten file did not make two contents: %+v", sr.Forks)
	}
}

func TestAFileRewrittenToTheSameLengthIsTold(t *testing.T) {
	root := t.TempDir()
	a := newMachine(t, machineA, root)
	rel := project + "/" + conv + ".jsonl"
	first := slices.Concat(talkLine("user", "u1", "", "t1"), talkLine("assistant", "a1", "u1", "t2"))
	write(t, a.path(rel), first)
	a.cut(t)
	// Zeros of the same length, in place, then a line after them: a power cut.
	f, err := os.OpenFile(a.path(rel), os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt(make([]byte, 20), int64(len(first)-30)); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	appendTo(t, a.path(rel), talkLine("user", "u2", "a1", "t3"))
	if r := a.cut(t); len(r.Anew) != 1 {
		t.Fatalf("zeros in place were not told: %+v", r)
	}
}

func TestTwoMachinesThatWentOnApartAreTwoContentsAndTheFirstWordKeepsTheName(t *testing.T) {
	root := t.TempDir()
	a, b := newMachine(t, machineA, root), newMachine(t, machineB, root)
	rel := project + "/" + conv + ".jsonl"
	base := slices.Concat(talkLine("user", "u1", "", "2026-12-20T10:00:00Z"), talkLine("assistant", "a1", "u1", "2026-12-20T10:00:01Z"))
	write(t, a.path(rel), base)
	a.cut(t)
	b.runShadow(t)
	write(t, b.path(rel), base) // as 15b will have put it there
	b.cut(t)
	appendTo(t, a.path(rel), talkLine("user", "ua", "a1", "2026-12-20T11:00:00Z"))
	appendTo(t, b.path(rel), talkLine("user", "ub", "a1", "2026-12-20T10:30:00Z"))
	a.cut(t)
	b.cut(t)
	r := a.runShadow(t)
	if len(r.Forks) != 1 || r.Forks[0].Would != "two conversations" || r.Forks[0].Keeper != machineB {
		t.Fatalf("%+v", r.Forks)
	}
	if r2 := b.runShadow(t); len(r2.Forks) != 1 || r2.Forks[0].Keeper != machineB {
		t.Fatalf("the other machine chose another keeper: %+v", r2.Forks)
	}
	// What the keeper's content is, on the machine that lost the name, is the
	// other's file; its own goes beside it.
	shadowDir := filepath.Join(a.home, "shadow")
	if got := read(t, filepath.Join(shadowDir, filepath.FromSlash(rel))); !bytes.Equal(got, read(t, b.path(rel))) {
		t.Fatal("the keeper is not the one that went on first")
	}
	forks, _ := filepath.Glob(filepath.Join(shadowDir, project, conv+".jsonl.fork-*"))
	if len(forks) != 1 || !bytes.Equal(read(t, forks[0]), read(t, a.path(rel))) {
		t.Fatalf("the other content is not beside it: %v", forks)
	}
}

func TestASilentEndIsToldFromTwoConversations(t *testing.T) {
	root := t.TempDir()
	a, b := newMachine(t, machineA, root), newMachine(t, machineB, root)
	rel := project + "/" + conv + ".jsonl"
	base := slices.Concat(talkLine("user", "u1", "", "t1"), talkLine("assistant", "a1", "u1", "t2"))
	write(t, a.path(rel), base)
	write(t, b.path(rel), base)
	a.cut(t)
	b.cut(t)
	appendTo(t, a.path(rel), slices.Concat(talkLine("control", "", "", ""), talkLine("command", "c1", "a1", "t3")))
	appendTo(t, b.path(rel), talkLine("user", "ub", "a1", "t4"))
	a.cut(t)
	b.cut(t)
	r := a.runShadow(t)
	if len(r.Forks) != 1 || r.Forks[0].Would != "silent end set aside" || r.Forks[0].Keeper != machineB {
		t.Fatalf("%+v", r.Forks)
	}
}

func TestTheChainCheckTellsAWordPutOutOfSight(t *testing.T) {
	root := t.TempDir()
	a, b := newMachine(t, machineA, root), newMachine(t, machineB, root)
	rel := project + "/" + conv + ".jsonl"
	base := slices.Concat(talkLine("user", "u1", "", "t1"), talkLine("assistant", "a1", "u1", "t2"))
	write(t, a.path(rel), base)
	a.cut(t)
	// B takes it, then what A said next comes to B's file while it is open:
	// B's next word names a1, an older line, and A's u2 is out of sight.
	write(t, b.path(rel), base)
	b.cut(t)
	appendTo(t, a.path(rel), talkLine("user", "u2", "a1", "t3"))
	a.cut(t)
	appendTo(t, b.path(rel), talkLine("user", "u2", "a1", "t3"))
	b.cut(t)
	appendTo(t, b.path(rel), talkLine("user", "ub", "a1", "t4"))
	b.cut(t)
	r := a.runShadow(t)
	if r.ChainChecks == 0 || len(r.ChainFails) != 1 {
		t.Fatalf("checks %d, fails %v", r.ChainChecks, r.ChainFails)
	}
}

// A machine that goes on from what came, naming its last line, passes the
// check: it is checked, and does not fail.
func TestTheChainCheckPassesWhatGoesOnFromWhatCame(t *testing.T) {
	root := t.TempDir()
	a, b := newMachine(t, machineA, root), newMachine(t, machineB, root)
	rel := project + "/" + conv + ".jsonl"
	base := slices.Concat(talkLine("user", "u1", "", "t1"), talkLine("assistant", "a1", "u1", "t2"))
	write(t, a.path(rel), base)
	write(t, b.path(rel), base)
	a.cut(t)
	b.cut(t)
	appendTo(t, a.path(rel), talkLine("user", "u2", "a1", "t3"))
	a.cut(t)
	// What A said came to B's file, closed, and B goes on from it.
	appendTo(t, b.path(rel), talkLine("user", "u2", "a1", "t3"))
	b.cut(t)
	appendTo(t, b.path(rel), talkLine("assistant", "b2", "u2", "t4"))
	b.cut(t)
	r := a.runShadow(t)
	if r.ChainChecks != 1 || len(r.ChainFails) != 0 || len(r.Forks) != 0 {
		t.Fatalf("checks %d, fails %v, forks %v", r.ChainChecks, r.ChainFails, r.Forks)
	}
}

func TestWhatWouldMeetAnOpenConversationIsSaid(t *testing.T) {
	root := t.TempDir()
	a, b := newMachine(t, machineA, root), newMachine(t, machineB, root)
	rel := project + "/" + conv + ".jsonl"
	base := slices.Concat(talkLine("user", "u1", "", "t1"), talkLine("assistant", "a1", "u1", "t2"))
	write(t, a.path(rel), base)
	write(t, b.path(rel), base)
	a.cut(t)
	b.cut(t)
	appendTo(t, a.path(rel), talkLine("user", "u2", "a1", "t3"))
	a.cut(t)
	r := b.runShadow(t, conv)
	if r.Behind != 1 || len(r.WouldWait) != 1 {
		t.Fatalf("%+v", r)
	}
	if r := b.runShadow(t); len(r.WouldWait) != 0 {
		t.Fatalf("closed, it still waits: %+v", r)
	}
}

func TestAFolderOfAConversationGoesButNotItsTasksNorMemory(t *testing.T) {
	root := t.TempDir()
	a, b := newMachine(t, machineA, root), newMachine(t, machineB, root)
	write(t, a.path(project+"/"+conv+".jsonl"), talkLine("user", "u1", "", "t1"))
	write(t, a.path(project+"/"+conv+"/subagents/agent-x.jsonl"), talkLine("assistant", "s1", "", "t1"))
	write(t, a.path(project+"/"+conv+"/tool-results/toolu_1.txt"), []byte("result"))
	write(t, a.path(project+"/"+conv+"/mcp-tasks/x.json"), []byte("{}"))
	write(t, a.path(project+"/memory/MEMORY.md"), []byte("memory"))
	write(t, a.path(project+"/notes.bak"), []byte("x"))
	write(t, a.path(project+"/"+conv+".orphaned-1-x.jsonl"), []byte("x"))
	r := a.cut(t)
	if r.Files != 3 {
		t.Fatalf("listed %d", r.Files)
	}
	b.runShadow(t)
	for _, rel := range []string{conv + ".jsonl", conv + "/subagents/agent-x.jsonl", conv + "/tool-results/toolu_1.txt"} {
		if got := read(t, filepath.Join(b.home, "shadow", project, filepath.FromSlash(rel))); !bytes.Equal(got, read(t, a.path(project+"/"+rel))) {
			t.Errorf("%s did not come back", rel)
		}
	}
	// A whole file written again comes again; the later wins.
	a.clock = a.clock.Add(time.Minute)
	write(t, a.path(project+"/"+conv+"/tool-results/toolu_1.txt"), []byte("result, again"))
	if err := os.Chtimes(a.path(project+"/"+conv+"/tool-results/toolu_1.txt"), a.clock, a.clock); err != nil {
		t.Fatal(err)
	}
	a.cut(t)
	b.runShadow(t)
	if got := read(t, filepath.Join(b.home, "shadow", project, conv, "tool-results", "toolu_1.txt")); string(got) != "result, again" {
		t.Fatalf("got %q", got)
	}
}

func TestTheProjectsOfTemporaryFoldersStayHome(t *testing.T) {
	skip := TempSkip(`C:\Users\x\AppData\Local\Temp`)
	if !skip("C--Users-x-AppData-Local-Temp-assistant-eval") || skip("C--src-demo") || !skip(Key(`C:\Users\x\AppData\Local\Temp`)) {
		t.Fatal("the temporary folders' projects were not told")
	}
}

func TestAPieceMissingLeavesItsContentWaiting(t *testing.T) {
	root := t.TempDir()
	a, b := newMachine(t, machineA, root), newMachine(t, machineB, root)
	rel := project + "/" + conv + ".jsonl"
	write(t, a.path(rel), talkLine("user", "u1", "", "t1"))
	a.cut(t)
	appendTo(t, a.path(rel), talkLine("assistant", "a1", "u1", "t2"))
	a.cut(t)
	pieces, _ := filepath.Glob(filepath.Join(root, project, conv+".jsonl", "*.piece"))
	if len(pieces) != 2 {
		t.Fatal(pieces)
	}
	ix, _ := LoadIndex(root, filepath.Join(t.TempDir(), "ix.json"))
	first := ""
	for _, p := range ix.Pieces[rel] {
		if p.After == "" {
			first = filepath.Join(root, filepath.FromSlash(p.Path))
		}
	}
	if err := os.Rename(first, first+".away"); err != nil {
		t.Fatal(err)
	}
	if r := b.runShadow(t); r.Incomplete != 1 || r.Written != 0 {
		t.Fatalf("%+v", r)
	}
	if err := os.Rename(first+".away", first); err != nil {
		t.Fatal(err)
	}
	if r := b.runShadow(t); r.Incomplete != 0 || r.Written != 1 {
		t.Fatalf("%+v", r)
	}
}

func TestAConversationIsReadSharingAllWhileAnotherWrites(t *testing.T) {
	p := filepath.Join(t.TempDir(), "x.jsonl")
	write(t, p, []byte("a\n"))
	f, _, err := openShared(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	// While it is held to read, another appends, and renames over it.
	appendTo(t, p, []byte("b\n"))
	if got := read(t, p); string(got) != "a\nb\n" {
		t.Fatalf("got %q", got)
	}
	if err := os.Rename(p, p+".moved"); err != nil {
		t.Fatalf("a rename was refused while it was read: %v", err)
	}
}

func TestKeyIsClaudeCodesFolderName(t *testing.T) {
	for in, want := range map[string]string{`C:\src\saya\bold`: "C--src-saya-bold", `C:\Users\USER\Documents\Claude Code`: "C--Users-USER-Documents-Claude-Code"} {
		if got := Key(in); got != want && !strings.HasPrefix(fmt.Sprint(os.PathSeparator), "/") {
			t.Errorf("%s: %s", in, got)
		}
	}
}
