package apply

import (
	"os"

	"golang.org/x/sys/windows"
)

// names is how many names the open file has: its hard links.
func names(f *os.File) (uint32, error) {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &info); err != nil {
		return 0, err
	}
	return info.NumberOfLinks, nil
}
