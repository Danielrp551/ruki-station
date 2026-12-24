package talk

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
)

// A silent end set aside (research 76, 15b2a; review 77). On the machine whose
// own file is a head set aside (end.go), its file is K + tail, where K is the
// last content it holds with the end. When every condition of 15b1 holds, its
// tail is all of kinds known to say nothing, and its bytes before K are the
// group's K, the tail is set aside and the file made the end, under one note:
//
//  1. the note, in writing.json;
//  2. the tail is copied into the folder of what is set aside, flushed;
//  3. the file is renamed aside, beside itself (<session>.jsonl.ruki-aside),
//     which neither Claude Code nor the cutter lists;
//  4. the new file is made beside it (<session>.jsonl.ruki-new): its own bytes
//     up to K, then the group's from K to the end, flushed and checked
//     against the end's digest;
//  5. the registrations are read again: open now, or its name came back (a
//     Claude Code that had read it writes by its name, T32), nothing is
//     placed, both are kept, and it is said;
//  6. it is given the name, only if the name is free; what the cutter
//     remembers is set at the end, with its new identity;
//  7. what was renamed aside is taken away: its bytes are the new file's up to
//     K and the copy's after. The note goes once cut.json is kept.
//
// Nothing of Claude Code's is cut or written over (77, 3). A turn stopped in
// the middle is taken forward by what is on disk, never back (forwardAside).
//
// A name given in the tail (a /rename there) is not written here: the machine
// where the conversation went on carries it, once it is closed there, unless
// a name was given there since they parted (the owner's D15b2-2; names.go).

// The kinds of note of 15b2a.
const (
	noteAside = "aside"
	noteNames = "names"
)

// The names beside a conversation's file while its silent end is set aside.
const (
	asideSuffix = ".ruki-aside"
	newSuffix   = ".ruki-new"
)

// asideKept is how long a tail set aside is kept (research 76).
const asideKept = 30 * 24 * time.Hour

// The reasons a silent end is not set aside now.
const (
	whyNoAside  = "no folder to set a tail aside in"
	whyLoud     = "its tail has a line not known to be silent"
	whyBefore   = "its bytes before where it parts are not the group's"
	whyFirst    = "it parts from the end at its first piece"
	whyCameBack = "its name came back as it was set aside"
	// whyAsideThere is a file set aside before under the other name, and
	// kept: a person looks at it.
	whyAsideThere = "something is set aside under its other name already"
	// whyAsideKept begins why a file renamed aside was kept, with its path.
	whyAsideKept = "written into after it was set aside: kept as "
)

// errBefore is a file whose bytes before K are not the group's K.
var errBefore = errors.New("talk: its bytes before where it parts are not the group's")

// silentControl are the lines of no message that are known to say nothing:
// what leaving writes (T27, T38), the last prompt, the lines that give a name
// (research 76, lines that only name), the control lines of real
// conversations that hold no words: ids, tool names, paths touched, flags;
// and the files kept for /rewind, which a /compact stopped by a hook writes
// (research 79, T54). A line that may hold words (`queue-operation`,
// `api-request`, `api-request-blob`, `call-started`) is not among them.
var silentControl = map[string]bool{
	"cost-state": true, "mode": true, "permission-mode": true, "api-request-route": true,
	"last-prompt": true, "custom-title": true, "agent-name": true, "ai-title": true,
	"atis-latch": true, "bridge-session": true, "session-owner": true, "data-flow-records": true,
	"data-flow-incomplete": true, "api-request-shape": true, "tools-used": true,
	"history-suppression": true, "relocated": true, "pr-link": true, "derived-from": true,
	"continued-in": true, "file-history-snapshot": true,
}

// silentAttachments are the kinds of attachment known to say nothing, as
// counted in 120 real conversations (2026-12-21). A prompt queued while
// Claude was busy (`queued_command`), a person's or another session's, and a
// prompt's snapshot (`prompt_snapshot`) hold words: they are not here, nor is
// any kind a later Claude Code adds.
var silentAttachments = map[string]bool{
	"environment": true, "deferred_tools_record": true, "total_tokens_reminder": true,
	"silent_turn_reminder": true, "diagnostics": true, "edited_text_file": true,
	"deferred_tools_delta": true, "skill_listing": true, "date": true,
	"batching_reminder_sent": true, "mcp_instructions_delta": true, "agent_listing_delta": true,
	"compact_file_reference": true, "model": true, "file": true, "session_context": true,
	"credential_org": true, "instructions": true, "remote_session_change": true,
	"auto_mode": true, "critical_system_reminder": true, "hook_success": true,
	"language": true, "invoked_skills": true, "auto_mode_rules": true,
	"hook_additional_context": true, "thinking_drop": true, "hook_system_message": true,
	"command_permissions": true, "task_status": true, "nested_memory": true,
	"read_truncation_notice": true, "session_cron_carry": true,
}

// silentSystem are the system lines known to say nothing: a local command's
// (T29), a prompt stopped by a hook (T37), a hook's summary, a turn's length.
var silentSystem = map[string]bool{"local_command": true, "informational": true, "stop_hook_summary": true, "turn_duration": true}

// silentLine tells raw's kind, and whether it is of a kind known to say
// nothing (research 76; 77, 6): a line of any other kind, or one that does not
// read as expected, is not.
func silentLine(raw []byte) (string, bool) {
	var l struct {
		line
		Attachment struct {
			Type string `json:"type"`
		} `json:"attachment"`
	}
	if err := json.Unmarshal(raw, &l); err != nil {
		return "a line that does not read", false
	}
	kind := l.Type
	if l.Subtype != "" {
		kind += "/" + l.Subtype
	}
	if l.Type == "attachment" {
		kind += "/" + l.Attachment.Type
	}
	switch {
	case silentControl[l.Type] && l.UUID == "":
		return kind, true
	case l.Type == "system" && silentSystem[l.Subtype]:
		return kind, true
	case l.Type == "attachment" && silentAttachments[l.Attachment.Type]:
		return kind, true
	case l.Type == "user" && l.IsMeta:
		return "user (meta)", true
	case l.Type == "user":
		// A local command's own line, as Claude Code wrote them before it
		// wrote them as system lines: never said.
		if text, tool := l.text(); !tool && localCommand.MatchString(text) && l.said() == "" {
			return "user (a local command)", true
		}
	}
	if kind == "" {
		kind = "a line of no kind"
	}
	return kind, false
}

// readTail reads f from at to size, this machine's own tail: its digest, the
// last name given in it, and why it is not to be set aside, "" when every line
// is of a kind known to say nothing. A command's own line passes only when a
// local command's output follows it in the tail, as Read tells (answeredBy):
// a prompt command's (a skill, a command of a person's own) is sent to the
// model with the person's words, its answer to come (found by the second and
// third reviews of 15b2a).
func readTail(f *os.File, at, size int64) (sum, title, loud string, err error) {
	h := sha256.New()
	br := bufio.NewReaderSize(io.NewSectionReader(f, at, size-at), 64<<10)
	command := 0
	for n := 1; ; n++ {
		raw, rerr := br.ReadBytes('\n')
		h.Write(raw)
		if len(raw) > 0 && loud == "" {
			l := bytes.TrimSpace(raw)
			switch {
			case raw[len(raw)-1] != '\n':
				loud = "its tail does not end at a line's end"
			case len(l) == 0:
			default:
				kind, ok := silentLine(l)
				if !ok {
					loud = fmt.Sprintf("its line %d after where it parts is %s, not known to be silent", n, kind)
				}
				var ln line
				if json.Unmarshal(l, &ln) == nil && ln.message() {
					switch {
					case command > 0 && ln.output():
						command = 0
					case command > 0 && ln.ends():
						loud = fmt.Sprintf("its line %d after where it parts is a command's with no output after it: a prompt", command)
					case command == 0 && ln.invocation():
						command = n
					}
				}
				if t := readLinks(raw, false).Title; t != "" {
					title = t
				}
			}
		}
		if errors.Is(rerr, io.EOF) {
			break
		}
		if rerr != nil {
			return "", "", "", rerr
		}
	}
	if command > 0 && loud == "" {
		loud = fmt.Sprintf("its line %d after where it parts is a command's with no output after it: a prompt", command)
	}
	return hex.EncodeToString(h.Sum(nil)), title, loud, nil
}

