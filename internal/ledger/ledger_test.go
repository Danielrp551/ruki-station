package ledger

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/seal"
)

const laptop, pc = "0123456789abcdef0123456789abcdef", "fedcba9876543210fedcba9876543210"

func keys(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	return pub, priv
}

func first() Record {
	return Record{Machine: laptop, Seq: 1, Epoch: 1, Kind: Genesis, Body: []byte(`{"members":1}`)}
}

func TestARecordOpensAsItWasSigned(t *testing.T) {
	t.Parallel()
	pub, priv := keys(t)
	r := first()
	object, err := Sign(r, priv)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Open(object, laptop, 1, pub)
	if err != nil || got.Machine != r.Machine || got.Seq != 1 || got.Epoch != 1 || got.Kind != Genesis || !bytes.Equal(got.Body, r.Body) || got.Prev != r.Prev {
		t.Fatalf("Open = %+v, %v", got, err)
	}
	peeked, err := Peek(object)
	if err != nil || peeked.Machine != laptop {
		t.Errorf("Peek = %+v, %v", peeked, err)
	}

	second := Record{Machine: laptop, Seq: 2, Prev: Digest(object), Epoch: 1, Kind: Change, Body: []byte("sealed")}
	object2, err := Sign(second, priv)
	if err != nil {
		t.Fatal(err)
	}
	got2, err := Open(object2, laptop, 2, pub)
	if err != nil || got2.Prev != Digest(object) {
		t.Errorf("the second record does not chain to the first: %v", err)
	}
	if Digest(object) == Digest(object2) {
		t.Error("two records share a digest")
	}
	if Name(laptop, 2) != "logs/"+laptop+"/000000000002" {
		t.Errorf("Name = %s", Name(laptop, 2))
	}
	if Name(laptop, 10) < Name(laptop, 9) {
		t.Error("names do not sort as numbers")
	}
}

// Another key, another place, or any change to the signed bytes or the
// signature is refused.
func TestARecordIsCheckedBeforeItIsBelieved(t *testing.T) {
	t.Parallel()
	pub, priv := keys(t)
	otherPub, otherPriv := keys(t)
	object, err := Sign(first(), priv)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Open(object, laptop, 1, otherPub); !errors.Is(err, ErrSignature) {
		t.Errorf("another key = %v, want ErrSignature", err)
	}
	if _, err := Open(object, pc, 1, pub); err == nil {
		t.Error("a record opened as another machine's")
	}
	if _, err := Open(object, laptop, 2, pub); err == nil {
		t.Error("a record opened at another place in the log")
	}

	// Re-signed by someone else after a change: the signature is valid but
	// not the writer's.
	var o outer
	if err := json.Unmarshal(object, &o); err != nil {
		t.Fatal(err)
	}
	in, _ := base64.StdEncoding.DecodeString(o.Record)
	changed := bytes.Replace(in, []byte(`"epoch":1`), []byte(`"epoch":2`), 1)
	forged, _ := json.Marshal(outer{
		Record:    base64.StdEncoding.EncodeToString(changed),
		Signature: base64.StdEncoding.EncodeToString(seal.Sign(otherPriv, signPurpose, changed)),
	})
	if _, err := Open(forged, laptop, 1, pub); !errors.Is(err, ErrSignature) {
		t.Errorf("a record changed and signed by another = %v, want ErrSignature", err)
	}
	// Changed and left with the writer's signature.
	altered, _ := json.Marshal(outer{Record: base64.StdEncoding.EncodeToString(changed), Signature: o.Signature})
	if _, err := Open(altered, laptop, 1, pub); !errors.Is(err, ErrSignature) {
		t.Errorf("a changed record = %v, want ErrSignature", err)
	}
	// Every byte of the stored object.
	for i := range object {
		a := slices.Clone(object)
		a[i] ^= 0x01
		if _, err := Open(a, laptop, 1, pub); err == nil {
			t.Fatalf("flipping a bit of byte %d still opens", i)
		}
	}
	// A signature made for another purpose with the writer's own key.
	other, _ := json.Marshal(outer{Record: o.Record, Signature: base64.StdEncoding.EncodeToString(seal.Sign(priv, "membership", in))})
	if _, err := Open(other, laptop, 1, pub); !errors.Is(err, ErrSignature) {
		t.Errorf("a signature for another purpose = %v", err)
	}
}

