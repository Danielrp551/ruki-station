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
//
// Reading goes in two steps, so that what it takes in does not depend on
// the order of the logs. Every log is first fetched and checked as far as it
// goes, members' and those of the machines their enroll records name, and
// the leave records found are taken in. When a leave took any machine away,
// nothing else is taken in but this machine's own log: this machine is to
// stop synchronizing there, and a machine taken away may have written
// anything since. Otherwise the members' logs are taken in. Found by the
// independent review: read in one step, a machine taken away whose id came
// first had its log taken in before the leave that took it away was read. A
// log is read no further than its machine's leave: the program never writes
// after it.
func (s *session) readLogs(ctx context.Context) error {
	if s.m.Class == ledger.Workspace {
		return s.readWorkspaceLogs(ctx)
	}
	me := s.m.Identity.Machine
	for moved := true; moved; {
		before := s.progress()
		logs, failed := s.fetchAll(ctx)
		readers := slices.Sorted(maps.Keys(s.state.Members))
		if s.anyTaken() {
			readers = []string{me}
			moved = false
		}
		for _, machine := range readers {
			for _, f := range logs[machine] {
				if err := s.apply(f.record); err != nil {
					return err
				}
				s.state.Logs[machine] = newPosition(f.record.Seq, ledger.Digest(f.object))
			}
			if err := failed[machine]; err != nil {
				return err
			}
		}
		moved = moved && s.progress() != before
	}
	s.read = true
	return nil
}

// fetchAll fetches the log of every member, and of every machine an enroll
// record it fetched names, to find every leave whatever order the logs come
// in; it returns the members' logs, and why each stopped short.
func (s *session) fetchAll(ctx context.Context) (map[string][]fetched, map[string]error) {
	logs, failed := map[string][]fetched{}, map[string]error{}
	keys := maps.Clone(s.state.Members)
	queue := slices.Sorted(maps.Keys(keys))
	for len(queue) > 0 {
		machine := queue[0]
		queue = queue[1:]
		recs, err := s.fetchLog(ctx, machine, keys[machine])
		if _, member := s.state.Members[machine]; member {
			logs[machine], failed[machine] = recs, err
		}
		for _, f := range recs {
			var e enrollment
			if f.record.Kind != ledger.Enroll || json.Unmarshal(f.record.Body, &e) != nil || !machineName.MatchString(e.Member.Machine) {
				continue
			}
			if _, known := keys[e.Member.Machine]; !known {
				keys[e.Member.Machine] = e.Member
				queue = append(queue, e.Member.Machine)
			}
		}
	}
	return logs, failed
}

// anyTaken tells whether a leave took any machine away.
func (s *session) anyTaken() bool {
	for _, d := range s.state.Left {
		if len(d.Removed) > 0 {
			return true
		}
	}
	return false
}

// progress counts the records reading has taken in: a member enrolled is
// learned of through one.
func (s *session) progress() uint64 {
	var n uint64
	for _, pos := range s.state.Logs {
		n += pos.Seq
	}
	return n
}

// fetched is a record of a log, its signature and its place checked, not yet
// taken in.
type fetched struct {
	object []byte
	record ledger.Record
}

