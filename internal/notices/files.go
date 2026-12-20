package notices

import (
	"fmt"
	"regexp"
	"strings"
)

// lookFiles is the command that looks at them.
const lookFiles = "ruki-station config files"

// Files are some files that the profiles carry, as their CLAUDE.md and their
// agents, by name, and what is said of them.
type Files struct {
	// Asks wait for the owner's word.
	Asks []string
	// Came are those that came from another machine since it was last said, Runs
	// those of them, or changed there, that may have programs run, Changed those
	// changed there, Went those taken out here as they were there, and Gone those
	// that go from the other machines as they were deleted here.
	Came, Runs, Changed, Went, Gone []string
}

// waiting is what is said of them until it is settled.
func (f Files) waiting() []string {
	if len(f.Asks) == 0 {
		return nil
	}
	return []string{filesAre(f.Asks, "waits for a word", "wait for a word")}
}

// told is what is said of them once.
func (f Files) told() []string {
	var out []string
	say := func(names []string, one, more string) {
		if len(names) > 0 {
			out = append(out, filesAre(names, one, more))
		}
	}
	say(f.Runs, "came from another machine, and may have programs run on this one", "came from another machine, and may have programs run on this one")
	say(f.Came, "came from another machine", "came from another machine")
	say(f.Changed, "was changed on another machine, and so here", "were changed on another machine, and so here")
	say(f.Went, "was taken out here, as on another machine, and is kept aside", "were taken out here, as on another machine, and are kept aside")
	say(f.Gone, "goes from your other machines, as it was deleted here", "go from your other machines, as they were deleted here")
	return out
}

func filesAre(names []string, one, more string) string {
	if len(names) == 1 {
		return fmt.Sprintf("a file of the profiles %s: %s", one, fileNames(names))
	}
	return fmt.Sprintf("%d files of the profiles %s: %s", len(names), more, fileNames(names))
}

// plainFile is a file's name that may be said: any other is somebody's text.
var plainFile = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,63}$`)

func fileNames(all []string) string {
	const most = 5
	var said []string
	for _, n := range all {
		if plainFile.MatchString(n) && len(said) < most {
			said = append(said, n)
		}
	}
	if more := len(all) - len(said); more > 0 && len(said) > 0 {
		return fmt.Sprintf("%s and %d more", strings.Join(said, ", "), more)
	} else if more > 0 {
		return "with names that are not plain"
	}
	return strings.Join(said, ", ")
}
