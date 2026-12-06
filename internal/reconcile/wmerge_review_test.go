package reconcile

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/workspace"
)

// Tests of the independent review of step 10a, taken in: each showed a
// defect, fixed since, and its comment says the defect as it was.

// reviewMerge merges three texts of path p by lines, as the workspace
// would once mergeByContent asks for bytes: the base b0, the sides c1 and
// c2.
func reviewMerge(p, base, a, b string) wmerged {
	return mergeLines(p, kindOf(p), wsideOf("b0", 1, base), wsideOf("c1", 2, a), wsideOf("c2", 3, b))
}

// reviewNamed is a side whose content name is the hex SHA-256 of its text,
// so that the rule of the smaller content name meets names as real as the
// store's.
func reviewNamed(text string) wside {
	sum := sha256.Sum256([]byte(text))
	return wsideOf(hex.EncodeToString(sum[:]), 1, text)
}

// The defect, as the code was: DuplicateKey takes a key as the text
// before the first '=' or ':', but java.util.Properties also ends a key at
// white space, so "timeout 30" names the key timeout. Two machines adding
// timeout to app.properties, one as "timeout 30" at the top and one as
// "timeout=60" at the end, merge clean with the key twice. Properties.load
// keeps 60 (checked with Java 21): the 30 is lost with no copy and no
// markers.
func TestAPropertiesKeySeparatedBySpaceIsOneKey(t *testing.T) {
	t.Parallel()
	const base = "a=1\nb=2\nc=3\nd=4\n"
	m := reviewMerge("app.properties", base, "timeout 30\n"+base, base+"timeout=60\n")
	if m.Lines {
		t.Errorf("merged clean with timeout named twice, no copy: %q", m.Keep.Bytes)
	}
}

// The defect, as the code was: DuplicateKey starts afresh at every line
// starting with '[', so a section named twice is two sections to it. Two
// machines adding a [proxy] section with host to settings.ini, one at the
// top and one at the end, merge clean with host twice in one section.
// Python's configparser refuses the file by default (DuplicateSectionError);
// with strict=False it keeps the second host, and Windows'
// GetPrivateProfileString keeps the first (both checked). One host is lost,
// or the file refused, with no copy and no markers.
func TestAKeyOfARepeatedIniSectionIsOneKey(t *testing.T) {
	t.Parallel()
	const base = "[t]\nx=1\ny=2\nz=3\n"
	m := reviewMerge("settings.ini", base, "[proxy]\nhost=a\n"+base, base+"[proxy]\nhost=b\n")
	if m.Lines {
		t.Errorf("merged clean with host named twice in [proxy], no copy: %q", m.Keep.Bytes)
	}
}

// The defect, as the code was: in .env.example, "export TIMEOUT=30" and
// "TIMEOUT=60" name one variable to dotenv readers (python-dotenv and Node's
// dotenv both take an "export " prefix), but DuplicateKey takes
// "export TIMEOUT" for the key. Two machines adding TIMEOUT that way merge
// clean with it twice; python-dotenv keeps 60 (checked): the 30 is lost with
// no copy and no markers.
func TestAnExportedEnvKeyIsOneKey(t *testing.T) {
	t.Parallel()
	const base = "A=1\nB=2\nC=3\nD=4\n"
	m := reviewMerge("cfg/.env.example", base, "export TIMEOUT=30\n"+base, base+"TIMEOUT=60\n")
	if m.Lines {
		t.Errorf("merged clean with TIMEOUT named twice, no copy: %q", m.Keep.Bytes)
	}
}

// The defect, as the code was: TOML takes "timeout" and timeout for one
// key, a dotted key tool.timeout for timeout in [tool], and a line of a
// nested array starting with '[' for no table at all; DuplicateKey takes
// each for another key, or for a new section that forgets the keys before
// it. Each merge below is clean and names one key twice, which TOML forbids:
// Python's tomllib refuses all three (checked), so the file is broken on
// every machine with no copy and no markers.
func TestATOMLKeyInAnotherSpellingIsOneKey(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ base, a, b string }{
		"a quoted key": {
			"[tool]\na = 1\nb = 2\nc = 3\n",
			"[tool]\n\"timeout\" = 30\na = 1\nb = 2\nc = 3\n",
			"[tool]\na = 1\nb = 2\nc = 3\ntimeout = 60\n",
		},
		"a dotted key": {
			"name = \"x\"\na = 1\nb = 2\n[tool]\nc = 3\n",
			"name = \"x\"\ntool.timeout = 30\na = 1\nb = 2\n[tool]\nc = 3\n",
			"name = \"x\"\na = 1\nb = 2\n[tool]\nc = 3\ntimeout = 60\n",
		},
		"a nested array's line": {
			"[tool]\nm = [\n  [1, 2],\n]\nx = 1\ny = 2\nz = 3\n",
			"[tool]\ntimeout = 30\nm = [\n  [1, 2],\n]\nx = 1\ny = 2\nz = 3\n",
			"[tool]\nm = [\n  [1, 2],\n]\nx = 1\ny = 2\nz = 3\ntimeout = 60\n",
		},
	} {
		if m := reviewMerge("pyproject.toml", c.base, c.a, c.b); m.Lines {
			t.Errorf("%s: merged clean with timeout named twice, no copy: %q", name, m.Keep.Bytes)
		}
	}
}

