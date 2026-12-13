package plugins

import "golang.org/x/sys/windows"

// far tells whether a drive, "C:", is one of the network: to look at what is
// on it would reach for it.
func far(volume string) bool {
	root, err := windows.UTF16PtrFromString(volume + `\`)
	return err != nil || windows.GetDriveType(root) == windows.DRIVE_REMOTE
}
