package ledger

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/seal"
)

// The memory class's wire bytes are pinned below, as the version of
// 2026-12 wrote them, before the workspace class touched any file the two
// share. Machines on an older version read what a newer one writes, and the
// other way round: a change that would alter these bytes fails here, never
// on a remote two machines share. The files in testdata/memory-wire were
// made once by that version (RUKI_WRITE_TESTDATA set, the file missing).

func sequenceOf(from byte, n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = from + byte(i)
	}
	return b
}

var (
	wireSigner = ed25519.NewKeyFromSeed(sequenceOf(0x10, 32))
	wireEpoch  = seal.EpochKey(sequenceOf(0x40, 32))
	wirePrev   = [32]byte(sequenceOf(0x60, 32))
)

// golden compares got with the pinned file, or writes it once.
func golden(t *testing.T, name string, got []byte) {
	t.Helper()
	path := filepath.Join("testdata", "memory-wire", name)
	want, err := os.ReadFile(path)
	if os.IsNotExist(err) && os.Getenv("RUKI_WRITE_TESTDATA") != "" {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, got, 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s is not what memory wrote before:\n got %q\nwant %q", name, got, want)
	}
}

// committed returns the pinned file, made once by make: for bytes drawn at
// random, as a sealed body's nonce, which are checked by opening them.
func committed(t *testing.T, name string, make func() []byte) []byte {
	t.Helper()
	path := filepath.Join("testdata", "memory-wire", name)
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) && os.Getenv("RUKI_WRITE_TESTDATA") != "" {
		data = make()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		return data
	}
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// Every kind of record memory writes is signed into the same bytes, and the
// digest the next record names is the same.
// A change's body is sealed, bytes of any value: those above set base64's
// own alphabet apart from others'.
func TestMemoryRecordsAreWrittenAsBefore(t *testing.T) {
	t.Parallel()
	pub := wireSigner.Public().(ed25519.PublicKey)
	for _, r := range []Record{
		{Machine: laptop, Seq: 1, Epoch: 1, Kind: Genesis, Body: []byte(`{"member":{},"wrap":"AAEC","members":{}}`)},
		{Machine: laptop, Seq: 2, Prev: wirePrev, Epoch: 1, Kind: Enroll, Body: []byte(`{"member":{},"wrap":"AwQF","members":{}}`)},
		{Machine: laptop, Seq: 3, Prev: wirePrev, Epoch: 1, Kind: Change, Body: append([]byte{0xfb, 0xef, 0xbe, 0xff}, "a sealed body stands here"...)},
		{Machine: laptop, Seq: 4, Prev: wirePrev, Epoch: 1, Kind: Leave, Body: []byte(`{"to":"another remote"}`)},
	} {
		object, err := Sign(r, wireSigner)
		if err != nil {
			t.Fatal(err)
		}
		golden(t, string(r.Kind)+"-record.json", object)
		digest := Digest(object)
		golden(t, string(r.Kind)+"-record.digest", []byte(hex.EncodeToString(digest[:])+"\n"))
		if got, err := Open(object, laptop, r.Seq, pub); err != nil || got.Kind != r.Kind || !bytes.Equal(got.Body, r.Body) || got.Prev != r.Prev {
			t.Errorf("%s: Open = %+v, %v", r.Kind, got, err)
		}
	}
}

// A change body and a v1 blob sealed by that version still open to what
// they held, bound to where they were stored; and blobs are named as they
// were.
func TestMemoryBodiesAndBlobsStillOpen(t *testing.T) {
	t.Parallel()
	plain := []byte(`{"versions":[{"path":"-C--src/memory/MEMORY.md","content":"0a","blob":"blobs/0123456789abcdef0123456789abcdef/0a"}]}`)
	record := Record{Machine: laptop, Seq: 3, Prev: wirePrev, Epoch: 1, Kind: Change}
	record.Body = committed(t, "change-body.sealed", func() []byte { return SealBody(wireEpoch, record, plain) })
	if got, err := OpenBody(wireEpoch, record); err != nil || !bytes.Equal(got, plain) {
		t.Errorf("the sealed body opens to %q, %v", got, err)
	}
	other := record
	other.Seq = 4
	if _, err := OpenBody(wireEpoch, other); err == nil {
		t.Error("the sealed body opens for another record")
	}

	content := []byte("---\nname: notes\n---\nA memory line.\n")
	name := BlobName(laptop, wireEpoch, content)
	golden(t, "blob-names.txt", []byte(name+"\n"+BlobNameTry(laptop, wireEpoch, content, 1)+"\n"))
	sealed := committed(t, "blob-v1.sealed", func() []byte {
		b, err := SealBlob(wireEpoch, 1, name, content)
		if err != nil {
			t.Fatal(err)
		}
		return b
	})
	if got, err := OpenBlob(wireEpoch, 1, name, sealed, 1<<20); err != nil || !bytes.Equal(got, content) {
		t.Errorf("the v1 blob opens to %q, %v", got, err)
	}
	// What this version seals is v1 still: codec 1, DEFLATE, the same
	// context.
	fresh, err := SealBlob(wireEpoch, 1, name, content)
	if err != nil {
		t.Fatal(err)
	}
	p, err := seal.Open(wireEpoch, fresh, "blob", "1", name)
	if err != nil || len(p) == 0 || p[0] != codecDeflate {
		t.Errorf("a v1 blob's plaintext starts %v, %v", p[:min(len(p), 1)], err)
	}
}
