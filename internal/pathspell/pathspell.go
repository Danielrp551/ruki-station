// Package pathspell rewrites references to one Windows folder into another,
// in every way the AI coding tools on a Windows machine spell a path.
//
// The same folder appears as C:\Users\me\x in a transcript's text, as
// C:\\Users\\me\\x inside JSON, as C:/Users/me/x in ~/.claude.json, as
// /c/Users/me/x in a Git Bash command, as /mnt/c/Users/me/x from WSL, and as
// C--Users-me-x in a Claude Code project key. Moving a folder means rewriting
// all of them, and rewriting nothing else.
//
// Two rules keep it from damaging data. A match is case insensitive, because
// Windows paths are, and the same folder shows up as c:\users\... and
// C:\Users\... in the same machine's files. And a match must begin and end at
// a path boundary: C:\...\REPOS is not the start of C:\...\REPOSITORIES, and
// /c/Users inside /home/me/c/Users is not a drive path.
package pathspell

import (
	"bytes"
	"io"
	"os"
	"strings"
	"unicode"
)

// Spelling is one way a path is written.
type Spelling int

// The spellings, in the order they are rewritten. The order matters: WSL
// before MSYS, because /c/Users/... is a suffix of /mnt/c/Users/..., and the
// longer form has to claim its matches first.
const (
	Windows Spelling = iota
	JSONEscaped
	JSONInsideJSON
	ForwardSlash
	WSL
	MSYS
	ClaudeKey
	numSpellings
)

func (s Spelling) String() string {
	return [...]string{"windows", "json-escaped", "json-inside-json", "forward-slash", "wsl", "msys", "project-key"}[s]
}

// Counts is how many references were rewritten, per spelling.
type Counts [numSpellings]int

// Total is the number of references rewritten in every spelling.
func (c Counts) Total() int {
	n := 0
	for _, v := range c {
		n += v
	}
	return n
}

// Rewrite replaces every reference to the folder from with the folder to, in
// every spelling, and reports how many it replaced. Both arguments are
// absolute Windows paths such as C:\Users\me\x, without a trailing separator.
func Rewrite(text, from, to string) (string, Counts) {
	var counts Counts
	for s := Spelling(0); s < numSpellings; s++ {
		old, ok := spell(from, s)
		if !ok {
			continue
		}
		repl, ok := spell(to, s)
		if !ok {
			continue
		}
		var n int
		text, n = replace(text, old, repl, s)
		counts[s] = n
	}
	return text, counts
}

// Count reports how many references to the folder from Rewrite would replace,
// without building the rewritten text. Planning reads gigabytes of
// transcripts and needs only the numbers, so the text is lowered once and
// searched for every spelling, instead of being copied once per spelling.
func Count(text, from string) Counts {
	var counts Counts
	lower := asciiLower(text)
	for s := Spelling(0); s < numSpellings; s++ {
		old, ok := spell(from, s)
		if !ok || old == "" {
			continue
		}
		needle := asciiLower(old)
		for from := 0; ; {
			i := strings.Index(lower[from:], needle)
			if i < 0 {
				break
			}
			start := from + i
			end := start + len(needle)
			if startsAtBoundary(text, start, s) && endsAtBoundary(text, end, s) && !claimedByEarlier(text, start, from, s) {
				counts[s]++
				from = end
			} else {
				from = start + 1
			}
		}
	}
	return counts
}

// claimedByEarlier reports whether a match at start belongs to a spelling
// that Rewrite processes first and would already have replaced. Only MSYS is
// affected: /c/Users/... is the tail of /mnt/c/Users/..., which WSL claims.
// The boundary rule already rejects an MSYS match with a name before it, and
// the t of mnt is one, so nothing further is needed; the function exists to
// keep Count and Rewrite in step
// if another overlapping spelling is ever added.
func claimedByEarlier(_ string, _, _ int, _ Spelling) bool { return false }

