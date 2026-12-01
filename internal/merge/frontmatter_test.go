package merge

import (
	"bytes"
	"strings"
	"testing"
)

// memoryRules are the rules for Claude Code's memory frontmatter, as the
// memory adapter will give them.
var memoryRules = FrontmatterRules{
	Latest:  []string{"metadata.modified"},
	Follows: map[string]string{"metadata.originSessionId": "metadata.modified"},
}

func memoryFile(description, session, modified, body string) string {
	return "---\nname: billing-notes\ndescription: \"" + description + "\"\nmetadata:\n  node_type: memory\n  type: project\n" +
		"  originSessionId: " + session + "\n  modified: " + modified + "\n---\n" + body
}

const body = "First paragraph.\n\nSecond paragraph.\n\nThird paragraph.\n"

// The case that makes frontmatter merging necessary: both machines edit a
// memory file, Claude Code stamps each write, and the edits themselves are
// far apart.
func TestBothMachinesEditingAMemoryFileMergeClean(t *testing.T) {
	t.Parallel()
	base := memoryFile("notes", "s-base", "2026-11-28T10:00:00.000Z", body)
	ours := memoryFile("notes", "s-laptop", "2026-11-29T09:00:00.000Z", strings.Replace(body, "First", "First, edited,", 1))
	theirs := memoryFile("notes", "s-pc", "2026-11-29T11:30:00.000Z", strings.Replace(body, "Third", "Third, edited,", 1))
	r, err := Memory([]byte(base), []byte(ours), []byte(theirs), Labels{}, memoryRules)
	if err != nil {
		t.Fatal(err)
	}
	want := memoryFile("notes", "s-pc", "2026-11-29T11:30:00.000Z", "First, edited, paragraph.\n\nSecond paragraph.\n\nThird, edited, paragraph.\n")
	if r.Conflicts != 0 || string(r.Content) != want {
		t.Errorf("got %d conflicts %v:\n%s\nwant:\n%s", r.Conflicts, r.FrontmatterConflicts, r.Content, want)
	}
}

// theirsBlock is what a frontmatter conflict appends after the body.
func theirsBlock(lines string) string {
	return "<<<<<<< ours, in the frontmatter above\n=======\n" + lines + ">>>>>>> theirs\n"
}

func TestFrontmatterKeys(t *testing.T) {
	t.Parallel()
	base := memoryFile("notes", "s", "2026-11-28T10:00:00Z", body)
	cases := []struct {
		name, ours, theirs, want string
		conflicts                []string
	}{
		{"one side describes it anew",
			memoryFile("better notes", "s", "2026-11-28T10:00:00Z", body), base,
			memoryFile("better notes", "s", "2026-11-28T10:00:00Z", body), nil},
		{"both describe it differently: ours kept, theirs after the body",
			memoryFile("laptop notes", "s", "2026-11-28T10:00:00Z", body), memoryFile("pc notes", "s", "2026-11-28T10:00:00Z", body),
			memoryFile("laptop notes", "s", "2026-11-28T10:00:00Z", body) + theirsBlock("description: \"pc notes\"\n"), []string{"description"}},
		{"changed against removed: ours kept, the removal said after the body",
			strings.Replace(base, "name: billing-notes", "name: billing", 1), strings.Replace(base, "name: billing-notes\n", "", 1),
			strings.Replace(base, "name: billing-notes", "name: billing", 1) + theirsBlock("# theirs removes name\n"), []string{"name"}},
		{"a nested key both changed: theirs shown under its mapping",
			strings.Replace(base, "  type: project\n", "  type: reference\n", 1), strings.Replace(base, "  type: project\n", "  type: user\n", 1),
			strings.Replace(base, "  type: project\n", "  type: reference\n", 1) + theirsBlock("metadata:\n  type: user\n"), []string{"metadata.type"}},
		{"a key added on one side",
			base, strings.Replace(base, "  type: project\n", "  type: project\n  pinned: true\n", 1),
			strings.Replace(base, "  type: project\n", "  type: project\n  pinned: true\n", 1), nil},
		{"a key removed on one side",
			strings.Replace(base, "  node_type: memory\n", "", 1), base,
			strings.Replace(base, "  node_type: memory\n", "", 1), nil},
		{"removed against changed: ours kept, theirs after the body",
			strings.Replace(base, "name: billing-notes\n", "", 1), strings.Replace(base, "name: billing-notes", "name: billing", 1),
			strings.Replace(base, "name: billing-notes\n", "", 1) + theirsBlock("name: billing\n"), []string{"name"}},
	}
	for _, tc := range cases {
		r, err := Memory([]byte(base), []byte(tc.ours), []byte(tc.theirs), Labels{}, memoryRules)
		if err != nil {
			t.Fatal(err)
		}
		if string(r.Content) != tc.want || strings.Join(r.FrontmatterConflicts, ",") != strings.Join(tc.conflicts, ",") {
			t.Errorf("%s: got %v\n%s\nwant %v\n%s", tc.name, r.FrontmatterConflicts, r.Content, tc.conflicts, tc.want)
		}
		if len(tc.conflicts) != r.Conflicts {
			t.Errorf("%s: Conflicts = %d, want %d", tc.name, r.Conflicts, len(tc.conflicts))
		}
	}
}

