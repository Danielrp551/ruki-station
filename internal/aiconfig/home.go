package aiconfig

import (
	"strings"

	"github.com/Danielrp551/ruki-station/internal/hometoken"
)

// Home is a machine's home folder, as settings spell it: its long name and,
// when Windows gives it one, its 8.3 name.
type Home struct{ long, short string }

// HomeOf returns the home at path.
func HomeOf(path string) Home { return Home{long: path, short: shortName(path)} }

// Tokenize writes every reference to the home in text, JSON, as the
// sentinel, as adoption does: the 8.3 name first, since '~' ends a folder's
// name for pathspell and the long name, were it the short one's stem, would
// claim part of it.
func (h Home) Tokenize(text string) string {
	if h.short != "" && !strings.EqualFold(h.short, h.long) {
		text, _ = Tokenize(text, h.short)
	}
	text, _ = Tokenize(text, h.long)
	return text
}

// Render writes the home's long name back where text, JSON, has the
// sentinel.
func (h Home) Render(text string) string { return Render(text, h.long) }

// HoldsSentinel tells whether text holds the sentinel's name, which a
// rendering would read as the home.
func HoldsSentinel(text string) bool { return hometoken.Holds(text) }
