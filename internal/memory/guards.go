package memory

import (
	"bytes"
	"fmt"
	"unicode/utf8"
)

// Guards are what a file must pass before it is published, so that damage
// on one machine is not copied to every other. A refused file stays as it
// is on this machine and is reported; nothing is lost by refusing.
type Guards struct {
	// MaxShrink refuses a file that lost more than this share of its bytes
	// since the version last agreed on, as a file truncated by a crash or
	// emptied by mistake would. 0.5 refuses one that lost more than half.
	MaxShrink float64
	// ShrinkFloor is the size below which a file is not checked for
	// shrinking: a short note cut to a word is an edit, not damage.
	ShrinkFloor int
}

// DefaultGuards are the guards used when the person sets none: refuse a
// file of a kilobyte or more that lost more than half of itself.
func DefaultGuards() Guards { return Guards{MaxShrink: 0.5, ShrinkFloor: 1024} }

// zeroRun is the shortest run of NUL bytes taken for a write that did not
// land, wherever it falls in a file.
const zeroRun = 16

var zeros = make([]byte, zeroRun)

// Check returns why next may not be published over previous, the version
// last agreed on (nil when there was none), or nil when it may.
//
// Memory is text, and a file that is not UTF-8 is damaged. So is one a power
// loss cut, which holds zeros where the write did not land: a configuration
// file of another tool on the machine measured was nothing but zeros. Text
// can hold a NUL on purpose, though: a memory on that machine quotes the Exif
// signature, "Exif" and two NUL bytes, and was once taken for damage here and
// never published. So only the marks of a lost write are refused: zeros at
// the end, where they run when the write ended there, or a run of sixteen or
// more anywhere. Text that quotes binary quotes a few bytes; a lost write
// leaves a run as long as itself.
func (g Guards) Check(previous, next []byte) error {
	switch {
	case len(next) > 0 && next[len(next)-1] == 0, bytes.Contains(next, zeros):
		return fmt.Errorf("it holds NUL bytes, as a file cut by a power loss does")
	case !utf8.Valid(next):
		return fmt.Errorf("it is not UTF-8 text")
	case len(bytes.TrimSpace(previous)) > 0 && len(bytes.TrimSpace(next)) == 0:
		// Found by the independent review: most memory files are under the
		// shrink floor, and a power cut often leaves a file empty. Emptying a
		// memory is not an edit Claude Code makes; deleting it is.
		return fmt.Errorf("it became empty, as a file cut by a power loss often does")
	case previous != nil && len(previous) >= g.ShrinkFloor && float64(len(next)) < float64(len(previous))*(1-g.MaxShrink):
		return fmt.Errorf("it shrank from %d to %d bytes, more than %.0f%% of it", len(previous), len(next), g.MaxShrink*100)
	}
	return nil
}
