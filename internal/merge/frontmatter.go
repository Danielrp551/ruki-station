package merge

import (
	"bytes"
	"regexp"
	"time"
)

// Claude Code's memory files open with YAML frontmatter, and two of its
// fields change on every write: when the file was modified and which session
// wrote it. Merged as lines, every file both machines touched would conflict
// on them. So frontmatter is merged by key, with rules for such fields given
// by whoever knows the format, and only the body by lines.
//
// The frontmatter is not parsed into YAML values and written back, which
// would requote strings and reflow lines nobody changed. It is read as an
// ordered list of entries, each a key and the exact lines that hold it, one
// level of nested mapping deep, which is what Claude Code writes; each entry
// keeps its bytes.

// FrontmatterRules say how fields that both versions changed are settled.
// Keys are paths, such as "metadata.modified".
type FrontmatterRules struct {
	// Latest are timestamp fields where the later value wins.
	Latest []string
	// Follows maps a field to the Latest field whose winning side it takes.
	Follows map[string]string
}

// MemoryResult is a memory file's merge.
type MemoryResult struct {
	Result
	// FrontmatterConflicts are the frontmatter keys both versions changed
	// differently. The merged frontmatter keeps ours for them, so that its YAML
	// stays valid, and what theirs had is written after the body between
	// conflict markers, so that neither is lost and the conflict is found as
	// any other is.
	FrontmatterConflicts []string
}

// Memory merges a file that may open with frontmatter: the frontmatter by
// key, the body by lines. When the three versions do not all have
// frontmatter, or one's is not plain (see plain), the whole file is merged
// by lines.
func Memory(base, ours, theirs []byte, labels Labels, rules FrontmatterRules) (MemoryResult, error) {
	// The frontmatter is merged by key, not by Merge, so the whole of each
	// version is checked here: a version that is not text is not merged in
	// any part.
	if err := text(base, ours, theirs); err != nil {
		return MemoryResult{}, err
	}
	fb, bb, okB := splitFrontmatter(base)
	fo, bo, okO := splitFrontmatter(ours)
	ft, bt, okT := splitFrontmatter(theirs)
	if !okB || !okO || !okT || !plain(fb.entries) || !plain(fo.entries) || !plain(ft.entries) {
		r, err := Merge(base, ours, theirs, labels)
		return MemoryResult{Result: r}, err
	}
	body, err := Merge(bb.body, bo.body, bt.body, labels)
	if err != nil {
		return MemoryResult{}, err
	}
	front, conflicts, theirsLines := mergeEntries(fb.entries, fo.entries, ft.entries, "", rules, map[string]int{})
	var out bytes.Buffer
	out.Write(fo.open)
	for _, e := range front {
		out.Write(e.raw)
	}
	out.Write(fo.close)
	out.Write(body.Content)
	if len(conflicts) > 0 {
		labels = withDefaults(labels)
		eol := markerEOL(splitLines(ours))
		if b := body.Content; len(b) > 0 && b[len(b)-1] != '\n' {
			out.WriteString(eol)
		}
		out.WriteString("<<<<<<< " + labels.Ours + ", in the frontmatter above" + eol)
		out.WriteString("=======" + eol)
		out.Write(theirsLines)
		out.WriteString(">>>>>>> " + labels.Theirs + eol)
	}
	return MemoryResult{
		Result:               Result{Content: out.Bytes(), Conflicts: body.Conflicts + len(conflicts)},
		FrontmatterConflicts: conflicts,
	}, nil
}

// plain tells whether a frontmatter's entries can be merged by key: no key
// twice in one mapping, and no line of a conflict's markers. Merged by key,
// a key said twice was kept once, its other lines lost, and no conflict
// said; and the markers of a conflict, each line taken with the key before
// it, were cut apart, a closing marker kept where its opening one was not.
// Found by the independent review of the merge of versions with no history
// in common, which leaves the fences out of the markers and so the markers
// inside the frontmatter. A file whose frontmatter is not plain is merged by
// lines, which keeps every line.
func plain(es []entry) bool {
	seen := map[string]bool{}
	for _, e := range es {
		if seen[e.key] {
			return false
		}
		seen[e.key] = true
		for _, l := range splitLines(e.raw) {
			if markerLine(l) {
				return false
			}
		}
		if !plain(e.children) {
			return false
		}
	}
	return true
}

