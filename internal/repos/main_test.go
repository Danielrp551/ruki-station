package repos

import (
	"fmt"
	"os"
	"slices"
	"strconv"
	"testing"
	"time"
)

// The test binary is also the programs git is given in the lab: its askpass,
// which fails at once as this program's does, writing that it was asked, and
// a credential helper that hangs, writing its process id, so that a test can
// see that a time out ends it with git.
const (
	askedEnv  = "RUKI_TEST_ASKED"
	helperEnv = "RUKI_TEST_HELPER"
	slowEnv   = "RUKI_TEST_SLOW_GIT"
)

func TestMain(m *testing.M) {
	// A git that never answers in time, for a scan's deadline.
	if os.Getenv(slowEnv) != "" {
		time.Sleep(5 * time.Minute)
		os.Exit(1)
	}
	if dir := os.Getenv(helperEnv); dir != "" && len(os.Args) > 1 && slices.Contains([]string{"get", "store", "erase"}, os.Args[1]) {
		if os.Args[1] == "get" {
			_ = os.WriteFile(fmt.Sprintf("%s/helper-%d.pid", dir, os.Getpid()), []byte(strconv.Itoa(os.Getpid())), 0o600)
			time.Sleep(2 * time.Minute)
		}
		os.Exit(0)
	}
	if os.Getenv(AskpassEnv) != "" {
		if file := os.Getenv(askedEnv); file != "" {
			if f, err := os.OpenFile(file, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
				fmt.Fprintln(f, os.Args[1:])
				_ = f.Close()
			}
		}
		os.Exit(1)
	}
	os.Exit(m.Run())
}
