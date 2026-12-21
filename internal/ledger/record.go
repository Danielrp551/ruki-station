// Package ledger is what a machine writes to a remote: its log, one signed
// record per cycle, chained by digest, and the blobs that hold the content
// the records name. It says how they are written and checked; what they
// mean is reconcile's.
package ledger

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"

	"github.com/Danielrp551/ruki-station/internal/seal"
)

// The versions of records. A record of a kind the first version of this
// program knew is written in format 1, as that version wrote it, so a machine
// still on it reads it; a record of any later kind is written in format 2,
// which such a machine refuses as written by a newer version, instead of
// misreading it. Both have the same fields: an older reader decodes a record
// strictly before it looks at its format, so a field it does not know would
// make it call the record no record at all. A reader refuses any other
// format.
const (
	formatFirst  = 1
	formatLatest = 2
)

// Kind says what a record is.
type Kind string

// The kinds of record.
const (
	// Genesis is the first record of the first machine: the epoch, its
	// first member, and the epoch key wrapped for it.
	Genesis Kind = "genesis"
	// Enroll adds a member: its public keys and the epoch key wrapped for it.
	Enroll Kind = "enroll"
	// Change publishes new versions of files; its body is sealed.
	Change Kind = "change"
	// Leave says its machine left the remote, for another, and which members
	// it took away with it.
	Leave Kind = "leave"
)

// kindFormats is the format each kind is written in: the kinds the first
// version knew in format 1, and each later kind in the format it came with,
// never 1. A reader that meets a kind it does not know, in a format past 1,
// says a newer version wrote it.
var kindFormats = map[Kind]int{Genesis: formatFirst, Enroll: formatFirst, Change: formatFirst, Leave: formatLatest}

// format returns the format a record of kind k is written in, 0 for a kind
// this program does not know.
func (k Kind) format() int { return kindFormats[k] }

// Record is one entry of a machine's log.
type Record struct {
	// Machine wrote the record, in its own log.
	Machine string
	// Seq is the record's place in the log, from 1 with no gaps.
	Seq uint64
	// Prev is the digest of the record before it, zero for the first, so a
	// log cannot be reordered, cut or forked without it showing.
	Prev [32]byte
	// Epoch is the epoch the record was written in.
	Epoch uint64
	Kind  Kind
	// Body is as stored: sealed for Change, plain for the others.
	Body []byte
}

// signPurpose is what a record's signature is made for.
const signPurpose = "log record"

// Class is the class of files a log is for. Each class's records are signed,
// and their bodies sealed, under purposes of its own: one machine signs the
// records of every class with one key, and a record of one class never
// verifies as another's. Found by the review of the workspace engine's
// design: a remote serving one group's log where the other's belongs had
// it taken in, enrollments and all. Memory, the first class, signs under
// the purposes it always did, so a machine on an older version reads it.
type Class string

// The classes.
const (
	// Memory is Claude Code's memory, the first class, the zero value.
	Memory Class = ""
	// Workspace is the work outside git under a root such as C:\src.
	Workspace Class = "w1"
	// Config is the AI tools' declarations, under a root of this program's
	// own (design, milestone 4, step 14c).
	Config Class = "c1"
	// Talk is Claude Code's conversations, as pieces under a root of this
	// program's own (design 67, milestone 5).
	Talk Class = "t1"
)

// Valid tells whether c is a class this program knows. Found by the review
// of the class binding: an unknown class, as a typo, signed its records
// under a purpose of its own and named its versions as memory does.
func (c Class) Valid() bool { return c == Memory || c == Workspace || c == Config || c == Talk }

// Stored tells whether class c keeps a store of versions and runs the
// workspace engine: every class this program knows but memory's.
func (c Class) Stored() bool { return c.Valid() && c != Memory }

// Group names class c's group for a person: memory, workspace, config. A class this
// program does not know is named by itself, never taken for memory's: found
// by the independent review of step 14c1, a new class with no case here was
// told memory's commands.
func (c Class) Group() string {
	switch c {
	case Memory:
		return "memory"
	case Workspace:
		return "workspace"
	case Config:
		return "config"
	case Talk:
		return "conversations"
	}
	return fmt.Sprintf("%q", string(c))
}

