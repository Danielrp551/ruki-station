//go:build !windows

package main

import "time"

// startTalkTurn does nothing more where no scheduled task runs the turn: the
// next one takes the note (research 79).
func startTalkTurn(time.Duration) error { return nil }
