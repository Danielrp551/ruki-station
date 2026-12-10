// Package serve runs a remote on this machine for the others: a folder of
// its disk, kept by remote.Folder, answered over HTTP in the subset of the
// S3 protocol the client speaks, each request signed with an access key of
// its machine's own (see Keys).
package serve

import (
	"crypto/rand"
	"encoding/base32"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Danielrp551/ruki-station/internal/identity"
)

// keyPurpose is what a key's secret is sealed for (see identity.SaveSecret):
// a secret kept for another purpose never opens as a key.
const keyPurpose = "serve-key"

// keyIDPrefix starts every access key's id: key files are named by it, and
// a client's key_id holds it.
const keyIDPrefix = "RUKI"

var (
	// keyID is an access key's id: not secret, sent with every request.
	keyID = regexp.MustCompile(`^` + keyIDPrefix + `[A-Z2-7]{16}$`)
	// keyName names the machine a key was made for.
	keyName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)
	// lower is base32 in lower case, easier to read aloud and type.
	lower = base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)
)

// Key is an access key's id and the name of the machine it was made for.
type Key struct {
	ID, Name string
}

// keyFile is what a key's sealed file holds.
type keyFile struct {
	Name   string `json:"name"`
	Secret string `json:"secret"`
}

// Keys are the access keys a server takes: one file each in a folder, the
// secret sealed as this machine's identity is (DPAPI on Windows, a file
// only its owner may read elsewhere). A key made is a file created, a key
// taken away a file deleted, so two people adding keys at once never lose
// one. The server looks at a key's file on every request, so a key taken
// away is refused from the next request on, with no restart.
type Keys struct {
	dir string

	mu    sync.Mutex
	cache map[string]cachedKey
}

type cachedKey struct {
	mod    time.Time
	size   int64
	secret string
}

// OpenKeys returns the keys kept in dir, which is made when the first key
// is.
func OpenKeys(dir string) *Keys {
	return &Keys{dir: dir, cache: map[string]cachedKey{}}
}

func (k *Keys) path(id string) string { return filepath.Join(k.dir, id+".key") }

// Add makes a key for the machine name and returns its id and its secret,
// which is kept sealed here and given to no one but the caller: about 120
// bits, in groups of four letters and digits.
func (k *Keys) Add(name string) (id, secret string, err error) {
	if !keyName.MatchString(name) {
		return "", "", fmt.Errorf("serve: %q is not a name for a key: lower-case letters, digits and hyphens, 32 at most", name)
	}
	if err := os.MkdirAll(k.dir, 0o700); err != nil {
		return "", "", err
	}
	raw := make([]byte, 10+15)
	if _, err := rand.Read(raw); err != nil {
		return "", "", err
	}
	id = keyIDPrefix + base32.StdEncoding.EncodeToString(raw[:10])
	var groups []string
	for s := lower.EncodeToString(raw[10:]); s != ""; s = s[4:] {
		groups = append(groups, s[:4])
	}
	secret = strings.Join(groups, "-")
	path := k.path(id)
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		// 80 random bits taken already: something is wrong, not unlucky.
		return "", "", fmt.Errorf("serve: the key %s is there already", id)
	}
	data, err := json.Marshal(keyFile{Name: name, Secret: secret}) //nolint:gosec // G117: sealed by SaveSecret before it reaches the disk
	if err != nil {
		return "", "", err
	}
	if err := identity.SaveSecret(path, keyPurpose, data); err != nil {
		return "", "", err
	}
	return id, secret, nil
}

// load opens the key file at path.
func load(path string) (keyFile, error) {
	data, err := identity.LoadSecret(path, keyPurpose)
	if err != nil {
		return keyFile{}, err
	}
	var f keyFile
	if err := json.Unmarshal(data, &f); err != nil || !keyName.MatchString(f.Name) || f.Secret == "" {
		return keyFile{}, fmt.Errorf("serve: %s is not a key", path)
	}
	return f, nil
}

// List returns the keys, sorted by name then id; never their secrets. A
// file that is not a key is an error naming it.
func (k *Keys) List() ([]Key, error) {
	entries, err := os.ReadDir(k.dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var keys []Key
	for _, e := range entries {
		id, ok := strings.CutSuffix(e.Name(), ".key")
		if !ok || !keyID.MatchString(id) {
			continue
		}
		f, err := load(filepath.Join(k.dir, e.Name()))
		if err != nil {
			return nil, err
		}
		keys = append(keys, Key{ID: id, Name: f.Name})
	}
	slices.SortFunc(keys, func(a, b Key) int {
		if c := strings.Compare(a.Name, b.Name); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return keys, nil
}

// Remove takes the key id away: from the next request on, nothing signed
// with it is taken.
func (k *Keys) Remove(id string) error {
	if !keyID.MatchString(id) {
		return fmt.Errorf("serve: %q is not a key id", id)
	}
	if err := os.Remove(k.path(id)); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("serve: there is no key %s", id)
		}
		return err
	}
	k.mu.Lock()
	delete(k.cache, id)
	k.mu.Unlock()
	return nil
}

// Secret returns the secret of the key id, if it is kept: an id outside
// the grammar is never looked for on the disk, as it comes from whoever
// sent a request. The key's file is looked at on every call; it is opened
// again only when it changed.
func (k *Keys) Secret(id string) (string, bool) {
	if !keyID.MatchString(id) {
		return "", false
	}
	path := k.path(id)
	info, err := os.Lstat(path)
	k.mu.Lock()
	defer k.mu.Unlock()
	if err != nil || !info.Mode().IsRegular() {
		delete(k.cache, id)
		return "", false
	}
	if c, ok := k.cache[id]; ok && c.mod.Equal(info.ModTime()) && c.size == info.Size() {
		return c.secret, true
	}
	f, err := load(path)
	if err != nil {
		delete(k.cache, id)
		return "", false
	}
	k.cache[id] = cachedKey{mod: info.ModTime(), size: info.Size(), secret: f.Secret}
	return f.Secret, true
}
