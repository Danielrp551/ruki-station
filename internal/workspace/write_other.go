//go:build !windows

package workspace

import "os"

// keepWritersOut returns f: no system but Windows keeps writers out (see
// guard, which tells a change by the file's size and time instead).
func keepWritersOut(f *os.File) (*os.File, error) { return f, nil }

// busy returns err: no system but Windows refuses for a file another
// program has open.
func busy(err error) error { return err }

// refusal returns err: a replacement or removal refused here is not this
// writer's own hold of the file, which no system but Windows minds.
func refusal(_ *os.File, err error) error { return err }

// diskName returns base: names are told by their case here (macOS, whose
// names are not, is not handled yet).
func diskName(_ *os.File, base string) string { return base }

// protect keeps nothing more: a file's mode is the temp's (Writer.temp).
func protect(*os.Root, string, *os.File) (func(bool) error, error) {
	return func(bool) error { return nil }, nil
}
