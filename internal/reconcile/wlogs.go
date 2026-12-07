package reconcile

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"regexp"
	"slices"
	"time"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/ledger"
	"github.com/Danielrp551/ruki-station/internal/remote"
)

// The workspace class's records and logs (design, step 7e). Memory's are as
// they were: what follows is the workspace's alone.
//
// A workspace change record holds at most workspaceMaxVersions versions and
// workspaceMaxStored bytes as stored, and a reader takes none larger than
// workspaceMaxRecord: memory's 64 MiB would let a remote make every reader
// hold that much for each record. A cycle publishes what it made in as many
// records as those take, one after another, each taken into the store once
// stored, so a cycle stopped between them goes on from the next.
const (
	workspaceMaxVersions = 4000
	workspaceMaxStored   = 8 << 20
	workspaceMaxRecord   = workspaceMaxStored + 1<<20
)

// workspaceBodyFormat is the format of a workspace change record's body. A
// body of another is refused, never read in part: a field a later version
// adds (a detach, step 9) read as nothing would be a deletion. Format 2 adds
// the time the sender published it and the release it ran (design, step 12,
// R12); a body of format 1 is still read.
const workspaceBodyFormat = 2

// releaseName is what a release is named by: a version, a commit, "dev".
var releaseName = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z._+-]{0,63}$`)

// maxZone is the highest zone a Mark of the Web names (internal/workspace).
const maxZone = 4

// workspaceBody is the body of a workspace change record, before it is
// sealed: its format, the cycle of the machine that made it, which a
// receiver's caps count by (step 9), and the versions.
type workspaceBody struct {
	Format int    `json:"format"`
	Cycle  uint64 `json:"cycle"`
	// Time is when its sender published it, in Unix seconds, and Release
	// the program's version it ran: what a later prune, and a person
	// looking for which release sent what, read (format 2).
	Time     int64     `json:"time,omitempty"`
	Release  string    `json:"release,omitempty"`
	Versions []Version `json:"versions"`
}

// errNewerBody reports a change record of a body format this program does
// not know: its writer runs a newer version.
var errNewerBody = errors.New("reconcile: a change record is of a newer format than this program reads; update it on this machine")

// decodeWorkspaceBody decodes a workspace change record's body strictly: one
// JSON value, no field this program does not know, of its format, from a
// cycle, every version whole.
func decodeWorkspaceBody(plain []byte) (workspaceBody, error) {
	var b workspaceBody
	// Its format first, read alone: found by the independent review, a
	// newer body that adds a field, as one will, was refused for the field
	// before its format was looked at, and taken for the logs tampered with.
	var format struct {
		Format int `json:"format"`
	}
	if json.Unmarshal(plain, &format) == nil && format.Format > workspaceBodyFormat {
		return b, fmt.Errorf("%w (format %d; this program reads %d)", errNewerBody, format.Format, workspaceBodyFormat)
	}
	dec := json.NewDecoder(bytes.NewReader(plain))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&b); err != nil {
		return b, fmt.Errorf("its body does not read: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return b, errors.New("its body holds more than one value")
	}
	switch {
	case b.Format != 1 && b.Format != workspaceBodyFormat:
		return b, fmt.Errorf("its body is of no format (%d)", b.Format)
	case b.Cycle == 0:
		return b, errors.New("its body names no cycle")
	case b.Format == 1 && (b.Time != 0 || b.Release != ""):
		return b, errors.New("its body of format 1 holds a time or a release")
	case b.Format >= 2 && b.Time <= 0:
		return b, errors.New("its body names no time")
	case b.Format >= 2 && !releaseName.MatchString(b.Release):
		return b, fmt.Errorf("its body names no release (%q)", b.Release)
	}
	for _, v := range b.Versions {
		if err := checkWorkspaceVersion(v); err != nil {
			return b, err
		}
	}
	return b, nil
}

// checkWorkspaceVersion checks a workspace version is whole: as any
// version, of no negative size, of a zone that is one, and a deletion of no
// size or zone.
func checkWorkspaceVersion(v Version) error {
	if err := v.check(); err != nil {
		return err
	}
	switch {
	case v.Size < 0:
		return fmt.Errorf("reconcile: a version of %s has a size below nothing", v.Path)
	case v.Zone < 0 || v.Zone > maxZone:
		return fmt.Errorf("reconcile: a version of %s has no zone %d", v.Path, v.Zone)
	case v.Content == "" && (v.Size != 0 || v.Zone != 0):
		return fmt.Errorf("reconcile: a deletion of %s has a size or a zone", v.Path)
	}
	return nil
}

// applyWorkspace takes in the versions of workspace change record r, whose
// body opened as plain.
func (s *session) applyWorkspace(r ledger.Record, plain []byte) error {
	body, err := decodeWorkspaceBody(plain)
	if errors.Is(err, errNewerBody) {
		return fmt.Errorf("record %d of %s: %w", r.Seq, r.Machine, err)
	}
	if err != nil {
		return fmt.Errorf("%w: record %d of %s: %w", ErrTampered, r.Seq, r.Machine, err)
	}
	for _, v := range body.Versions {
		id, err := s.graph.Add(v)
		if err != nil {
			return fmt.Errorf("%w: record %d of %s: %w", ErrTampered, r.Seq, r.Machine, err)
		}
		s.store.note(id, origin{Machine: r.Machine, Cycle: body.Cycle})
	}
	return nil
}

// publish appends versions this machine made, in cycle, to its log, as
// workspace change records of what the caps take. Each group stays in one
// record (a rename's deletion and arrival: design, 09 Addendum I). Once a
// record is stored, its versions enter the graph, their paths are on them
// here, and the store takes both: before, neither (design, durable order,
// "record"), so a cycle stopped before a record leaves nothing that would
// keep the next from making its versions again. Nothing is published when a
// version is not whole.
//
// taken says the versions were taken from this machine's disk: Local moves
// to them. A merge or a conflict copy this machine made is not what its
// disk holds, and Local stays until the writer puts it in place (design,
// step 10, revision item 1). Every version is kept as coming from this
// machine's change: a merge's, so the caps count its writes here as that
// change's, as at every receiver (revision item 7); any, so status names
// this machine as the one that first published a conflict copy's content
// (sub-step 10c).
func (s *session) publish(ctx context.Context, groups [][]Version, cycle uint64, taken bool) error {
	for _, g := range groups {
		for _, v := range g {
			if err := checkWorkspaceVersion(v); err != nil {
				return err
			}
		}
	}
	if err := s.fitsTheGraph(slices.Concat(groups...)); err != nil {
		return err
	}
	for len(groups) > 0 {
		n := s.fit(groups)
		var versions []Version
		for {
			versions = slices.Concat(groups[:n]...)
			body, err := json.Marshal(workspaceBody{Format: workspaceBodyFormat, Cycle: cycle, Time: time.Now().Unix(), Release: s.workspaceRelease(), Versions: versions})
			if err != nil {
				return fmt.Errorf("reconcile: %w", err)
			}
			// What every member will read it as, first: found by the
			// independent review, a body they refuse (of no cycle, as a
			// counter starting at 0 would make) was stored all the same, in a
			// log nothing can take a record back from, and every member
			// stopped at it for good.
			if _, err := decodeWorkspaceBody(body); err != nil {
				return fmt.Errorf("reconcile: nothing was published: %w", err)
			}
			err = s.append(ctx, ledger.Change, body)
			if errors.Is(err, errRecordTooLarge) && n > 1 {
				n /= 2 // half as many, until a record holds them
				continue
			}
			if err != nil {
				return err
			}
			break
		}
		for _, v := range versions {
			id, err := s.graph.Add(v)
			if err != nil {
				return err
			}
			if taken {
				s.state.Local[v.Path] = id
			}
			s.store.note(id, origin{Machine: s.m.Identity.Machine, Cycle: cycle})
		}
		if err := s.store.flush(s.state, s.graph); err != nil {
			return err
		}
		groups = groups[n:]
	}
	return nil
}

// fitsTheGraph tells whether versions, published, would be taken into the
// graph of every member: none names as its parent a version of another
// file, known here or among them. Found by the independent review: such a
// version was stored before the graph refused it, and every member that
// read it stopped there for good.
func (s *session) fitsTheGraph(versions []Version) error {
	paths := map[string]string{}
	for _, v := range versions {
		paths[s.graph.ID(v)] = v.Path
	}
	for _, v := range versions {
		for _, p := range v.Parents {
			path, ok := paths[p]
			if known, in := s.graph.lookup(p); in {
				path, ok = known.Path, true
			}
			if ok && path != v.Path {
				return fmt.Errorf("reconcile: nothing was published: a version of %s names a parent that is %s's", v.Path, path)
			}
		}
	}
	return nil
}

// fit returns how many of groups, at least one, a record takes by its
// count of versions, s.maxVersions. What bytes it takes, append tells, and
// publish halves what it tries until a record holds it: at about 380 bytes
// a version, 4,000 make some 2.7 MB as stored, so the count binds first
// (map 8.9), and halving is for paths of unusual length.
func (s *session) fit(groups [][]Version) int {
	versions := 0
	for i, g := range groups {
		if i > 0 && versions+len(g) > s.maxVersions {
			return i
		}
		versions += len(g)
	}
	return len(groups)
}

// readWorkspaceLogs is readLogs for the workspace class (design, revision
// items 1, 3 and 12). Every log is fetched and checked first, each record
// spooled to a file of its own in the state folder, so nothing holds more
// than one record at a time; the leaves found are taken in on the way, as
// memory's are. Then the members' records are applied from the spool, oldest
// first in each log, each record's versions and its log's place taken into
// the store together, versions first. The last record read of each log is
// checked by what the remote tells of it, not read again, when it gave a
// tag to tell by. The logs are read again only when a member was let in or
// left: a cycle that read neither reads them once.
func (s *session) readWorkspaceLogs(ctx context.Context) error {
	for {
		members, left := len(s.state.Members), len(s.state.Left)
		sp := s.spoolLogs(ctx)
		if s.spooled != nil {
			s.spooled(sp)
		}
		err := s.applySpool(sp)
		sp.remove()
		if err != nil {
			return err
		}
		if s.anyTaken() || (len(s.state.Members) == members && len(s.state.Left) == left) {
			break
		}
	}
	s.read = true
	return nil
}

// spooled is a record fetched and checked, kept in a file of the state
// folder until it is taken in.
type spooled struct {
	file   string
	seq    uint64
	digest [32]byte
	// size and tag are what the remote told of the record, kept with the
	// log's place once it is taken in.
	size int64
	tag  string
	// enrolls is the member an enroll record lets in, nil for any other.
	enrolls *memberKeys
}

// spool is what fetching every log found: each member's records, and why
// each log stopped short, if it did.
type spool struct {
	logs   map[string][]spooled
	failed map[string]error
	files  []string
}

// remove removes what is left of the spool's files.
func (sp *spool) remove() {
	for _, f := range sp.files {
		_ = os.Remove(f)
	}
}

// spoolLogs fetches and checks the log of every member, and of every
// machine an enroll record it fetched names, as fetchAll does, keeping each
// record in a file of the state folder.
func (s *session) spoolLogs(ctx context.Context) *spool {
	sp := &spool{logs: map[string][]spooled{}, failed: map[string]error{}}
	keys := maps.Clone(s.state.Members)
	queue := slices.Sorted(maps.Keys(keys))
	for len(queue) > 0 {
		machine := queue[0]
		queue = queue[1:]
		recs, err := s.spoolLog(ctx, sp, machine, keys[machine])
		if _, member := s.state.Members[machine]; member {
			sp.logs[machine], sp.failed[machine] = recs, err
		}
		for _, rec := range recs {
			if rec.enrolls == nil {
				continue
			}
			if _, known := keys[rec.enrolls.Machine]; !known {
				keys[rec.enrolls.Machine] = *rec.enrolls
				queue = append(queue, rec.enrolls.Machine)
			}
		}
	}
	return sp
}

// spoolLog is fetchLog for the workspace class: it checks the record last
// read is still there, then fetches, checks and spools the records past it,
// up to and with a leave, taking that in.
func (s *session) spoolLog(ctx context.Context, sp *spool, machine string, keys memberKeys) ([]spooled, error) {
	pos := s.state.Logs[machine]
	if d, ok := s.state.Left[machine]; ok && pos.Seq >= d.Seq {
		return nil, nil
	}
	if pos.Seq > 0 {
		if err := s.checkLast(ctx, machine, pos); err != nil {
			return nil, err
		}
	}
	var out []spooled
	prev := pos.digest()
	for seq := pos.Seq + 1; ; seq++ {
		object, tag, err := s.getRecord(ctx, ledger.Name(machine, seq))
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
		if err := s.inGroup(r); err != nil {
			return out, err
		}
		rec := spooled{seq: seq, digest: ledger.Digest(object), size: int64(len(object)), tag: tag}
		if r.Kind == ledger.Enroll {
			var e enrollment
			if json.Unmarshal(r.Body, &e) == nil && machineName.MatchString(e.Member.Machine) {
				rec.enrolls = &e.Member
			}
		}
		if r.Kind == ledger.Leave {
			if err := s.depart(r); err != nil {
				return out, err
			}
		}
		if rec.file, err = s.spoolFile(sp, object); err != nil {
			return out, err
		}
		out = append(out, rec)
		if r.Kind == ledger.Leave {
			return out, nil
		}
		prev = rec.digest
	}
}

// spoolFile keeps object in a new file of the state folder and returns its
// name. The name is atomicfile's temporary one, so what a stop leaves is
// swept when the store is next opened.
func (s *session) spoolFile(sp *spool, object []byte) (string, error) {
	f, err := os.CreateTemp(s.m.State, atomicfile.TempPrefix+"spool-*")
	if err != nil {
		return "", fmt.Errorf("reconcile: %w", err)
	}
	sp.files = append(sp.files, f.Name())
	_, err = f.Write(object)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", fmt.Errorf("reconcile: %w", err)
	}
	return f.Name(), nil
}

// applySpool takes in the spooled records of the members, as readLogs
// applies fetched ones: each log oldest first, only this machine's own when
// a leave took any machine away, and stopping at the first log that stopped
// short.
func (s *session) applySpool(sp *spool) error {
	readers := slices.Sorted(maps.Keys(s.state.Members))
	if s.anyTaken() {
		readers = []string{s.m.Identity.Machine}
	}
	// Found by the independent review: memory takes in the logs as far as
	// they were fetched, then stops at the first that stopped short, and
	// saves nothing; a workspace record taken in is kept at once. A log cut
	// short by an error may hide a leave that takes away a machine whose
	// records would be kept. So a log that stopped short stops the reading
	// before anything is taken in.
	for _, machine := range readers {
		if err := sp.failed[machine]; err != nil {
			return err
		}
	}
	for _, machine := range readers {
		for _, rec := range sp.logs[machine] {
			if err := s.applySpooled(machine, rec); err != nil {
				return err
			}
		}
	}
	return nil
}

// applySpooled takes in one spooled record of machine's log: its versions,
// then the log's place, into the store, versions first (design, durable
// order, "read"). Nothing is flushed to disk: a stop loses nothing written,
// and what a power cut loses is read again.
func (s *session) applySpooled(machine string, rec spooled) error {
	object, err := atomicfile.ReadFileLimit(rec.file, workspaceMaxRecord)
	if err != nil {
		return fmt.Errorf("reconcile: a record read from the remote, kept here, does not read: %w", err)
	}
	if ledger.Digest(object) != rec.digest {
		return fmt.Errorf("reconcile: record %d of %s changed here since it was read", rec.seq, machine)
	}
	r, err := s.m.Class.Open(object, machine, rec.seq, s.state.Members[machine].Signing)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrTampered, err)
	}
	if err := s.apply(r); err != nil {
		return err
	}
	pos := newPosition(rec.seq, rec.digest)
	pos.Size, pos.Tag = rec.size, rec.tag
	s.state.Logs[machine] = pos
	if err := s.store.flush(s.state, s.graph); err != nil {
		return err
	}
	_ = os.Remove(rec.file)
	return nil
}

// checkLast tells whether the record last read of machine's log is still
// there as it was read. When the remote gave a tag for it, it is asked what
// it holds now, and only read again when that differs (design, finding 12):
// a tag is a change detector, so what tells is the digest of the bytes. A
// record asked of and not found is told from a remote out of reach by the
// remote's format mark, as fetchLog does after a read; a remote that cannot
// tell, as an older server, has the record read whole.
func (s *session) checkLast(ctx context.Context, machine string, pos position) error {
	name := ledger.Name(machine, pos.Seq)
	if st, ok := s.m.Remote.(remote.Streamer); ok && pos.Tag != "" {
		info, err := st.Stat(ctx, name)
		switch {
		case err == nil && info.Size == pos.Size && info.Tag == pos.Tag:
			return nil
		case errors.Is(err, fs.ErrNotExist):
			return s.lastGone(ctx, machine, pos)
		case err != nil && !errors.Is(err, errors.ErrUnsupported):
			return err
		}
	}
	object, tag, err := s.getRecord(ctx, name)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return s.lastGone(ctx, machine, pos)
	case errors.Is(err, remote.ErrTooLarge):
		return fmt.Errorf("%w: record %d of %s, read before, has changed: %w", ErrTampered, pos.Seq, machine, err)
	case err != nil:
		return err
	case ledger.Digest(object) != pos.digest():
		return fmt.Errorf("%w: record %d of %s, read before, has changed", ErrTampered, pos.Seq, machine)
	}
	// The tag of the answer that gave these very bytes, never of a later
	// ask: what is kept is what was checked.
	pos.Size, pos.Tag = int64(len(object)), tag
	s.state.Logs[machine] = pos
	return nil
}

// lastGone is the error for machine's record last read, not found.
func (s *session) lastGone(ctx context.Context, machine string, pos position) error {
	if err := CheckRemote(ctx, s.m.Remote, s.m.Class); err != nil {
		return fmt.Errorf("reconcile: the remote cannot be read now; nothing was done: %w", err)
	}
	return fmt.Errorf("%w: record %d of %s, read before, is gone", ErrTampered, pos.Seq, machine)
}

// getRecord reads the record called name, of at most workspaceMaxRecord
// bytes, and returns it with the tag the remote gave for these bytes, ""
// for none: a remote that does not stream has the record read whole each
// time it is checked.
func (s *session) getRecord(ctx context.Context, name string) ([]byte, string, error) {
	if st, ok := s.m.Remote.(remote.Streamer); ok {
		var b bytes.Buffer
		info, err := st.GetTo(ctx, name, workspaceMaxRecord, bufferSink{&b})
		if err != nil {
			return nil, "", err
		}
		return b.Bytes(), info.Tag, nil
	}
	object, err := s.m.Remote.Get(ctx, name, workspaceMaxRecord)
	return object, "", err
}

// bufferSink is a remote.Sink of a buffer.
type bufferSink struct{ *bytes.Buffer }

func (b bufferSink) Reset() error {
	b.Buffer.Reset()
	return nil
}
