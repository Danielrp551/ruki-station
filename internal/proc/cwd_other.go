//go:build !linux && !(windows && (amd64 || arm64))

package proc

func list() ([]Process, error) { return nil, ErrUnsupported }
