package repos

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"
)

// Summary is what a look at the other machines' records found, kept for the
// notices to say without looking again (they read, within a second and a
// half, and start nothing).
type Summary struct {
	At int64 `json:"at"`
	// Waiting are the repositories waiting for the owner's yes, by owner.
	Waiting map[string]int `json:"waiting,omitempty"`
	// Unread are those no account here reads, by owner (FailAccess); SSO,
	// those whose organization wants single sign-on authorized (FailSSO).
	Unread map[string]int `json:"unread,omitempty"`
	SSO    map[string]int `json:"sso,omitempty"`
	// Outer are those that wait for the repository around them; Declined,
	// those of owners the owner said never to.
	// OuterHeld are those that wait inside a repository of an owner said
	// never to.
	Outer     int `json:"outer,omitempty"`
	OuterHeld int `json:"outerHeld,omitempty"`
	Declined  int `json:"declined,omitempty"`
	// ToClone are those of approved owners that the scheduled turn clones;
	// Failed, those it does not try again by itself for another reason.
	ToClone int `json:"toClone,omitempty"`
	Failed  int `json:"failed,omitempty"`
	// NoURL are those with no remote, which stay on their machine.
	NoURL int `json:"noURL,omitempty"`
	// Taken are those with something else at their path here.
	Taken int `json:"taken,omitempty"`
	// GoneThere are the paths the other machine had and has no more, which
	// stay here; BelowGone, those of the other machines below a repository
	// gone here, never cloned.
	GoneThere []string `json:"goneThere,omitempty"`
	BelowGone []string `json:"belowGone,omitempty"`
	// Short is how many bytes more the disk should have free for the
	// clones that wait for it.
	Short uint64 `json:"short,omitempty"`
	// Unreadable are the records that do not read, by machine, with why.
	Unreadable map[string]string `json:"unreadable,omitempty"`
}

// summarize counts choices.
func summarize(choices []Choice, seen []RecordSeen, at int64) *Summary {
	s := &Summary{At: at, Waiting: map[string]int{}, Unread: map[string]int{}, SSO: map[string]int{}, Unreadable: map[string]string{}}
	for _, ch := range choices {
		switch ch.Kind {
		case Waiting:
			s.Waiting[ch.Remote.Owner]++
		case ToClone:
			s.ToClone++
			if ch.Try != nil && ch.Try.Kind == FailDisk {
				s.Short = max(s.Short, ch.Try.Short)
			}
		case NoURL:
			s.NoURL++
		case Taken:
			s.Taken++
		case GoneThere:
			s.GoneThere = append(s.GoneThere, ch.Repo.Path)
		case BelowGone:
			s.BelowGone = append(s.BelowGone, ch.Repo.Path)
		case Outer:
			if ch.Held {
				s.OuterHeld++
			} else {
				s.Outer++
			}
		case Declined:
			s.Declined++
		case Tried:
			switch {
			case ch.Try != nil && ch.Try.Kind == FailAccess:
				s.Unread[ch.Remote.Owner]++
			case ch.Try != nil && ch.Try.Kind == FailSSO:
				s.SSO[ch.Remote.Owner]++
			default:
				s.Failed++
			}
		}
	}
	for _, r := range seen {
		if r.Err != nil {
			s.Unreadable[r.Machine] = r.Err.Error()
		}
	}
	return s
}

// TurnReport is what a scheduled turn did of the repositories.
type TurnReport struct {
	// Busy tells that another command had them: nothing was done.
	Busy bool
	// Scanned tells the repositories here were scanned; Found how many,
	// Complete whether the scan went to its end. Recorded tells this
	// machine's record was written into the config group's root.
	Scanned  bool
	Found    int
	Complete bool
	Recorded bool
	// Cloned are the repositories cloned, by path; Failed those that could
	// not be, with why.
	Cloned []string
	Failed []string
	// Held says why no clone came by itself, "" when none was held.
	Held string
	// Summary is what the records' look found.
	Summary *Summary
}

