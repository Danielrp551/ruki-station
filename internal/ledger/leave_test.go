package ledger

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/seal"
)

// A leave record is written in format 2, with the very fields of format 1:
// a machine on the first version decodes it, reaches the format, and says it
// was written by a newer version, instead of calling it no record at all.
// The kinds format 1 knew stay in format 1, and each kind is read only in its
// own format.
func TestALeaveRecordIsWrittenInFormatTwo(t *testing.T) {
	t.Parallel()
	pub, priv := keys(t)
	leave := Record{Machine: laptop, Seq: 3, Prev: [32]byte{1}, Epoch: 1, Kind: Leave, Body: []byte(`{}`)}
	object, err := Sign(leave, priv)
	if err != nil {
		t.Fatal(err)
	}
	in, _, err := split(object)
	if err != nil {
		t.Fatal(err)
	}
	var first inner
	if err := strict(in, &first); err != nil || first.Format != 2 {
		t.Fatalf("a leave record does not decode as format 1's fields, or is not format 2: %+v, %v", first, err)
	}
	if got, err := Open(object, laptop, 3, pub); err != nil || got.Kind != Leave {
		t.Errorf("Open = %+v, %v", got, err)
	}
	change, err := Sign(Record{Machine: laptop, Seq: 3, Prev: [32]byte{1}, Epoch: 1, Kind: Change}, priv)
	if err != nil {
		t.Fatal(err)
	}
	in, _, _ = split(change)
	if err := strict(in, &first); err != nil || first.Format != 1 {
		t.Errorf("a change record is in format %d, %v", first.Format, err)
	}
	// A kind this program does not know: in a format past 1, a newer version
	// wrote it; in format 1, nobody did.
	for format, want := range map[int]string{2: "written by a newer version", 1: "unknown kind"} {
		in, _ := json.Marshal(inner{Format: format, Machine: laptop, Seq: 3, Prev: strings.Repeat("01", 32), Epoch: 1, Kind: "rotate"})
		object, _ := json.Marshal(outer{
			Record:    base64.StdEncoding.EncodeToString(in),
			Signature: base64.StdEncoding.EncodeToString(seal.Sign(priv, signPurpose, in)),
		})
		if _, err := Open(object, laptop, 3, pub); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("an unknown kind in format %d = %v, want %q", format, err, want)
		}
	}
	// Each kind only in its format.
	for name, i := range map[string]inner{
		"a leave in format 1":  {Format: 1, Machine: laptop, Seq: 3, Prev: strings.Repeat("01", 32), Epoch: 1, Kind: Leave},
		"a change in format 2": {Format: 2, Machine: laptop, Seq: 3, Prev: strings.Repeat("01", 32), Epoch: 1, Kind: Change},
	} {
		in, _ := json.Marshal(i)
		object, _ := json.Marshal(outer{
			Record:    base64.StdEncoding.EncodeToString(in),
			Signature: base64.StdEncoding.EncodeToString(seal.Sign(priv, signPurpose, in)),
		})
		if _, err := Open(object, laptop, 3, pub); err == nil || !strings.Contains(err.Error(), "is written in format") {
			t.Errorf("%s = %v", name, err)
		}
	}
}
