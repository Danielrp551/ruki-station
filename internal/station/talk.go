package station

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/claudestate"
	"github.com/Danielrp551/ruki-station/internal/diskspace"
	"github.com/Danielrp551/ruki-station/internal/lockfile"
	"github.com/Danielrp551/ruki-station/internal/notices"
	"github.com/Danielrp551/ruki-station/internal/reconcile"
	"github.com/Danielrp551/ruki-station/internal/talk"
)

// The conversations group (design 67, milestone 5): what this machine's
// conversations added is cut into pieces of the group's root before each
// cycle and preview; after a cycle that ended well, the pieces are put back
// together, first in a folder of this program's own. Nothing of Claude Code is
// touched until placing is turned on, on this machine (Placing): then what
// came is placed, and added at the end of a conversation here that is behind
// and closed (research 73, 15b1).

// A turn of the conversations group ends before the scheduled task is stopped
// at ten minutes: the cut takes at most two, the cycle five more, and the
// putting together what is left until the ninth; no writing into Claude
// Code's files starts after the eighth. What is not reached is the next
// turn's.
const (
	talkCutTime    = 2 * time.Minute
	talkCycleTime  = 5 * time.Minute
	talkWriteTime  = 8 * time.Minute
	talkShadowTime = 9 * time.Minute
)

// talkRecheck is how long after a batch written into Claude Code's files the
// registrations are read again: a Claude Code reads a conversation a third of
// a second before it registers (research 73, T17).
var talkRecheck = 2 * time.Second

// talkFloor and talkCeiling bound what a machine keeps free of its disk,
// whatever comes (design 67, "What it costs"): a twentieth of the disk, never
// less than 20 GB, nor more than 50 GB (the owner's decision of 2026-12-23: a
// twentieth of a disk of 1.9 TB, 95 GB, kept the laptop from putting
// anything together with 93 GB free).
const (
	talkFloor   = 20 << 30
	talkCeiling = 50 << 30
)

// floorOf is what must stay free on the disk that holds dir.
func floorOf(dir string) uint64 {
	size, err := diskspace.Size(dir)
	if err != nil {
		return talkFloor
	}
	return floorFor(size)
}

// floorFor is what must stay free on a disk of size bytes.
func floorFor(size uint64) uint64 { return min(max(size/20, talkFloor), talkCeiling) }

// Talk returns this machine's station for its conversations group.
func (s Station) Talk() Station {
	s.group = talkGroup
	return s
}

func (s Station) talkPath(name string) string { return filepath.Join(s.Talk().syncDir(), name) }

// TalkCut is what the last cut did, and when, and what was found of the
// notes of a writing that a turn before left (talk.Shadow.Forward).
type TalkCut struct {
	At         time.Time          `json:"at"`
	Report     talk.CutReport     `json:"report"`
	Err        string             `json:"err,omitempty"`
	Forward    talk.ForwardReport `json:"forward"`
	ForwardErr string             `json:"forwardErr,omitempty"`
}

// TalkShadow is what the last putting together did, and when.
type TalkShadow struct {
	At     time.Time         `json:"at"`
	Report talk.ShadowReport `json:"report"`
	Err    string            `json:"err,omitempty"`
}

// projectsFolder is Claude Code's projects folder: the one every profile
// leads to. Profiles with folders of their own are refused (design 67,
// "Writing"): one root takes one folder.
func (s Station) projectsFolder() (string, error) {
	_, projects, err := s.talkProfiles()
	return projects, err
}

// talkProfiles reads Claude Code's profiles once, for a turn: their projects
// folder, and, for whoever writes into it, their registrations. One that
// cannot be read refuses the turn: what is open here could not be told
// (research 73, condition 3).
func (s Station) talkProfiles() ([]claudestate.Profile, string, error) {
	profiles, err := claudestate.Profiles(s.UserHome)
	if err != nil {
		return nil, "", fmt.Errorf("station: Claude Code's profiles: %w", err)
	}
	projects, err := projectsOf(profiles)
	return profiles, projects, err
}