// toAside is this machine's own file whose silent end may be set aside this
// turn.
type toAside struct {
	file  string
	known cutState
	// was is what the file was found against the end: apart or ahead.
	was string
	// end is the conversation's end; k the last piece the file holds with it.
	end Chain
	k   Piece
}

// toSetAside looks at file, here as the cutter cut it (known) and not on the
// end's way: when it is a head set aside, it is set aside after every file was
// looked at, if every condition holds then too. Why it waits is counted.
func (s Shadow) toSetAside(file string, t Tree, e ending, known cutState, was string, tn *turn) {
	if _, _, side, ok := conversationOf(file); !ok || side || e.c == nil {
		return
	}
	kc := t.Chain(known.Sum)
	end := e.c.End().Sum
	if kc == nil || known.Sum == end || t.Leads(known.Sum, end) {
		return
	}
	if !slices.ContainsFunc(e.aside, func(h Chain) bool { return h.End().Sum == known.Sum || t.Leads(known.Sum, h.End().Sum) }) {
		return
	}
	k := branch(kc, e.c)
	why := ""
	switch {
	case k == 0:
		why = whyFirst
	case saidFrom(kc, k):
		why = whyEnds
	case s.AsideDir == "":
		why = whyNoAside
	case tn.noted[file]:
		why = whyNoted
	}
	if why == "" {
		why = s.heldBy(file, known, tn.look)
		// Held back by its window alone: a prompt there is stopped until it
		// is closed (research 79, B1).
		s.namePartedSilent(file, e.c, known, kc[k-1], why)
	}
	if why != "" {
		tn.r.NotAdded[why]++
		return
	}
	s.leftUsed(file)
	tn.asides = append(tn.asides, toAside{file: file, known: known, was: was, end: e.c, k: kc[k-1]})
}

// setAsideAll sets aside the silent ends of asides, one note each: what the
// cutter remembers is kept as each is done, and only then its note dropped.
func (s Shadow) setAsideAll(asides []toAside, cut State, waiting *notes, r *ShadowReport) {
	var done []added
	for _, a := range asides {
		if !s.WriteUntil.IsZero() && s.now().After(s.WriteUntil) {
			r.NotAdded[whyLate]++
			continue
		}
		n, title, why, err := s.weighAside(a)
		if err != nil {
			r.Problems = append(r.Problems, fmt.Sprintf("%s: not set aside: %v", a.file, err))
		}
		if why != "" {
			r.notAside(a.file, why, s.Projects)
		}
		if why == whyChanged {
			// Written since it was cut: as a file not compared this turn.
			s.unjudged(a.file)
		}
		if err != nil || why != "" {
			continue
		}
		all := notes{Files: append(slices.Clone(waiting.Files), n)}
		if err := all.save(s.NotesPath); err != nil {
			r.Problems = append(r.Problems, "the notes of a writing: "+err.Error())
			// What was set aside before is looked at again all the same
			// (the review of 15c, H3).
			s.recheck(done, r)
			return
		}
		s.hook("aside-noted", a.file)
		what, st, why, err := s.goAside(&n, a.end, true, func(u note) error {
			return notes{Files: append(slices.Clone(waiting.Files), u)}.save(s.NotesPath)
		})
		ended := time.Now()
		if err != nil {
			r.Problems = append(r.Problems, fmt.Sprintf("%s: not set aside: %v", a.file, err))
		}
		switch what {
		case "finished":
			cut.Files[a.file] = st
			s.hook("aside-save", a.file)
			if err := cut.Save(s.CutPath); err != nil {
				// The note stays: the next turn finds the file placed, and
				// sets what the cutter remembers.
				r.Problems = append(r.Problems, "the cutter's state: "+err.Error())
				waiting.Files = append(waiting.Files, n)
				if err := waiting.save(s.NotesPath); err != nil {
					r.Problems = append(r.Problems, "the notes of a writing: "+err.Error())
				}
				// Written all the same, as what was set aside before it: their
				// windows are looked at (the review of 15c, H3).
				s.recheck(append(done, added{a: toAdd{file: a.file, c: a.end}, n: n, ended: ended}), r)
				return
			}
			r.SetAside++
			r.SetAsideBytes += n.Was.Size - n.At
			named := ""
			if title != "" {
				named = fmt.Sprintf(" (%q)", title)
			}
			say := fmt.Sprintf("%s%s: a silent end of %d bytes set aside, kept in %s", a.file, named, n.Was.Size-n.At, filepath.Join(s.AsideDir, filepath.FromSlash(n.Copy)))
			if why != "" {
				say += "; " + why
				r.Problems = append(r.Problems, a.file+": "+why)
			}
			r.SetAsideFiles = append(r.SetAsideFiles, say)
			r.wasSetAside(a.file, a.was)
			done = append(done, added{a: toAdd{file: a.file, c: a.end}, n: n, ended: ended})
		case "wait":
			waiting.Files = append(waiting.Files, n)
			if why != "" {
				r.notAside(a.file, why, s.Projects)
			}
			if n.placed {
				// The end has the name, and what is left waits: a window
				// may have read the file before (the review of 15c, H3). The
				// cutter does not know the new file yet.
				if info, id, err := identity(filepath.Join(s.Projects, filepath.FromSlash(a.file))); err == nil {
					done = append(done, added{a: toAdd{file: a.file, c: a.end}, n: n, ended: ended, id: id, size: info.Size()})
				}
			}
			if why == whyCameBack {
				r.Problems = append(r.Problems, a.file+": "+whyCameBack+": nothing placed, both kept; put together at the next turn it is closed")
			}
		default:
			if why != "" {
				r.notAside(a.file, why, s.Projects)
			}
			if w, _ := strings.CutSuffix(why, putBack); w == whyOpen {
				// Opened as it was set aside, and put back: that window is
				// stopped as any other on a silent end (research 79, S1).
				s.namePartedSilent(a.file, a.end, a.known, a.k, whyOpen)
			}
		}
		if err := waiting.save(s.NotesPath); err != nil {
			r.Problems = append(r.Problems, "the notes of a writing: "+err.Error())
		}
	}
	s.recheck(done, r)
}

