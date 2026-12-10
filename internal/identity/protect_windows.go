//go:build windows

package identity

import (
	"bytes"
	"fmt"
	"io/fs"
	"unsafe"

	"golang.org/x/sys/windows"
)

// protection names how this system keeps an identity's secret.
const protection = "dpapi"

// entropy is mixed into every secret this program seals, so another program
// running as the same user that asks DPAPI to open the blob is refused unless
// it knows it too. It is not a secret; it keeps others from opening by
// accident what is not theirs.
var entropy = []byte(identityEntropy)

// identityEntropy is the identity's entropy, and purposeEntropyPrefix starts
// each kept secret's (a remote's secret, a serve key): no DPAPI blob can be a
// golden, so the bytes as used are pinned by digest instead, in
// names_windows_test.go (design 31, C4).
const (
	identityEntropy      = "ruki-station/v1/identity"
	purposeEntropyPrefix = "ruki-station/v1/secret/"
)

// description is stored in the clear beside the sealed secret.
const description = "Ruki Station machine identity"

func protect(secret []byte) ([]byte, error) { return protectWith(secret, entropy) }

func unprotect(sealed []byte) ([]byte, error) { return unprotectWith(sealed, entropy) }

// purposeEntropy is the entropy a secret kept for purpose is sealed with.
func purposeEntropy(purpose string) []byte { return []byte(purposeEntropyPrefix + purpose) }

// protectFor and unprotectFor seal a secret kept for purpose, with entropy
// of its own, so a secret sealed for one purpose is never opened as another
// or as the identity.
func protectFor(purpose string, secret []byte) ([]byte, error) {
	return protectDescribed(secret, purposeEntropy(purpose), "Ruki Station secret: "+purpose)
}

func unprotectFor(purpose string, sealed []byte) ([]byte, error) {
	return unprotectWith(sealed, purposeEntropy(purpose))
}

// protectWith seals secret with CryptProtectData for the current user. The
// machine-wide flag is not set: any user of the computer could open it then.
func protectWith(secret, extra []byte) ([]byte, error) {
	return protectDescribed(secret, extra, description)
}

// protectDescribed is protectWith with the description stored beside the
// sealed secret.
func protectDescribed(secret, extra []byte, description string) ([]byte, error) {
	in, ent := blob(secret), blob(extra)
	desc, err := windows.UTF16PtrFromString(description)
	if err != nil {
		return nil, err
	}
	var out windows.DataBlob
	if err := windows.CryptProtectData(&in, desc, &ent, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out); err != nil {
		return nil, fmt.Errorf("identity: sealing the secret with DPAPI: %w", err)
	}
	return take(&out), nil
}

func unprotectWith(sealed, extra []byte) ([]byte, error) {
	in, ent := blob(sealed), blob(extra)
	var out windows.DataBlob
	if err := windows.CryptUnprotectData(&in, nil, &ent, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out); err != nil {
		return nil, fmt.Errorf("DPAPI does not open its secret; only the user who made it can, usually only on the same computer: %w", err)
	}
	return take(&out), nil
}

func blob(b []byte) windows.DataBlob {
	if len(b) == 0 {
		return windows.DataBlob{}
	}
	return windows.DataBlob{Size: uint32(len(b)), Data: &b[0]} //nolint:gosec // G115: a secret of a few hundred bytes
}

// take copies what DPAPI returned into memory Go owns, and frees DPAPI's.
func take(out *windows.DataBlob) []byte {
	if out.Data == nil {
		return nil
	}
	defer func() { _, _ = windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data))) }() //nolint:gosec // G103: DPAPI returns LocalAlloc memory, freed only this way
	return bytes.Clone(unsafe.Slice(out.Data, out.Size))                                  //nolint:gosec // G103: out.Size bytes at out.Data, as DPAPI returned them
}

// checkPermissions has nothing to check: DPAPI, not the file's permissions,
// keeps the secret.
func checkPermissions(string, fs.FileInfo) error { return nil }