// markerLine tells whether l is a line of a conflict's markers, as git and
// this package write them: seven of one character, then a space or the end
// of the line.
func markerLine(l []byte) bool {
	for _, m := range [][]byte{[]byte("<<<<<<<"), []byte("|||||||"), []byte("======="), []byte(">>>>>>>")} {
		if rest, ok := bytes.CutPrefix(l, m); ok {
			return len(rest) == 0 || rest[0] == ' ' || rest[0] == '\r' || rest[0] == '\n'
		}
	}
	return false
}

// frontmatter is a file's frontmatter: its opening and closing fence lines
// and its entries in order.
type frontmatter struct {
	open, close []byte
	entries     []entry
}

type rest struct{ body []byte }

// entry is one key of a mapping with the exact lines that hold it. A key
// whose value is a nested mapping also has that mapping's entries; its first
// line is then the key alone.
type entry struct {
	key      string
	raw      []byte // every line of the entry, its own and its children's
	head     []byte // the key's own line, for a mapping
	children []entry
}

var (
	fence = regexp.MustCompile(`^---[ \t]*\r?\n$`)
	// The opening fence may follow a UTF-8 byte order mark, which one real
	// memory file had; the mark stays with the line.
	openFence = regexp.MustCompile(`^(?:\x{FEFF})?---[ \t]*\r?\n$`)
	keyLine   = regexp.MustCompile(`^([^\s#:][^:]*):[ \t]*(\S.*)?\r?\n?$`)
	indented  = regexp.MustCompile(`^[ \t]+\S`)
)

// splitFrontmatter cuts a file into frontmatter and body. A file has
// frontmatter when its first line is a fence and a later line is one too.
func splitFrontmatter(text []byte) (frontmatter, rest, bool) {
	lines := splitLines(text)
	if len(lines) < 2 || !openFence.Match(lines[0]) {
		return frontmatter{}, rest{}, false
	}
	for i := 1; i < len(lines); i++ {
		if fence.Match(lines[i]) {
			body := bytes.Join(lines[i+1:], nil)
			return frontmatter{open: lines[0], close: lines[i], entries: parseEntries(lines[1:i], 0)}, rest{body: body}, true
		}
	}
	return frontmatter{}, rest{}, false
}

// parseEntries reads the entries of a mapping whose keys start at column
// indent. Lines before the first key, such as comments, form an entry of
// their own with an empty key.
func parseEntries(lines [][]byte, indent int) []entry {
	// A key of this mapping starts at exactly the mapping's indentation.
	startsKey := func(l []byte) bool {
		if len(l) <= indent || len(bytes.Trim(l[:indent], " \t")) != 0 {
			return false
		}
		if c := l[indent]; c == ' ' || c == '\t' {
			return false
		}
		return keyLine.Match(l[indent:])
	}
	var out []entry
	for _, l := range lines {
		starts := startsKey(l)
		if starts || len(out) == 0 {
			key := ""
			if starts {
				key = string(keyLine.FindSubmatch(l[indent:])[1])
			}
			out = append(out, entry{key: key})
		}
		e := &out[len(out)-1]
		e.raw = append(e.raw, l...)
	}
	for i := range out {
		e := &out[i]
		if e.key == "" {
			continue
		}
		lines := splitLines(e.raw)
		m := keyLine.FindSubmatch(lines[0][indent:])
		if len(m[2]) > 0 || len(lines) < 2 || !indented.Match(lines[1]) {
			continue // a scalar, or a block whose lines are its value
		}
		childIndent := len(lines[1]) - len(bytes.TrimLeft(lines[1], " \t"))
		e.head = lines[0]
		e.children = parseEntries(lines[1:], childIndent)
	}
	return out
}

