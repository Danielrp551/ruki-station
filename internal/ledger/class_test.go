package ledger

import (
	"bytes"
	"crypto/ed25519"
	"errors"
	"testing"
)

// A record of one class never opens as another's, though one key signs
// both: a remote serving the memory group's log where the workspace's
// belongs, or the other way round, is found out at the first record. A
// change's body is bound to its class as well.
func TestARecordOpensOnlyInItsClass(t *testing.T) {
	t.Parallel()
	pub := wireSigner.Public().(ed25519.PublicKey)
	classes := []Class{Memory, Workspace}
	for _, kind := range []Kind{Genesis, Enroll, Change, Leave} {
		r := Record{Machine: laptop, Seq: 2, Prev: wirePrev, Epoch: 1, Kind: kind, Body: []byte(`{}`)}
		for _, signed := range classes {
			object, err := signed.Sign(r, wireSigner)
			if err != nil {
				t.Fatal(err)
			}
			for _, read := range classes {
				got, err := read.Open(object, laptop, 2, pub)
				switch {
				case signed == read && (err != nil || got.Kind != kind):
					t.Errorf("a %s record of %q opened in its class = %+v, %v", kind, signed, got, err)
				case signed != read && !errors.Is(err, ErrSignature):
					t.Errorf("a %s record of %q opened as %q = %v, want ErrSignature", kind, signed, read, err)
				}
			}
		}
	}
	r := Record{Machine: laptop, Seq: 3, Prev: wirePrev, Epoch: 1, Kind: Change}
	plain := []byte(`{"versions":[]}`)
	for _, sealed := range classes {
		r.Body = sealed.SealBody(wireEpoch, r, plain)
		for _, read := range classes {
			got, err := read.OpenBody(wireEpoch, r)
			switch {
			case sealed == read && (err != nil || !bytes.Equal(got, plain)):
				t.Errorf("a body of %q opened in its class = %q, %v", sealed, got, err)
			case sealed != read && err == nil:
				t.Errorf("a body of %q opened as %q", sealed, read)
			}
		}
	}
}

// Memory's functions are its class's: the bytes 7a pinned are what
// Memory.Sign writes.
func TestMemoryIsTheFirstClass(t *testing.T) {
	t.Parallel()
	r := Record{Machine: laptop, Seq: 2, Prev: wirePrev, Epoch: 1, Kind: Enroll, Body: []byte(`{}`)}
	a, err := Sign(r, wireSigner)
	if err != nil {
		t.Fatal(err)
	}
	b, err := Memory.Sign(r, wireSigner)
	if err != nil || !bytes.Equal(a, b) {
		t.Errorf("Sign and Memory.Sign differ: %v", err)
	}
	w, err := Workspace.Sign(r, wireSigner)
	if err != nil || bytes.Equal(a, w) {
		t.Errorf("the workspace's record is memory's: %v", err)
	}
}

// Each class is named and stored as it is, and a class this program does
// not know is never taken for memory's (found by the independent review of
// step 14c1).
func TestEveryClassIsNamedAndStoredAsItIs(t *testing.T) {
	for c, want := range map[Class]struct {
		group  string
		stored bool
	}{Memory: {"memory", false}, Workspace: {"workspace", true}, Config: {"config", true}, Talk: {"conversations", true}, "w2": {`"w2"`, false}} {
		if c.Group() != want.group || c.Stored() != want.stored {
			t.Errorf("class %q: group %s, stored %v", c, c.Group(), c.Stored())
		}
	}
}
