package carried

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/Danielrp551/ruki-station/internal/merge"
	"github.com/Danielrp551/ruki-station/internal/skills"
)

// What is to be done of a file.
type What int

// The steps. Publish and Drop are the group's side, Write and Remove the
// profile's, and PutBack the group's root, which lost it.
const (
	Nothing What = iota
	// Remember: both sides are alike, and were not known to be. Forget: neither
	// has it any more.
	Remember
	Forget
	// Publish gives the group what is here, and Drop takes out of it what is here
	// no more.
	Publish
	Drop
	// Write puts here what the group has, and Remove takes away what it has no
	// more.
	Write
	Remove
	// PutBack writes in the root again what it lost with nobody deleting it.
	PutBack
	// Wait is for the owner's word, Later for a next turn, and Leave for what is
	// not kept alike.
	Wait
	Later
	Leave
)

// Why is why a file waits, or is left.
type Why string

// The reasons to wait for the owner's word.
const (
	// Both: it changed here and in the group, or was there on both sides, not the
	// same, when they first met.
	Both Why = "it is not the same here and in the group, and which of the two is right is not known"
	// InConflict: two machines changed the same lines, and the group holds both.
	InConflict Why = "two machines changed the same lines, and the group holds both texts in one"
	// Secret: it holds what looks like a credential. Refused: the group's own scan
	// would hold it at every cycle.
	Secret  Why = "it holds what looks like a secret, and does not leave this machine unasked"
	Refused Why = "it would never be sent"
	// Damaged: a side has it empty, or as no text, where it was one.
	Damaged Why = "one side has it empty, or as no text, as a file that a power cut left"
	// ManyGone and ManyWent: too many went at once to be somebody's doing, or all.
	ManyGone Why = "it is gone from here with others at once, or was the only one"
	ManyWent Why = "it is gone from the group with others at once, or was the only one"
	// Arrived: this machine asks first about what may run something.
	Arrived Why = "it came from the group, may have programs run, and this machine asks first"
)

// The reasons to leave a file for now, or for good.
const (
	BeingWritten Why = "it is being written"
	JustGone     Why = "it is gone since a moment"
	Unsent       Why = "its change in the group's folder is still to be sent"
	OnItsWay     Why = "its deletion is still to be sent"
	Lost         Why = "the group's folder lost it, and it is put back there"
	Link         Why = "it is a link, or is below one"
	Unread       Why = "it does not read"
	TooLarge     Why = "it is larger than a file that is carried may be"
	NoText       Why = "it is no text"
	TwoNames     Why = "two names differ only in their capitals"
	Copy         Why = "it is another version of a file, which two machines changed at once"
	KeptApart    Why = "each side keeps its own, at your word"
)

// decide says what becomes of a file, from the digest of what the profile and the
// group have, "" for none, and of what both had the last time, "" for not known.
// What is there on one side alone, with nothing known of it, never came to the
// other: it is not taken for deleted. A change wins over a deletion, as nothing is
// lost by it.
func decide(live, group, base string) What {
	switch {
	case live == "" && group == "" && base == "":
		return Nothing
	case live == "" && group == "":
		return Forget
	case live == group && base == live:
		return Nothing
	case live == group:
		return Remember
	case live == "" && base == group:
		return Drop
	case live == "":
		return Write
	case group == "" && base == live:
		return Remove
	case group == "":
		return Publish
	case base == live:
		return Write
	case base == group:
		return Publish
	}
	return Wait
}

func sumOf(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// isText tells whether data is a text: all that is carried is.
func isText(data []byte) bool { return utf8.Valid(data) && bytes.IndexByte(data, 0) < 0 }

// mark is how the group begins a conflict in a text: another's marks in one that
// tells of merges are its own.
var mark = regexp.MustCompile(`(?m)^<<<<<<< content [0-9a-f]{8}`)

func inConflict(data []byte) bool { return mark.Match(merge.StripBOM(data)) }

// runs tells whether the file at rel, below its profile, may have programs run
// with no question.
func runs(rel string, data []byte) bool {
	switch first, _, _ := strings.Cut(rel, "/"); first {
	case "workflows":
		return true
	case "commands", "agents":
		return skills.RunsPrograms(data, "mcpservers", "permissionmode")
	}
	return false
}
