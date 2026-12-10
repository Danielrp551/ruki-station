package reconcile

import (
	"bytes"
	"cmp"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/Danielrp551/ruki-station/internal/decl"
	"github.com/Danielrp551/ruki-station/internal/ledger"
	"github.com/Danielrp551/ruki-station/internal/merge"
	"github.com/Danielrp551/ruki-station/internal/workspace"
)

// The workspace's merge by type (design, step 10, and its revision after
// the independent review): what two contents of a path made apart become,
// decided over contents, never over versions, so that a fold over any
// subset of heads, merged again with the rest, gives the same file and the
// same copies on every machine.

// mergeLimit is the largest content merged by lines: a merge holds three
// in memory and parses them, at some times their size (found by the
// independent review of step 10a: JSON of 8 MiB took 617 MB to check).
const mergeLimit = 1 << 20

// mergeKind is how a path's contents merge, from its name.
type mergeKind int

const (
	// kindWhole is never merged by lines: binary, Office, notebooks, YAML,
	// JSON with comments, JSON lines; a conflict gives a copy.
	kindWhole mergeKind = iota
	// kindMarkers is text a person reads, or a program reads whole before
	// it acts: a conflict leaves both sides between markers.
	kindMarkers
	// kindLines is run line by line (shell, batch, SQL) or appended to (a
	// log): markers would run, or grow each cycle; a conflict gives a copy.
	kindLines
	// kindKeys is a key and value file: a conflict, or a key named twice in
	// one section after a clean merge, gives a copy.
	kindKeys
	// kindJSON merges by lines when clean and strictly parsed.
	kindJSON
	// kindCSV merges by lines when clean and shaped as its inputs.
	kindCSV
	// kindUnion is an ignore file: its rules only hold, so a conflict is
	// the union of both sides' lines.
	kindUnion
	// kindDecl is a config group's declaration (internal/decl): merged by
	// unit, a conflict kept in the file, never a copy nor a marker.
	kindDecl
)

// kindFor returns how the contents of p merge in a group of class c: in the
// config group's, a declaration of its layout merges by unit (design 28,
// R11); every other path merges as kindOf says, as in the workspace's, a
// file carried as a file too.
func kindFor(c ledger.Class, p string) mergeKind {
	if c == ledger.Config && decl.Declaration(p) {
		return kindDecl
	}
	return kindOf(p)
}

var (
	markerExts = names("md", "markdown", "txt", "text", "rst", "adoc", "tex", "go", "py", "js", "mjs", "cjs", "ts",
		"tsx", "jsx", "java", "kt", "c", "h", "cc", "cpp", "hpp", "cs", "rb", "rs", "php", "swift", "ps1", "psm1", "r",
		"lua", "html", "htm", "css", "scss", "less", "vue", "svelte")
	markerNames = names("makefile", "gnumakefile", "dockerfile")
	lineExts    = names("sh", "bash", "zsh", "bat", "cmd", "sql", "log")
	keyExts     = names("ini", "cfg", "conf", "properties", "toml")
)

// keyFormatOf returns how the key and value file name takes keys.
func keyFormatOf(name string) merge.KeyFormat {
	switch extOf(name) {
	case "properties":
		return merge.KeysProperties
	case "toml":
		return merge.KeysTOML
	case "conf":
		return merge.KeysConf
	case "ini", "cfg":
		return merge.KeysINIFolded
	}
	return merge.KeysEnv
}

func names(list ...string) map[string]bool {
	out := make(map[string]bool, len(list))
	for _, n := range list {
		out[n] = true
	}
	return out
}

