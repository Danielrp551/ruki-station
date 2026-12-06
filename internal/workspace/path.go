// Package workspace knows the files of the workspace class: the work kept
// outside git below a workspace root (C:\src on every machine). This file
// says which paths every machine can hold, and when two paths are one file.
package workspace

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// ErrPath reports a path some machine cannot hold below a workspace root.
var ErrPath = errors.New("workspace: not a path every machine can hold")

// conflictRoom is what a conflict copy adds to a name: ".conflict-" and 8
// characters of a version id.
const conflictRoom = 18

// MaxPath is the longest path below a root, in UTF-16 code units as Windows
// counts them. With C:\src\ before it (7) and a conflict copy's suffix in
// its name, a path stays under the 260 that programs other than this one
// still assume on Windows. Measured on the laptop's C:\src (2026-12-02): the
// longest path of work was 210, the 99th percentile 177; only a cache
// folder, excluded, went past 240.
const MaxPath = 230

// maxComponent is the longest name, in bytes, leaving room for a conflict
// copy's suffix: APFS and ext4 store 255 bytes, NTFS 255 UTF-16 code units,
// and a UTF-8 name never has fewer bytes than UTF-16 code units.
const maxComponent = 255 - conflictRoom

// reservedDevice are the names Windows takes for devices, also with an
// extension, in any case, and with spaces before the extension. Windows 11
// takes only NUL so; Windows 10 all of them.
var reservedDevice = regexp.MustCompile(`(?i)^(con|prn|aux|nul|com[0-9¹²³]|lpt[0-9¹²³]|conin\$|conout\$)$`)

// lookalike are characters a program reading names through a legacy code
// page (cp1252, cp437) is given as path syntax: / \ : . " * ? < > |. None
// was found below C:\src (2026-12-02).
const lookalike = "\uff0f\u2215\u2044\uff3c\uff1a\u2236\uff0e\uff02\uff0a\uff1f\uff1c\uff1e\uff5c"

// invisible tells whether r shows nothing, or turns the text around it:
// HFS+ ignores some of them when it compares names (so ".gi\u200ct" is .git
// there), and the direction marks make a name read as another. None was
// found below C:\src (2026-12-02).
func invisible(r rune) bool {
	switch {
	case r >= 0x200b && r <= 0x200f, r >= 0x202a && r <= 0x202e, r >= 0x2060 && r <= 0x206f:
		return true
	case r == 0xfeff, r == 0x061c, r == 0x00ad:
		return true
	}
	return false
}

// CheckPath returns nil when path, relative to a workspace root and written
// with "/", names a file or folder every machine can hold there, and an
// error wrapping ErrPath saying why not otherwise. Paths arrive in other
// machines' records, so every name in it is checked: none may be empty, "."
// or "..", hold a separator, a colon (on NTFS it names a hidden stream of
// another file), a character Windows forbids or a control character, end
// with a dot or a space (Windows drops them), be a device name, look like a
// short 8.3 name (on a disk that keeps them, PROGRA~1 opens Program Files),
// be ..namedfork (on macOS it opens a file's fork), hold a character legacy
// code pages turn into path syntax or one that shows nothing, or not be
// UTF-8; and the whole path is at most MaxPath long. A conflict copy's
// name (CopyName), and the path it is in, may hold conflictRoom more, the
// room kept for it: found by the independent review of step 10's design,
// the copy of a file at the limits was refused, and its content was on no
// machine's disk.
func CheckPath(path string) error {
	if path == "" {
		return fmt.Errorf("%w: the path is empty", ErrPath)
	}
	if !utf8.ValidString(path) {
		return fmt.Errorf("%w: %q is not UTF-8", ErrPath, path)
	}
	n := 0
	for _, r := range path {
		n += utf16.RuneLen(r)
	}
	names := strings.Split(path, "/")
	if most := MaxPath + copyRoom(names[len(names)-1]); n > most {
		return fmt.Errorf("%w: %q is %d characters long, and at most %d are held", ErrPath, path, n, most)
	}
	for _, name := range names {
		if problem := nameProblem(name); problem != "" {
			return fmt.Errorf("%w: in %q, %q %s", ErrPath, path, name, problem)
		}
	}
	return nil
}

func nameProblem(name string) string {
	stem, _, _ := strings.Cut(name, ".")
	switch {
	case name == "":
		return "is empty: the path starts or ends with /, or holds //"
	case name == "." || name == "..":
		return "names a folder by its place, not its name"
	case len(name) > maxComponent+copyRoom(name):
		return fmt.Sprintf("is longer than %d bytes", maxComponent+copyRoom(name))
	case strings.ContainsAny(name, `\:*?"<>|`):
		return `holds a character some system forbids in a name (\ : * ? " < > |)`
	case strings.IndexFunc(name, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0:
		return "holds a control character"
	case strings.HasSuffix(name, ".") || strings.HasSuffix(name, " "):
		return "ends with a dot or a space, which Windows drops"
	case reservedDevice.MatchString(strings.TrimRight(stem, " ")):
		return "is a device name Windows reserves"
	case shortName(name):
		return "looks like a short 8.3 name, which can open another file of a long name"
	case strings.EqualFold(name, "..namedfork"):
		return "opens a file's fork on macOS"
	case strings.ContainsAny(name, lookalike):
		return "holds a character a legacy code page turns into / \\ : . \" * ? < > or |"
	case strings.IndexFunc(name, invisible) >= 0:
		return "holds a character that shows nothing, or turns the text around it"
	}
	return ""
}

// shortName tells whether name has the shape of an 8.3 alias NTFS may give
// a long name: at most one dot, a stem of at most 8 characters holding "~"
// followed by a digit anywhere (a long name with a "~" of its own keeps it:
// "a~b long name.txt" is A~BLON~1.TXT), and an extension of at most 3. None
// was found below C:\src (2026-12-02).
func shortName(name string) bool {
	stem, ext, _ := strings.Cut(name, ".")
	if strings.Contains(ext, ".") || utf8.RuneCountInString(stem) > 8 || utf8.RuneCountInString(ext) > 3 {
		return false
	}
	for i := 0; i+1 < len(stem); i++ {
		if stem[i] == '~' && stem[i+1] >= '0' && stem[i+1] <= '9' {
			return true
		}
	}
	return false
}

// Fold returns what path is to a machine that ignores case or Unicode
// normalization: paths with the same fold are taken for one file on every
// machine. It takes for one at least every pair NTFS does (checked over all
// characters of the basic plane on a Windows 11 C:), and every pair APFS
// takes for one by normalization (café written precomposed or as e and an
// accent); it takes for one some more (ı and I, ſ and S, letters outside
// the basic plane), which only holds more back. The upper case of a string
// in NFD is itself in NFD (checked over every rune, and every base letter
// with two combining marks, 2026-12-02), so a fold is stable. It depends on
// the Unicode tables of this build: compute it when comparing, never keep it.
func Fold(path string) string {
	return strings.Map(unicode.ToUpper, norm.NFD.String(path))
}