func TestOnlyWellFormedRecordsAreSigned(t *testing.T) {
	t.Parallel()
	_, priv := keys(t)
	for name, r := range map[string]Record{
		"machine":             {Machine: "Laptop", Seq: 1, Epoch: 1, Kind: Genesis},
		"seq zero":            {Machine: laptop, Seq: 0, Epoch: 1, Kind: Genesis},
		"first with previous": {Machine: laptop, Seq: 1, Prev: [32]byte{1}, Epoch: 1, Kind: Genesis},
		"later without":       {Machine: laptop, Seq: 2, Epoch: 1, Kind: Change},
		"epoch zero":          {Machine: laptop, Seq: 1, Epoch: 0, Kind: Genesis},
		"unknown kind":        {Machine: laptop, Seq: 1, Epoch: 1, Kind: "revoke"},
		"too many seq digits": {Machine: laptop, Seq: 1_000_000_000_000, Prev: [32]byte{1}, Epoch: 1, Kind: Change},
	} {
		if _, err := Sign(r, priv); err == nil {
			t.Errorf("%s: Sign succeeded", name)
		}
	}
}

func TestARecordFromANewerProgramIsRefusedByName(t *testing.T) {
	t.Parallel()
	pub, priv := keys(t)
	in, _ := json.Marshal(inner{Format: 2, Machine: laptop, Seq: 1, Prev: strings.Repeat("0", 64), Epoch: 1, Kind: Genesis})
	object, _ := json.Marshal(outer{
		Record:    base64.StdEncoding.EncodeToString(in),
		Signature: base64.StdEncoding.EncodeToString(seal.Sign(priv, signPurpose, in)),
	})
	if _, err := Open(object, laptop, 1, pub); err == nil || !strings.Contains(err.Error(), "newer version") {
		t.Errorf("Open of format 2 = %v", err)
	}
	// A valid record, so only what follows it can make it fail.
	valid, err := Sign(first(), priv)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Open(append(slices.Clone(valid), []byte(`{}`)...), laptop, 1, pub); err == nil {
		t.Error("a record followed by more JSON opens")
	}
}

func TestAChangeBodyOpensOnlyInItsRecord(t *testing.T) {
	t.Parallel()
	key := seal.NewEpochKey()
	r := Record{Machine: laptop, Seq: 4, Prev: [32]byte{9}, Epoch: 1, Kind: Change}
	r.Body = SealBody(key, r, []byte(`{"versions":[]}`))
	if got, err := OpenBody(key, r); err != nil || string(got) != `{"versions":[]}` {
		t.Fatalf("OpenBody = %q, %v", got, err)
	}
	for name, moved := range map[string]Record{
		"another seq":     {Machine: laptop, Seq: 5, Epoch: 1, Kind: Change, Body: r.Body},
		"another machine": {Machine: pc, Seq: 4, Epoch: 1, Kind: Change, Body: r.Body},
		"another epoch":   {Machine: laptop, Seq: 4, Epoch: 2, Kind: Change, Body: r.Body},
		"another kind":    {Machine: laptop, Seq: 4, Epoch: 1, Kind: Enroll, Body: r.Body},
	} {
		if _, err := OpenBody(key, moved); err == nil {
			t.Errorf("a body moved to %s opens", name)
		}
	}
}

// SealedLimit must hold every blob of content within the limit, the
// incompressible included, or a reader would refuse good blobs.
func TestSealedLimitHoldsEveryBlobWithinTheLimit(t *testing.T) {
	t.Parallel()
	key := seal.NewEpochKey()
	for _, n := range []int{0, 1, 1000, 65535, 65536, 3*65535 + 1, 1<<20 + 7} {
		content := make([]byte, n)
		if _, err := rand.Read(content); err != nil {
			t.Fatal(err)
		}
		sealed, err := SealBlob(key, 1, BlobName(laptop, key, content), content)
		if err != nil {
			t.Fatal(err)
		}
		if int64(len(sealed)) > SealedLimit(int64(n)) {
			t.Errorf("%d random bytes seal to %d, more than SealedLimit's %d", n, len(sealed), SealedLimit(int64(n)))
		}
	}
}