// notAside counts why file was not set aside. What was put back under its
// name is said, and so is a file kept under its other name, by its path: a
// person looks at it.
func (r *ShadowReport) notAside(file, why, projects string) {
	if w, ok := strings.CutSuffix(why, putBack); ok {
		r.Problems = append(r.Problems, file+": "+w+putBack)
		why = w
	}
	if why == whyAsideThere {
		// What is there: what was renamed aside, or what was moved beside.
		name := filepath.Join(projects, filepath.FromSlash(file))
		found := []string{name + asideSuffix}
		if ok, _ := there(name + asideSuffix); !ok {
			if came, err := moved(name); err == nil && len(came) > 0 {
				found = came
			}
		}
		r.Problems = append(r.Problems, fmt.Sprintf("%s: %s: %s", file, whyAsideThere, strings.Join(found, ", ")))
	}
	r.NotAdded[why]++
}

// hook calls the test's hook at step, if there is one.
func (s Shadow) hook(step, file string) {
	if s.testHook != nil {
		s.testHook(step, filepath.Join(s.Projects, filepath.FromSlash(file)))
	}
}

// weighAside checks, right before anything is written, what only the bytes
// tell: the file is still as the cutter cut it; its tail after K is all of
// kinds known to say nothing (77, 6); its bytes before K are the group's K
// (77, 4); the group's bytes from K make the end, at a line's end; and the
// disk keeps its floor for the new file and for what is set aside. It returns
// the note to write, the title given in the tail, or why not.
func (s Shadow) weighAside(a toAside) (note, string, string, error) {
	path := filepath.Join(s.Projects, filepath.FromSlash(a.file))
	at := a.k.Offset + a.k.Size
	key := "q " + a.known.Sum + " " + a.k.Sum
	if s.memo != nil {
		s.memo.seen[key] = true
		if why, ok := s.memo.Tails[key]; ok && why != "" {
			return note{}, "", whyLoud, nil
		}
	}
	f, id, err := openShared(path)
	if err != nil {
		return note{}, "", "", err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return note{}, "", "", err
	}
	if id != a.known.ID || info.Size() != a.known.Size || info.ModTime().UnixNano() != a.known.Mtime {
		return note{}, "", whyChanged, nil
	}
	if tail, err := tailOf(f, a.known.Size); err != nil || tail != a.known.Tail {
		return note{}, "", whyChanged, err
	}
	sum, title, loud, err := readTail(f, at, a.known.Size)
	if err != nil {
		return note{}, "", "", err
	}
	if s.memo != nil {
		s.memo.Tails[key] = loud
		s.memo.changed = true
	}
	if loud != "" {
		return note{}, "", whyLoud, fmt.Errorf("talk: %s: waits, and is said", loud)
	}
	// Its own bytes up to K, then the group's from K: the end.
	h := sha256.New()
	if n, err := io.Copy(h, io.NewSectionReader(f, 0, at)); err != nil || n != at {
		return note{}, "", "", fmt.Errorf("talk: its bytes before where it parts do not read: %d of %d, %w", n, at, err)
	}
	if hex.EncodeToString(h.Sum(nil)) != a.k.Sum {
		return note{}, "", whyBefore, errBefore
	}
	last := make([]byte, 1)
	if _, err := f.ReadAt(last, at-1); err != nil {
		return note{}, "", "", err
	}
	err = s.rangeOf(a.end, at, func(b []byte) error {
		h.Write(b)
		last[0] = b[len(b)-1]
		return nil
	})
	if err != nil {
		return note{}, "", "", err
	}
	if hex.EncodeToString(h.Sum(nil)) != a.end.End().Sum {
		return note{}, "", whyNotGroups, nil
	}
	if last[0] != '\n' {
		return note{}, "", whyMidLine, nil
	}
	if s.Free != nil {
		tail := uint64(a.known.Size - at) //nolint:gosec // a size, never negative
		for _, where := range []struct {
			dir  string
			need uint64
		}{{s.Projects, uint64(a.end.Size()) + tail}, {s.AsideDir, tail}} { //nolint:gosec // a size, never negative
			if err := os.MkdirAll(where.dir, 0o700); err != nil {
				return note{}, "", "", err
			}
			free, err := s.Free(where.dir)
			if err != nil {
				return note{}, "", whyNoFree, fmt.Errorf("talk: the free space where %s is: %w", where.dir, err)
			}
			if free < s.Floor+where.need {
				s.short(free, s.Floor+where.need)
				return note{}, "", whyNoRoom, nil
			}
		}
	}
	if title == "" {
		title = s.titleHere(a.file)
	}
	project, conv, _, _ := conversationOf(a.file)
	n := note{Kind: noteAside, File: a.file, Was: a.known, End: a.end.End().Sum, Size: a.end.Size(), At: at, AtSum: a.k.Sum, Tail: sum,
		Copy: project + "/" + conv + "." + a.known.Sum[:16] + ".tail.jsonl"}
	return n, title, "", nil
}

