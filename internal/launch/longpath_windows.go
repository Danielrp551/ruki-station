package launch

import "golang.org/x/sys/windows"

// longPath is path with its 8.3 short names made long, or path as it is when
// Windows cannot say (design 34, finding 4).
func longPath(path string) string {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return path
	}
	buf := make([]uint16, 1024)
	for {
		n, err := windows.GetLongPathName(p, &buf[0], uint32(len(buf))) //nolint:gosec // G115: a path buffer holds at most 32,767 units.
		if err != nil || n == 0 {
			return path
		}
		if int(n) < len(buf) {
			return windows.UTF16ToString(buf[:n])
		}
		buf = make([]uint16, n)
	}
}