// The defect, as the code was: allConflict takes a conflict for one over
// the whole file only when the merge ends with a ">>>>>>>" line. A tool
// that rewrites line ends on one machine (LF to CRLF), against an edit on
// the other, changes every line but a last one with no line end, which all
// three share and which anchors the merge: the merge is one conflict over
// the whole file but that line, and notes.md is kept doubled inside markers,
// the very case the review of the design asked to give a copy.
func TestAWholeFileConflictBeforeAnUnendedLastLineIsACopy(t *testing.T) {
	t.Parallel()
	m := reviewMerge("notes.md", "a\nb\nend", "a\r\nb\r\nend", "A\nb\nend")
	if m.Lines {
		t.Errorf("kept by lines with %d conflict(s) over all but the last line, no copy: %q", m.Conflicts, m.Keep.Bytes)
	}
}

// The defect, as the code was: mergeLimit took text up to 8 MiB to a merge
// by lines, but merge.Merge finds no anchors at all once the base's lines
// times a side's pass maxCells (9,000,000, about 3,000 lines each:
// merge/essential.go:8, 28). Two edits 3,000 lines apart in a 29 KB
// notes.md then conflicted over the whole file, and the merge gave a copy,
// said as any conflict. The limit is now asked first (merge.Fits): past it
// the file is whole, said as too long to merge by lines here, and no merge
// is tried; within it, edits far apart merge clean.
func TestTextPastTheLinesMergedIsWholeAndSaid(t *testing.T) {
	t.Parallel()
	text := func(n int) (base, top, end string) {
		lines := make([]string, n)
		for i := range lines {
			lines[i] = fmt.Sprintf("line %d", i)
		}
		edit := func(at int, to string) string {
			l := slices.Clone(lines)
			l[at] = to
			return strings.Join(l, "\n") + "\n"
		}
		return strings.Join(lines, "\n") + "\n", edit(5, "edited near the top"), edit(n-5, "edited near the end")
	}
	base, top, end := text(2999)
	if m := reviewMerge("notes.md", base, top, end); !m.Lines || m.Conflicts != 0 {
		t.Errorf("2999 lines: by lines %v, %d conflicts", m.Lines, m.Conflicts)
	}
	base, top, end = text(3001)
	m := reviewMerge("notes.md", base, top, end)
	if m.Lines || len(m.Copies) != 1 || !strings.Contains(m.Note, "too long to merge by lines") {
		t.Errorf("3001 lines: by lines %v, %d copies, note %q", m.Lines, len(m.Copies), m.Note)
	}
}

// The defect, as the code was: mergeLimit says a merge holds three
// contents in memory, but a merge of 8 MiB of short lines (a CSV of one
// small row a line) allocates over 40 times its inputs, as merge.Merge and
// HasMarkers keep a slice header and an id for every line. Measured: about
// 1.1 GB allocated for three 8 MiB inputs, the process grown to about 450 MB,
// two seconds, for a merge that ends in a copy (no anchors past 3,000
// lines). The bound here, 16 times the inputs, is generous.
func TestAMergeOfShortLinesCostsLittleMoreThanItsInputs(t *testing.T) {
	const row = "1,2\n"
	base := bytes.Repeat([]byte(row), (mergeLimit-len(row))/len(row))
	a := append([]byte("0,0\n"), base[:len(base)-len(row)]...)
	b := append(bytes.Clone(base[:len(base)-len(row)]), "9,9\n"...)
	inputs := uint64(len(base) + len(a) + len(b))
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	mergeLines("t.csv", kindCSV, wsideOf("b0", 1, string(base)), wsideOf("c1", 2, string(a)), wsideOf("c2", 3, string(b)))
	runtime.ReadMemStats(&after)
	if got := after.TotalAlloc - before.TotalAlloc; got > 16*inputs {
		t.Errorf("a merge of %d MB of inputs allocated %d MB, %d times its inputs", inputs>>20, got>>20, got/inputs)
	}
}