// there tells whether a file is at path.
func there(path string) (bool, error) {
	_, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// goAside takes the setting aside of note n forward from what is on disk, to
// the end c (research 76, going forward from a cut turn):
//
//   - the file as noted, nothing renamed: a fresh turn copies the tail and
//     renames it aside; a turn taking a note forward drops the note, as
//     nothing was written, and the turn's own look decides again;
//   - renamed aside, no file under the name: from step 4;
//   - a file under the name that holds the end: steps 6 and 7;
//   - a file under the name that does not, and what was renamed aside: its
//     name came back; once closed, the two are put together as Claude Code
//     would have had them;
//   - a file under the name that does not, and nothing renamed: nothing is
//     written, all is kept, and it is said;
//   - neither: it is gone.
//
// Renamed aside, the conversation is not in Claude Code's folder: when steps
// 4 to 6 cannot go on now (open, in doubt, placing off, the end not made,
// what was renamed written into as it was), it is put back under its name, as
// it was, and the note goes. A rename loses nothing. A read that fails never
// drops the note: it waits.
//
// It returns "finished" with what the cutter is to remember, "wait", or
// "drop", and why.
func (s Shadow) goAside(np *note, c Chain, fresh bool, keep func(note) error) (string, cutState, string, error) {
	n := *np
	name := filepath.Join(s.Projects, filepath.FromSlash(n.File))
	aside, made := name+asideSuffix, name+newSuffix
	id := sessionOf(n.File)
	nThere, err := there(name)
	if err != nil {
		return "wait", cutState{}, "it cannot be looked at", err
	}
	aThere, err := there(aside)
	if err != nil {
		return "wait", cutState{}, "what was set aside cannot be looked at", err
	}
	came, err := moved(name)
	if err != nil {
		return "wait", cutState{}, "what was moved beside cannot be looked at", err
	}
	if nThere {
		// One file under two names: a rename that refuses a name taken
		// stopped between its two steps (renameFree). It is the first.
		_, nid, err := identity(name)
		if err != nil {
			return "wait", cutState{}, "it does not open", err
		}
		for _, other := range append(slices.Clone(came), aside) {
			if ok, err := there(other); err != nil || !ok {
				continue
			}
			if _, oid, err := identity(other); err != nil {
				return "wait", cutState{}, "what is beside it does not open", err
			} else if oid == nid {
				if err := os.Remove(other); err != nil {
					return "wait", cutState{}, "its other name could not be taken away", err
				}
			}
		}
		if aThere, err = there(aside); err != nil {
			return "wait", cutState{}, "what was set aside cannot be looked at", err
		}
		if came, err = moved(name); err != nil {
			return "wait", cutState{}, "what was moved beside cannot be looked at", err
		}
	}
	switch {
	case fresh && (aThere || len(came) > 0):
		// Left by an earlier setting aside: never joined to this one.
		return "drop", cutState{}, whyAsideThere, nil
	case (len(came) > 0 || n.Join != nil) && aThere:
		return s.together(np, name, aside, made, keep)
	case len(came) > 0:
		return "wait", cutState{}, "moved beside, with nothing set aside: look at " + came[0], nil
	}
	gone := func(why string) (string, cutState, string, error) {
		_ = os.Remove(made)
		return "drop", cutState{}, why, nil
	}
	switch {
	case nThere && !aThere:
		_, nid, err := identity(name)
		if err != nil {
			return "wait", cutState{}, "it does not open", err
		}
		if nid != n.Was.ID {
			_, ok, err := s.endHere(name, n, nil)
			switch {
			case err != nil:
				return "wait", cutState{}, "it does not read", err
			case !ok:
				return gone("another file is there; all is kept as it is")
			}
			return s.finishAside(n, name, aside, made, nil)
		}
		if !fresh {
			return gone("nothing was set aside yet; looked at again")
		}
		if err := s.copyTail(n, name); err != nil {
			return "drop", cutState{}, "its tail could not be copied", err
		}
		s.hook("aside-copied", n.File)
		if why, err := s.renameAside(n, name, aside); why != "" || err != nil {
			return "drop", cutState{}, why, err
		}
		s.hook("aside-renamed", n.File)
	case nThere && aThere:
		_, ok, err := s.endHere(name, n, nil)
		switch {
		case err != nil:
			return "wait", cutState{}, "it does not read", err
		case ok:
			return s.finishAside(n, name, aside, made, nil)
		case fresh:
			return "drop", cutState{}, whyAsideThere, nil
		}
		if _, nid, err := identity(name); err != nil || nid == n.Was.ID {
			// What is under the other name is not this one's.
			return "wait", cutState{}, whyAsideThere + ": " + aside, err
		}
		return s.together(np, name, aside, made, keep)
	case !nThere && !aThere:
		return gone("it is gone")
	}
	// Steps 4 to 6. What cannot go on now is put back.
	back := func(why string, err error) (string, cutState, string, error) {
		_ = os.Remove(made)
		perr := renameFree(aside, name)
		switch {
		case perr == nil:
			s.hook("aside-back", n.File)
			return "drop", cutState{}, why + putBack, err
		case errors.Is(perr, fs.ErrExist):
			// A Claude Code wrote by its name: put together once closed.
			return "wait", cutState{}, whyCameBack, err
		}
		return "wait", cutState{}, why + ": could not be put back under its name: " + aside, errors.Join(err, perr)
	}
	if !s.Place {
		return back("placing is off", nil)
	}
	if c == nil {
		return back("the group's pieces of its end are not all here", nil)
	}
	if why := s.openNowFor(n.File); why != "" {
		return back(why, nil)
	}
	hash, err := s.makeNew(n, c, aside, made)
	if err != nil {
		why := "the new file could not be made"
		if errors.Is(err, errBefore) {
			why = whyBefore
		}
		return back(why, err)
	}
	s.hook("aside-made", n.File)
	// Step 5: read again; a Claude Code that had read it writes by its name.
	if why := s.openNow().why(id); why == whyOpen || why == whyDoubt {
		return back(why, nil)
	}
	// What was renamed is as noted: a line written into it just before it was
	// renamed is not left out of sight under the other name.
	if ok, err := asNoted(aside, n); err != nil || !ok {
		if err != nil {
			return back("what was set aside does not open", err)
		}
		return back(whyWrittenAside, nil)
	}
	switch ok, err := there(name); {
	case err != nil:
		return back("it cannot be looked at", err)
	case ok:
		_ = os.Remove(made)
		return "wait", cutState{}, whyCameBack, nil
	}
	// Step 6: the name, only if free.
	if err := takeName(made, name, shadowFile{Sum: n.End, Size: n.Size, Hash: hash}); err != nil {
		if errors.Is(err, errPlaced) {
			_ = os.Remove(made)
			return "wait", cutState{}, whyCameBack, nil
		}
		return back("it could not be given its name", err)
	}
	s.hook("aside-placed", n.File)
	np.placed = true
	return s.finishAside(n, name, aside, made, hash)
}

// putBack ends why a setting aside put the file back under its name.
const putBack = "; put back as it was"

// whyWrittenAside is a file written into as it was renamed aside.
const whyWrittenAside = "written into as it was renamed aside"

// renameFree renames from to to, in one folder, only if to is free: never over
// a file there. A refusal that passes (a file held a moment, as an antivirus
// holds one) is tried again for two seconds, as atomicfile renames.
func renameFree(from, to string) error {
	deadline := time.Now().Add(2 * time.Second)
	for wait := time.Millisecond; ; wait *= 2 {
		err := renameFreeOnce(from, to)
		left := time.Until(deadline)
		if err == nil || !atomicfile.InUse(err) || left <= 0 {
			return err
		}
		time.Sleep(min(wait, left))
	}
}

// asNoted tells whether the file at path is the one n noted, of its size and
// time.
func asNoted(path string, n note) (bool, error) {
	info, id, err := identity(path)
	if err != nil {
		return false, err
	}
	return id == n.Was.ID && info.Size() == n.Was.Size && info.ModTime().UnixNano() == n.Was.Mtime, nil
}

// identity opens path sharing all, and tells its size and identity.
func identity(path string) (os.FileInfo, string, error) {
	f, id, err := openShared(path)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	return info, id, err
}

// copyTail copies the tail of n, the bytes of the file at from after K, into
// the folder of what is set aside, flushed, checked against its digest. A copy
// already there with those bytes is kept.
func (s Shadow) copyTail(n note, from string) error {
	f, id, err := openShared(from)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	if id != n.Was.ID {
		return errors.New("talk: another file is there now")
	}
	to := filepath.Join(s.AsideDir, filepath.FromSlash(n.Copy))
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return err
	}
	h := sha256.New()
	err = atomicfile.CreateNewFrom(to, io.TeeReader(io.NewSectionReader(f, n.At, n.Was.Size-n.At), h), func() error {
		if hex.EncodeToString(h.Sum(nil)) != n.Tail {
			return errors.New("talk: its tail is not what was weighed")
		}
		return nil
	})
	if errors.Is(err, fs.ErrExist) {
		if sum, err := fileSum(to); err != nil || sum != n.Tail {
			return fmt.Errorf("talk: %s is there with other bytes", to)
		}
		return nil
	}
	return err
}

