package station

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/claudestate"
	"github.com/Danielrp551/ruki-station/internal/diskspace"
	"github.com/Danielrp551/ruki-station/internal/lockfile"
	"github.com/Danielrp551/ruki-station/internal/reconcile"
	"github.com/Danielrp551/ruki-station/internal/talk"
)

// The conversations group (design 67, milestone 5): what this machine's
// conversations added is cut into pieces of the group's root before each
// cycle and preview; after a cycle that ended well, the pieces are put back
// together, first in a folder of this program's own. Nothing of Claude Code is
// touched until placing is turned on, on this machine (Placing).

// A turn of the conversations group ends before the scheduled task is stopped
// at ten minutes: the cut takes at most two, the cycle five more, and the
// putting together what is left until the ninth. What is not reached is the
// next turn's.
const (
	talkCutTime    = 2 * time.Minute
	talkCycleTime  = 5 * time.Minute
	talkShadowTime = 9 * time.Minute
)

// talkFloor is what a machine keeps free of its disk at least, whatever comes
// (design 67, "What it costs"): the larger of this and a twentieth of the
// disk.
const talkFloor = 20 << 30

// floorOf is what must stay free on the disk that holds dir.
func floorOf(dir string) uint64 {
	if size, err := diskspace.Size(dir); err == nil && size/20 > talkFloor {
		return size / 20
	}
	return talkFloor
}

// Talk returns this machine's station for its conversations group.
func (s Station) Talk() Station {
	s.group = talkGroup
	return s
}

func (s Station) talkPath(name string) string { return filepath.Join(s.Talk().syncDir(), name) }

// TalkCut is what the last cut did, and when.
type TalkCut struct {
	At     time.Time      `json:"at"`
	Report talk.CutReport `json:"report"`
	Err    string         `json:"err,omitempty"`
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
	profiles, err := claudestate.Profiles(s.UserHome)
	if err != nil {
		return "", fmt.Errorf("station: Claude Code's profiles: %w", err)
	}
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
// for at most until, and keeps what it did. Two cuts never run at once.
func (s Station) cutTalk(ctx context.Context, root, machine string, until time.Time) (err error) {
	t := s.Talk()
	if err := os.MkdirAll(t.syncDir(), 0o700); err != nil {
		return err
	}
	var r talk.CutReport
	// Whatever stops it is kept, for status to say: a projects folder that
	// cannot be told is no reason to say nothing.
	defer func() {
		keep := TalkCut{At: time.Now(), Report: r}
		if err != nil {
			keep.Err = err.Error()
		}
		if b, merr := json.Marshal(keep); merr == nil {
			_ = atomicfile.Replace(s.talkPath("cut-last.json"), b)
		}
	}()
	projects, err := s.projectsFolder()
	if err != nil {
		return err
	}
	l, err := lockfile.Acquire(s.talkPath("cut.lock"))
	if err != nil {
		return fmt.Errorf("station: another command cuts the conversations now: %w", err)
	}
	defer func() { _ = l.Release() }()
	c := talk.Cutter{Projects: projects, Root: root, StatePath: s.talkPath("cut.json"), Machine: machine, IndexPath: s.talkPath("pieces.json"),
		Skip: talk.TempSkip(talkTemps()...), Until: until}
	r, err = c.Cut(ctx)
	return err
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
// keeps what it found.
func (s Station) shadowTalk(root, machine string, until time.Time) (r talk.ShadowReport, err error) {
	defer func() {
		keep := TalkShadow{At: time.Now(), Report: r}
		if err != nil {
			keep.Err = err.Error()
		}
		if b, merr := json.Marshal(keep); merr == nil {
			_ = atomicfile.Replace(s.talkPath("shadow-last.json"), b)
		}
	}()
	projects, err := s.projectsFolder()
	if err != nil {
		return r, err
	}
	profiles, _ := claudestate.Profiles(s.UserHome)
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
	sh := talk.Shadow{Place: place, KeepDays: keepDays(profiles), Root: root, IndexPath: s.talkPath("pieces.json"), Dir: s.talkPath("shadow"), StatePath: s.talkPath("shadow.json"), MemoPath: s.talkPath("found.json"),
		Projects: projects, Machine: machine, CutPath: s.talkPath("cut.json"), Free: diskspace.Free, Floor: floorOf(s.Talk().syncDir()), Until: until,
		Open: func() map[string]bool {
			open := map[string]bool{}
			for _, live := range claudestate.LiveSessions(profiles) {
				open[live.SessionID] = true
			}
			return open
		}}
	return sh.Run()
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
	return atomicfile.Replace(s.talkPath("place.json"), b)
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

// talkParts are what a leave of the conversations group moves aside besides
// the state and the root: what the cutter and the shadow remember, and the
// shadow itself, so that a group made after starts from none.
func (s Station) talkParts() []string {
	var out []string
	for _, n := range []string{"cut.json", "cut-last.json", "pieces.json", "shadow.json", "found.json", "shadow-last.json", "shadow", "place.json"} {
		out = append(out, s.talkPath(n))
	}
	return out
}