// kindOf returns how the contents of p merge, by its name's extension, or
// its whole name, case folded.
func kindOf(p string) mergeKind {
	name := fileOf(strings.ToLower(path.Base(p)))
	switch {
	case strings.HasPrefix(name, ".") && strings.HasSuffix(name, "ignore"):
		return kindUnion
	case name == ".env.example":
		return kindKeys
	case markerNames[name]:
		return kindMarkers
	}
	ext := extOf(name)
	switch {
	case markerExts[ext]:
		return kindMarkers
	case lineExts[ext]:
		return kindLines
	case keyExts[ext]:
		return kindKeys
	case ext == "json":
		return kindJSON
	case ext == "csv" || ext == "tsv":
		return kindCSV
	}
	return kindWhole
}

// fileOf returns the name of the file name is a copy of, through every
// copy's suffix it holds: a copy, or a copy of a copy, merges as its file
// does (found by the independent review of step 10a: a copy of a copy of
// .gitignore merged whole).
func fileOf(name string) string {
	for {
		of, ok := workspace.CopyOf(name)
		if !ok {
			return name
		}
		name = of
	}
}

// extOf returns a name's extension, without its dot: "" for none, or for a
// dotfile with no other dot.
func extOf(name string) string {
	i := strings.LastIndexByte(name, '.')
	if i <= 0 {
		return ""
	}
	return name[i+1:]
}

// wside is one side of a workspace merge: its content's name ("" for a
// deletion), the time and zone its version gives the file, its size, its
// bytes once read, and the version it is ("" for none: a base merged, or
// the tests of the merge by type), by which the cycle finds its bases.
type wside struct {
	Content string
	Time    int64
	Zone    int
	Size    int64
	Bytes   []byte
	ID      string
}

func (s wside) deleted() bool { return s.Content == "" }

// wmerged is what merging two sides of a path gives.
type wmerged struct {
	// Delete is set when the path is deleted.
	Delete bool
	// Keep is what the path keeps: a side, or, when Lines is set, new
	// bytes merged by lines (Keep.Content unnamed: the caller names it).
	Keep  wside
	Lines bool
	// Conflicts counts the conflicts left between markers in Keep.Bytes.
	Conflicts int
	// Copies are the contents that go beside the path, each as a conflict
	// copy named after it.
	Copies []wside
	// Note says what a person should know, "" for nothing.
	Note string
}

// ordered returns a and b in the order of their contents' names, so a
// merge is the same whichever machine, or fold, gives which.
func ordered(a, b wside) (wside, wside) {
	if b.Content < a.Content {
		return b, a
	}
	return a, b
}

// mergeByContent merges a and b over base (nil for none) as far as their
// names, times and sizes tell; needBytes is set when it cannot, and the
// caller reads base, a and b and calls mergeLines. A deletion is no base.
//
// A deletion against a change keeps the change, one against a content left
// as the base had it deletes; two deletions delete. Two equal contents need
// no copy. A side left as the base had it gives way to the other. Past
// that, a path with no base, of a kind never merged by lines, or too large
// to merge, is whole.
func mergeByContent(kind mergeKind, base *wside, a, b wside) (wmerged, bool) {
	a, b = ordered(a, b)
	hasBase := base != nil && !base.deleted()
	switch {
	case a.deleted() && b.deleted():
		return wmerged{Delete: true}, false
	case a.deleted() || b.deleted():
		kept := b
		if b.deleted() {
			kept = a
		}
		if hasBase && kept.Content == base.Content {
			return wmerged{Delete: true}, false
		}
		return wmerged{Keep: kept, Note: "deleted on one machine and changed on another: the change is kept"}, false
	case a.Content == b.Content:
		kept := a
		kept.Time, kept.Zone = max(a.Time, b.Time), max(a.Zone, b.Zone)
		return wmerged{Keep: kept}, false
	case hasBase && a.Content == base.Content:
		return wmerged{Keep: b}, false
	case hasBase && b.Content == base.Content:
		return wmerged{Keep: a}, false
	// A declaration with no base merges over an empty one: two machines
	// that made it apart (design 28, R1), never a copy (R7).
	case !hasBase && kind != kindDecl, kind == kindWhole, a.Size > mergeLimit, b.Size > mergeLimit,
		hasBase && base.Size > mergeLimit:
		return whole(a, b), false
	}
	return wmerged{}, true
}