// projectsOf is the one projects folder profiles lead to.
func projectsOf(profiles []claudestate.Profile) (string, error) {
	dirs := claudestate.ProjectsDirs(profiles)
	switch len(dirs) {
	case 0:
		return "", errors.New("station: no profile of Claude Code has a projects folder")
	case 1:
		return dirs[0], nil
	}
	return "", fmt.Errorf("station: the profiles of Claude Code keep their conversations in %d folders (%s): join them first (config profiles --join)", len(dirs), strings.Join(dirs, ", "))
}

// cutTalk cuts what this machine's conversations added into pieces of root,
// for at most until, and keeps what it did. Two cuts never run at once. A
// turn (forward) first takes forward the notes of a writing that a turn
// before left, under the same lock: a turn cuts first, and a note found
// later would let the cutter send this program's bytes as this machine's
// (research 74, 4). A preview leaves them; the cutter leaves their files alone.
func (s Station) cutTalk(ctx context.Context, root, machine string, until time.Time, forward bool) (err error) {
	t := s.Talk()
	if err := os.MkdirAll(t.syncDir(), 0o700); err != nil {
		return err
	}
	keep := TalkCut{}
	// Whatever stops it is kept, for status to say: a projects folder that
	// cannot be told is no reason to say nothing.
	defer func() {
		keep.At = time.Now()
		if err != nil {
			keep.Err = err.Error()
		}
		if b, merr := json.Marshal(keep); merr == nil {
			_ = atomicfile.Replace(s.talkPath("cut-last.json"), b)
		}
	}()
	profiles, projects, err := s.talkProfiles()
	if err != nil {
		return err
	}
	l, err := lockfile.Acquire(s.talkPath("cut.lock"))
	if err != nil {
		return fmt.Errorf("station: another command cuts the conversations now: %w", err)
	}
	defer func() { _ = l.Release() }()
	if forward {
		place, perr := s.Placing()
		sh, _ := s.talkShadow(root, machine, projects, profiles, place && perr == nil)
		if keep.Forward, err = sh.Forward(); err != nil {
			keep.ForwardErr = err.Error()
		}
	}
	c := talk.Cutter{Projects: projects, Root: root, StatePath: s.talkPath("cut.json"), Machine: machine, IndexPath: s.talkPath("pieces.json"),
		NotesPath: s.talkPath("writing.json"), Skip: talk.TempSkip(talkTemps()...), Until: until}
	keep.Report, err = c.Cut(ctx)
	return err
}

// talkShadow is the shadow of this machine's conversations group: what puts
// the pieces back together, and, with place, writes them into Claude Code's
// folder. It knows what is open here by one reading of the profiles. leftover
// says, once it ran, the registrations its readings found left from before
// the machine started (research 79).
func (s Station) talkShadow(root, machine, projects string, profiles []claudestate.Profile, place bool) (talk.Shadow, func() []string) {
	list := s.processes
	if list == nil {
		list = claudestate.Running
	}
	// The registrations are read again at each look; the programs running,
	// which only tell a Claude Code with its config folder elsewhere, are
	// listed again after five seconds: placing thousands of files looks once
	// for each.
	var listed []claudestate.Process
	var listedErr error
	var listedAt time.Time
	processes := func() ([]claudestate.Process, error) {
		if listedAt.IsZero() || time.Since(listedAt) > 5*time.Second {
			listed, listedErr = list()
			listedAt = time.Now()
		}
		return listed, listedErr
	}
	// The windows of each conversation, as the last reading found them; and
	// the registrations left from before the machine started, of every one.
	var last claudestate.Opened
	leftover := map[string]bool{}
	sh := talk.Shadow{Place: place, KeepDays: keepDays(profiles), Root: root, IndexPath: s.talkPath("pieces.json"), Dir: s.talkPath("shadow"),
		StatePath: s.talkPath("shadow.json"), MemoPath: s.talkPath("found.json"), NotesPath: s.talkPath("writing.json"), AsideDir: s.talkPath("aside"),
		BehindPath: s.talkPath("behind.json"), LeftDir: s.talkPath("exits"),
		Projects: projects, Machine: machine, CutPath: s.talkPath("cut.json"), Free: diskspace.Free,
		Floor: max(floorOf(s.Talk().syncDir()), floorOf(projects)), RecheckAfter: talkRecheck,
		Open: func() (map[string]bool, error) {
			// A window that left at /exit runs on with no registration while
			// its SessionEnd hooks do: no doubt (research 85, 15c1).
			leaving := leavingOf(func() []talk.Left { return talk.LeftIn(s.talkPath("exits"), time.Now()) })
			o := claudestate.ReadOpenLeaving(profiles, processes, leaving, time.Now())
			last = o
			for _, f := range o.Leftover {
				leftover[f] = true
			}
			if len(o.Doubts) > 0 {
				return o.IDs, errors.New(strings.Join(o.Doubts, "; "))
			}
			return o.IDs, nil
		},
		Windows: func(id string) []talk.Window { return talkWindows(last, id) },
		Alive:   claudestate.Alive}
	return sh, func() []string { return slices.Sorted(maps.Keys(leftover)) }
}