// Purpose returns base for memory, and base marked with the class for any
// other: what a class signs, seals or digests under, so that nothing of one
// class is taken for another's.
func (c Class) Purpose(base string) string {
	if c == Memory {
		return base
	}
	return base + "/" + string(c)
}

// machineName is the form of a machine id, as internal/identity makes it.
var machineName = regexp.MustCompile(`^[0-9a-f]{32}$`)

// MaxRecord is the most bytes a stored record may hold. A writer never stores
// a larger one and a reader never reads one: a record is read whole, and a
// file planted where a record belongs must not fill the reader's memory. The
// largest measured, the first record of a machine publishing 1,373 memory
// files, held 646 KB, about 470 bytes for each version; this allows a cycle
// some 140,000 versions.
const MaxRecord = 64 << 20

// seqDigits is how many digits a sequence number is padded to in a name.
const seqDigits = 12

// Name returns where the record of machine at seq is stored. The sequence
// is zero-padded so that names sort as numbers do.
func Name(machine string, seq uint64) string {
	return fmt.Sprintf("logs/%s/%0*d", machine, seqDigits, seq)
}

// Digest returns the digest of a stored record, the next record's Prev.
func Digest(object []byte) [32]byte {
	return seal.Digest("record", object)
}

type outer struct {
	Record    string `json:"record"`
	Signature string `json:"signature"`
}

type inner struct {
	Format  int    `json:"format"`
	Machine string `json:"machine"`
	Seq     uint64 `json:"seq"`
	Prev    string `json:"prev"`
	Epoch   uint64 `json:"epoch"`
	Kind    Kind   `json:"kind"`
	Body    string `json:"body"`
}

// Sign returns the object to store at Name(r.Machine, r.Seq), signed with
// the writer's key. The signature covers the exact bytes of the record, so
// nothing depends on how JSON is written.
func Sign(r Record, key ed25519.PrivateKey) ([]byte, error) {
	return Memory.Sign(r, key)
}

// Sign is Sign for a record of class c.
func (c Class) Sign(r Record, key ed25519.PrivateKey) ([]byte, error) {
	if err := r.check(); err != nil {
		return nil, err
	}
	in, err := json.Marshal(inner{
		Format:  r.Kind.format(),
		Machine: r.Machine,
		Seq:     r.Seq,
		Prev:    hex.EncodeToString(r.Prev[:]),
		Epoch:   r.Epoch,
		Kind:    r.Kind,
		Body:    base64.StdEncoding.EncodeToString(r.Body),
	})
	if err != nil {
		return nil, fmt.Errorf("ledger: %w", err)
	}
	out, err := json.Marshal(outer{
		Record:    base64.StdEncoding.EncodeToString(in),
		Signature: base64.StdEncoding.EncodeToString(seal.Sign(key, c.Purpose(signPurpose), in)),
	})
	if err != nil {
		return nil, fmt.Errorf("ledger: %w", err)
	}
	return append(out, '\n'), nil
}

// ErrSignature reports a record its writer did not sign, or that was
// altered after signing.
var ErrSignature = errors.New("ledger: the record's signature is not its writer's")

// Open checks that object is the record stored at Name(machine, seq), signed
// by key, and returns it.
func Open(object []byte, machine string, seq uint64, key ed25519.PublicKey) (Record, error) {
	return Memory.Open(object, machine, seq, key)
}

// Open is Open for a record of class c: one of another class is not
// signed for it.
func (c Class) Open(object []byte, machine string, seq uint64, key ed25519.PublicKey) (Record, error) {
	in, sig, err := split(object)
	if err != nil {
		return Record{}, err
	}
	if !seal.Verify(key, c.Purpose(signPurpose), in, sig) {
		return Record{}, fmt.Errorf("%w: %s", ErrSignature, Name(machine, seq))
	}
	r, err := parse(in)
	if err != nil {
		return Record{}, err
	}
	if r.Machine != machine || r.Seq != seq {
		return Record{}, fmt.Errorf("ledger: %s holds the record of machine %s at %d", Name(machine, seq), r.Machine, r.Seq)
	}
	return r, nil
}

// Peek returns the record in object without checking its signature, for the
// one reader that has no key to check it with yet: a machine joining, which
// reads the genesis to learn the key it then verifies and shows the person.
// Nothing else may act on what Peek returns.
func Peek(object []byte) (Record, error) {
	in, _, err := split(object)
	if err != nil {
		return Record{}, err
	}
	return parse(in)
}

