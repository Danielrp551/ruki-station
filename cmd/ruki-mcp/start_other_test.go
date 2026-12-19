//go:build !windows

package main

import "syscall"

func alive(pid int) bool { return syscall.Kill(pid, 0) == nil }

// helped has no part here: who starts a helper is not told off Windows.
func helped(string) int { return 9 }
