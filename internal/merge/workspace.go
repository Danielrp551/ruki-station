package merge

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"
)

// What the workspace's merge by type asks of bytes (design, step 10,
// decisions 3 and 4, and the revision after its review, item 9): whether
// files are text to merge, and whether a merge of a structured format still
// means what its inputs meant.

// sniffLength is how much of a file is looked at for a NUL, as git does.
const sniffLength = 8000

// utf8BOM is UTF-8's byte order mark.
var utf8BOM = []byte("\xef\xbb\xbf")

// Mergeable tells whether versions are text to merge by lines: each valid
// UTF-8 with no NUL in its first sniffLength bytes, and all with a byte
// order mark or none; shared tells which. The inputs are never transcoded
// nor normalized.
func Mergeable(versions ...[]byte) (shared, ok bool) {
	for i, v := range versions {
		if !utf8.Valid(v) || bytes.IndexByte(v[:min(len(v), sniffLength)], 0) >= 0 {
			return false, false
		}
		has := bytes.HasPrefix(v, utf8BOM)
		if i == 0 {
			shared = has
		} else if has != shared {
			return false, false
		}
	}
	return shared, true
}

// StripBOM returns b without a leading byte order mark.
func StripBOM(b []byte) []byte { return bytes.TrimPrefix(b, utf8BOM) }

// WithBOM returns b with a byte order mark put first.
func WithBOM(b []byte) []byte { return append(append([]byte{}, utf8BOM...), b...) }

// ErrDuplicateName reports a JSON object naming one member twice: legal
// JSON with no meaning a program can rely on (the research's one silent
// failure of a line merge, in 1.6% of trials).
var ErrDuplicateName = errors.New("merge: an object names a member twice")

// JSONStrict returns nil when data is one JSON value, nothing after it, no
// object in it naming a member twice.
func JSONStrict(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	// names holds, for each object open, the names it has; a nil entry is
	// an array.
	var names []map[string]bool
	expectName := func() bool { return len(names) > 0 && names[len(names)-1] != nil }
	key := true // in an object, whether the next token is a name
	values := 0
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			// Token ends a stream in the middle of an object or an array
			// with io.EOF all the same.
			if len(names) > 0 {
				return errors.New("merge: an object or an array is not closed")
			}
			break
		}
		if err != nil {
			return fmt.Errorf("merge: %w", err)
		}
		if len(names) == 0 {
			values++
			if values > 1 {
				return errors.New("merge: more than one JSON value")
			}
		}
		switch t := tok.(type) {
		case json.Delim:
			switch t {
			case '{':
				names = append(names, map[string]bool{})
				key = true
				continue
			case '[':
				names = append(names, nil)
			case '}', ']':
				names = names[:len(names)-1]
			}
		case string:
			if expectName() && key {
				if names[len(names)-1][t] {
					return fmt.Errorf("%w: %q", ErrDuplicateName, t)
				}
				names[len(names)-1][t] = true
				key = false
				continue
			}
		}
		// A value read: in an object, a name comes next.
		if expectName() {
			key = true
		}
	}
	if values == 0 {
		return errors.New("merge: no JSON value")
	}
	return nil
}

// Delimiter returns the field separator of a CSV or TSV file: a tab for
// tsv, else a semicolon when the first line holds more of them than commas,
// else a comma.
func Delimiter(ext string, first []byte) rune {
	if strings.EqualFold(ext, "tsv") {
		return '\t'
	}
	line, _, _ := bytes.Cut(first, []byte("\n"))
	if bytes.Count(line, []byte(";")) > bytes.Count(line, []byte(",")) {
		return ';'
	}
	return ','
}

// CSVShape parses data as delimited records, quotes taken as loosely as
// files in the wild use them, and returns how many fields its records hold.
func CSVShape(data []byte, comma rune) (map[int]bool, error) {
	r := csv.NewReader(bytes.NewReader(data))
	r.Comma = comma
	r.LazyQuotes = true
	r.FieldsPerRecord = -1
	counts := map[int]bool{}
	for {
		rec, err := r.Read()
		if errors.Is(err, io.EOF) {
			return counts, nil
		}
		if err != nil {
			return nil, fmt.Errorf("merge: %w", err)
		}
		counts[len(rec)] = true
	}
}

// HasMarkers tells whether data holds a conflict's markers, as a merge
// writes them: lines starting <<<<<<<, ======= and >>>>>>>.
func HasMarkers(data []byte) bool {
	var open, middle bool
	for _, line := range splitLines(data) {
		switch {
		case bytes.HasPrefix(line, []byte("<<<<<<< ")):
			open = true
		case open && bytes.HasPrefix(line, []byte("=======")):
			middle = true
		case middle && bytes.HasPrefix(line, []byte(">>>>>>> ")):
			return true
		}
	}
	return false
}

// Union returns the lines of a, then those of b that a lacks, each line
// whole: the merge of an ignore file, whose rules only hold more. An
// exception (a line starting with !) that a side took out of base stays
// out: kept, the union holds less than that side does. Found by the
// independent review of step 10a: a side that dropped !debug.log to hold
// every log had it put back.
func Union(base, a, b []byte) []byte {
	key := func(l []byte) string { return string(bytes.TrimRight(l, "\r\n")) }
	inA, inB := map[string]bool{}, map[string]bool{}
	for _, l := range splitLines(a) {
		inA[key(l)] = true
	}
	for _, l := range splitLines(b) {
		inB[key(l)] = true
	}
	out := []byte{}
	have := map[string]bool{}
	for _, l := range splitLines(base) {
		if k := key(l); strings.HasPrefix(strings.TrimSpace(k), "!") && (!inA[k] || !inB[k]) {
			have[k] = true // taken out by a side: never added back
		}
	}
	for _, side := range [][]byte{a, b} {
		for _, l := range splitLines(side) {
			k := key(l)
			if have[k] {
				continue
			}
			have[k] = true
			if len(out) > 0 && out[len(out)-1] != '\n' {
				out = append(out, eolOf(a, b)...)
			}
			out = append(out, l...)
		}
	}
	return out
}

// Fits tells whether base, ours and theirs are short enough in lines for
// Merge to find its anchors: past maxCells lines of the base by lines of a
// side, it finds none, and the whole file is one conflict. Asked before a
// merge, it spares the work and the memory a merge that can only fail takes
// (found by the independent review of step 10a: three files of 8 MiB of
// short lines took 1.1 GB).
func Fits(base, ours, theirs []byte) bool {
	n := bytes.Count(base, []byte("\n")) + 1
	m := max(bytes.Count(ours, []byte("\n")), bytes.Count(theirs, []byte("\n"))) + 1
	return n <= maxCells/m
}

// eolOf returns the line end a file of versions uses: CRLF when the first
// of them holding a line end ends it so, else LF.
func eolOf(versions ...[]byte) []byte {
	for _, v := range versions {
		if i := bytes.IndexByte(v, '\n'); i >= 0 {
			if i > 0 && v[i-1] == '\r' {
				return []byte("\r\n")
			}
			return []byte("\n")
		}
	}
	return []byte("\n")
}
