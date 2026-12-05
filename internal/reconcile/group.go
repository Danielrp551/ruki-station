package reconcile

import (
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/Danielrp551/ruki-station/internal/ledger"
	"github.com/Danielrp551/ruki-station/internal/seal"
)

// A group is one remote's machines and their epoch key. Two groups of one
// class, as a test bucket's and the real one's, made by the same machines,
// sign their records with the same keys: what tells them apart is the epoch
// key, which only change bodies are sealed under. So every workspace
// membership record (genesis, enroll, leave) names its group by a digest of
// the key, and a reader refuses one of another group; and a machine joining
// a workspace group is given its code on the enrolling machine's screen
// (design, step 8, revision items 2 and 6). Found by the independent review
// of the design: a joined machine anchors each log on what the remote serves
// first, so another group's enrollments were taken in after the join.

// ErrGroup reports a group code that is not the group's a machine was
// enrolled in: the person is joining another group than they mean, and
// nothing is done. As for a fingerprint, the code the group has is never
// said: it is read on the enrolling machine's screen.
var ErrGroup = errors.New("reconcile: the group code does not match the group this machine was enrolled in; nothing was done")

// groupPurpose is what a group's digest is made for.
const groupPurpose = "group code"

// groupDigest returns the digest that names the group whose epoch key is
// key. It tells nothing of the key.
func groupDigest(key seal.EpochKey) string {
	d := seal.Digest(groupPurpose, key[:])
	return hex.EncodeToString(d[:])
}

// groupCode returns the code a person reads and types for the group whose
// epoch key is key: the digest's first 80 bits, shown as a fingerprint is.
func groupCode(key seal.EpochKey) string {
	d := seal.Digest(groupPurpose, key[:])
	s := base32.StdEncoding.EncodeToString(d[:10])
	return s[0:4] + "-" + s[4:8] + "-" + s[8:12] + "-" + s[12:16]
}

// groupOf returns the group a membership body names, "" for none.
func groupOf(r ledger.Record) (string, error) {
	var named struct {
		Group string `json:"group"`
	}
	if err := json.Unmarshal(r.Body, &named); err != nil {
		return "", fmt.Errorf("%w: %s record %d of %s does not read", ErrTampered, r.Kind, r.Seq, r.Machine)
	}
	return named.Group, nil
}

// inGroup tells whether a membership record is of this session's group: a
// workspace genesis, enroll or leave must name it. Memory's records name
// none, and are not asked.
func (s *session) inGroup(r ledger.Record) error {
	if s.m.Class != ledger.Workspace || (r.Kind != ledger.Genesis && r.Kind != ledger.Enroll && r.Kind != ledger.Leave) {
		return nil
	}
	group, err := groupOf(r)
	if err != nil {
		return err
	}
	if group != groupDigest(s.key) {
		return fmt.Errorf("%w: %s record %d of %s is of another group", ErrTampered, r.Kind, r.Seq, r.Machine)
	}
	return nil
}

// ownGroup returns what a membership body this session writes names as its
// group: the workspace's digest, nothing for memory.
func (s *session) ownGroup() string {
	if s.m.Class != ledger.Workspace {
		return ""
	}
	return groupDigest(s.key)
}
