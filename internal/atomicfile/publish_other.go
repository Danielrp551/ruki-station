//go:build !windows && !linux && !darwin

package atomicfile

// publish gives temp the name with a hard link, the one operation that
// refuses a name already taken on every system.
func publish(temp, name string) error { return publishByLink(temp, name) }
