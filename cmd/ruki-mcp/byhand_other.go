//go:build !windows

package main

// byClaudeCode cannot be told here: both go through a shell that Claude Code
// starts. So a Claude Code under a session gets no keys, and its servers are
// seen to fail.
func byClaudeCode() bool { return false }