// The defect, as the code was: whole files fold to one file and each
// other content once, whatever the order, by the rule of the smaller
// content name; a kind merged by lines does not, once one pair conflicts
// and another merges clean. Y and Z change one line of run.sh, W another,
// all from one base (the best common ancestor of every step here). The
// fold Y, Z, W keeps the merge of Y and W with Z as a copy; the fold Z, W, Y
// (a machine that merged Z and W before Y reached it) keeps the merge of Z
// and W with Y as a copy, the merge's content name being smaller than Y's.
// Two machines keep different files and copies; when their merges meet, one
// keeps the other's as a copy, so a change lies both in the file and in a
// copy, and the copies hold contents no machine wrote.
func TestAFoldOfLinesKeepsOneFileInAnyOrder(t *testing.T) {
	t.Parallel()
	base := reviewNamed("a\nb\nc\nd\ne\n")
	y, z, w := reviewNamed("a\nY\nc\nd\ne\n"), reviewNamed("a\nZ\nc\nd\ne\n"), reviewNamed("a\nb\nc\nd\nW\n")
	for _, p := range []string{"run.sh", "notes.md"} {
		fold := func(order ...wside) (string, []string) {
			m, err := foldSides(p, kindOf(p), &base, order, func(*wside) error { return nil })
			if err != nil {
				t.Fatal(err)
			}
			var copies []string
			for _, c := range m.Copies {
				copies = append(copies, string(c.Bytes))
			}
			slices.Sort(copies)
			return string(m.Keep.Bytes), copies
		}
		want, wantCopies := fold(y, z, w)
		if len(wantCopies) != 2 {
			t.Errorf("%s: three heads, two of them in conflict: kept %q, copies %q; want one kept and two copies", p, want, wantCopies)
		}
		for _, order := range [][]wside{{y, w, z}, {z, y, w}, {z, w, y}, {w, y, z}, {w, z, y}} {
			got, copies := fold(order...)
			if got != want || !slices.Equal(copies, wantCopies) {
				t.Errorf("%s: one order keeps %q with copies %q, another %q with copies %q", p, want, wantCopies, got, copies)
			}
		}
	}
}

// reviewIgnored tells whether git ignores a file named name by rules that
// are name patterns: the last rule that matches says, and one starting with
// ! takes the file back. Rules for folders only (ending in /) are passed
// over.
func reviewIgnored(rules []byte, name string) bool {
	ignored := false
	for _, line := range strings.Split(string(rules), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasSuffix(line, "/") {
			continue
		}
		if ok, _ := path.Match(strings.TrimPrefix(line, "!"), name); ok {
			ignored = !strings.HasPrefix(line, "!")
		}
	}
	return ignored
}

// The defect, as the code was: a conflict in an ignore file becomes the
// union of both sides' lines, because "rules only hold", but in .gitignore,
// .dockerignore and .npmignore a line starting with ! takes a file back. One
// machine removes the exception !debug.log, so every log is ignored; the
// other changes a nearby line. The union brings the exception back after
// *.log, and debug.log is not ignored though one side ignored it and the
// other never touched the rule (git check-ignore agrees): that machine's
// change is undone with no copy and no markers.
func TestAnIgnoreUnionKeepsASidesRemovalOfAnException(t *testing.T) {
	t.Parallel()
	const base = "node_modules/\n*.log\n!debug.log\ndist/\n"
	a := "node_modules/\n*.log\nbuild/\n"
	b := "node_modules/\n*.log\n!debug.log\nout/\n"
	m := reviewMerge(".gitignore", base, a, b)
	for _, name := range []string{"debug.log", "x.log"} {
		if (reviewIgnored([]byte(a), name) || reviewIgnored([]byte(b), name)) && !reviewIgnored(m.Keep.Bytes, name) {
			t.Errorf("%s is ignored by a side but not by the merge %q", name, m.Keep.Bytes)
		}
	}
}

// The defect, as the code was: every .conf is a key and value file to
// kindOf, and DuplicateKey takes the text before a line's first ':' for a
// key. In an nginx .conf, two "proxy_pass http://..." lines in two location
// blocks are the key "proxy_pass http" twice, so the base itself fails the
// check and every merge of the file is a copy, here two edits far apart.
func TestANginxConfWithTwoProxyPassLinesMerges(t *testing.T) {
	t.Parallel()
	const base = "server {\n  listen 80;\n  location /a {\n    proxy_pass http://127.0.0.1:8001;\n  }\n  location /b {\n    proxy_pass http://127.0.0.1:8002;\n  }\n}\n"
	a := strings.Replace(base, "listen 80;", "listen 8080;", 1)
	b := strings.Replace(base, "  }\n}\n", "  }\n  # served by b\n}\n", 1)
	if m := reviewMerge("site.conf", base, a, b); !m.Lines || m.Conflicts != 0 {
		t.Errorf("two edits far apart: by lines %v, %d conflicts, %d copies", m.Lines, m.Conflicts, len(m.Copies))
	}
}

// The defect, as the code was: kindOf takes one copy's suffix off a
// name, so a copy of a copy of a name with no extension, or of a dotfile,
// keeps the other suffix as its extension and merges whole: the copy of a
// copy of .gitignore is not a union, of Makefile not text with markers, of
// .env.example not keys and values.
func TestACopyOfACopyMergesAsItsFile(t *testing.T) {
	t.Parallel()
	for _, p := range []string{".gitignore", "Makefile", "cfg/.env.example", "notes.md"} {
		cp := workspace.CopyName(workspace.CopyName(p, "1a2b3c4d00"), "5e6f7a8b00")
		if got, want := kindOf(cp), kindOf(p); got != want {
			t.Errorf("kindOf(%q) = %v, its file %q merges as %v", cp, got, p, want)
		}
	}
}
