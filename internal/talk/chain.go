package talk

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// The chain check (design 67; research 73, the rule that holds the danger):
// where a piece follows what came from another machine, its first message
// must name the end of what came, or a line after it. A machine whose Claude
// Code had read the file before what came was added names the old end, and
// what came is out of sight there (T5, T7). In 15b1 such a piece is added on
// no machine, and said loudly: the machine that missed keeps its words in
// sight, and so does the other.
//
// The last prompt's line (leafUuid) hides what came only when it names a line
// on another branch: the lab found that one naming the end, or a line before
// it on its chain, hid nothing, and that a real one may name a line written
// after it (x10 to x12, 2026-12-21).

// chainLine is a line of a conversation as the chain check reads it: a
// message's parentUuid (a compaction's logicalParentUuid when it has none),
// the last prompt's leafUuid. A file history's messageId names the line after
// it, and is no parent.
type chainLine struct {
	Type        string          `json:"type"`
	UUID        string          `json:"uuid"`
	Parent      json.RawMessage `json:"parentUuid"`
	Logical     string          `json:"logicalParentUuid"`
	Leaf        string          `json:"leafUuid"`
	IsSidechain bool            `json:"isSidechain"`
	CustomTitle string          `json:"customTitle"`
	Summary     string          `json:"summary"`
}

// linkReading is what the lines of a piece say of the chain.
type linkReading struct {
	// HasNode tells whether a line of the chain is there; Named is what the
	// first one names as its parent ("" for one that begins a chain anew).
	HasNode bool
	Named   string
	// Leaves are what the last prompt's lines before the first line of the
	// chain name.
	Leaves []string
	// Nodes are its lines of the chain, each with its parent; Last the last.
	Nodes map[string]string
	Last  string
	// Title is the last title its lines give, if any.
	Title string
	// Split tells that it ends in the middle of a line: a line longer than a
	// piece, which no piece holds whole, and whose fields no piece reads.
	Split bool
}

// readLinks reads the lines of b. A line of the chain is one with an id that
// names its parent, or says it has none; side is a file of a conversation's
// folder (a subagent's), whose lines are all of a side chain and are its
// chain, where a conversation's own side lines are not.
func readLinks(b []byte, side bool) linkReading {
	r := linkReading{Split: len(b) > 0 && b[len(b)-1] != '\n'}
	for len(b) > 0 {
		i := bytes.IndexByte(b, '\n')
		var raw []byte
		if i < 0 {
			raw, b = b, nil
		} else {
			raw, b = b[:i], b[i+1:]
		}
		raw = bytes.TrimSpace(raw)
		if len(raw) == 0 || raw[0] != '{' {
			continue
		}
		var l chainLine
		if err := json.Unmarshal(raw, &l); err != nil {
			// A field of another type than the one read here is passed over,
			// and the rest of the line read: a line is never unseen for it
			// (found by the second review of 15b1).
			var te *json.UnmarshalTypeError
			if !errors.As(err, &te) {
				continue
			}
		}
		switch l.Type {
		case "custom-title":
			if l.CustomTitle != "" {
				r.Title = l.CustomTitle
			}
		case "summary":
			if l.Summary != "" && r.Title == "" {
				r.Title = l.Summary
			}
		}
		if !side && l.IsSidechain {
			continue
		}
		if l.UUID != "" && len(l.Parent) > 0 {
			var parent string
			if json.Unmarshal(l.Parent, &parent) != nil || parent == "" {
				parent = l.Logical
			}
			if !r.HasNode {
				r.HasNode, r.Named = true, parent
			}
			if r.Nodes == nil {
				r.Nodes = map[string]string{}
			}
			r.Nodes[l.UUID] = parent
			r.Last = l.UUID
			continue
		}
		if l.Leaf != "" && !r.HasNode {
			r.Leaves = append(r.Leaves, l.Leaf)
		}
	}
	return r
}

// sideFile tells whether file is a file of a conversation's folder.
func sideFile(file string) bool { return strings.Count(file, "/") >= 2 }

// titleBack is how many pieces before a failing one are read for the
// conversation's title.
const titleBack = 64

// The answers of the chain check, as kept.
const (
	chainPass = ""  // it names the end of what came, or a line after it
	chainNone = "-" // no line of it names anything: nothing to check
	// chainUntold begins the answer of a piece whose check cannot be told: a
	// line longer than a piece. It fails, as one that names an older end, but
	// it decides nothing (research 77, 5).
	chainUntold = "?"
)

// chainKey begins the keys of the chain check's answers in found.json. Since
// 15b2 an answer that cannot be told is kept apart from one that fails: the
// answers kept before are not read.
const chainKey = "k "

// otherOf tells which machine but m cut content sum, "" when none did: a
// piece of m whose bytes another machine cut too is that machine's words,
// whichever way the chain was chosen through them (found by the independent
// review of 15b1).
func otherOf(t Tree, sum, m string) string {
	for _, q := range t.bySum[sum] {
		if q.Machine != m {
			return q.Machine
		}
	}
	return ""
}