// mergeDecl merges two declarations over base (none when its content is
// empty) by unit (internal/decl): a conflict stays in the file, so the fold
// goes on step by step and every machine folds to one content. A version
// that is no declaration, which no machine publishes (its scan holds it),
// makes the merge whole, said.
func mergeDecl(p string, base, a, b wside) wmerged {
	a, b = ordered(a, b)
	var over []byte
	if base.Content != "" {
		over = base.Bytes
		if over == nil {
			over = []byte{}
		}
	}
	out, err := decl.Merge(p, over, a.Bytes, b.Bytes)
	if err != nil {
		m := whole(a, b)
		m.Note = "changed on two machines apart, and a version is no declaration: one kept, the other beside it as a conflict copy"
		return m
	}
	return wmerged{Keep: wside{Zone: max(a.Zone, b.Zone), Size: int64(len(out)), Bytes: out}, Lines: true}
}

// noteWhole and noteWholeMany are what a merge that kept one content whole,
// the others beside it as conflict copies, says of it and no more: the
// cycle's list of paths kept whole says it, so it is not said again per
// path (design, step 13d). A note that says more, as "too long to merge by
// lines here", is.
const (
	noteWhole     = "changed on two machines apart: one kept, the other beside it as a conflict copy"
	noteWholeMany = "changed on more than two machines apart: one kept, the others beside it as conflict copies"
)

// whole keeps the path's content as one of a and b, the other beside it as
// a copy: the smaller content name, a rule on the content alone, so a fold
// over any subset of heads, merged again with the rest, keeps the same and
// copies each other content once. Found by this step's own test of folds:
// the later in time, as the review of the design suggested, kept one
// content at the path and as a copy where two heads held it with two
// times. A stale machine's older files, the reason for a time, are now
// adopted as the versions they are (wcycle.go, local). Each side keeps its
// own time and zone.
func whole(a, b wside) wmerged {
	keep, lose := a, b
	if b.Content < a.Content {
		keep, lose = b, a
	}
	return wmerged{Keep: keep, Copies: []wside{lose}, Note: noteWhole}
}

