package migrate

import (
	"path/filepath"
	"strings"

	"github.com/Danielrp551/ruki-station/internal/pathspell"
)

// A folder below the home folder is often written without it: "the vault is
// in Documents/Projects/companies/Lumen/secrets/". After a move out of the home
// folder such a mention points at nothing, and in real migrations 14 memory
// files and 13 documents kept one. pathspell finds them; this decides where
// they are rewritten.
//
// In prose a mention is a pointer for whoever reads it, the model or a
// person, and the right text after the move is the new absolute path. In
// code the same words are usually joined to the home folder at run time, as
// in path.join(home, 'OneDrive/...'), and an absolute path there means
// different things in different languages. So mentions are rewritten in
// Claude Code memory and in prose files, and only reported anywhere else.

// RelativeMention is a file outside Claude Code's own state that mentions the
// moved folder below the home folder, in code or configuration, where it is
// left for the owner to review.
type RelativeMention struct {
	Path  string
	Count int
}

// proseExtensions are file types written for people to read.
var proseExtensions = map[string]bool{".md": true, ".markdown": true, ".mdx": true, ".txt": true, ".rst": true}

// prose reports whether a file of the given kind is prose: Claude Code memory,
// or a file of the projects, a profile's instructions or another workspace
// written for people to read. Transcripts, tool results and the like are
// history, and settings and state are data; neither is prose.
func prose(path, kind string) bool {
	switch kind {
	case KindMemory, KindOtherMemory:
		return true
	case KindTranscript, KindToolResult, KindHistory, KindState, KindSettings, KindPlugins:
		return false
	}
	return proseExtensions[strings.ToLower(filepath.Ext(path))]
}

// reportsRelative reports whether a mention in a file of this kind that is not
// rewritten is listed for review. Claude Code's own history is left alone and
// not listed: it would bury the few files that matter.
func reportsRelative(kind string) bool {
	switch kind {
	case KindTranscript, KindToolResult, KindHistory, KindState, KindSettings, KindPlugins:
		return false
	}
	return true
}

// setHome prepares the search for mentions below the home folder, which only
// exist when the folder being moved is inside it.
func (p *Plan) setHome(home string) {
	tail, ok := pathspell.HomeTail(home, p.From)
	if !ok {
		return
	}
	p.relTail = tail
	if newTail, ok := pathspell.HomeTail(home, p.To); ok {
		p.relNewTail = newTail
	}
}

// relativeCount is how many mentions below the home folder text holds, or 0
// when the plan does not look for them.
func (p *Plan) relativeCount(text string) int {
	if p.relTail == "" {
		return 0
	}
	return pathspell.CountRelative(text, p.relTail)
}

// rewriteRelative replaces the mentions below the home folder in text.
func (p *Plan) rewriteRelative(text string) (string, int) {
	if p.relTail == "" {
		return text, 0
	}
	return pathspell.RewriteRelative(text, p.relTail, p.relNewTail, p.To)
}

// planned decides what a plan does with one file that holds abs references
// to the folder and rel mentions of it below the home folder: whether it is
// rewritten, and how many relative mentions that includes. A mention left in
// code is listed for review.
func (p *Plan) planned(path, kind string, abs, rel int) (rewrite bool, relative int) {
	if rel > 0 && prose(path, kind) {
		return true, rel
	}
	if rel > 0 && reportsRelative(kind) {
		p.RelativeMentions = append(p.RelativeMentions, RelativeMention{Path: path, Count: rel})
	}
	return abs > 0, 0
}