// say says, in r, what fails of ck but the pieces of skip, in order.
func (ck checks) say(r *ShadowReport, skip map[string]bool) {
	var out []string
	for path, why := range ck.said {
		if !skip[path] {
			out = append(out, why)
		}
	}
	slices.Sort(out)
	r.ChainFails = append(r.ChainFails, out...)
}

// cameBefore returns, for each piece of h, the index of the last piece before
// it that another machine than its own cut, or -1: the end of what came, which
// the chain check checks it against.
func cameBefore(t Tree, h Chain) []int {
	machines := map[string]bool{}
	for _, ps := range t.bySum {
		for _, q := range ps {
			machines[q.Machine] = true
		}
	}
	out := make([]int, len(h))
	// last[m] is the last piece before the one looked at that another
	// machine than m cut.
	last := map[string]int{}
	for i := range h {
		out[i] = -1
		if j, ok := last[h[i].Machine]; ok && i > 0 {
			out[i] = j
		}
		for m := range machines {
			if otherOf(t, h[i].Sum, m) != "" {
				last[m] = i
			}
		}
	}
	return out
}

// checks is what the chain check found of a file's heads, by the pieces'
// paths: those that fail, and of them those whose check cannot be told (a
// piece that does not read, a line longer than a piece), which decide nothing;
// and what is to be said of each that fails.
type checks struct {
	failed, untold map[string]bool
	said           map[string]string
}

// checkChains checks every piece of every head that follows what another
// machine sent: one that follows that machine's piece, and one of its own
// machine's pieces after it. It returns the pieces that fail, by their path:
// also one that could not be read, which is said, and is untold too. What was
// found is kept by the digests it depends on, so that a piece is read once
// (research 73, the quiet fixes). What fails is said by the caller (ck.say):
// a silent tail that failed, and is set aside, hides nothing (end.go).
func (s Shadow) checkChains(t Tree, heads []Chain, r *ShadowReport) checks {
	ck := checks{failed: map[string]bool{}, untold: map[string]bool{}, said: map[string]string{}}
	seen := map[string]bool{}
	side := sideFile(t.File)
	for _, h := range heads {
		for i, j := range cameBefore(t, h) {
			if j < 0 {
				continue
			}
			p := h[i]
			key := h[j].Sum + " " + p.After + " " + p.Sum
			if seen[key] {
				continue
			}
			seen[key] = true
			got, err := s.checkPiece(t, h, i, j, side)
			switch {
			case err != nil:
				// What cannot be read cannot be told to pass.
				ck.failed[p.Path] = true
				ck.untold[p.Path] = true
				r.Problems = append(r.Problems, fmt.Sprintf("%s: the chain check: %v", p.Path, err))
			case got == chainNone:
			case got == chainPass:
				r.ChainChecks++
			default:
				r.ChainChecks++
				ck.failed[p.Path] = true
				if strings.HasPrefix(got, chainUntold) {
					ck.untold[p.Path] = true
					got = got[len(chainUntold):]
				}
				ck.said[p.Path] = got
			}
		}
	}
	return ck
}

// checkPiece checks h[i], which follows h[j], the last piece another machine
// cut before it: chainPass, chainNone, or why it fails. An answer is kept; an
// error is not.
func (s Shadow) checkPiece(t Tree, h Chain, i, j int, side bool) (string, error) {
	p := h[i]
	key := chainKey + h[j].Sum + " " + p.After + " " + p.Sum
	if s.memo != nil {
		s.memo.seen[key] = true
		if got, ok := s.memo.Chains[key]; ok {
			return got, nil
		}
	}
	got, err := s.weighPiece(t, h, i, j, side)
	if err != nil {
		return "", err
	}
	if s.memo != nil {
		s.memo.Chains[key] = got
		s.memo.changed = true
	}
	return got, nil
}

// chainReader reads the pieces of one chain for one check, each once.
type chainReader struct {
	s    Shadow
	h    Chain
	side bool
	read map[int]linkReading
}

func (c chainReader) at(k int) (linkReading, error) {
	if r, ok := c.read[k]; ok {
		return r, nil
	}
	b, err := c.s.bytes(c.h[k])
	if err != nil {
		return linkReading{}, err
	}
	r := readLinks(b, c.side)
	c.read[k] = r
	return r, nil
}

