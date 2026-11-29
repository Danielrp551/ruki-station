//go:build !windows

package migrate

// scheduledTasks reads no scheduler outside Windows yet: cron and launchd keep
// their jobs in forms of their own, left for when the tool is used there.
func scheduledTasks() (map[string][]taskAction, error) { return nil, nil }