// leavingOf tells a Claude Code process that left at /exit by the notes
// left: its pid and its start, as the note recorded them. The notes are read
// once, when a process with no registration is first asked about.
func leavingOf(read func() []talk.Left) func(claudestate.Process) bool {
	var notes []talk.Left
	done := false
	return func(p claudestate.Process) bool {
		if !done {
			notes, done = read(), true
		}
		return slices.ContainsFunc(notes, func(n talk.Left) bool { return n.PID == p.PID && claudestate.StartedAs(p, n.Start) })
	}
}

// talkWindows are the windows o found registered for the conversation id,
// each with its process's start and its registration's making, as the shadow
// tells a window that may have read a file before it was written (research
// 79; the review of 15c, G1, H1).
func talkWindows(o claudestate.Opened, id string) []talk.Window {
	var out []talk.Window
	for _, w := range o.Windows[strings.ToLower(id)] {
		began, _ := claudestate.Session{ProcStart: w.Start}.StartedAt()
		out = append(out, talk.Window{PID: w.PID, Start: w.Start, Began: began, Registered: w.Registered})
	}
	return out
}

// talkTemps are this machine's temporary folders, each as it is given and as
// it finally is: the scheduled task may be given one by its short name
// (C:\Users\ABCDEF~1\...), whose key is not the long one's.
func talkTemps() []string {
	given := []string{os.TempDir(), os.Getenv("TEMP"), os.Getenv("TMP")}
	if l := os.Getenv("LOCALAPPDATA"); l != "" {
		given = append(given, filepath.Join(l, "Temp"))
	}
	var out []string
	for _, t := range given {
		if t == "" {
			continue
		}
		out = append(out, t)
		if real, err := claudestate.RealPath(t); err == nil {
			out = append(out, real)
		}
	}
	return out
}

// shadowTalk puts the conversations back together in the shadow's folder, and
// writes into Claude Code's folder with placing on, starting nothing after
// writeUntil; and keeps what it found.
func (s Station) shadowTalk(root, machine string, until, writeUntil time.Time, forwarded []talk.Ended) (r talk.ShadowReport, err error) {
	defer func() {
		keep := TalkShadow{At: time.Now(), Report: r}
		if err != nil {
			keep.Err = err.Error()
		}
		if b, merr := json.Marshal(keep); merr == nil {
			_ = atomicfile.Replace(s.talkPath("shadow-last.json"), b)
		}
	}()
	profiles, projects, err := s.talkProfiles()
	if err != nil {
		return r, err
	}
	place, err := s.Placing()
	if err != nil {
		return r, err
	}
	// One turn at a time, with the cutter's lock: placing writes what the
	// cutter remembers, and two turns must never write one file of the
	// shadow (found by the independent review, 71).
	l, err := lockfile.Acquire(s.talkPath("cut.lock"))
	if err != nil {
		return r, fmt.Errorf("station: another command cuts the conversations now: %w", err)
	}
	defer func() { _ = l.Release() }()
	sh, leftover := s.talkShadow(root, machine, projects, profiles, place)
	sh.Until, sh.WriteUntil, sh.Forwarded = until, writeUntil, forwarded
	r, err = sh.Run()
	r.Leftover = leftover()
	// Placing turned off as the turn ran: every prompt goes (S11).
	if on, perr := s.Placing(); err == nil && (perr != nil || !on) {
		_ = talk.ClearBehind(s.talkPath("behind.json"))
	}
	return r, err
}

// talkPlace is what the switch of placing says (design 67, 15a): whether
// what another machine had is put into Claude Code's folder here, since when.
type talkPlace struct {
	On    bool      `json:"on"`
	Since time.Time `json:"since"`
}