// TurnOptions bound a turn.
type TurnOptions struct {
	// ScanUntil is when a scan stops; Until, after which no clone starts,
	// and End, when one under way is ended.
	ScanUntil, Until, End time.Time
	// Battery and Metered tell whether the machine runs on its battery, and
	// on a connection that costs by what it carries: clones wait then
	// (D16-6). Nil asks the system.
	Battery, Metered func() bool
}

// Turn is the scheduled turn of the repositories: the scan and the record,
// at most every six hours, then a clone at a time of what approved owners
// have on the other machines and this one lacks, within the turn's time,
// not on battery nor on a metered connection (D16-6). What it could not do
// is said, and none of it asks anything of anybody.
func Turn(ctx context.Context, m Machine, o TurnOptions) (TurnReport, error) {
	var r TurnReport
	s, err := Open(m)
	if errors.Is(err, ErrBusy) {
		r.Busy = true
		return r, nil
	}
	if err != nil {
		return r, err
	}
	defer s.Close()
	var errs []error
	scanned, cut, wrote, err := s.Scan(ctx, o.ScanUntil, false)
	r.Scanned, r.Recorded = scanned, wrote
	if scanned {
		r.Found, r.Complete = len(s.State.Known), !cut
	}
	if err != nil {
		errs = append(errs, err)
	}
	choices, seen := s.Choose(ctx, false)
	s.State.Turn = summarize(choices, seen, m.now().Unix())
	if err := s.save(); err != nil {
		return r, errors.Join(append(errs, err)...)
	}
	r.Summary = s.State.Turn
	todo := slices.DeleteFunc(slices.Clone(choices), func(ch Choice) bool { return ch.Kind != ToClone })
	battery, metered := o.Battery, o.Metered
	if battery == nil {
		battery = OnBattery
	}
	if metered == nil {
		metered = Metered
	}
	switch {
	case len(todo) == 0:
	case battery():
		r.Held = "this machine runs on its battery"
	case metered():
		r.Held = "the connection is metered"
	}
	if r.Held != "" {
		return r, errors.Join(errs...)
	}
	for _, ch := range todo {
		now := m.now()
		if ctx.Err() != nil || (!o.Until.IsZero() && now.After(o.Until)) {
			break
		}
		left := 30 * time.Minute
		if !o.End.IsZero() {
			left = o.End.Sub(now)
		}
		if left < time.Minute {
			break
		}
		out := s.Clone(ctx, ch, false, left)
		switch {
		case out.Already:
		case out.Done:
			r.Cloned = append(r.Cloned, ch.Repo.Path)
			s.State.Came = append(s.State.Came, Came{Path: ch.Repo.Path, At: m.now().Unix()})
		default:
			why := out.Failure.Said()
			if out.Why != "" && out.Why != why {
				why += " (" + out.Why + ")"
			}
			r.Failed = append(r.Failed, ch.Repo.Path+": "+why)
		}
		// What came is said for a week at most, whoever reads it.
		week := m.now().Add(-7 * 24 * time.Hour).Unix()
		s.State.Came = slices.DeleteFunc(s.State.Came, func(c Came) bool { return c.At < week })
		if err := s.save(); err != nil {
			return r, errors.Join(append(errs, err)...)
		}
		if out.Failure == FailDisk {
			break // the floor holds the rest back too
		}
	}
	if len(r.Cloned) > 0 || len(r.Failed) > 0 {
		choices, seen = s.Choose(ctx, false)
		s.State.Turn = summarize(choices, seen, m.now().Unix())
		r.Summary = s.State.Turn
		if err := s.save(); err != nil {
			errs = append(errs, err)
		}
	}
	return r, errors.Join(errs...)
}

// Owners says the owners of a summary's counts, the most first.
func Owners(counts map[string]int) []string {
	out := make([]string, 0, len(counts))
	for o := range counts {
		out = append(out, o)
	}
	slices.SortFunc(out, func(a, b string) int {
		if counts[a] != counts[b] {
			return counts[b] - counts[a]
		}
		return strings.Compare(a, b)
	})
	return out
}

// Total sums a summary's counts.
func Total(counts map[string]int) int {
	n := 0
	for _, c := range counts {
		n += c
	}
	return n
}
