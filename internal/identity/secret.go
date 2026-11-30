package identity

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
)

// A kept secret is one this machine holds for itself alone, such as the
// access key of the bucket its remote is in. It is kept as the identity's
// keys are: sealed with DPAPI on Windows, in a file only its owner may read
// elsewhere. It is sealed for one purpose, and opened only for that one.

// secretFormat is the version of a kept secret's file. A reader refuses any
// other.
const secretFormat = 1

type secretFile struct {
	Format     int    `json:"format"`
	Purpose    string `json:"purpose"`
	Protection string `json:"protection"`
	Secret     string `json:"secret"`
}

var purposeName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)

// SaveSecret keeps secret at path for purpose, replacing what was there.
func SaveSecret(path, purpose string, secret []byte) error {
	if !purposeName.MatchString(purpose) {
		return fmt.Errorf("identity: %q is not a purpose a secret is kept for", purpose)
	}
	if len(secret) == 0 {
		return errors.New("identity: an empty secret is not kept")
	}
	sealed, err := protectFor(purpose, secret)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(secretFile{
		Format:     secretFormat,
		Purpose:    purpose,
		Protection: protection,
		Secret:     base64.StdEncoding.EncodeToString(sealed),
	}, "", "  ")
	if err != nil {
		return fmt.Errorf("identity: %w", err)
	}
	if err := atomicfile.Replace(path, append(data, '\n')); err != nil {
		return fmt.Errorf("identity: %w", err)
	}
	// A file that was there keeps its permissions; if anyone else could read
	// it, saying so now beats failing at the next load.
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("identity: %w", err)
	}
	return checkPermissions(path, info)
}

// LoadSecret returns the secret kept at path for purpose. A file not there
// is an error matching fs.ErrNotExist.
func LoadSecret(path, purpose string) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("identity: %w", err)
	}
	if err := checkPermissions(path, info); err != nil {
		return nil, err
	}
	data, err := atomicfile.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("identity: %w", err)
	}
	var f secretFile
	switch err := strict(data, &f); {
	case err != nil:
		return nil, fmt.Errorf("identity: %s is not a kept secret: %w", path, err)
	case f.Format != secretFormat:
		return nil, fmt.Errorf("identity: %s is in format %d, which this program does not know", path, f.Format)
	case f.Purpose != purpose:
		return nil, fmt.Errorf("identity: %s is kept for %q, not for %q", path, f.Purpose, purpose)
	case f.Protection != protection:
		return nil, fmt.Errorf("identity: %s is protected with %q, which this system does not use: a secret is kept on its machine and never copied", path, f.Protection)
	}
	sealed, err := base64.StdEncoding.DecodeString(f.Secret)
	if err != nil {
		return nil, fmt.Errorf("identity: %s: its secret is not base64: %w", path, err)
	}
	secret, err := unprotectFor(purpose, sealed)
	if err != nil {
		return nil, fmt.Errorf("identity: %s: %w", path, err)
	}
	return secret, nil
}