// fileSum is the digest of the file at path.
func fileSum(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// renameAside renames the file at name to aside (step 3), right after it is
// found closed and as noted, only if nothing is set aside under that name.
func (s Shadow) renameAside(n note, name, aside string) (string, error) {
	if why := s.openNowFor(n.File); why != "" {
		return why, nil
	}
	f, fid, err := openShared(name)
	if err != nil {
		return "", err
	}
	info, err := f.Stat()
	same := err == nil && fid == n.Was.ID && info.Size() == n.Was.Size && info.ModTime().UnixNano() == n.Was.Mtime
	if same {
		tail, terr := tailOf(f, n.Was.Size)
		same = terr == nil && tail == n.Was.Tail
	}
	_ = f.Close()
	if !same {
		return whyChanged, err
	}
	if ok, err := there(aside); ok || err != nil {
		return whyAsideThere, err
	}
	err = renameFree(name, aside)
	if errors.Is(err, fs.ErrExist) {
		return whyAsideThere, nil
	}
	return "", err
}

// makeNew makes the file of the end beside its name (step 4): the bytes of
// what was renamed aside up to K, checked against the group's K, then the
// group's from K, checked against the end's digest; flushed, and dated at the
// end's last line. A file left there by a turn stopped is this program's own,
// and is made again. It returns the state of the hash at the end.
func (s Shadow) makeNew(n note, c Chain, aside, made string) ([]byte, error) {
	src, sid, err := openShared(aside)
	if err != nil {
		return nil, err
	}
	defer func() { _ = src.Close() }()
	if sid != n.Was.ID {
		return nil, errors.New("talk: what was set aside is another file now")
	}
	if err := os.Remove(made); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	out, err := createShared(made)
	if err != nil {
		return nil, err
	}
	keep := false
	defer func() {
		_ = out.Close()
		if !keep {
			_ = os.Remove(made)
		}
	}()
	h := sha256.New()
	w := io.MultiWriter(out, h)
	if m, err := io.Copy(w, io.NewSectionReader(src, 0, n.At)); err != nil || m != n.At {
		return nil, fmt.Errorf("talk: what was set aside does not read: %d of %d, %w", m, n.At, err)
	}
	if hex.EncodeToString(h.Sum(nil)) != n.AtSum {
		return nil, errBefore
	}
	if err := s.rangeOf(c, n.At, func(b []byte) error { _, err := w.Write(b); return err }); err != nil {
		return nil, err
	}
	if hex.EncodeToString(h.Sum(nil)) != n.End {
		return nil, errWrong
	}
	if err := out.Sync(); err != nil {
		return nil, err
	}
	if err := out.Close(); err != nil {
		return nil, err
	}
	at := s.lastTime(c)
	if now := s.now(); at.IsZero() || at.After(now) {
		at = now
	}
	if err := os.Chtimes(made, at, at); err != nil {
		return nil, err
	}
	hash, err := h.(encoding.BinaryMarshaler).MarshalBinary()
	if err != nil {
		return nil, err
	}
	keep = true
	return hash, nil
}

// takeName gives the file made the name, only if it is free: a second name on
// the same disk, else a copy checked against was and given the name only if
// free. errPlaced is a name taken.
func takeName(made, name string, was shadowFile) error {
	err := os.Link(made, name)
	if errors.Is(err, fs.ErrExist) {
		return errPlaced
	}
	if err != nil {
		if err := copyChecked(made, name, was); err != nil {
			return err
		}
		info, err := os.Stat(made)
		if err != nil {
			return err
		}
		if err := os.Chtimes(name, info.ModTime(), info.ModTime()); err != nil {
			return err
		}
	}
	return nil
}

// endHere tells whether the file at name, not the one renamed aside, holds the
// end of n at its start: then what the cutter is to remember of it. hash is
// the hash's state at the end when known, else the end is read.
func (s Shadow) endHere(name string, n note, hash []byte) (cutState, bool, error) {
	f, id, err := openShared(name)
	if err != nil {
		return cutState{}, false, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return cutState{}, false, err
	}
	if id == n.Was.ID || info.Size() < n.Size {
		return cutState{}, false, nil
	}
	if hash == nil {
		h := sha256.New()
		if m, err := io.Copy(h, io.NewSectionReader(f, 0, n.Size)); err != nil || m != n.Size {
			// A short read is no answer: it waits.
			if err == nil {
				err = io.ErrUnexpectedEOF
			}
			return cutState{}, false, fmt.Errorf("talk: %d of %d bytes read: %w", m, n.Size, err)
		}
		if hex.EncodeToString(h.Sum(nil)) != n.End {
			return cutState{}, false, nil
		}
		if hash, err = h.(encoding.BinaryMarshaler).MarshalBinary(); err != nil {
			return cutState{}, false, err
		}
	}
	tail, err := tailOf(f, n.Size)
	if err != nil {
		return cutState{}, false, err
	}
	return cutState{ID: id, Size: n.Size, Mtime: info.ModTime().UnixNano(), Sum: n.End, Hash: hash, Tail: tail, Checked: s.now().Unix()}, true, nil
}

// finishAside ends a setting aside whose file under the name holds the end
// (steps 6 and 7): the file made under its other name goes, and so does what
// was renamed aside, once it is still as it was noted and its tail is kept in
// the folder of what is set aside. It returns what the cutter is to remember.
func (s Shadow) finishAside(n note, name, aside, made string, hash []byte) (string, cutState, string, error) {
	st, ok, err := s.endHere(name, n, hash)
	if err != nil || !ok {
		return "wait", cutState{}, "the file under its name does not read as the end", err
	}
	if err := os.Remove(made); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "wait", cutState{}, "the file made could not be taken away", err
	}
	why := ""
	if ok, err := there(aside); err != nil {
		return "wait", cutState{}, "what was set aside cannot be looked at", err
	} else if ok {
		same, err := asNoted(aside, n)
		if err != nil {
			return "wait", cutState{}, "what was set aside does not open", err
		}
		if same {
			// The tail is kept before the only other copy of it goes.
			if err := s.copyTail(n, aside); err != nil {
				return "wait", cutState{}, "its tail could not be copied", err
			}
			if err := os.Remove(aside); err != nil {
				return "wait", cutState{}, "what was set aside could not be taken away", err
			}
			s.hook("aside-removed", n.File)
		} else {
			// Written into after it was given its name: never so by Claude
			// Code, which writes by the name (T32). Kept, and said.
			why = whyAsideKept + aside
		}
	}
	return "finished", st, why, nil
}