// Found in real memory files: one opened with a byte order mark before its
// fence, and one had 2,599 lines. Both merge the typical edit clean.
func TestRealShapesMergeClean(t *testing.T) {
	t.Parallel()
	base := bom + memoryFile("notes", "s", "2026-11-28T10:00:00Z", body)
	ours := bom + memoryFile("notes", "s2", "2026-11-29T10:00:00Z", body+"Added on the laptop.\n")
	theirs := bom + memoryFile("notes", "s3", "2026-11-29T09:00:00Z", "Added on the PC.\n"+body)
	r, err := Memory([]byte(base), []byte(ours), []byte(theirs), Labels{}, memoryRules)
	want := bom + memoryFile("notes", "s2", "2026-11-29T10:00:00Z", "Added on the PC.\n"+body+"Added on the laptop.\n")
	if err != nil || r.Conflicts != 0 || string(r.Content) != want {
		t.Errorf("byte order mark: %v, %d conflicts\n%q", err, r.Conflicts, r.Content)
	}

	var long strings.Builder
	for i := range 2600 {
		long.WriteString("line " + strings.Repeat("x", i%7) + "\n")
	}
	base = memoryFile("notes", "s", "2026-11-28T10:00:00Z", long.String())
	ours = memoryFile("notes", "s2", "2026-11-29T10:00:00Z", long.String()+"Added on the laptop.\n")
	theirs = memoryFile("notes", "s3", "2026-11-29T09:00:00Z", "Added on the PC.\n"+long.String())
	r, err = Memory([]byte(base), []byte(ours), []byte(theirs), Labels{}, memoryRules)
	if err != nil || r.Conflicts != 0 || !strings.Contains(string(r.Content), "Added on the PC.\nline \n") || !strings.HasSuffix(string(r.Content), "Added on the laptop.\n") {
		t.Errorf("2,600 lines: %v, %d conflicts", err, r.Conflicts)
	}
}

// Frontmatter written with CRLF keeps it; a version without frontmatter
// falls back to a merge of the whole file by lines.
func TestFrontmatterKeepsItsBytesAndFallsBack(t *testing.T) {
	t.Parallel()
	crlf := func(s string) string { return strings.ReplaceAll(s, "\n", "\r\n") }
	base := crlf(memoryFile("notes", "s", "2026-11-28T10:00:00Z", body))
	ours := crlf(memoryFile("notes", "s2", "2026-11-29T10:00:00Z", strings.Replace(body, "First", "Uno", 1)))
	theirs := crlf(memoryFile("notes", "s3", "2026-11-29T08:00:00Z", strings.Replace(body, "Third", "Tres", 1)))
	r, err := Memory([]byte(base), []byte(ours), []byte(theirs), Labels{}, memoryRules)
	if err != nil {
		t.Fatal(err)
	}
	want := crlf(memoryFile("notes", "s2", "2026-11-29T10:00:00Z", "Uno paragraph.\n\nSecond paragraph.\n\nTres paragraph.\n"))
	if r.Conflicts != 0 || string(r.Content) != want {
		t.Errorf("CRLF: got %d conflicts\n%q\nwant\n%q", r.Conflicts, r.Content, want)
	}

	// A conflict in a CRLF file whose body has no final newline: the block
	// starts on a line of its own, every line of it ends as the file's do,
	// and the labels given name the sides.
	base = crlf(memoryFile("notes", "s", "2026-11-28T10:00:00Z", "No newline at the end."))
	ours = crlf(strings.Replace(memoryFile("laptop notes", "s", "2026-11-28T10:00:00Z", "No newline at the end."), "name: billing-notes", "name: billing", 1))
	theirs = crlf(strings.Replace(memoryFile("pc notes", "s", "2026-11-28T10:00:00Z", "No newline at the end."), "name: billing-notes\n", "", 1))
	r, err = Memory([]byte(base), []byte(ours), []byte(theirs), Labels{Ours: "version 1a2b", Theirs: "version 3c4d"}, memoryRules)
	if err != nil {
		t.Fatal(err)
	}
	want = ours + "\r\n<<<<<<< version 1a2b, in the frontmatter above\r\n=======\r\n# theirs removes name\r\ndescription: \"pc notes\"\r\n>>>>>>> version 3c4d\r\n"
	if r.Conflicts != 2 || string(r.Content) != want {
		t.Errorf("CRLF conflict: got %d conflicts\n%q\nwant\n%q", r.Conflicts, r.Content, want)
	}

	plain := "no frontmatter\n" + body
	r, err = Memory([]byte(base), []byte(plain), []byte(base), Labels{}, memoryRules)
	if err != nil || r.Conflicts != 0 || string(r.Content) != plain {
		t.Errorf("fallback: got %v %d %q", err, r.Conflicts, r.Content)
	}
}