func split(object []byte) (in, sig []byte, err error) {
	var o outer
	if err := strict(object, &o); err != nil {
		return nil, nil, fmt.Errorf("ledger: not a record: %w", err)
	}
	in, err = base64.StdEncoding.DecodeString(o.Record)
	if err != nil {
		return nil, nil, fmt.Errorf("ledger: not a record: %w", err)
	}
	sig, err = base64.StdEncoding.DecodeString(o.Signature)
	if err != nil {
		return nil, nil, fmt.Errorf("ledger: not a record: %w", err)
	}
	return in, sig, nil
}

func parse(in []byte) (Record, error) {
	var i inner
	if err := strict(in, &i); err != nil {
		return Record{}, fmt.Errorf("ledger: not a record: %w", err)
	}
	switch {
	case i.Format > formatLatest:
		return Record{}, fmt.Errorf("ledger: the record is in format %d, written by a newer version of this program, which knows only up to %d", i.Format, formatLatest)
	case i.Format < formatFirst:
		return Record{}, fmt.Errorf("ledger: the record is in format %d, which this program does not know", i.Format)
	}
	if i.Kind.format() == 0 && i.Format > formatFirst {
		return Record{}, fmt.Errorf("ledger: the record is of kind %q, written by a newer version of this program, which does not know it", i.Kind)
	}
	r := Record{Machine: i.Machine, Seq: i.Seq, Epoch: i.Epoch, Kind: i.Kind}
	prev, err := hex.DecodeString(i.Prev)
	if err != nil || len(prev) != len(r.Prev) {
		return Record{}, errors.New("ledger: the record's previous digest is not 32 bytes of hex")
	}
	copy(r.Prev[:], prev)
	if r.Body, err = base64.StdEncoding.DecodeString(i.Body); err != nil {
		return Record{}, fmt.Errorf("ledger: the record's body is not base64: %w", err)
	}
	if err := r.check(); err != nil {
		return Record{}, err
	}
	if i.Format != r.Kind.format() {
		return Record{}, fmt.Errorf("ledger: a record of kind %s is written in format %d, not %d", r.Kind, r.Kind.format(), i.Format)
	}
	return r, nil
}

func (r Record) check() error {
	switch {
	case !machineName.MatchString(r.Machine):
		return fmt.Errorf("ledger: machine %q is not 32 lower-case hex digits", r.Machine)
	case r.Seq == 0:
		return errors.New("ledger: sequence numbers start at 1")
	case r.Seq == 1 && r.Prev != [32]byte{}:
		return errors.New("ledger: the first record has no previous one")
	case r.Seq > 1 && r.Prev == [32]byte{}:
		return fmt.Errorf("ledger: record %d does not name the one before it", r.Seq)
	case len(strconv.FormatUint(r.Seq, 10)) > seqDigits:
		return fmt.Errorf("ledger: sequence %d has more than %d digits", r.Seq, seqDigits)
	case r.Epoch == 0:
		return errors.New("ledger: epochs start at 1")
	case r.Kind.format() == 0:
		return fmt.Errorf("ledger: unknown kind of record %q", r.Kind)
	}
	return nil
}

// SealBody seals a Change record's body, bound to the record it belongs to.
func SealBody(key seal.EpochKey, r Record, body []byte) []byte {
	return Memory.SealBody(key, r, body)
}

// OpenBody opens the body of a Change record.
func OpenBody(key seal.EpochKey, r Record) ([]byte, error) {
	return Memory.OpenBody(key, r)
}

// SealBody is SealBody for a record of class c, bound to the class too.
func (c Class) SealBody(key seal.EpochKey, r Record, body []byte) []byte {
	return seal.Seal(key, body, c.bodyContext(r)...)
}

// OpenBody is OpenBody for a record of class c.
func (c Class) OpenBody(key seal.EpochKey, r Record) ([]byte, error) {
	return seal.Open(key, r.Body, c.bodyContext(r)...)
}

func (c Class) bodyContext(r Record) []string {
	return []string{c.Purpose("record body"), strconv.FormatUint(r.Epoch, 10), r.Machine, strconv.FormatUint(r.Seq, 10), string(r.Kind)}
}

// strict decodes JSON that holds exactly the fields of v and nothing after.
func strict(data []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if dec.More() {
		return errors.New("something follows it")
	}
	return nil
}
