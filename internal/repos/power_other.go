//go:build !windows

package repos

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// OnBattery tells whether this machine runs on its battery now: on Linux, by
// the power supplies the kernel lists, a battery and no mains online; on
// other systems it is not known here, and taken for no (no scheduled task
// runs a turn by itself there).
func OnBattery() bool {
	if runtime.GOOS != "linux" {
		return false
	}
	supplies, err := filepath.Glob("/sys/class/power_supply/*")
	if err != nil {
		return false
	}
	battery, mains := false, false
	for _, s := range supplies {
		kind, _ := os.ReadFile(filepath.Join(s, "type"))
		switch strings.TrimSpace(string(kind)) {
		case "Battery":
			battery = true
		case "Mains", "USB":
			if online, _ := os.ReadFile(filepath.Join(s, "online")); strings.TrimSpace(string(online)) == "1" {
				mains = true
			}
		}
	}
	return battery && !mains
}

// Metered tells whether the connection costs by what it carries: not known
// here, and taken for no.
func Metered() bool { return false }
