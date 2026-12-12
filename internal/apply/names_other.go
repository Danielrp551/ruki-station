//go:build !windows

package apply

import (
	"errors"
	"os"
	"syscall"
)

// names is how many names the open file has: its hard links.
func names(f *os.File) (uint32, error) {
	info, err := f.Stat()
	if err != nil {
		return 0, err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, errors.New("the system does not say how many names it has")
	}
	return uint32(st.Nlink), nil //nolint:unconvert,gosec // uint16 on some systems, uint64 on others; a count of names
}
