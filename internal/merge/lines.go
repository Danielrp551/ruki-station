// Package merge merges three versions of a text file: the base both sides
// last agreed on, and the two versions edited from it since.
//
// It exists because memory files change on two machines at once, and the
// only merge that matched git's own on every case tried was licensed in a way
// an Apache-2.0 tool cannot carry. It is conservative by design: it may report
// a conflict where git would merge, but it must never merge silently where git
// reports a conflict, and where both merge the result is byte for byte the
// same. A test checks that against `git merge-file` whenever git is present.
// The one difference on purpose is a NUL byte: git takes a file that holds
// one for binary and does not merge it, while here it is a byte like any
// other (see ErrBinary).
//
// Lines are compared and kept exactly, terminators included, so files with
// CRLF, LF or both keep every byte they had.
package merge

import "bytes"

// splitLines cuts text into lines, each with its own terminator ("\n" or
// "\r\n"); the last one may have none. Joining them gives back the text.
func splitLines(text []byte) [][]byte {
	var out [][]byte
	for len(text) > 0 {
		i := bytes.IndexByte(text, '\n')
		if i < 0 {
			out = append(out, text)
			break
		}
		out = append(out, text[:i+1])
		text = text[i+1:]
	}
	return out
}

// interned gives each distinct line one small number, so that the dynamic
// programming compares integers instead of byte slices.
type interned struct {
	ids map[string]int
}

func (in *interned) of(lines [][]byte) []int {
	out := make([]int, len(lines))
	for i, l := range lines {
		id, ok := in.ids[string(l)]
		if !ok {
			id = len(in.ids)
			in.ids[string(l)] = id
		}
		out[i] = id
	}
	return out
}