// mergeEntries merges three versions of one mapping by key. It returns the
// merged entries, in ours' order with keys only theirs added placed after the
// key they follow there, the paths of keys that conflict, and what theirs had
// for them: its lines, under the head of the mapping they are in, or a
// comment where theirs removed the key. Where a Latest field is settled,
// winners records which side won it: 1 for ours, 2 for theirs.
func mergeEntries(base, ours, theirs []entry, prefix string, rules FrontmatterRules, winners map[string]int) ([]entry, []string, []byte) {
	index := func(es []entry) map[string]*entry {
		m := map[string]*entry{}
		for i := range es {
			m[es[i].key] = &es[i]
		}
		return m
	}
	inBase, inOurs, inTheirs := index(base), index(ours), index(theirs)
	var conflicts []string
	var theirsLines []byte
	resolved := map[string]*entry{}
	dropped := map[string]bool{}
	path := func(k string) string {
		if prefix == "" {
			return k
		}
		return prefix + "." + k
	}

	// Latest fields first, so that the fields following them see who won.
	order := append([]string(nil), keysOf(ours)...)
	for _, k := range keysOf(theirs) {
		if inOurs[k] == nil {
			order = append(order, k)
		}
	}
	for _, k := range keysOf(base) {
		if inOurs[k] == nil && inTheirs[k] == nil {
			order = append(order, k)
		}
	}
	isLatest := func(k string) bool { return contains(rules.Latest, path(k)) }
	sorted := append(filter(order, isLatest), filter(order, func(k string) bool { return !isLatest(k) })...)

	for _, k := range sorted {
		b, o, t := inBase[k], inOurs[k], inTheirs[k]
		switch {
		case eq(o, b):
			if t == nil {
				dropped[k] = true
			} else {
				resolved[k] = t
			}
		case eq(t, b), eq(o, t):
			if o == nil {
				dropped[k] = true
			} else {
				resolved[k] = o
			}
		case o != nil && t != nil && len(o.children) > 0 && len(t.children) > 0 && (b == nil || len(b.children) > 0):
			var bc []entry
			if b != nil {
				bc = b.children
			}
			children, c, lines := mergeEntries(bc, o.children, t.children, path(k), rules, winners)
			conflicts = append(conflicts, c...)
			if len(lines) > 0 {
				theirsLines = append(append(theirsLines, t.head...), lines...)
			}
			merged := entry{key: k, head: o.head, children: children}
			merged.raw = append(merged.raw, o.head...)
			for _, ch := range children {
				merged.raw = append(merged.raw, ch.raw...)
			}
			resolved[k] = &merged
		case o != nil && t != nil && isLatest(k):
			if later(value(t), value(o)) {
				resolved[k], winners[path(k)] = t, 2
			} else {
				resolved[k], winners[path(k)] = o, 1
			}
		case o != nil && t != nil && rules.Follows[path(k)] != "" && winners[rules.Follows[path(k)]] != 0:
			if winners[rules.Follows[path(k)]] == 2 {
				resolved[k] = t
			} else {
				resolved[k] = o
			}
		default:
			conflicts = append(conflicts, path(k))
			if t == nil {
				// Ours has the key here, so its line says which ending the file uses.
				eol := "\n"
				if bytes.HasSuffix(o.raw, []byte("\r\n")) {
					eol = "\r\n"
				}
				theirsLines = append(theirsLines, "# theirs removes "+path(k)+eol...)
			} else {
				theirsLines = append(theirsLines, t.raw...)
			}
			if o == nil {
				dropped[k] = true // ours deleted it: ours stays as it is
			} else {
				resolved[k] = o
			}
		}
	}

	var out []entry
	for _, k := range order {
		if dropped[k] || resolved[k] == nil {
			continue
		}
		out = append(out, *resolved[k])
	}
	return out, conflicts, theirsLines
}

func keysOf(es []entry) []string {
	out := make([]string, len(es))
	for i, e := range es {
		out[i] = e.key
	}
	return out
}

func filter(keys []string, keep func(string) bool) []string {
	var out []string
	for _, k := range keys {
		if keep(k) {
			out = append(out, k)
		}
	}
	return out
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func eq(a, b *entry) bool {
	if a == nil || b == nil {
		return a == b
	}
	return bytes.Equal(a.raw, b.raw)
}

// value is the scalar on an entry's own line.
func value(e *entry) string {
	lines := splitLines(e.raw)
	m := keyLine.FindSubmatch(bytes.TrimLeft(lines[0], " \t"))
	if m == nil {
		return ""
	}
	return string(bytes.Trim(m[2], ` "'`))
}

// later reports whether timestamp a is after b. Values that are not RFC 3339
// timestamps compare as text, which orders ISO 8601 times of one format.
func later(a, b string) bool {
	ta, ea := time.Parse(time.RFC3339Nano, a)
	tb, eb := time.Parse(time.RFC3339Nano, b)
	if ea == nil && eb == nil {
		return ta.After(tb)
	}
	return a > b
}
