package atomicfile

import (
	"errors"
	"io/fs"
	"os"
)

// Reason is the system's reason alone, when err has one: with the name of a
// temporary file in it, the same fault is another text each time, and a log that
// says what changed says it each time.
func Reason(err error) error {
	var path *fs.PathError
	var link *os.LinkError
	switch {
	case errors.As(err, &path):
		return path.Err
	case errors.As(err, &link):
		return link.Err
	}
	return err
}
