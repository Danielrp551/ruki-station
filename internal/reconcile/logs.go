package reconcile

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"slices"

	"github.com/Danielrp551/ruki-station/internal/ledger"
	"github.com/Danielrp551/ruki-station/internal/remote"
)

// ErrTampered reports a remote whose logs are not what their writers wrote,
// or not what this machine read from them before: a record altered, a log
// rolled back below where it was read, or forked. Nothing is acted on.
var ErrTampered = errors.New("reconcile: the remote's logs are not what their writers wrote")

// changeBody is the body of a change record, before it is sealed.
type changeBody struct {
	Versions []Version `json:"versions"`
}

// readLogs reads every trusted member's log past where it was last read,
// this machine's own included: a record a stopped cycle left published is
// learned of instead of written twice. Members enrolled in what it reads are
// trusted from then on, and their logs read too.
//
// Each record must be signed by its log's machine, name the one before it,
// and be of the epoch this machine knows; the record last read must still be
// there, unchanged. Anything else stops the reading with ErrTampered.
func (s *session) readLogs(ctx context.Context) error {
	for grew := true; grew; {
		grew = false
		for _, machine := range slices.Sorted(maps.Keys(s.state.Members)) {
			// A machine another took away is read no further: what it
			// writes from then on may be anyone's.
			if s.takenAway(machine) && machine != s.m.Identity.Machine {
				continue
			}
			before := len(s.state.Members)
			if err := s.readLog(ctx, machine); err != nil {
				return err
			}
			if len(s.state.Members) != before {
				grew = true
			}
		}
	}
	s.read = true
	return nil
}

func (s *session) readLog(ctx context.Context, machine string) error {
	keys := s.state.Members[machine]
	pos := s.state.Logs[machine]
	if pos.Seq > 0 {
		object, err := s.m.Remote.Get(ctx, ledger.Name(machine, pos.Seq), ledger.MaxRecord)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			// Windows answers a network path out of reach as one that does
			// not exist (Go maps ERROR_BAD_NETPATH to fs.ErrNotExist): a share
			// that drops mid-cycle would look like a log rolled back. The
			// remote's format mark, which nothing removes, tells the two
			// apart. Suspected by the independent review.
			if err := CheckRemote(ctx, s.m.Remote); err != nil {
				return fmt.Errorf("reconcile: the remote cannot be read now; nothing was done: %w", err)
			}
			return fmt.Errorf("%w: record %d of %s, read before, is gone", ErrTampered, pos.Seq, machine)
		case errors.Is(err, remote.ErrTooLarge):
			return fmt.Errorf("%w: record %d of %s, read before, has changed: %w", ErrTampered, pos.Seq, machine, err)
		case err != nil:
			return err
		case ledger.Digest(object) != pos.digest():
			return fmt.Errorf("%w: record %d of %s, read before, has changed", ErrTampered, pos.Seq, machine)
		}
	}
	for seq := pos.Seq + 1; ; seq++ {
		object, err := s.m.Remote.Get(ctx, ledger.Name(machine, seq), ledger.MaxRecord)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if errors.Is(err, remote.ErrTooLarge) {
			return fmt.Errorf("%w: %w", ErrTampered, err)
		}
		if err != nil {
			return err
		}
		r, err := ledger.Open(object, machine, seq, keys.Signing)
		if err != nil {
			return fmt.Errorf("%w: %w", ErrTampered, err)
		}
		if r.Prev != pos.digest() {
			return fmt.Errorf("%w: record %d of %s does not follow the one before it", ErrTampered, seq, machine)
		}
		if r.Epoch != s.state.Epoch {
			return fmt.Errorf("reconcile: record %d of %s is of epoch %d, and this machine knows only %d", seq, machine, r.Epoch, s.state.Epoch)
		}
		if err := s.apply(r); err != nil {
			return err
		}
		pos = newPosition(seq, ledger.Digest(object))
		s.state.Logs[machine] = pos
	}
}

