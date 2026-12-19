// Package hometoken writes a machine's home as a folder that stands for it, and
// back, so that what names the home means the same on every machine.
package hometoken

import (
	"strings"

	"github.com/Danielrp551/ruki-station/internal/pathspell"
)

// Sentinel is the folder that stands for a machine's home in a declaration
// (design, milestone 4, R6): every reference to the home, in every spelling
// a tool writes it (C:\Users\me, C:/Users/me, /c/Users/me as permission rules
// write it, doubled backslashes inside a string, a project key), is written
// as this folder in the same spelling, and rendering writes the machine's own
// home back the same way. A home with no backslash (Linux, macOS) stands as
// PosixSentinel.
const (
	Sentinel      = `Z:\` + Name
	PosixSentinel = "/" + Name
)

// Name is the name in both sentinels. A value that already holds
// it, in any case, is warned of: rendering would read it as the home.
const Name = "RUKI-HOME"

// Tokenize writes every reference to home in text as the sentinel.
func Tokenize(text, home string) (string, pathspell.Counts) {
	if !strings.Contains(home, `\`) {
		return posixRewrite(text, home, PosixSentinel)
	}
	out, counts := pathspell.Rewrite(text, home, Sentinel)
	out, deeper := pathspell.Rewrite(out, deepen(home), deepen(Sentinel))
	counts[pathspell.JSONInsideJSON] += deeper.Total()
	return out, counts
}

// deepen writes a Windows path as JSON inside JSON writes it, four
// backslashes for one. pathspell's spellings of that are the deeper
// nestings, eight and sixteen backslashes, which a permission rule holding a
// command's JSON inside a JSON string has (found on the laptop); they count
// as json-inside-json.
func deepen(path string) string { return strings.ReplaceAll(path, `\`, `\\\\`) }

// Render writes home back where text has the sentinel: Tokenize's inverse,
// in each reference's spelling.
func Render(text, home string) string {
	if !strings.Contains(home, `\`) {
		out, _ := posixRewrite(text, PosixSentinel, home)
		return out
	}
	out, _ := pathspell.Rewrite(text, Sentinel, home)
	out, _ = pathspell.Rewrite(out, deepen(Sentinel), deepen(home))
	return out
}

// posixRewrite replaces the folder from by the folder to, for a home with no
// drive and no backslash: as a path (forward slashes) and as a Claude Code
// project key (-home-me).
func posixRewrite(text, from, to string) (string, pathspell.Counts) {
	var counts pathspell.Counts
	text, counts[pathspell.ForwardSlash] = posixReplace(text, from, to, false)
	text, counts[pathspell.ClaudeKey] = posixReplace(text, pathspell.ProjectKey(from), pathspell.ProjectKey(to), true)
	return text, counts
}

// posixReplace replaces from by to where it begins and ends a folder's name.
// A match right after a drive (Z:/RUKI-HOME, the Windows sentinel's
// forward-slash spelling) is not a POSIX path.
func posixReplace(text, from, to string, key bool) (string, int) {
	n := 0
	var b strings.Builder
	for i := 0; ; {
		j := strings.Index(text[i:], from)
		if j < 0 {
			b.WriteString(text[i:])
			break
		}
		start, end := i+j, i+j+len(from)
		before := start == 0 || !nameByte(text[start-1]) && !afterDrive(text, start)
		after := end == len(text) || !nameByte(text[end]) || key && text[end] == '-'
		b.WriteString(text[i:start])
		if before && after {
			b.WriteString(to)
			n++
		} else {
			b.WriteString(from)
		}
		i = end
	}
	return b.String(), n
}

// afterDrive tells whether text has a drive (a letter and a colon, after no
// name) right before i.
func afterDrive(text string, i int) bool {
	if i < 2 || text[i-1] != ':' {
		return false
	}
	c := text[i-2]
	letter := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
	return letter && (i == 2 || !nameByte(text[i-3]))
}

// nameByte tells whether c can be part of a folder's name; the bytes of a
// multibyte UTF-8 character can.
func nameByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-' || c == '.' || c >= 0x80
}

// Holds tells whether text holds the sentinels' name, which a rendering would
// read as the home.
func Holds(text string) bool { return strings.Contains(strings.ToUpper(text), Name) }
