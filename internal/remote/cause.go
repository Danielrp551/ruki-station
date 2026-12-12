package remote

import (
	"errors"
	"net"
)

// The causes a failed cycle may be said to have had, for a person who is not
// shown its error: that may hold a path, or any text a service answered.
const (
	ClockOff = "clock"  // the service refuses requests by this machine's time
	BadKey   = "key"    // it refuses the access key
	NoDisk   = "disk"   // the disk is full
	NoRemote = "remote" // the remote was not reached, or did not answer
)

// Cause names what err most likely comes from, "" when it is none of those.
func Cause(err error) string {
	var a *answer
	var n net.Error
	switch {
	case err == nil:
		return ""
	case errors.As(err, &a) && a.code == "RequestTimeTooSkewed":
		return ClockOff
	case KeyRefused(err):
		return BadKey
	case diskFull(err):
		return NoDisk
	case errors.Is(err, ErrUnavailable), errors.As(err, &n):
		return NoRemote
	}
	return ""
}
