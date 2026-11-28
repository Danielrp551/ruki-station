package migrate

import (
	"sort"
	"strings"

	"github.com/Danielrp551/ruki-station/internal/proc"
)

// Busy is a process working inside a folder that is to move.
type Busy struct {
	proc.Process
	// Launcher marks a process ruki-station itself runs under: the terminal
	// it was started from, or the shell or session behind that.
	Launcher bool `json:",omitempty"`
}

// Advice says what to do about the process.
func (b Busy) Advice() string {
	ps := isPowerShell(b.Name)
	switch {
	case b.Launcher && ps:
		return "it is the terminal ruki-station runs in; start it from a new terminal opened outside the folder. In PowerShell cd does not move the process: [Environment]::CurrentDirectory = 'C:\\' does"
	case b.Launcher:
		return "it is the terminal ruki-station runs in; start it from a terminal whose folder is outside"
	case ps:
		return "close it, or run [Environment]::CurrentDirectory = 'C:\\' in it; in PowerShell cd does not move the process"
	}
	return "close it or move it out of the folder"
}

func isPowerShell(name string) bool {
	switch strings.ToLower(name) {
	case "powershell.exe", "pwsh.exe", "pwsh", "powershell":
		return true
	}
	return false
}

// busyIn returns the processes working inside dir, except those in skip,
// with the ones ruki-station runs under first.
func busyIn(dir string, skip map[int]bool) ([]Busy, error) {
	snap, err := proc.Take()
	if err != nil {
		return nil, err
	}
	launchers := map[int]bool{}
	for _, a := range snap.Ancestors() {
		launchers[a.PID] = true
	}
	var out []Busy
	for _, pr := range snap.WorkingIn(dir) {
		if !skip[pr.PID] {
			out = append(out, Busy{Process: pr, Launcher: launchers[pr.PID]})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Launcher && !out[j].Launcher })
	return out, nil
}
