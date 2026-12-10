package aiconfig

import "golang.org/x/sys/windows"

// shortName is path's 8.3 name, as C:\Users\DANIEL~1, which some files
// spell instead of the long one; path when Windows gives none.
func shortName(path string) string {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return path
	}
	var buf [windows.MAX_LONG_PATH]uint16
	n, err := windows.GetShortPathName(p, &buf[0], windows.MAX_LONG_PATH)
	if err != nil || n == 0 || int(n) > len(buf) {
		return path
	}
	return windows.UTF16ToString(buf[:n])
}