// fetchLog fetches and checks the records of machine's log, signed with
// keys, past where it was read, up to and with its leave record, taking that
// in; it returns those it checked, and why it stopped before the log's end,
// if it did.
func (s *session) fetchLog(ctx context.Context, machine string, keys memberKeys) ([]fetched, error) {
	pos := s.state.Logs[machine]
	if d, ok := s.state.Left[machine]; ok && pos.Seq >= d.Seq {
		return nil, nil
	}
	if pos.Seq > 0 {
		object, err := s.m.Remote.Get(ctx, ledger.Name(machine, pos.Seq), ledger.MaxRecord)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			// Windows answers a network path out of reach as one that does
			// not exist (Go maps ERROR_BAD_NETPATH to fs.ErrNotExist): a share
			// that drops mid-cycle would look like a log rolled back. The
			// remote's format mark, which nothing removes, tells the two
			// apart. Suspected by the independent review.
			if err := CheckRemote(ctx, s.m.Remote, s.m.Class); err != nil {
				return nil, fmt.Errorf("reconcile: the remote cannot be read now; nothing was done: %w", err)
			}
			return nil, fmt.Errorf("%w: record %d of %s, read before, is gone", ErrTampered, pos.Seq, machine)
		case errors.Is(err, remote.ErrTooLarge):
			return nil, fmt.Errorf("%w: record %d of %s, read before, has changed: %w", ErrTampered, pos.Seq, machine, err)
		case err != nil:
			return nil, err
		case ledger.Digest(object) != pos.digest():
			return nil, fmt.Errorf("%w: record %d of %s, read before, has changed", ErrTampered, pos.Seq, machine)
		}
	}
	var out []fetched
	prev := pos.digest()
	for seq := pos.Seq + 1; ; seq++ {
		object, err := s.m.Remote.Get(ctx, ledger.Name(machine, seq), ledger.MaxRecord)
		if errors.Is(err, fs.ErrNotExist) {
			return out, nil
		}
		if errors.Is(err, remote.ErrTooLarge) {
			return out, fmt.Errorf("%w: %w", ErrTampered, err)
		}
		if err != nil {
			return out, err
		}
		r, err := s.m.Class.Open(object, machine, seq, keys.Signing)
		if err != nil {
			return out, fmt.Errorf("%w: %w", ErrTampered, err)
		}
		if r.Prev != prev {
			return out, fmt.Errorf("%w: record %d of %s does not follow the one before it", ErrTampered, seq, machine)
		}
		if r.Epoch != s.state.Epoch {
			return out, fmt.Errorf("reconcile: record %d of %s is of epoch %d, and this machine knows only %d", seq, machine, r.Epoch, s.state.Epoch)
		}
		if r.Kind == ledger.Leave {
			if err := s.depart(r); err != nil {
				return out, err
			}
			return append(out, fetched{object, r}), nil
		}
		out = append(out, fetched{object, r})
		prev = ledger.Digest(object)
	}
}

// apply takes in what one record says.
func (s *session) apply(r ledger.Record) error {
	if err := s.inGroup(r); err != nil {
		return err
	}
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
		return s.depart(r)
	case ledger.Change:
		plain, err := s.m.Class.OpenBody(s.key, r)
		if err != nil {
			return fmt.Errorf("%w: the body of record %d of %s does not open: %w", ErrTampered, r.Seq, r.Machine, err)
		}
		if s.m.Class == ledger.Workspace {
			return s.applyWorkspace(r, plain)
		}
		var body changeBody
		if err := json.Unmarshal(plain, &body); err != nil {
			return fmt.Errorf("%w: the body of record %d of %s does not read", ErrTampered, r.Seq, r.Machine)
		}
		for _, v := range body.Versions {
			if s.m.Class == ledger.Memory {
				// Memory has none of the workspace's fields; a member's
				// record carrying them, as a newer version's might, is taken
				// without them, so that the state stays one an older version
				// reads. Found by the review of the class binding.
				v.Size, v.Zone, v.Time = 0, 0, 0
			}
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

// errRecordTooLarge reports a record larger than any machine reads, which
// is not stored.
var errRecordTooLarge = errors.New("reconcile: a record too large")

// recordTooLarge is errRecordTooLarge, saying what memory always said:
// found by the independent review, memory's message had changed.
type recordTooLarge struct{ size, max int }

func (e recordTooLarge) Error() string {
	return fmt.Sprintf("reconcile: the record would hold %d bytes, more than the %d any machine reads; nothing was published", e.size, e.max)
}

func (e recordTooLarge) Is(target error) bool { return target == errRecordTooLarge }

// append adds a record to this machine's log, after the last one it read.
func (s *session) append(ctx context.Context, kind ledger.Kind, body []byte) error {
	if !s.read {
		return errors.New("reconcile: appending before reading the logs")
	}
	me := s.m.Identity.Machine
	pos := s.state.Logs[me]
	r := ledger.Record{Machine: me, Seq: pos.Seq + 1, Prev: pos.digest(), Epoch: s.state.Epoch, Kind: kind, Body: body}
	if kind == ledger.Change {
		r.Body = s.m.Class.SealBody(s.key, r, body)
	}
	object, err := s.m.Class.Sign(r, s.m.Identity.Signing)
	if err != nil {
		return err
	}
	if len(object) > s.maxRecord {
		return recordTooLarge{len(object), s.maxRecord}
	}
	// A preview's session puts nothing (wpreview.go).
	if !s.dry {
		err = remote.Store(ctx, s.m.Remote, ledger.Name(me, r.Seq), object)
	}
	if errors.Is(err, remote.ErrConflict) {
		return fmt.Errorf("%w (%s)", ErrCopied, ledger.Name(me, r.Seq))
	}
	if err != nil {
		return err
	}
	s.state.Logs[me] = newPosition(r.Seq, ledger.Digest(object))
	return nil
}