// together puts back together a file whose name came back as it was set aside
// (77, 9): what was renamed aside, then what Claude Code wrote by its name,
// as Claude Code would have had them. Nothing is ever replaced (found by the
// second review of 15b2a), and it goes forward by its note alone, never by
// bytes found at a place (found by the third):
//
//  0. the note keeps what was renamed aside, its size and digest, before
//     anything is moved;
//  1. what is under the name is moved beside, to the next of its own names
//     (cameSuffix), once it is closed and nobody wrote it in the last minute;
//     the note keeps its name, size and digest;
//  2. the registrations are read again; open, or in doubt, the last moved is
//     put back under the name, and it waits;
//  3. what was renamed aside, then each file moved, each as far as the note
//     keeps it, are joined into the file made beside (.ruki-new), flushed;
//     the note keeps the joining's size and digest;
//  4. it is given the name only if the name is free: else Claude Code wrote by
//     its name again, and the next closed turn moves that too;
//  5. once the file under the name begins with the joining, it never goes
//     back to step 1: what each part grew by since (an append under way) is
//     added at the end, one write each, the note kept right after; each part
//     goes once nobody holds it and it is exactly as far as the note keeps it.
func (s Shadow) together(n *note, name, aside, made string, keep func(note) error) (string, cutState, string, error) {
	id := sessionOf(n.File)
	// What was renamed aside is this conversation's file, as steps 4 to 6
	// check it.
	if _, aid, err := identity(aside); err != nil {
		return "wait", cutState{}, "what was set aside does not open", err
	} else if aid != n.Was.ID {
		return "wait", cutState{}, "what was set aside is another file now: look at " + aside, nil
	}
	save := func() error { return keep(*n) }
	if n.Join == nil {
		size, sum, err := fileDigest(aside)
		if err != nil {
			return "wait", cutState{}, "what was set aside does not read", err
		}
		n.Join = &joining{Aside: part{Size: size, Sum: sum}}
		if err := save(); err != nil {
			n.Join = nil
			return "wait", cutState{}, "its note could not be kept", err
		}
	}
	j := n.Join
	placed, err := s.holds(name, j.Size, j.Sum)
	if err != nil {
		return "wait", cutState{}, "it does not read", err
	}
	if placed {
		return s.joinEnds(n, name, aside, made, save)
	}
	// Not given the name yet: the files moved are those beside it. One the
	// note does not know was moved by a turn that stopped right after; one it
	// knows that is gone was put back under the name.
	came, err := moved(name)
	if err != nil {
		return "wait", cutState{}, "what was moved beside cannot be looked at", err
	}
	if known := j.knows(came); known != len(j.Moved) || len(came) != known {
		if err := j.learn(came); err != nil {
			return "wait", cutState{}, "what was moved beside does not read", err
		}
		if err := save(); err != nil {
			return "wait", cutState{}, "its note could not be kept", err
		}
	}
	nThere, err := there(name)
	if err != nil {
		return "wait", cutState{}, "it cannot be looked at", err
	}
	if nThere {
		// Step 1.
		if !s.Place {
			return "wait", cutState{}, "placing is off: nothing is put together", nil
		}
		if why := s.openNow().why(id); why != "" {
			return "wait", cutState{}, why, nil
		}
		info, _, err := identity(name)
		if err != nil {
			return "wait", cutState{}, "it does not open", err
		}
		if s.now().Sub(info.ModTime()) <= untouched {
			return "wait", cutState{}, whyTouched, nil
		}
		next := name + cameSuffix + strconv.Itoa(nextMoved(came))
		if err := renameFree(name, next); err != nil {
			return "wait", cutState{}, "what is under its name could not be moved beside", err
		}
		s.hook("aside-moved", n.File)
		size, sum, err := fileDigest(next)
		if err != nil {
			return "wait", cutState{}, "what was moved beside does not read", err
		}
		j.Moved = append(j.Moved, part{Name: filepath.Base(next), Size: size, Sum: sum})
		j.Size, j.Sum = 0, ""
		if err := save(); err != nil {
			return "wait", cutState{}, "its note could not be kept", err
		}
	}
	if len(j.Moved) == 0 {
		return "wait", cutState{}, "nothing under its name to put together", nil
	}
	// The name is free. What cannot go on now puts the last moved back under
	// it, so that Claude Code finds what it wrote there.
	back := func(why string, err error) (string, cutState, string, error) {
		_ = os.Remove(made)
		last := filepath.Join(filepath.Dir(name), j.Moved[len(j.Moved)-1].Name)
		perr := renameFree(last, name)
		switch {
		case perr == nil:
			j.Moved, j.Size, j.Sum = j.Moved[:len(j.Moved)-1], 0, ""
			return "wait", cutState{}, why, errors.Join(err, save())
		case errors.Is(perr, fs.ErrExist):
			return "wait", cutState{}, whyCameBack, err
		}
		return "wait", cutState{}, why + ": could not be put back under its name: " + name, errors.Join(err, perr)
	}
	// Step 2.
	if !s.Place {
		return back("placing is off: nothing is put together", nil)
	}
	if why := s.openNow().why(id); why != "" {
		return back(why, nil)
	}
	// Step 3.
	sum, size, at, err := joinInto(made, aside, name, j)
	if err != nil {
		return back("it could not be put together", err)
	}
	if err := os.Chtimes(made, at, at); err != nil {
		return back("it could not be put together", err)
	}
	j.Size, j.Sum = size, sum
	if err := save(); err != nil {
		return back("its note could not be kept", err)
	}
	s.hook("aside-join-made", n.File)
	// Step 4.
	if err := takeName(made, name, shadowFile{Sum: sum, Size: size}); err != nil {
		_ = os.Remove(made)
		if errors.Is(err, errPlaced) {
			return "wait", cutState{}, whyCameBack, nil
		}
		return back("it could not be given its name", err)
	}
	s.hook("aside-joined", n.File)
	return s.joinEnds(n, name, aside, made, save)
}

// joining is how far a putting together has gone, as its note keeps it.
type joining struct {
	// Aside is what was renamed aside, and Moved each file moved beside, in
	// order, each as far as it is put together.
	Aside part   `json:"aside"`
	Moved []part `json:"moved,omitempty"`
	// Size and Sum are the joining's, kept before it is given the name; zero
	// while there is none.
	Size int64  `json:"size,omitempty"`
	Sum  string `json:"sum,omitempty"`
	// More is an addition under way at the end of the file under the name.
	More *more `json:"more,omitempty"`
}

// part is one file put together: a file moved beside by its name, what was
// renamed aside with none; how far it is put together, and its digest so far.
type part struct {
	Name string `json:"name,omitempty"`
	Size int64  `json:"size"`
	Sum  string `json:"sum"`
}

// more is an addition at the end of the file under the name: of which part
// (0 what was renamed aside, k the k-th moved), up to what size of it, its
// digest up to there, the digest of the bytes added, and the file's size
// before.
type more struct {
	Part int    `json:"part"`
	To   int64  `json:"to"`
	Sum  string `json:"sum"`
	Own  string `json:"own"`
	At   int64  `json:"at"`
}

// knows counts the files of came that j knows, in its order.
func (j *joining) knows(came []string) int {
	k := 0
	for _, c := range came {
		if slices.ContainsFunc(j.Moved, func(p part) bool { return p.Name == filepath.Base(c) }) {
			k++
		}
	}
	return k
}

// learn makes j know the files of came: those it does not are learnt as they
// are now, after those it does; those gone, put back under the name, are
// forgotten. Never once the joining has the name.
func (j *joining) learn(came []string) error {
	var keep []part
	for _, p := range j.Moved {
		if slices.ContainsFunc(came, func(c string) bool { return filepath.Base(c) == p.Name }) {
			keep = append(keep, p)
		}
	}
	for _, c := range came {
		if slices.ContainsFunc(keep, func(p part) bool { return p.Name == filepath.Base(c) }) {
			continue
		}
		size, sum, err := fileDigest(c)
		if err != nil {
			return err
		}
		keep = append(keep, part{Name: filepath.Base(c), Size: size, Sum: sum})
	}
	j.Moved, j.Size, j.Sum = keep, 0, ""
	return nil
}

// cameSuffix begins the names of what Claude Code wrote by a file's name as it
// was set aside, moved beside to be put together with what was renamed aside:
// <session>.jsonl.ruki-came.1, .2, in the order they came.
const cameSuffix = ".ruki-came."

// moved are the files moved beside name, in the order they came.
func moved(name string) ([]string, error) {
	entries, err := os.ReadDir(filepath.Dir(name))
	if err != nil {
		return nil, err
	}
	type one struct {
		path string
		n    int
	}
	var out []one
	prefix := filepath.Base(name) + cameSuffix
	for _, e := range entries {
		rest, ok := strings.CutPrefix(e.Name(), prefix)
		if !ok {
			continue
		}
		if k, err := strconv.Atoi(rest); err == nil && k > 0 {
			out = append(out, one{filepath.Join(filepath.Dir(name), e.Name()), k})
		}
	}
	slices.SortFunc(out, func(a, b one) int { return a.n - b.n })
	paths := make([]string, len(out))
	for i, o := range out {
		paths[i] = o.path
	}
	return paths, nil
}

