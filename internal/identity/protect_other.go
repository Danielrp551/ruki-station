//go:build !windows

package identity

import (
	"bytes"
	"fmt"
	"io/fs"
)

// protection names how this system keeps an identity's secret: in the file,
// which only its owner may read.
const protection = "file"

func protect(secret []byte) ([]byte, error) { return bytes.Clone(secret), nil }

func unprotect(sealed []byte) ([]byte, error) { return bytes.Clone(sealed), nil }

// protectFor and unprotectFor keep a secret for purpose as the identity's is
// kept: in a file only its owner may read.
func protectFor(_ string, secret []byte) ([]byte, error) { return bytes.Clone(secret), nil }

func unprotectFor(_ string, sealed []byte) ([]byte, error) { return bytes.Clone(sealed), nil }

// checkPermissions refuses an identity anyone but its owner can read or
// write, as ssh refuses such a private key.
func checkPermissions(path string, info fs.FileInfo) error {
	if perm := info.Mode().Perm(); perm&0o077 != 0 {
		return fmt.Errorf("identity: %s can be read or written by others (%v); only its owner may: chmod 600 %s", path, perm, path)
	}
	return nil
}
