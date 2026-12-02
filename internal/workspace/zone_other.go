//go:build !windows

package workspace

import "os"

// zoneOf returns no zone: only Windows keeps one (zone.go).
func zoneOf(*os.File) (int, error) { return zoneNone, nil }

// mark writes no zone: only Windows keeps one (zone.go).
func mark(*os.File, int) error { return nil }