// A frontmatter with a key twice in one mapping, or the markers of a
// conflict, is merged by lines, which keeps every line. Merged by key, a
// key said twice was kept once and its other lines lost, with no conflict
// said. Found by the independent review: two versions with no history in
// common conflict inside the frontmatter, its fences being lines both share,
// and the next merge of that file, each side editing the body, lost one
// side's description and two marker lines, and said no conflict.
func TestAFrontmatterThatIsNotPlainIsMergedByLines(t *testing.T) {
	t.Parallel()
	first, err := Memory(nil, []byte("---\nname: n\ndescription: A\n---\np1\n\np2\n\np3\n"),
		[]byte("---\nname: n\ndescription: B\n---\np1\n\np2\n\np3\n"), Labels{}, memoryRules)
	if err != nil || first.Conflicts != 1 || !strings.HasPrefix(string(first.Content), "---\nname: n\n<<<<<<< ours\n") {
		t.Fatalf("the first merge: %d conflicts, %v:\n%s", first.Conflicts, err, first.Content)
	}
	conflicted := string(first.Content)
	for _, tc := range []struct{ name, base, ours, theirs string }{
		{"a conflict in the frontmatter", conflicted,
			strings.Replace(conflicted, "p1", "P1", 1), strings.Replace(conflicted, "p3", "P3", 1)},
		{"a conflict's markers, no key twice",
			"---\nname: n\n<<<<<<< ours\nx: 1\n||||||| base\n=======\n>>>>>>> theirs\n---\nbody\n",
			"---\nname: n\n<<<<<<< ours\nx: 2\n||||||| base\n=======\n>>>>>>> theirs\n---\nbody\n",
			"---\nname: n\n---\nbody\n"},
		{"a key twice", "---\nname: a\nname: b\n---\nbody\n",
			"---\nname: a\nname: b\n---\nbody, edited\n", "---\nname: a\nname: c\n---\nbody\n"},
		{"a key twice in a nested mapping, both sides editing it", "---\nmetadata:\n  type: a\n  type: b\n  k: 1\n---\nbody\n",
			"---\nmetadata:\n  type: a\n  type: b\n  k: 2\n---\nbody\n", "---\nmetadata:\n  type: a\n  type: c\n  k: 1\n---\nbody\n"},
		{"a key twice in the base only, each side keeping one", "---\nname: a\nname: b\n---\nbody\n",
			"---\nname: a\n---\nbody\n", "---\nname: b\n---\nbody\n"},
		{"a key twice in theirs only", "---\nname: a\n---\nbody\n",
			"---\nname: a\n---\nbody, edited\n", "---\nname: a\nname: b\n---\nbody\n"},
		{"a key twice in ours only", "---\nname: a\n---\nbody\n",
			"---\nname: a\nname: b\n---\nbody\n", "---\nname: a\n---\nbody, edited\n"},
	} {
		r, err := Memory([]byte(tc.base), []byte(tc.ours), []byte(tc.theirs), Labels{}, memoryRules)
		if err != nil {
			t.Fatal(err)
		}
		byLines, _ := Merge([]byte(tc.base), []byte(tc.ours), []byte(tc.theirs), Labels{})
		if !bytes.Equal(r.Content, byLines.Content) || r.Conflicts != byLines.Conflicts {
			t.Errorf("%s: merged\n%s\n(%d conflicts), want it merged by lines:\n%s\n(%d conflicts)", tc.name, r.Content, r.Conflicts, byLines.Content, byLines.Conflicts)
		}
	}
}

func TestMarkerLines(t *testing.T) {
	t.Parallel()
	for line, want := range map[string]bool{
		"<<<<<<< ours\n": true, "||||||| base\r\n": true, "=======\n": true, "=======\r\n": true, ">>>>>>> theirs": true, "=======": true,
		"========\n": false, "<<<<<<<x\n": false, "<<<<<< ours\n": false, "name: =======\n": false, " =======\n": false,
	} {
		if got := markerLine([]byte(line)); got != want {
			t.Errorf("markerLine(%q) = %v, want %v", line, got, want)
		}
	}
}