// mergeLines merges a and b over base by lines, by kind, their bytes read:
// whole (a copy) when they are not text to merge, when a check of the kind
// fails on an input or on the merge, when a conflict is not one the kind
// leaves between markers, when an input already held markers and conflicts
// again, or when the conflict is over the whole file. A byte order mark all
// three share is taken off before and put back first. The merge's time is
// the caller's; its zone the highest of its sides'.
func mergeLines(p string, kind mergeKind, base, a, b wside) wmerged {
	if kind == kindDecl {
		return mergeDecl(p, base, a, b)
	}
	a, b = ordered(a, b)
	shared, ok := merge.Mergeable(base.Bytes, a.Bytes, b.Bytes)
	if !ok {
		return whole(a, b)
	}
	bb, ab, cb := base.Bytes, a.Bytes, b.Bytes
	if shared {
		bb, ab, cb = merge.StripBOM(bb), merge.StripBOM(ab), merge.StripBOM(cb)
	}
	// Too long for the merge to find its anchors: the whole file is one
	// conflict, said, not parsed nor merged for nothing (found by the
	// independent review of step 10a).
	if !merge.Fits(bb, ab, cb) {
		m := whole(a, b)
		m.Note = "changed on two machines apart, and too long to merge by lines here: one kept, the other beside it as a conflict copy"
		return m
	}
	name := fileOf(strings.ToLower(path.Base(p)))
	ext := extOf(name)
	keys := keyFormatOf(name)
	var shape map[int]bool
	comma := merge.Delimiter(ext, bb)
	for _, in := range [][]byte{bb, ab, cb} {
		switch kind {
		case kindJSON:
			if merge.JSONStrict(in) != nil {
				return whole(a, b)
			}
		case kindCSV:
			counts, err := merge.CSVShape(in, comma)
			if err != nil {
				return whole(a, b)
			}
			if shape == nil {
				shape = map[int]bool{}
			}
			for n := range counts {
				shape[n] = true
			}
		case kindKeys:
			if _, dup := merge.DuplicateKey(in, keys); dup {
				return whole(a, b)
			}
		}
	}
	labels := merge.Labels{Ours: "content " + short8(a.Content), Base: "content " + short8(base.Content), Theirs: "content " + short8(b.Content)}
	r, err := merge.Merge(bb, ab, cb, labels)
	if err != nil {
		return whole(a, b)
	}
	out := r.Content
	switch {
	case kind == kindUnion && r.Conflicts > 0:
		out, r.Conflicts = merge.Union(bb, ab, cb), 0
	case kind == kindMarkers && r.Conflicts > 0:
		if merge.HasMarkers(bb) || merge.HasMarkers(ab) || merge.HasMarkers(cb) || allConflict(out, r.Conflicts) {
			return whole(a, b)
		}
	case r.Conflicts > 0:
		return whole(a, b)
	case kind == kindJSON:
		if merge.JSONStrict(out) != nil {
			return whole(a, b)
		}
	case kind == kindCSV:
		counts, err := merge.CSVShape(out, comma)
		if err != nil {
			return whole(a, b)
		}
		for n := range counts {
			if !shape[n] {
				return whole(a, b)
			}
		}
	case kind == kindKeys:
		if _, dup := merge.DuplicateKey(out, keys); dup {
			return whole(a, b)
		}
	}
	if shared {
		out = merge.WithBOM(out)
	}
	m := wmerged{Keep: wside{Zone: max(a.Zone, b.Zone), Size: int64(len(out)), Bytes: out}, Lines: true, Conflicts: r.Conflicts}
	if r.Conflicts > 0 {
		m.Note = "changed on two machines apart: merged, with conflicts between markers to resolve"
	}
	return m
}

// allConflict tells whether a merge's conflicts are over the whole file:
// at most one line kept outside the markers, which only doubles the file.
// Found by the independent review of step 10a: a last line with no line
// end, the one anchor left, kept the file doubled (one side rewrote every
// line's end, the other edited one).
func allConflict(merged []byte, conflicts int) bool {
	if conflicts == 0 {
		return false
	}
	outside, inside := 0, false
	for _, line := range bytes.SplitAfter(merged, []byte("\n")) {
		switch {
		case len(line) == 0:
		case bytes.HasPrefix(line, []byte("<<<<<<< ")):
			inside = true
		case inside && bytes.HasPrefix(line, []byte(">>>>>>> ")):
			inside = false
		case !inside:
			outside++
		}
	}
	return outside <= 1
}

// mergedContent names, within a fold, a step's merge by lines: no content
// name is so short.
const mergedContent = "merged"

// foldSides merges the contents of a path's heads over one base (nil for
// none): foldOver with that base for every step and every side, as two
// heads have, and as the tests of the merge by type give it.
func foldSides(p string, kind mergeKind, base *wside, sides []wside, read func(*wside) error) (wmerged, error) {
	return foldOver(p, kind, sides, func([]wside, wside) (*wside, error) { return base, nil }, read)
}