// ProjectKey is the name Claude Code gives the folder that holds a project's
// sessions and memory: the path with every character that is not an ASCII
// letter or digit replaced by '-'. Verified against Claude Code 2.1.332 on two
// machines. Paths whose key exceeds 200 characters are truncated and given a
// hash by Claude Code, in a form its documentation does not specify, so
// callers must check LongKey before relying on this value.
func ProjectKey(path string) string {
	var b strings.Builder
	b.Grow(len(path))
	for _, r := range path {
		if r < unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r)) {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	return b.String()
}

// LongKey reports whether Claude Code would truncate and hash the project key
// of path, in which case ProjectKey does not predict the folder name.
func LongKey(path string) bool { return len(ProjectKey(path)) > 200 }

func spell(path string, s Spelling) (string, bool) {
	drive, rest, ok := splitDrive(path)
	switch s {
	case Windows:
		return path, true
	case JSONEscaped:
		return strings.ReplaceAll(path, `\`, `\\`), true
	case JSONInsideJSON:
		return strings.ReplaceAll(path, `\`, `\\\\`), true
	case ForwardSlash:
		return strings.ReplaceAll(path, `\`, `/`), true
	case WSL:
		if !ok {
			return "", false
		}
		return "/mnt/" + strings.ToLower(drive) + strings.ReplaceAll(rest, `\`, `/`), true
	case MSYS:
		if !ok {
			return "", false
		}
		return "/" + strings.ToLower(drive) + strings.ReplaceAll(rest, `\`, `/`), true
	case ClaudeKey:
		return ProjectKey(path), true
	}
	return "", false
}

// splitDrive splits C:\x into "C" and \x.
func splitDrive(path string) (drive, rest string, ok bool) {
	if len(path) >= 3 && path[1] == ':' && (path[2] == '\\' || path[2] == '/') && isASCIILetter(path[0]) {
		return path[:1], path[2:], true
	}
	return "", "", false
}

// replace substitutes every boundary-delimited, case-insensitive occurrence of
// old in text with repl.
func replace(text, old, repl string, s Spelling) (string, int) {
	if old == "" {
		return text, 0
	}
	lower := asciiLower(text)
	needle := asciiLower(old)

	var b strings.Builder
	n, last, from := 0, 0, 0
	for {
		i := strings.Index(lower[from:], needle)
		if i < 0 {
			break
		}
		start := from + i
		end := start + len(needle)
		if startsAtBoundary(text, start, s) && endsAtBoundary(text, end, s) {
			b.WriteString(text[last:start])
			b.WriteString(repl)
			last = end
			n++
			from = end
		} else {
			from = start + 1
		}
	}
	if n == 0 {
		return text, 0
	}
	b.WriteString(text[last:])
	return b.String(), n
}

// startsAtBoundary reports whether a match at i is the start of a path rather
// than the middle of a longer one.
func startsAtBoundary(text string, i int, s Spelling) bool {
	if i == 0 {
		return true
	}
	if afterEscape(text, i) {
		return true
	}
	if s == MSYS || s == WSL {
		// A drive path written /c/... is the tail of a longer path when a name
		// comes right before it, as in /home/me/c/... or /mnt/c/... (which WSL
		// already claimed). Slashes in front of it do not make it longer:
		// Claude Code writes Read(//c/Users/...) and a URL file:///c/Users/...,
		// unless a name comes before the slashes, as in /home/me//c/....
		j := i
		for j > 0 && text[j-1] == '/' {
			j--
		}
		return j == 0 || !isNameByte(text[j-1]) || afterEscape(text, j)
	}
	return !isNameByte(text[i-1])
}

// afterEscape reports whether the text before i ends in a JSON escape whose
// last byte is a letter: \n, \r, \t, \b or \f, behind one backslash or, in
// JSON inside JSON, several. Command output stored in a transcript puts a path
// at the start of a line right after an escaped newline, and the n there is
// not part of a folder name. Every spelling searched for starts with a drive
// letter, a '/' or a key's drive letter, none of which can continue a name
// that ends in such a letter, so a real name is never mistaken for one.
func afterEscape(text string, i int) bool {
	if i < 2 || text[i-2] != '\\' {
		return false
	}
	switch text[i-1] {
	case 'n', 'r', 't', 'b', 'f':
		return true
	}
	return false
}

// endsAtBoundary reports whether the character after a match at end ends the
// folder name, rather than continuing it into a different folder.
func endsAtBoundary(text string, end int, s Spelling) bool {
	if end == len(text) {
		return true
	}
	next := text[end]
	if next == '.' {
		// A sentence or an ellipsis can end right after a path, as in
		// "your current working directory is C:\...\REPOS." Windows drops
		// trailing dots from a name, so no folder ends in one: a run of dots
		// followed by something that cannot continue a name ends the path
		// here. REPOS.bak is still a different folder.
		j := end
		for j < len(text) && text[j] == '.' {
			j++
		}
		return j == len(text) || !isNameByte(text[j])
	}
	if s == ClaudeKey {
		// In a key every separator became '-', so a '-' after the match is the
		// start of a subfolder. Anything else that could be part of a name is
		// a longer folder.
		return next == '-' || !isNameByte(next)
	}
	return !isNameByte(next)
}

// isNameByte reports whether b can be part of a folder name. Bytes of a
// multibyte UTF-8 character count as part of a name.
func isNameByte(b byte) bool {
	return isASCIILetter(b) || (b >= '0' && b <= '9') || b == '_' || b == '-' || b == '.' || b >= 0x80
}

func isASCIILetter(b byte) bool { return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') }

// asciiLower lowers ASCII letters only, byte for byte, so the result has
// exactly the length of its input.
//
// strings.ToLower is not safe here. It replaces an invalid UTF-8 byte with
// U+FFFD, three bytes long, and some letters lower to a different length (İ
// becomes i plus a combining dot). The positions found in the lowered copy are
// used to cut the original, so any change of length cuts it in the wrong
// place. The fuzzer found it with a single 0xA0 byte in front of a path.
// Folding ASCII only is what Windows needs for the drive letters and user
// names these paths differ in; other characters are compared exactly.
func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + ('a' - 'A')
		}
	}
	return string(b)
}

// CountStream counts occurrences of every spelling of from in the file at
// path, reading it in chunks so that a database of gigabytes needs a few
// tens of megabytes of memory. It returns the count and the file size.
//
// The count ignores path boundaries and can count one reference twice when
// two spellings overlap (/c/x inside /mnt/c/x), so it is an estimate, for
// files that are reported and never rewritten.
func CountStream(path, from string) (int, int64) {
	f, err := os.Open(path)
	if err != nil {
		return 0, 0
	}
	defer func() { _ = f.Close() }() // read only

	var needles [][]byte
	longest := 0
	for s := Spelling(0); s < numSpellings; s++ {
		if old, ok := spell(from, s); ok && old != "" {
			needles = append(needles, []byte(asciiLower(old)))
			longest = max(longest, len(old))
		}
	}
	const chunk = 32 << 20
	buf := make([]byte, longest-1+chunk)
	carry, total := 0, 0
	var size int64
	for {
		n, err := io.ReadFull(f, buf[carry:])
		size += int64(n)
		window := buf[:carry+n]
		lowerInPlace(window[carry:])
		// A match that lies entirely inside the carried tail was counted in
		// the previous window. The tail is as long as the longest needle less
		// one, so shorter needles can fit in it: each needle is counted only
		// from where a match of its length would end past the tail.
		for _, nd := range needles {
			total += bytes.Count(window[max(0, carry-len(nd)+1):], nd)
		}
		if err != nil {
			return total, size
		}
		carry = copy(buf, window[len(window)-(longest-1):])
	}
}

func lowerInPlace(b []byte) {
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + ('a' - 'A')
		}
	}
}