// Placing tells whether this machine puts the conversations that come into
// Claude Code's folder: off until a person turns it on.
func (s Station) Placing() (bool, error) {
	b, err := os.ReadFile(s.talkPath("place.json"))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var p talkPlace
	if err := json.Unmarshal(b, &p); err != nil {
		return false, fmt.Errorf("station: %s does not read: %w", s.talkPath("place.json"), err)
	}
	return p.On, nil
}

// SetPlacing turns placing on or off on this machine; it takes effect at the
// next cycle.
func (s Station) SetPlacing(on bool) error {
	if err := os.MkdirAll(s.Talk().syncDir(), 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(talkPlace{On: on, Since: time.Now()})
	if err != nil {
		return err
	}
	if err := atomicfile.Replace(s.talkPath("place.json"), b); err != nil {
		return err
	}
	if !on {
		// No window here is stopped from now on (research 79, S11).
		return s.ClearTalkBehind()
	}
	return nil
}

// ClearTalkBehind says to the hooks that nothing is placed here: every prompt
// goes (research 79, S11). A turn writes it again as it finds things.
func (s Station) ClearTalkBehind() error {
	if err := talk.ClearBehind(s.talkPath("behind.json")); err != nil {
		return fmt.Errorf("station: %w", err)
	}
	return nil
}

// keepDays is how many days this machine's Claude Code keeps conversations:
// the most of its profiles' cleanupPeriodDays, 30 where none says (design 67,
// "Gone").
func keepDays(profiles []claudestate.Profile) int {
	most := 0
	for _, p := range profiles {
		days := 30
		if b, err := os.ReadFile(filepath.Join(p.ConfigDir, "settings.json")); err == nil {
			var set struct {
				Cleanup *int `json:"cleanupPeriodDays"`
			}
			if json.Unmarshal(b, &set) == nil && set.Cleanup != nil && *set.Cleanup > 0 {
				days = *set.Cleanup
			}
		}
		most = max(most, days)
	}
	if most == 0 {
		return 30
	}
	return most
}

// LastTalk returns what the last cut and putting together did, each zero when
// none was kept.
func (s Station) LastTalk() (TalkCut, TalkShadow) {
	var c TalkCut
	var sh TalkShadow
	if b, err := os.ReadFile(s.talkPath("cut-last.json")); err == nil {
		_ = json.Unmarshal(b, &c)
	}
	if b, err := os.ReadFile(s.talkPath("shadow-last.json")); err == nil {
		_ = json.Unmarshal(b, &sh)
	}
	return c, sh
}

// talkPolicy is the conversations group's own part of a cycle's policy: only
// pieces go, each whole and where its header says, and a piece is never
// deleted (design 67): one gone from the root is nobody's deletion, and one
// damaged there is nobody's edit. A cycle takes five minutes at most.
func talkPolicy(root string, p *reconcile.WorkspacePolicy) {
	p.Puts = func(path string) bool { return talk.Sendable(root, path) }
	p.Deletes = func(string, func([32]byte) bool) bool { return false }
	if p.Deadline > talkCycleTime {
		p.Deadline = talkCycleTime
	}
}

// putBackTries and putBackWait are how long a leave waits for a turn that
// holds the cutter's lock.
var (
	putBackTries = 50
	putBackWait  = 200 * time.Millisecond
)

// putBackTalk puts back under its name every conversation's file that a note
// of a writing renamed aside, under the cutter's lock (talk.PutBackAside).
func (s Station) putBackTalk() error {
	if !present(s.talkPath("writing.json")) {
		return nil
	}
	// A turn holds the lock a while: waited for a moment.
	l, err := lockfile.Acquire(s.talkPath("cut.lock"))
	for try := 0; errors.Is(err, lockfile.ErrHeld) && try < putBackTries; try++ {
		time.Sleep(putBackWait)
		l, err = lockfile.Acquire(s.talkPath("cut.lock"))
	}
	if err != nil {
		return fmt.Errorf("station: another command cuts the conversations now, try again in a moment: %w", err)
	}
	defer func() { _ = l.Release() }()
	return talk.PutBackAside(s.talkPath("writing.json"), func() (string, error) {
		_, projects, err := s.talkProfiles()
		return projects, err
	})
}

// talkParts are what a leave of the conversations group moves aside besides
// the state and the root: what the cutter and the shadow remember, the shadow
// itself, and the tails set aside, so that a group made after starts from
// none.
func (s Station) talkParts() []string {
	var out []string
	for _, n := range []string{"cut.json", "cut-last.json", "pieces.json", "shadow.json", "found.json", "shadow-last.json", "shadow", "place.json", "writing.json", "aside",
		"behind.json", "exits", "told", "leftover-said.json", "room-said.json"} {
		out = append(out, s.talkPath(n))
	}
	return out
}

// talkLeftoverSaid is where the registrations told of, left from before the
// machine started, are kept: each is told once.
func (s Station) talkLeftoverSaid() string { return s.talkPath("leftover-said.json") }

// roomSaidEvery is how often the notices say again that the disk's floor
// keeps conversations from being put together or added: once a day or so.
const roomSaidEvery = 20 * time.Hour

// roomSaidFor is how old a turn's finding may be for it to be said.
const roomSaidFor = time.Hour

// talkRoomSaid is where it is kept when that was last said.
func (s Station) talkRoomSaid() string { return s.talkPath("room-said.json") }

// talkRoomWait is what the notices say of the disk's floor (the owner's
// decision of 2026-12-23): when the last turn, an hour old at most, could not
// put together, place or add what came for it, how much more to free; at a
// session's start once in roomSaidEvery, to a person asking always.
func (s Station) talkRoomWait(now time.Time) (add func(*notices.Waiting), remember func() error, err error) {
	_, sh := s.LastTalk()
	if sh.Report.Short == 0 || now.Sub(sh.At) > roomSaidFor {
		return nil, nil, nil
	}
	var said struct {
		At int64 `json:"at"`
	}
	if data, err := atomicfile.ReadFileLimit(s.talkRoomSaid(), maxDeclaration); err == nil {
		_ = json.Unmarshal(data, &said) // said again, at the worst
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, nil, fmt.Errorf("station: %w", err)
	}
	short, today := sh.Report.Short, said.At != 0 && now.UnixNano()-said.At < int64(roomSaidEvery)
	if today {
		return func(w *notices.Waiting) { w.DiskShort, w.DiskToldToday = short, true }, nil, nil
	}
	return func(w *notices.Waiting) { w.DiskShort = short }, func() error {
		data, err := json.Marshal(map[string]int64{"at": now.UnixNano()})
		if err != nil {
			return fmt.Errorf("station: %w", err)
		}
		if err := atomicfile.Replace(s.talkRoomSaid(), data); err != nil {
			return fmt.Errorf("station: %w", err)
		}
		return nil
	}, nil
}

// talkWait is what the notices say of the conversations group: the
// registrations of Claude Code the last turn found left from before the
// machine started, not told yet (research 79), and what tells them.
func (s Station) talkWait() (add func(*notices.Waiting), remember func() error, err error) {
	_, sh := s.LastTalk()
	if len(sh.Report.Leftover) == 0 {
		return nil, nil, nil
	}
	var said []string
	if data, err := atomicfile.ReadFileLimit(s.talkLeftoverSaid(), maxDeclaration); err == nil {
		_ = json.Unmarshal(data, &said) // told again, at the worst
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, nil, fmt.Errorf("station: %w", err)
	}
	var news []string
	for _, f := range sh.Report.Leftover {
		if !slices.Contains(said, f) {
			news = append(news, f)
		}
	}
	if len(news) == 0 {
		return nil, nil, nil
	}
	// What is not left any more is forgotten: told again if it comes back.
	keep := slices.Clone(sh.Report.Leftover)
	return func(w *notices.Waiting) { w.Leftover = news }, func() error {
		data, err := json.Marshal(keep)
		if err != nil {
			return fmt.Errorf("station: %w", err)
		}
		if err := atomicfile.Replace(s.talkLeftoverSaid(), data); err != nil {
			return fmt.Errorf("station: %w", err)
		}
		return nil
	}, nil
}

// TalkPath is where name is in the conversations group's own folder: what a
// hook of Claude Code's reads and leaves there (research 79).
func (s Station) TalkPath(name string) string { return s.talkPath(name) }
