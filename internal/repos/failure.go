package repos

import (
	"strings"
	"time"
)

// Failure is why a clone could not be made, told apart by what a retry may
// do (design 83, "How a clone is made"): the network, or the time, may let
// the next one make it; no account here that reads it, a folder in the way,
// a checkout this system refuses never will by themselves, and are said
// with what to do.
type Failure string

const (
	// FailNetwork is the network: tried again later.
	FailNetwork Failure = "network"
	// FailTime is a clone that did not end in the time it had: tried again
	// once more by the scheduled turn, then left for repos clone.
	FailTime Failure = "time"
	// FailAccess is no account here that reads it: the remote answers as
	// GitHub does for a private repository it is not shown (401, 403 or
	// 404), or the credential helper had none to give without asking.
	FailAccess Failure = "access"
	// FailSSO is an account that may read it, but whose organization wants
	// it authorized for single sign-on first.
	FailSSO Failure = "sso"
	// FailDisk is the disk's floor.
	FailDisk Failure = "disk"
	// FailPath is something at its path, or on the way to it.
	FailPath Failure = "path"
	// FailCheckout is a checkout that failed: a name or a path this system
	// refuses.
	FailCheckout Failure = "checkout"
	// FailOther is anything else: tried again later.
	FailOther Failure = "other"
	// FailStopped is a clone a person stopped: nothing is remembered of it.
	FailStopped Failure = "stopped"
)

// classify tells a failed clone's kind by what git said.
func classify(stderr string, timedOut bool) Failure {
	s := strings.ToLower(stderr)
	has := func(words ...string) bool {
		for _, w := range words {
			if strings.Contains(s, w) {
				return true
			}
		}
		return false
	}
	switch {
	case timedOut:
		return FailTime
	case has("saml", "single sign-on", "sso "):
		return FailSSO
	case has("authentication failed", "could not read username", "could not read password", "terminal prompts disabled",
		"error: 401", "error: 403", "error: 404", "repository not found", "' not found", "permission to", "access denied",
		"invalid username or password", "denied to"):
		return FailAccess
	case has("could not resolve", "failed to connect", "couldn't connect", "connection refused", "connection reset",
		"timed out", "early eof", "rpc failed", "hung up", "ssl", "tls", "certificate", "proxy", "network", "error: 5",
		"transfer closed", "unable to access"):
		return FailNetwork
	}
	return FailOther
}

// again tells whether the scheduled turn tries a clone that failed so
// again now. What a retry may make is tried, a little later each time, at
// most a day apart; the rest waits for repos clone, in the owner's console.
func (t Try) again(now time.Time) bool {
	wait := time.Hour << min(max(t.Count-1, 0), 5)
	wait = min(wait, 24*time.Hour)
	late := now.Sub(time.Unix(t.At, 0)) >= wait
	switch t.Kind {
	case FailNetwork, FailOther:
		return late
	case FailTime:
		return t.Count < 2 && late
	case FailDisk:
		return true // the floor is looked at before each clone
	}
	return false
}

// Said is a person's words for a kind of failure.
func (f Failure) Said() string {
	switch f {
	case FailNetwork:
		return "the network failed: it is tried again later"
	case FailTime:
		return "it did not end in its time"
	case FailAccess:
		return "no account here reads it"
	case FailSSO:
		return "its organization wants the account authorized for single sign-on first"
	case FailDisk:
		return "the disk's floor keeps it out"
	case FailPath:
		return "something is in the way of its folder"
	case FailCheckout:
		return "its files could not be written here"
	case FailStopped:
		return "it was stopped"
	}
	return "it failed"
}