// Found by the independent review: a blob damaged by the remote kept its name
// from ever being stored again. The other names a machine may store content
// at are its own, keyed, and open only to that content.
func TestEveryTryIsANameOfItsOwnForItsContent(t *testing.T) {
	t.Parallel()
	key := seal.NewEpochKey()
	content, other := []byte("the content"), []byte("other content")
	seen := map[string]bool{}
	for try := range BlobTries {
		name := BlobNameTry(laptop, key, content, try)
		if seen[name] || (try > 0) != strings.HasSuffix(name, "."+strconv.Itoa(try)) {
			t.Errorf("try %d: name %s", try, name)
		}
		seen[name] = true
		if try > 0 && strings.Contains(name, seal.Name(key, content)) {
			t.Errorf("try %d's name holds the first name's: %s", try, name)
		}
		sealed, err := SealBlob(key, 1, name, content)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := OpenBlob(key, 1, name, sealed, 1<<20); err != nil || !bytes.Equal(got, content) {
			t.Errorf("try %d does not open: %q, %v", try, got, err)
		}
	}
	if BlobNameTry(laptop, key, content, 0) != BlobName(laptop, key, content) {
		t.Error("the first try is not the content's own name")
	}
	// Past the tries: a name of its own each time, keyed, opening only to
	// its content.
	after1, after2 := BlobNameAfterTries(laptop, key, content), BlobNameAfterTries(laptop, key, content)
	if after1 == after2 || seen[after1] || !strings.Contains(after1, ".r") {
		t.Errorf("names past the tries: %s, %s", after1, after2)
	}
	sealed, err := SealBlob(key, 1, after1, content)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := OpenBlob(key, 1, after1, sealed, 1<<20); err != nil || !bytes.Equal(got, content) {
		t.Errorf("a name past the tries does not open: %q, %v", got, err)
	}
	// The same random part, under another content's name.
	stolen := blobName(laptop, key, other, after1[strings.LastIndex(after1, ".")+1:])
	if sealed, err := SealBlob(key, 1, stolen, content); err != nil {
		t.Fatal(err)
	} else if _, err := OpenBlob(key, 1, stolen, sealed, 1<<20); err == nil {
		t.Errorf("%s opened, though it is no name of the content", stolen)
	}
	base := BlobName(laptop, key, content)
	for _, name := range []string{
		base + ".0", base + ".01", base + "." + strconv.Itoa(BlobTries), base + ".x", base + ".-1",
		BlobNameTry(laptop, key, other, 1),
		strings.TrimSuffix(BlobNameTry(laptop, key, content, 1), ".1") + ".2",
	} {
		sealed, err := SealBlob(key, 1, name, content)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := OpenBlob(key, 1, name, sealed, 1<<20); err == nil {
			t.Errorf("%s opened, though it is no name of the content", name)
		}
	}
}

func TestABlobHoldsWhatItsNameSays(t *testing.T) {
	t.Parallel()
	key := seal.NewEpochKey()
	content := []byte(strings.Repeat("---\nname: notes\n---\nA memory line.\n", 200))
	name := BlobName(laptop, key, content)
	sealed, err := SealBlob(key, 1, name, content)
	if err != nil {
		t.Fatal(err)
	}
	if len(sealed) >= len(content)/4 {
		t.Errorf("a repetitive %d-byte file sealed to %d bytes: it was not compressed", len(content), len(sealed))
	}
	if got, err := OpenBlob(key, 1, name, sealed, 1<<20); err != nil || !bytes.Equal(got, content) {
		t.Fatalf("OpenBlob = %d bytes, %v", len(got), err)
	}
	if _, err := OpenBlob(key, 2, name, sealed, 1<<20); err == nil {
		t.Error("a blob opened in another epoch")
	}
	if _, err := OpenBlob(key, 1, BlobName(pc, key, content), sealed, 1<<20); err == nil {
		t.Error("a blob opened under another machine's name")
	}
	// Content sealed under the name of other content, by a member with the key.
	wrongName := BlobName(laptop, key, []byte("other"))
	misnamed, err := SealBlob(key, 1, wrongName, content)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := OpenBlob(key, 1, wrongName, misnamed, 1<<20); err == nil || !strings.Contains(err.Error(), "its name says") {
		t.Errorf("a blob under another content's name = %v", err)
	}
	empty := BlobName(laptop, key, nil)
	sealedEmpty, _ := SealBlob(key, 1, empty, nil)
	if got, err := OpenBlob(key, 1, empty, sealedEmpty, 1<<20); err != nil || len(got) != 0 {
		t.Errorf("an empty blob = %q, %v", got, err)
	}
}

// A blob that expands past what the reader allows is refused before it
// fills memory: 64 MB of zeros seal to a few kilobytes.
func TestABlobCannotExpandPastTheLimit(t *testing.T) {
	t.Parallel()
	key := seal.NewEpochKey()
	huge := make([]byte, 64<<20)
	name := BlobName(laptop, key, huge)
	sealed, err := SealBlob(key, 1, name, huge)
	if err != nil {
		t.Fatal(err)
	}
	if len(sealed) > 1<<20 {
		t.Fatalf("64 MB of zeros sealed to %d bytes", len(sealed))
	}
	if _, err := OpenBlob(key, 1, name, sealed, 1<<20); !errors.Is(err, ErrTooLarge) {
		t.Errorf("OpenBlob past the limit = %v, want ErrTooLarge", err)
	}
	if got, err := OpenBlob(key, 1, name, sealed, int64(len(huge))); err != nil || len(got) != len(huge) {
		t.Errorf("OpenBlob at exactly the size = %d bytes, %v", len(got), err)
	}
}
