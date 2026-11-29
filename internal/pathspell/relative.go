package pathspell

import "strings"

// People write paths under their home folder without the home folder:
// "the vault is in Documents/Projects/companies/Lumen/secrets/", "~/OneDrive/CV",
// "%USERPROFILE%\OneDrive\ACME\BILLING\REPOS". A move out of the home folder
// leaves every such mention pointing at nothing, and none of them is spelled
// like the absolute path Rewrite looks for. Found in real migrations: 14
// memory files and 13 documents kept them.
//
// A mention is the folder's path below the home folder, with either
// separator, at a path boundary: either right after an explicit home anchor
// (~/, %USERPROFILE%\, $env:USERPROFILE\, $HOME/, ${HOME}/), or after nothing
// that could make it part of another path. The same tail inside
// C:\Users\someone-else\... is that other user's folder, and stays.
//
// A folder right below the home folder has a one-word tail, such as "work",
// and a bare word is not a path: it is a mention only after an anchor, as in
// ~/work.

// anchors are the ways of naming the home folder before a path, lowered.
var anchors = []string{"~", "%userprofile%", "$env:userprofile", "${home}", "$home"}

// HomeTail returns the path of path below home, and false when path is not
// inside home. Both are absolute Windows paths; case is ignored, as Windows
// does.
func HomeTail(home, path string) (string, bool) {
	h := strings.TrimRight(home, `\/`)
	if len(path) <= len(h)+1 || !strings.EqualFold(path[:len(h)], h) || path[len(h)] != '\\' && path[len(h)] != '/' {
		return "", false
	}
	return path[len(h)+1:], true
}

// CountRelative reports how many mentions of the folder whose path below the
// home folder is tail RewriteRelative would replace.
func CountRelative(text, tail string) int {
	_, n := rewriteRelative(text, tail, "", "", false)
	return n
}

// RewriteRelative replaces every mention of the folder whose path below the
// home folder is tail. When the folder's new place is inside the home folder
// too, newTail is its path below it and a mention keeps its anchor; otherwise
// newTail is empty and a mention becomes newAbs, the absolute path, anchor
// and all. Each mention keeps the separator it was written with.
func RewriteRelative(text, tail, newTail, newAbs string) (string, int) {
	return rewriteRelative(text, tail, newTail, newAbs, true)
}

func rewriteRelative(text, tail, newTail, newAbs string, build bool) (string, int) {
	tail = strings.Trim(tail, `\/`)
	if tail == "" {
		return text, 0
	}
	lower := asciiLower(text)
	type match struct {
		start, end int
		repl       string
	}
	// A tail of one name reads the same with either separator, so it is
	// searched for once, and only after an anchor.
	seps, single := []string{`\`, "/"}, !strings.ContainsAny(tail, `\/`)
	if single {
		seps = seps[:1]
	}
	var found []match
	for _, sep := range seps {
		needle := asciiLower(strings.NewReplacer(`\`, sep, "/", sep).Replace(tail))
		for from := 0; ; {
			i := strings.Index(lower[from:], needle)
			if i < 0 {
				break
			}
			start, end := from+i, from+i+len(needle)
			from = start + 1
			if !endsAtBoundary(text, end, Windows) {
				continue
			}
			// A one-name tail holds no separator of its own, so the mention is
			// written with whichever follows its anchor.
			style := sep
			anchorStart, anchored := anchorBefore(lower, start, sep)
			if !anchored && single {
				style = "/"
				anchorStart, anchored = anchorBefore(lower, start, style)
			}
			if !anchored && (single || !freeStart(text, start)) {
				continue
			}
			repl := ""
			if build {
				switch {
				case newTail != "" && anchored:
					repl = text[anchorStart:start] + spellWith(newTail, style)
				case newTail != "":
					repl = spellWith(newTail, style)
				default:
					repl = spellWith(newAbs, style)
				}
			}
			if anchored {
				start = anchorStart
			}
			found = append(found, match{start, end, repl})
			from = end
		}
	}
	if len(found) == 0 || !build {
		return text, len(found)
	}
	// Matches of the two separators cannot overlap, since a tail of several
	// names holds a separator and each needle holds only its own; a match
	// that overlaps an earlier one is still skipped, so that no input can
	// make the text be cut out of order.
	for i := 1; i < len(found); i++ {
		for j := i; j > 0 && found[j].start < found[j-1].start; j-- {
			found[j], found[j-1] = found[j-1], found[j]
		}
	}
	var b strings.Builder
	last := 0
	for _, m := range found {
		if m.start < last {
			continue
		}
		b.WriteString(text[last:m.start])
		b.WriteString(m.repl)
		last = m.end
	}
	b.WriteString(text[last:])
	return b.String(), len(found)
}

// anchorBefore reports whether lower, the lowered text, names the home folder
// right before i, followed by sep, and where that anchor starts.
func anchorBefore(lower string, i int, sep string) (int, bool) {
	if i < len(sep) || lower[i-len(sep):i] != sep {
		return 0, false
	}
	j := i - len(sep)
	for _, a := range anchors {
		if j >= len(a) && lower[j-len(a):j] == a && freeStart(lower, j-len(a)) {
			return j - len(a), true
		}
	}
	return 0, false
}

// freeStart reports whether a path can start at i: nothing before it could
// make it the tail of a longer path, a drive path or a URL.
func freeStart(text string, i int) bool {
	if i == 0 {
		return true
	}
	c := text[i-1]
	return !isNameByte(c) && !strings.ContainsRune(`\/:~%$`, rune(c))
}

// spellWith writes path with sep as its separator. An absolute POSIX path has
// only one spelling, so it is written as it is.
func spellWith(path, sep string) string {
	if strings.HasPrefix(path, "/") {
		return path
	}
	return strings.NewReplacer(`\`, sep, "/", sep).Replace(path)
}
