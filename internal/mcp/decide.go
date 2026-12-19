package mcp

import (
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"slices"
	"strings"
)

// Base is what a server was when both sides were last alike: as it was
// declared, and as Claude Code had it once it was written. A build of it drops
// what it does not know, and says nothing: each side is held against its own,
// or a machine with an older one would take a field off the other's server.
type Base struct {
	Declared string `json:"declared"`
	Live     string `json:"live"`
}

// Look is one server as a turn sees it.
type Look struct {
	Name string
	Base *Base
	// Live and Declared are its two sides, nil for one that does not have it.
	Live, Declared *Form
	// LiveLeft and DeclaredLeft are why a side is none that can be held
	// against the other, "" when it is.
	LiveLeft, DeclaredLeft string
	// Conflict tells that two machines declared it apart: it has no value.
	Conflict bool
	// LiveAway and KeyAway tell that the file's, and the declared one, names a
	// key that is not kept here, and LiveElsewhere and DeclaredElsewhere that one
	// named there is kept for another place than that side's.
	LiveAway, KeyAway, LiveElsewhere, DeclaredElsewhere bool
	// Replaced tells that the file names a key that another took the place of.
	Replaced bool
	// Seen tells that the file's is as an earlier look saw it, and not the last.
	Seen bool
	// Asked is why it waited when several did for one another, "" for none: once
	// the others were answered for it waits still, alone as it is.
	Asked Why
	// Own tells that it is this machine's own, and halfway is what a write of it
	// that was cut was to write.
	Own     bool
	halfway *Form
}

// What is what a turn does of a server.
type What int

// The things a turn does.
const (
	// Nothing: they are as they were.
	Nothing What = iota
	// Remember: they are alike, and it was not remembered.
	Remember
	// Rewrite: alike, and the file's has a key in the open, or this program's form
	// of another machine, which gives none here: it is written again.
	Rewrite
	// Write and Remove bring the group's to the file.
	Write
	Remove
	// Capture and CaptureGone bring the file's to the group.
	Capture
	CaptureGone
	// Forget: neither has it any more.
	Forget
	// Wait: nothing is done, for the reason given.
	Wait
)

// Why is the reason something waits for, or is left.
type Why string

// The reasons. Those of the first group are the owner's to settle, and those of
// the second end by themselves, or with what is done elsewhere.
const (
	TwoOfOneName Why = "there is one here and another in the group, of one name"
	BothChanged  Why = "it changed here, and in the group too"
	WentBack     Why = "it went back to what it was before"
	Several      Why = "several went at once, or the only one"
	MadeAgain    Why = "the file was made again since it was last looked at"
	AnotherPlace Why = "its key is for another address or command"

	InConflict Why = "two machines changed it apart"
	NoKeyYet   Why = "its key has not come to this machine"
	NoProgram  Why = "its program is not found on the PATH of this machine"
	LeftAsItIs Why = "it is left as it is"
	TooOften   Why = "something writes it back each time"
	Refused    Why = "Claude Code did not take it"
	HereOnly   Why = "it is this machine's own"
)

// Asks tells whether the owner's word settles it.
func (w Why) Asks() bool {
	switch w {
	case TwoOfOneName, BothChanged, WentBack, Several, MadeAgain, AnotherPlace, TooOften, Refused, HereOnly:
		return true
	}
	return false
}

// Decide is the table of design 54: what is done of one server, by what was
// last alike and what each side has. What it returns holds for the declared
// side as Meeting gives it, which is what it is held against.
func (l Look) Decide() (What, Why) {
	switch {
	case l.Conflict:
		return Wait, InConflict
	case l.LiveLeft != "" || l.DeclaredLeft != "":
		return Wait, LeftAsItIs
	case l.Live == nil && l.Declared == nil:
		if l.Base != nil {
			return Forget, ""
		}
		return Nothing, ""
	}
	switch {
	case l.Live == nil:
		switch {
		case l.Base == nil:
			return l.write()
		case l.Declared.Shape == l.Base.Declared:
			return CaptureGone, ""
		}
		return Wait, BothChanged
	case l.Declared == nil:
		switch {
		case l.Base == nil:
			return l.capture()
		case l.Live.Shape == l.Base.Live:
			return Remove, ""
		}
		return Wait, BothChanged
	}
	asBefore := l.Base != nil && l.Live.Shape == l.Base.Live && l.Declared.Shape == l.Base.Declared
	switch {
	case asBefore || l.Live.Shape == l.Declared.Shape:
		switch {
		case l.LiveElsewhere:
			return Wait, AnotherPlace
		case l.LiveAway:
			return Wait, NoKeyYet
		case l.Live.Open || l.Live.Foreign:
			return Rewrite, ""
		case !asBefore:
			return Remember, ""
		}
		return Nothing, ""
	case l.KeyAway || l.Declared.Has(Old):
		// A key that is not here is not another than the one that is: which of
		// the two it is will be known once it comes.
		return Wait, NoKeyYet
	case l.Base == nil:
		return Wait, TwoOfOneName
	case l.Live.Shape == l.Base.Live:
		return l.write()
	case l.Declared.Shape == l.Base.Declared:
		return l.capture()
	}
	return Wait, BothChanged
}

func (l Look) write() (What, Why) {
	switch {
	case l.KeyAway || l.Declared.Has(Old):
		return Wait, NoKeyYet
	case l.DeclaredElsewhere:
		return Wait, AnotherPlace
	}
	return Write, ""
}

func (l Look) capture() (What, Why) {
	switch {
	case l.LiveAway:
		return Wait, NoKeyYet // published, it would name a key that nobody has
	case l.Replaced:
		return Wait, WentBack
	case l.LiveElsewhere:
		return Wait, AnotherPlace
	}
	return Capture, ""
}

// Step is what a turn does of a server, and why when it waits.
type Step struct {
	Look
	What What
	Why  Why
}

// Plan is what a turn does of all of them, in the order of their names. again
// tells that the file was made again since the last look.
func Plan(looks []Look, again bool) []Step {
	out := make([]Step, 0, len(looks))
	gone, back, here := 0, 0, 0
	for _, l := range looks {
		s := Step{Look: l}
		s.What, s.Why = l.Decide()
		out = append(out, s)
		if l.Live != nil || l.LiveLeft != "" {
			here++
		}
		switch {
		case s.What == CaptureGone:
			gone++
		case s.What == Capture && l.Seen:
			back++
		}
	}
	for i := range out {
		s := &out[i]
		switch {
		case s.What != Capture && s.What != CaptureGone:
		case again:
			s.What, s.Why = Wait, MadeAgain
		case s.What == CaptureGone && (gone > 1 || here == 0 || s.Asked == Several):
			s.What, s.Why = Wait, Several
		case s.What == Capture && s.Seen && (back > 1 || s.Asked == WentBack):
			s.What, s.Why = Wait, WentBack
		}
	}
	slices.SortFunc(out, func(a, b Step) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// Code names what waits of a server in the profile, as it is now: the owner's
// answer gives it, and is for that alone. It changes when either side does.
func (s Step) Code(profile string) string {
	parts := []string{profile, s.Name, string(s.Why), shapeOf(s.Live, s.LiveLeft), shapeOf(s.Declared, s.DeclaredLeft)}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:4])
}

func shapeOf(f *Form, why string) string {
	if f == nil {
		return why
	}
	// A key in the open that is kept under no id has one mark for any value:
	// which field it is in is told, and the value is in no code.
	return f.Shape + "\x00" + strings.Join(slices.Sorted(maps.Keys(f.values)), " ")
}