// foldOver merges the contents of a path's heads two at a time, in the
// order of their contents' names (then of their versions), so the fold is
// the same whichever machine, or order, gives them. baseOf gives the base
// a merge of the sides of set, as one, with next goes over (nil for none):
// each step's, the sides folded so far with the next; and, in a whole
// decision, each side's own, the others with it. read gives a side's bytes
// when a step needs them.
//
// With more than two sides, a fold that would leave a copy or a conflict
// at any step is decided whole over every side's content instead
// (wholeOver): found by the independent review of step 10a, merges by
// lines folded in two orders kept different files, an edit left in a copy
// of a merge no machine wrote. Found by the independent review of step
// 10b: one base for every step, the ancestor of every head, lost an edit
// two heads made over a newer one (a line changed back taken as
// unchanged); and a step's merge by lines that a later step kept, a side
// as the base had it giving way, lost that it was one, and the cycle
// published its placeholder as a content.
func foldOver(p string, kind mergeKind, sides []wside, baseOf func(set []wside, next wside) (*wside, error), read func(*wside) error) (wmerged, error) {
	sides = slices.Clone(sides)
	slices.SortFunc(sides, func(x, y wside) int {
		return cmp.Or(strings.Compare(x.Content, y.Content), strings.Compare(x.ID, y.ID))
	})
	acc := sides[0]
	var out wmerged
	for i, s := range sides[1:] {
		base, err := baseOf(sides[:i+1], s)
		if err != nil {
			return wmerged{}, err
		}
		m, needBytes := mergeByContent(kind, base, acc, s)
		if needBytes {
			// A declaration may have no base (baseOf gives none for a
			// deletion either): read none, and merge over none.
			var over wside
			for _, side := range []*wside{base, &acc, &s} {
				if side != nil && side.Bytes == nil {
					if err := read(side); err != nil {
						return wmerged{}, err
					}
				}
			}
			if base != nil {
				over = *base
			}
			m = mergeLines(p, kind, over, acc, s)
		}
		if len(sides) > 2 && (len(m.Copies) > 0 || m.Conflicts > 0) {
			return wholeOver(sides, baseOf)
		}
		out = m
		acc = m.Keep
		if m.Delete {
			acc = wside{}
		}
		if m.Lines {
			// A step's merge is a content no machine named yet: the fold
			// goes on from its bytes, under a name no content has. Its
			// markers' labels never show it: with more than two sides, a
			// conflict makes the fold whole.
			acc.Content, acc.ID = mergedContent, ""
			if acc.Bytes == nil {
				acc.Bytes = []byte{}
			}
		}
	}
	if out.Keep.Content == mergedContent {
		out.Lines = true
	}
	return out, nil
}

// wholeOver decides a path's sides whole, over their contents: a side whose
// content is that of its own base with the others (baseOf) gives way,
// deletions give way to any content, equal contents are one; the smallest
// content name keeps the path and every other content goes beside it as a
// copy. Where every side gives way, none does. Two deletions delete.
func wholeOver(sides []wside, baseOf func(set []wside, next wside) (*wside, error)) (wmerged, error) {
	byName := map[string]wside{}
	add := func(s wside) {
		if old, ok := byName[s.Content]; ok {
			s.Time, s.Zone = max(s.Time, old.Time), max(s.Zone, old.Zone)
		}
		byName[s.Content] = s
	}
	for i, s := range sides {
		if s.deleted() {
			continue
		}
		base, err := baseOf(slices.Delete(slices.Clone(sides), i, i+1), s)
		if err != nil {
			return wmerged{}, err
		}
		if base == nil || base.deleted() || s.Content != base.Content {
			add(s)
		}
	}
	if len(byName) == 0 {
		for _, s := range sides {
			if !s.deleted() {
				add(s)
			}
		}
	}
	if len(byName) == 0 {
		return wmerged{Delete: true}, nil
	}
	contents := slices.Sorted(maps.Keys(byName))
	m := wmerged{Keep: byName[contents[0]]}
	for _, c := range contents[1:] {
		m.Copies = append(m.Copies, byName[c])
	}
	if len(m.Copies) > 0 {
		m.Note = noteWholeMany
	}
	return m, nil
}

// short8 is the first eight characters of a content's name, as a marker's
// label and a copy's name give it.
func short8(content string) string {
	if len(content) > 8 {
		return content[:8]
	}
	return content
}