// nextMoved is the number of the next file moved beside, after came.
func nextMoved(came []string) int {
	k := 0
	for _, c := range came {
		if i := strings.LastIndex(c, cameSuffix); i >= 0 {
			if n, err := strconv.Atoi(c[i+len(cameSuffix):]); err == nil {
				k = max(k, n)
			}
		}
	}
	return k + 1
}

// fileDigest is the size and digest of the file at path, read sharing all.
func fileDigest(path string) (int64, string, error) {
	f, _, err := openShared(path)
	if err != nil {
		return 0, "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	n, err := io.Copy(h, f)
	return n, hex.EncodeToString(h.Sum(nil)), err
}

// prefixDigest is the digest of the first size bytes of f.
func prefixDigest(f *os.File, size int64) (string, error) {
	h := sha256.New()
	m, err := io.Copy(h, io.NewSectionReader(f, 0, size))
	if err == nil && m != size {
		err = io.ErrUnexpectedEOF
	}
	return hex.EncodeToString(h.Sum(nil)), err
}

// holds tells whether the file at name begins with the content of size and
// digest sum; never one of no size.
func (s Shadow) holds(name string, size int64, sum string) (bool, error) {
	if size == 0 {
		return false, nil
	}
	f, _, err := openShared(name)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil || info.Size() < size {
		return false, err
	}
	got, err := prefixDigest(f, size)
	return got == sum, err
}

// joinInto writes what was renamed aside, then each file moved, each as far as
// j keeps it and checked against its digest there, into a new file at made,
// flushed, sharing all. It returns its digest and size, and the latest time
// of the files moved.
func joinInto(made, aside, name string, j *joining) (string, int64, time.Time, error) {
	if err := os.Remove(made); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", 0, time.Time{}, err
	}
	out, err := createShared(made)
	if err != nil {
		return "", 0, time.Time{}, err
	}
	keep := false
	defer func() {
		_ = out.Close()
		if !keep {
			_ = os.Remove(made)
		}
	}()
	h := sha256.New()
	w := io.MultiWriter(out, h)
	var size int64
	var at time.Time
	for i, p := range j.parts() {
		path := aside
		if i > 0 {
			path = filepath.Join(filepath.Dir(name), p.Name)
		}
		f, _, err := openShared(path)
		if err != nil {
			return "", 0, at, err
		}
		info, err := f.Stat()
		if err == nil && i > 0 && info.ModTime().After(at) {
			at = info.ModTime()
		}
		part := sha256.New()
		var m int64
		if err == nil {
			m, err = io.Copy(io.MultiWriter(w, part), io.NewSectionReader(f, 0, p.Size))
		}
		_ = f.Close()
		if err == nil && (m != p.Size || hex.EncodeToString(part.Sum(nil)) != p.Sum) {
			err = fmt.Errorf("talk: %s is not what was noted of it: %w", path, errChangedSince)
		}
		if err != nil {
			return "", 0, at, err
		}
		size += m
	}
	if err := out.Sync(); err != nil {
		return "", 0, at, err
	}
	if err := out.Close(); err != nil {
		return "", 0, at, err
	}
	keep = true
	return hex.EncodeToString(h.Sum(nil)), size, at, nil
}

// parts are what was renamed aside, then each file moved: pointers into j.
func (j *joining) parts() []*part {
	out := []*part{&j.Aside}
	for i := range j.Moved {
		out = append(out, &j.Moved[i])
	}
	return out
}

// joinEnds ends a putting together whose joining has the name (step 5): what a
// part grew by since it was put together is added at the end of the file under
// the name, one write each, the note kept right after; then each part goes,
// the files moved first, once nobody holds it and it is exactly as far as the
// note keeps it.
func (s Shadow) joinEnds(n *note, name, aside, made string, save func() error) (string, cutState, string, error) {
	j := n.Join
	paths := []string{aside}
	for _, p := range j.Moved {
		paths = append(paths, filepath.Join(filepath.Dir(name), p.Name))
	}
	parts := j.parts()
	if j.More != nil {
		// An addition under way when a turn stopped: written, when the file
		// under the name has those bytes where they went, or at its end.
		m := j.More
		if m.Part < 0 || m.Part >= len(parts) {
			return "wait", cutState{}, "its note does not read", nil
		}
		done, err := endedWith(name, m.At, m.To-parts[m.Part].Size, m.Own)
		if err != nil {
			return "wait", cutState{}, "it does not read", err
		}
		if done {
			parts[m.Part].Size, parts[m.Part].Sum = m.To, m.Sum
		}
		j.More = nil
		if err := save(); err != nil {
			return "wait", cutState{}, "its note could not be kept", err
		}
	}
	for k, path := range paths {
		p := parts[k]
		f, _, err := openShared(path)
		if errors.Is(err, fs.ErrNotExist) {
			// Taken away already, once it was as far as it was put together.
			continue
		}
		if err != nil {
			return "wait", cutState{}, "what is beside it does not open", err
		}
		info, err := f.Stat()
		if err != nil || info.Size() == p.Size {
			_ = f.Close()
			if err != nil {
				return "wait", cutState{}, "what is beside it does not open", err
			}
			continue
		}
		if info.Size() < p.Size {
			_ = f.Close()
			return "wait", cutState{}, "shorter than when it was put together: look at " + path, nil
		}
		// Only what it grew by: the rest is put together already.
		if got, err := prefixDigest(f, p.Size); err != nil || got != p.Sum {
			_ = f.Close()
			return "wait", cutState{}, "not what was put together of it: look at " + path, err
		}
		extra := make([]byte, info.Size()-p.Size)
		_, err = f.ReadAt(extra, p.Size)
		whole, derr := prefixDigest(f, info.Size())
		_ = f.Close()
		if err != nil || derr != nil {
			return "wait", cutState{}, "what is beside it does not read", errors.Join(err, derr)
		}
		at, err := sizeOf(name)
		if err != nil {
			return "wait", cutState{}, "it does not open", err
		}
		j.More = &more{Part: k, To: info.Size(), Sum: whole, Own: sumBytes(extra), At: at}
		if err := save(); err != nil {
			j.More = nil
			return "wait", cutState{}, "its note could not be kept", err
		}
		if why, err := s.addMore(n, name, extra); why != "" || err != nil {
			return "wait", cutState{}, why, err
		}
		s.hook("aside-joined-more", n.File)
		p.Size, p.Sum, j.More = info.Size(), whole, nil
		if err := save(); err != nil {
			return "wait", cutState{}, "its note could not be kept", err
		}
	}
	for k := len(paths) - 1; k >= 0; k-- {
		err := takeAwayUnheld(paths[k], parts[k].Size, parts[k].Sum)
		switch {
		case err == nil, errors.Is(err, fs.ErrNotExist):
		case errors.Is(err, errHeld):
			return "wait", cutState{}, "written into as it was put together: it waits for the writer", nil
		case errors.Is(err, errChangedSince):
			return "wait", cutState{}, "written into as it was put together: added at the next turn", nil
		default:
			return "wait", cutState{}, "what is beside it could not be taken away", err
		}
	}
	_ = os.Remove(made)
	return "drop", cutState{}, whyCameBack + ": put together as Claude Code would have had it", nil
}

