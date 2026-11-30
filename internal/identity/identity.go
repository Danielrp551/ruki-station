// Package identity is a machine's own: an id drawn at random on the
// machine, an age identity that receives the epoch key wrapped for it, and an
// Ed25519 key that signs what the machine publishes. All three are made on
// the machine and never leave it. On Windows the secret keys are sealed with
// DPAPI, which only the same user can open, usually only on the same
// computer; elsewhere the file must be readable by its owner alone, as ssh
// requires of a private key, until the systems' keychains are wired in.
package identity

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base32"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"

	"filippo.io/age"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/seal"
)

// format is the version of the identity file. A reader refuses any other.
const format = 1

// machineID is the form of a machine id: 16 random bytes in lower-case hex,
// a name every remote accepts.
var machineID = regexp.MustCompile(`^[0-9a-f]{32}$`)

// Identity is a machine's id and secret keys.
type Identity struct {
	// Machine is the machine's id, drawn at random when the identity is
	// made. Nothing about the machine can be learned from it.
	Machine string
	// Age receives the epoch key, wrapped for this machine alone.
	Age *age.HybridIdentity
	// Signing signs everything this machine publishes.
	Signing ed25519.PrivateKey
}

// Public is what other machines learn of this one.
type Public struct {
	Machine   string
	Recipient *age.HybridRecipient
	Signing   ed25519.PublicKey
}

// New makes an identity with a fresh id and fresh keys, in memory.
func New() (*Identity, error) {
	var id [16]byte
	rand.Read(id[:])
	a, err := age.GenerateHybridIdentity()
	if err != nil {
		return nil, fmt.Errorf("identity: making the age identity: %w", err)
	}
	_, signing, err := ed25519.GenerateKey(nil)
	if err != nil {
		return nil, fmt.Errorf("identity: making the signing key: %w", err)
	}
	return &Identity{Machine: hex.EncodeToString(id[:]), Age: a, Signing: signing}, nil
}

// Public returns the public half of the identity.
func (id *Identity) Public() Public {
	return Public{
		Machine:   id.Machine,
		Recipient: id.Age.Recipient(),
		Signing:   id.Signing.Public().(ed25519.PublicKey),
	}
}

// String names the machine and nothing else, so an identity printed by
// mistake, in a log or an error, shows no secret. fmt would otherwise print
// the keys field by field.
func (id Identity) String() string { return "machine " + id.Machine }

// GoString does the same for %#v.
func (id Identity) GoString() string { return "identity.Identity{Machine: " + id.Machine + "}" }

// Fingerprint is what a person compares on the screens of both machines
// when one enrolls the other: 80 bits of a digest of the machine id and both
// public keys, in base32 (no 0, 1, 8 or 9 to misread) as four groups of four.
// Making keys with a chosen fingerprint takes about 2^80 tries.
func (p Public) Fingerprint() string {
	return fingerprint(p.Machine, p.Recipient.String(), p.Signing)
}

func fingerprint(machine, recipient string, signing []byte) string {
	d := seal.Digest("fingerprint", []byte(machine), []byte(recipient), signing)
	s := base32.StdEncoding.EncodeToString(d[:10])
	return s[0:4] + "-" + s[4:8] + "-" + s[8:12] + "-" + s[12:16]
}

// file is the identity file. The public half is kept in the clear, so it can
// be shown without opening the secret, and is checked against the secret
// whenever the file is read.
type file struct {
	Format     int    `json:"format"`
	Machine    string `json:"machine"`
	Recipient  string `json:"recipient"`
	Signing    string `json:"signing"`
	Protection string `json:"protection"`
	Secret     string `json:"secret"`
}

// secret is what Protection seals.
type secret struct {
	Age     string `json:"age"`
	Signing string `json:"signing"`
}

// Create makes a new identity and stores it at path, in a folder that must
// exist. It never replaces an identity already there: a machine that lost
// its identity would be a new machine to every other, and its log on the
// remote would stop. An identity at path is an error matching fs.ErrExist.
func Create(path string) (*Identity, error) {
	id, err := New()
	if err != nil {
		return nil, err
	}
	data, err := id.encode()
	if err != nil {
		return nil, err
	}
	if err := atomicfile.CreateNew(path, data); err != nil {
		return nil, fmt.Errorf("identity: %w", err)
	}
	return id, nil
}

// Load reads the identity stored at path.
func Load(path string) (*Identity, error) {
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
	id, err := decode(data)
	if err != nil {
		return nil, fmt.Errorf("identity: %s: %w", path, err)
	}
	return id, nil
}

func (id *Identity) encode() ([]byte, error) {
	inner, err := json.Marshal(secret{
		Age:     id.Age.String(),
		Signing: base64.StdEncoding.EncodeToString(id.Signing.Seed()),
	})
	if err != nil {
		return nil, fmt.Errorf("identity: %w", err)
	}
	sealed, err := protect(inner)
	if err != nil {
		return nil, err
	}
	pub := id.Public()
	out, err := json.MarshalIndent(file{
		Format:     format,
		Machine:    id.Machine,
		Recipient:  pub.Recipient.String(),
		Signing:    base64.StdEncoding.EncodeToString(pub.Signing),
		Protection: protection,
		Secret:     base64.StdEncoding.EncodeToString(sealed),
	}, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("identity: %w", err)
	}
	return append(out, '\n'), nil
}

var errAltered = errors.New("its public keys do not match its secret keys: the file was altered")

func decode(data []byte) (*Identity, error) {
	var f file
	if err := strict(data, &f); err != nil {
		return nil, fmt.Errorf("it is not an identity file: %w", err)
	}
	switch {
	case f.Format > format:
		return nil, fmt.Errorf("it is in format %d, written by a newer version of this program, which knows only %d", f.Format, format)
	case f.Format != format:
		return nil, fmt.Errorf("it is in format %d, which this program does not know", f.Format)
	case !machineID.MatchString(f.Machine):
		return nil, fmt.Errorf("its machine id %q is not 32 lower-case hex digits", f.Machine)
	case f.Protection != protection:
		return nil, fmt.Errorf("its secret is protected with %q, which this system does not use: an identity is made on its machine and never copied", f.Protection)
	}
	sealed, err := base64.StdEncoding.DecodeString(f.Secret)
	if err != nil {
		return nil, fmt.Errorf("its secret is not base64: %w", err)
	}
	inner, err := unprotect(sealed)
	if err != nil {
		return nil, err
	}
	var s secret
	if err := strict(inner, &s); err != nil {
		return nil, fmt.Errorf("its secret does not hold the keys: %w", err)
	}
	a, err := age.ParseHybridIdentity(s.Age)
	if err != nil {
		return nil, fmt.Errorf("its age identity does not parse: %w", err)
	}
	seed, err := base64.StdEncoding.DecodeString(s.Signing)
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, fmt.Errorf("its signing key is not a %d-byte Ed25519 seed", ed25519.SeedSize)
	}
	id := &Identity{Machine: f.Machine, Age: a, Signing: ed25519.NewKeyFromSeed(seed)}
	pub := id.Public()
	signing, err := base64.StdEncoding.DecodeString(f.Signing)
	if err != nil || pub.Recipient.String() != f.Recipient || !bytes.Equal(pub.Signing, signing) {
		return nil, errAltered
	}
	return id, nil
}

// strict decodes JSON that holds exactly the fields of v and nothing after.
func strict(data []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if dec.More() {
		return errors.New("something follows the identity")
	}
	return nil
}
