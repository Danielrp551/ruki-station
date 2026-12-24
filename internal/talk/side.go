package talk

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
)

// Side files (research 73, 15b1: side files): the files of a conversation's
// folder that are written whole (a subagent's meta.json, a record of model
// calls, results of tools). Their versions carry no lineage, so the clocks
// alone cannot say which is newer (74, 7): a version is newer only by both
// counts, that it came here after this machine's own, by this machine's
// clock, and that its writer's time is later. Where the counts disagree, it
// was changed on two machines: this machine's stays, the other stays in the
// bucket, and it is said (the owner's D15b-2).

// sidesKept is how long a side file changed on two machines is remembered as
// said: as long as the bucket keeps a version (the owner's D15-5).
const sidesKept = 30 * 24 * time.Hour

// errSideChanged is a side file that changed as it was to be put in place.
var errSideChanged = errors.New("talk: it changed as it was to be put in place")

// side puts in place of the side file here, as the cutter cut it (known), a
// version of the group newer by both counts, when its conversation is closed
// here and nobody wrote the file in the last minute. A version where the two
// counts disagree was changed on two machines: it is said once (kept in
// found.json by both digests, and counted each turn), and it keeps nothing
// from being put in place that is newer than it by both counts too. It tells
// whether it put one, and what the cutter is to remember then.
func (s Shadow) side(file string, t Tree, heads []Chain, known cutState, l look, r *ShadowReport) (cutState, bool) {
	if !t.Has(known.Sum) {
		// A version the group does not have is never written over.
		return cutState{}, false
	}
	newest := -1
	var disagree []Chain
	for i, h := range heads {
		sum := h.End().Sum
		if sum == known.Sum {
			continue
		}
		came, later := s.cameAfter(t, known.Sum, h), t.Latest(sum) > t.Latest(known.Sum)
		if came != later {
			disagree = append(disagree, h)
			continue
		}
		if came && (newest < 0 || t.Latest(sum) > t.Latest(heads[newest].End().Sum) ||
			(t.Latest(sum) == t.Latest(heads[newest].End().Sum) && sum < heads[newest].End().Sum)) {
			newest = i
		}
	}
	listed := false
	for _, d := range disagree {
		r.TwoMachinesNow++
		key := "s " + known.Sum + " " + d.End().Sum
		if s.memo != nil {
			s.memo.seen[key] = true
			if s.memo.Sides[key] != 0 {
				continue
			}
			s.memo.Sides[key] = max(s.now().Unix(), 1)
			s.memo.changed = true
		}
		if !listed {
			r.TwoMachines = append(r.TwoMachines, file)
			listed = true
		}
	}
	if newest < 0 {
		return cutState{}, false
	}
	c := heads[newest]
	for _, d := range disagree {
		if !s.cameAfter(t, d.End().Sum, c) || t.Latest(c.End().Sum) <= t.Latest(d.End().Sum) {
			// Not newer than one changed on two machines: this machine's stays.
			return cutState{}, false
		}
	}
	_, id, _, _ := conversationOf(file)
	why := l.why(id)
	switch {
	case why != "":
	case s.now().Sub(time.Unix(0, known.Mtime)) <= untouched:
		why = whyTouched
	case !s.WriteUntil.IsZero() && s.now().After(s.WriteUntil):
		why = whyLate
	}
	if why == "" && s.Free != nil {
		free, err := s.Free(s.Projects)
		switch {
		case err != nil:
			why = whyNoFree
			r.Problems = append(r.Problems, fmt.Sprintf("%s: the free space where it is: %v", file, err))
		case free < s.Floor+uint64(c.Size()): //nolint:gosec // a size, never negative
			why = whyNoRoom
			s.short(free, s.Floor+uint64(c.Size())) //nolint:gosec // a size, never negative
		}
	}
	if why == "" {
		// Read again right before it is written.
		why = s.openNow().why(id)
	}
	if why != "" {
		r.NotAdded[why]++
		return cutState{}, false
	}
	got, err := s.putSide(file, c, known)
	if err != nil {
		if !errors.Is(err, errSideChanged) {
			r.Problems = append(r.Problems, fmt.Sprintf("%s: not put in place: %v", file, err))
		} else {
			r.NotAdded[whyChanged]++
		}
		return cutState{}, false
	}
	r.SidePut++
	r.SidePutBytes += c.Size()
	return got, true
}

// cameAfter tells whether content other came here after this machine's copy
// of the file, the content here: after this machine cut it, by its own clock
// (when it was first found in the root, against when its own piece was cut).
// A copy that came from the group and was never cut here is weighed by the
// clock of a machine that cut both, else by when each was first found here.
// What was found before this was kept is not known, and is not after.
func (s Shadow) cameAfter(t Tree, here string, other Chain) bool {
	arrived := seenOf(other)
	own, ownCut := false, int64(0)
	cutBy := map[string]int64{}
	for _, p := range t.bySum[here] {
		if p.Machine == s.Machine {
			own = true
			ownCut = max(ownCut, p.Time)
		}
		cutBy[p.Machine] = max(cutBy[p.Machine], p.Time)
	}
	if own {
		return arrived > 0 && arrived > ownCut
	}
	for _, p := range t.bySum[other.End().Sum] {
		if at, ok := cutBy[p.Machine]; ok {
			return p.Time > at
		}
	}
	came := seenOf(t.Chain(here))
	return arrived > 0 && came > 0 && arrived > came
}

// seenOf is when the last of c's pieces was first found here, zero when one of
// them is not known.
func seenOf(c Chain) int64 {
	var m int64
	for _, p := range c {
		if p.Seen == 0 {
			return 0
		}
		m = max(m, p.Seen)
	}
	return m
}

// putSide writes content c beside the file under a temporary name, checks
// it, gives it its writer's time, and renames it over the file, which must be
// as the cutter cut it right before. It returns what the cutter is to
// remember.
func (s Shadow) putSide(file string, c Chain, known cutState) (cutState, error) {
	path := filepath.Join(s.Projects, filepath.FromSlash(file))
	h := sha256.New()
	pend, err := atomicfile.PrepareFrom(path, func(w io.Writer) error {
		_, err := s.write(io.MultiWriter(w, h), c)
		return err
	})
	if err != nil {
		return cutState{}, err
	}
	if hex.EncodeToString(h.Sum(nil)) != c.End().Sum {
		pend.Abort()
		return cutState{}, errWrong
	}
	state, err := h.(interface{ MarshalBinary() ([]byte, error) }).MarshalBinary()
	if err != nil {
		pend.Abort()
		return cutState{}, err
	}
	// Its writer's time, never later than now.
	at := time.Unix(0, c[0].Mtime)
	if now := s.now(); at.After(now) {
		at = now
	}
	if err := pend.Chtimes(at); err != nil {
		pend.Abort()
		return cutState{}, err
	}
	if s.testHook != nil {
		s.testHook("side", path)
	}
	err = pend.CommitIf(func() error {
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		if info.Size() != known.Size || info.ModTime().UnixNano() != known.Mtime {
			return errSideChanged
		}
		f, id, err := openShared(path)
		if err != nil {
			return err
		}
		_ = f.Close()
		if id != known.ID {
			return errSideChanged
		}
		return nil
	})
	if err != nil {
		return cutState{}, err
	}
	return placedState(path, shadowFile{Sum: c.End().Sum, Size: c.Size(), Hash: state})
}