// sizeOf is the size of the file at path, opened sharing all.
func sizeOf(path string) (int64, error) {
	info, _, err := identity(path)
	if err != nil {
		return 0, err
	}
	return info.Size(), nil
}

// endedWith tells whether the file at name has length bytes of digest own at
// at, or at its end: an addition made before a turn stopped.
func endedWith(name string, at, length int64, own string) (bool, error) {
	f, _, err := openShared(name)
	if err != nil {
		return false, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return false, err
	}
	for _, from := range []int64{at, info.Size() - length} {
		if from < 0 || from+length > info.Size() {
			continue
		}
		h := sha256.New()
		if _, err := io.Copy(h, io.NewSectionReader(f, from, length)); err != nil {
			return false, err
		}
		if hex.EncodeToString(h.Sum(nil)) == own {
			return true, nil
		}
	}
	return false, nil
}

// addMore adds extra at the end of the file at name, once closed and nobody
// wrote it in the last minute: in one write, through a handle that shares all
// and adds at the end only, read back.
func (s Shadow) addMore(n *note, name string, extra []byte) (string, error) {
	if !s.Place {
		return "placing is off: nothing is put together", nil
	}
	if why := s.openNow().why(sessionOf(n.File)); why != "" {
		return why, nil
	}
	f, _, err := openAppend(name)
	if err != nil {
		return "it does not open", err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return "it does not open", err
	}
	if s.now().Sub(info.ModTime()) <= untouched {
		return whyTouched, nil
	}
	if err := f.Append(extra); err != nil {
		return "what was written as it was put together could not be added", err
	}
	if err := f.Sync(); err != nil {
		return "what was written as it was put together could not be added", err
	}
	got := make([]byte, len(extra))
	if _, err := f.ReadAt(got, info.Size()); err != nil || !bytes.Equal(got, extra) {
		return "what was written as it was put together could not be added", err
	}
	return "", nil
}

// errHeld is a file somebody holds open; errChangedSince one whose bytes are
// not what they were.
var (
	errHeld         = errors.New("talk: somebody holds it open")
	errChangedSince = errors.New("talk: it changed since it was read")
)

// sameBytes tells, as errChangedSince, a file f that is not of size and digest
// sum.
func sameBytes(f *os.File, size int64, sum string) error {
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if info.Size() != size {
		return errChangedSince
	}
	h := sha256.New()
	if _, err := io.Copy(h, io.NewSectionReader(f, 0, size)); err != nil {
		return err
	}
	if hex.EncodeToString(h.Sum(nil)) != sum {
		return errChangedSince
	}
	return nil
}

// forwardAside takes a note of a silent end set aside forward (research 76,
// going forward from a cut turn).
func (s Shadow) forwardAside(np *note, cut State, ix Index, keep func(note) error) (string, cutState, string, error) {
	n := *np
	known, ok := cut.Files[n.File]
	if ok && known.Sum == n.End && known.Size == n.Size && known.ID != n.Was.ID {
		return "kept", cutState{}, "", nil
	}
	if !ok || !sameCut(known, n.Was) {
		return "drop", cutState{}, "the cutter knows it otherwise now", nil
	}
	// The end is wanted only to make it (step 4): without its pieces, a file
	// renamed aside is put back.
	return s.goAside(np, TreeOf(n.File, ix.Pieces[n.File]).Chain(n.End), false, keep)
}

// pruneAside takes away what was set aside more than 30 days ago.
func (s Shadow) pruneAside(r *ShadowReport) {
	if s.AsideDir == "" {
		return
	}
	old := s.now().Add(-asideKept)
	// Taken away below the folder itself, never through a link that a folder
	// of it became since it was listed.
	dir, err := os.OpenRoot(s.AsideDir)
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	if err != nil {
		r.Problems = append(r.Problems, fmt.Sprintf("what was set aside: %v", err))
		return
	}
	defer func() { _ = dir.Close() }()
	err = fs.WalkDir(dir.FS(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !d.Type().IsRegular() {
			return nil //nolint:nilerr // what cannot be looked at is left for the next time
		}
		if info, err := d.Info(); err == nil && info.ModTime().Before(old) {
			if err := dir.Remove(filepath.FromSlash(p)); err != nil && len(r.Problems) < 100 {
				r.Problems = append(r.Problems, fmt.Sprintf("what was set aside: %v", err))
			}
		}
		return nil
	})
	if err != nil && len(r.Problems) < 100 {
		r.Problems = append(r.Problems, fmt.Sprintf("what was set aside: %v", err))
	}
}

// PutBackAside settles every file that a note at notesPath set aside, before a
// leave moves the notes away, which would leave it out of Claude Code's
// folder for good: renamed aside with nothing under its name, it is put back
// under it, as it was, never over a file; its name holding the end already
// (step 6 on), it is finished as a turn would finish it, what was renamed
// aside taken away once it is as noted, its tail kept in the folder of what
// is set aside beside the notes. One being put together with what Claude Code
// wrote by its name, or any other, is said with where it is: a turn must
// finish it first. projects tells Claude Code's projects folder, asked only
// when a note is of a file set aside.
func PutBackAside(notesPath string, projects func() (string, error)) error {
	ns, err := loadNotes(notesPath)
	if err != nil {
		return err
	}
	var aside []note
	for _, n := range ns.Files {
		if n.Kind == noteAside {
			aside = append(aside, n)
		}
	}
	if len(aside) == 0 {
		return nil
	}
	dir, err := projects()
	if err != nil {
		return err
	}
	s := Shadow{Projects: dir, AsideDir: filepath.Join(filepath.Dir(notesPath), "aside"), Place: true}
	var stuck []string
	for _, n := range aside {
		name := filepath.Join(dir, filepath.FromSlash(n.File))
		if why := s.settle(n, name); why != "" {
			stuck = append(stuck, why)
		}
	}
	if len(stuck) > 0 {
		return fmt.Errorf("talk: a turn must finish a file set aside first: %s", strings.Join(stuck, "; "))
	}
	return nil
}

// settle puts back, or finishes, the file of note n at name, or tells why not,
// with where it is.
func (s Shadow) settle(n note, name string) string {
	aside, made := name+asideSuffix, name+newSuffix
	came, err := moved(name)
	if err != nil {
		return fmt.Sprintf("%s: %v", name, err)
	}
	if n.Join != nil || len(came) > 0 {
		return name + ": what Claude Code wrote by its name is being put together with what was set aside (" + aside + ")"
	}
	aThere, err := there(aside)
	if err != nil {
		return fmt.Sprintf("%s: %v", aside, err)
	}
	if !aThere {
		_ = os.Remove(made)
		return ""
	}
	nThere, err := there(name)
	if err != nil {
		return fmt.Sprintf("%s: %v", name, err)
	}
	if !nThere {
		if err := renameFree(aside, name); err != nil {
			return fmt.Sprintf("%s: not put back under its name: %v", aside, err)
		}
		_ = os.Remove(made)
		return ""
	}
	if _, ok, err := s.endHere(name, n, nil); err != nil || !ok {
		return name + ": its name came back as it was set aside (" + aside + ")"
	}
	what, _, why, err := s.finishAside(n, name, aside, made, nil)
	if what != "finished" || why != "" || err != nil {
		return fmt.Sprintf("%s: %s %v", aside, why, err)
	}
	return ""
}
