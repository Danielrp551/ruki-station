//go:build !windows

package claudestate

import (
	"io/fs"
	"time"
)

// createdAt is when the file of info was made: not told here (a change of
// its inode's time is no making).
func createdAt(fs.FileInfo) (time.Time, bool) { return time.Time{}, false }