// weighPiece is the check of h[i] after h[j] (research 73, as the lab of
// x10 to x12 refined it):
//
//   - its first line of the chain must name, as its parent, the end of what
//     came or a line of its own machine's pieces since; a line that begins a
//     chain anew fails;
//   - a last prompt's line before it, or in a piece with no line of the
//     chain, fails only when it names a line of the content up to what came
//     that is not its end nor before its end on its chain: a line of another
//     branch. Naming the end, a line before it on its chain, a line of its own
//     machine's pieces since, a line later in the same piece, or a line no
//     piece has, passes;
//   - a last prompt's line after its first line of the chain is not looked at;
//   - where a line longer than a piece (cut in two, read by no piece) may be
//     the end of what came, or the piece's first line of the chain, what it
//     names cannot be told, and it fails (found by the second review of
//     15b1; no conversation measured had one).
func (s Shadow) weighPiece(t Tree, h Chain, i, j int, side bool) (string, error) {
	c := chainReader{s: s, h: h, side: side, read: map[int]linkReading{}}
	pr, err := c.at(i)
	if err != nil {
		return "", err
	}
	if !pr.HasNode && pr.Split {
		return chainUntold + s.failure(t, h, i, j, c, "its first line is longer than a piece: what it names cannot be told"), nil
	}
	if !pr.HasNode && len(pr.Leaves) == 0 {
		return chainNone, nil
	}
	// A line of its own machine's pieces since what came.
	since := func(id string) (bool, error) {
		for k := i - 1; k > j; k-- {
			kr, err := c.at(k)
			if err != nil {
				return false, err
			}
			if _, ok := kr.Nodes[id]; ok {
				return true, nil
			}
		}
		return false, nil
	}
	// The end of what came: its last line of the chain, or, when it has none
	// (control lines alone), the last one before it.
	end, split := "", false
	for k := j; k >= 0 && end == ""; k-- {
		kr, err := c.at(k)
		if err != nil {
			return "", err
		}
		end, split = kr.Last, split || kr.Split
	}
	why, untold := "", ""
	if split {
		// A line cut in two after the last line read may be the end.
		why, untold = "the end of what %s had sent is in a line longer than a piece: what it is cannot be told", chainUntold
	}
	if why == "" && pr.HasNode && pr.Named != end {
		ok, err := since(pr.Named)
		if err != nil {
			return "", err
		}
		if !ok {
			why = "its first message names no end of what %s had sent"
		}
	}
	for _, leaf := range pr.Leaves {
		if why != "" {
			break
		}
		if _, later := pr.Nodes[leaf]; leaf == end || later {
			continue
		}
		ok, err := since(leaf)
		if err != nil {
			return "", err
		}
		if ok {
			continue
		}
		other, err := c.otherBranch(j, end, leaf)
		if err != nil {
			return "", err
		}
		if other {
			why = "its last prompt names a line on another branch than what %s had sent"
		}
	}
	if why == "" {
		return chainPass, nil
	}
	return untold + s.failure(t, h, i, j, c, fmt.Sprintf(why, otherOf(t, h[j].Sum, h[i].Machine)[:8])), nil
}

// otherBranch tells whether id is a line of the content up to h[j] that is
// neither end nor a line before end on its chain. The pieces are read back
// from h[j] until id is found; a parent comes before its child.
func (c chainReader) otherBranch(j int, end, id string) (bool, error) {
	parent := map[string]string{}
	found := false
	for k := j; k >= 0 && !found; k-- {
		kr, err := c.at(k)
		if err != nil {
			return false, err
		}
		for n, p := range kr.Nodes {
			parent[n] = p
		}
		_, found = kr.Nodes[id]
	}
	if !found {
		return false, nil // no piece has it
	}
	seen := map[string]bool{}
	for n := end; n != "" && !seen[n]; n = parent[n] {
		if n == id {
			return false, nil
		}
		seen[n] = true
	}
	return true, nil
}

// failure says a piece that fails, with its conversation's title: from the
// pieces read, the pieces before, or as its folder here keeps it.
func (s Shadow) failure(t Tree, h Chain, i, j int, c chainReader, why string) string {
	title := ""
	for k := i; k >= 0 && k >= j-titleBack && title == ""; k-- {
		if kr, ok := c.read[k]; ok {
			title = kr.Title
		} else if kb, err := s.bytes(h[k]); err == nil {
			title = readLinks(kb, c.side).Title
		}
	}
	if title == "" {
		title = s.titleHere(t.File)
	}
	named := ""
	if title != "" {
		named = fmt.Sprintf(" (%q)", title)
	}
	p := h[i]
	return fmt.Sprintf("%s%s at %d: a piece of %s: %s; added on no machine", t.File, named, p.Offset, p.Machine[:8], why)
}

// titleHere is the title a person gave the conversation of file, as its
// folder here keeps it, if it does.
func (s Shadow) titleHere(file string) string {
	project, id, _, ok := conversationOf(file)
	if !ok || s.Projects == "" {
		return ""
	}
	b, err := os.ReadFile(filepath.Join(s.Projects, project, id, "custom-title.json"))
	if err != nil {
		return ""
	}
	var t struct {
		CustomTitle string `json:"customTitle"`
	}
	if json.Unmarshal(b, &t) != nil {
		return ""
	}
	return t.CustomTitle
}