// apply takes in what one record says.
func (s *session) apply(r ledger.Record) error {
	switch r.Kind {
	case ledger.Genesis:
		if r.Seq != 1 {
			return fmt.Errorf("%w: %s has a genesis at %d", ErrTampered, r.Machine, r.Seq)
		}
	case ledger.Enroll:
		var e enrollment
		if err := json.Unmarshal(r.Body, &e); err != nil {
			return fmt.Errorf("%w: enroll record %d of %s does not read", ErrTampered, r.Seq, r.Machine)
		}
		if _, err := e.Member.fingerprint(); err != nil || !machineName.MatchString(e.Member.Machine) {
			return fmt.Errorf("%w: enroll record %d of %s holds no valid machine", ErrTampered, r.Seq, r.Machine)
		}
		known, ok := s.state.Members[e.Member.Machine]
		switch {
		case !ok:
			s.state.Members[e.Member.Machine] = e.Member
		case known.Recipient != e.Member.Recipient || !bytes.Equal(known.Signing, e.Member.Signing):
			return fmt.Errorf("%w: %s enrolled machine %s with keys other than it has", ErrTampered, r.Machine, e.Member.Machine)
		}
	case ledger.Leave:
		var b leaveBody
		if err := json.Unmarshal(r.Body, &b); err != nil {
			return fmt.Errorf("%w: leave record %d of %s does not read", ErrTampered, r.Seq, r.Machine)
		}
		for _, machine := range b.Removed {
			if !machineName.MatchString(machine) || machine == r.Machine {
				return fmt.Errorf("%w: leave record %d of %s takes away no valid machine", ErrTampered, r.Seq, r.Machine)
			}
		}
		if _, ok := s.state.Left[r.Machine]; !ok {
			s.state.Left[r.Machine] = departure{Seq: r.Seq, Removed: slices.Sorted(slices.Values(b.Removed)), Note: b.Note}
		}
	case ledger.Change:
		plain, err := ledger.OpenBody(s.key, r)
		if err != nil {
			return fmt.Errorf("%w: the body of record %d of %s does not open: %w", ErrTampered, r.Seq, r.Machine, err)
		}
		var body changeBody
		if err := json.Unmarshal(plain, &body); err != nil {
			return fmt.Errorf("%w: the body of record %d of %s does not read", ErrTampered, r.Seq, r.Machine)
		}
		for _, v := range body.Versions {
			if _, err := s.graph.Add(v); err != nil {
				return fmt.Errorf("%w: record %d of %s: %w", ErrTampered, r.Seq, r.Machine, err)
			}
		}
	}
	return nil
}

// ErrCopied reports a place in this machine's log already taken by other
// bytes: another machine writes with this machine's identity, or this
// machine's state was restored from an older copy. Nothing more is written.
var ErrCopied = errors.New("reconcile: this machine's log already has other records where it would write; is its identity on two machines, or its state restored from a backup?")

// append adds a record to this machine's log, after the last one it read.
func (s *session) append(ctx context.Context, kind ledger.Kind, body []byte) error {
	if !s.read {
		return errors.New("reconcile: appending before reading the logs")
	}
	me := s.m.Identity.Machine
	pos := s.state.Logs[me]
	r := ledger.Record{Machine: me, Seq: pos.Seq + 1, Prev: pos.digest(), Epoch: s.state.Epoch, Kind: kind, Body: body}
	if kind == ledger.Change {
		r.Body = ledger.SealBody(s.key, r, body)
	}
	object, err := ledger.Sign(r, s.m.Identity.Signing)
	if err != nil {
		return err
	}
	if len(object) > s.maxRecord {
		return fmt.Errorf("reconcile: the record would hold %d bytes, more than the %d any machine reads; nothing was published", len(object), s.maxRecord)
	}
	err = remote.Store(ctx, s.m.Remote, ledger.Name(me, r.Seq), object)
	if errors.Is(err, remote.ErrConflict) {
		return fmt.Errorf("%w (%s)", ErrCopied, ledger.Name(me, r.Seq))
	}
	if err != nil {
		return err
	}
	s.state.Logs[me] = newPosition(r.Seq, ledger.Digest(object))
	return nil
}
