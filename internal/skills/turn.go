package skills

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/reconcile"
	"github.com/Danielrp551/ruki-station/internal/workspace"
)

const (
	// goneFor is how long a skill is seen gone before its zip is deleted: the
	// skills CLI takes a skill's folder away before it writes the new one.
	goneFor = time.Minute
	// manyGone is how many skills seen gone at once are too many to be
	// somebody's doing, and so is a quarter of them when there are fewAre or
	// more; manyChanged is how many changed at once.
	manyGone, fewAre, manyChanged = 5, 8, 25
)

// Group is the config group as a turn asks it.
type Group interface {
	// Stands says how the zips stand, disk being those in the root, by their
	// path below it, with the hash of each, and known what this machine says of
	// some.
	Stands(disk map[string]string, known map[string]reconcile.Known) (map[string]reconcile.Stand, error)
	// PutBack writes in the root again the last version of a path that is not
	// there.
	PutBack(ctx context.Context, path string) error
}

// Turn brings the skills folder and the zips of the group's root together:
// Out before the group's cycle, what is to go to it; In after a cycle that
// ended well, what is to come here (design 46).
type Turn struct {
	// Folder is the skills folder, a real one, and Root the group's root.
	Folder, Root string
	// Memory is the file of what is remembered.
	Memory string
	Group  Group
	Reader Reader
	// Late tells that there is no time left to begin another skill.
	Late func() bool
	// LetGo lets go what waits as too many at once.
	LetGo bool
	// Hold makes what comes wait for a word.
	Hold bool
	// Kept is a folder where what the owner's word writes over is kept, as a
	// zip.
	Kept string

	// step, when set, is called before each thing that is written: a test's way
	// to end a turn anywhere.
	step func()

	m *memory
	// zips are the zips in the root, by their path below it, with the hash of
	// each; stands, how each stands; copies, the conflict copies, by the skill.
	zips   map[string]string
	stands map[string]reconcile.Stand
	copies map[string][]string
}

// Report is what a half of a turn did and what it left.
type Report struct {
	// Sent are the skills whose zips were put in the root, with how many files
	// each has; Dropped, those whose zips were deleted.
	Sent    map[string]int
	Dropped []string
	// News are what came of the group.
	News []News
	// Waits are the skills of which nothing is done now, and why.
	Waits map[string]string
	// ManyGone and ManyChanged are those that wait as too many at once.
	ManyGone, ManyChanged []string
	// Both are those changed here and in the group, not alike.
	Both []string
	// Again says why all was met again, "" when it was not.
	Again string
	// Versions are the versions brought from their authors whose zips went to
	// the root: the tree, and the sum of the zip's list (design 50).
	Versions map[string]Version
	// Late tells that the time ended before the last skill.
	Late bool
}

func newReport() Report {
	return Report{Sent: map[string]int{}, Waits: map[string]string{}, Versions: map[string]Version{}}
}

// ErrNoFolder reports a skills folder that is not there or cannot be listed:
// nothing is taken for gone.
var ErrNoFolder = errors.New("skills: the skills folder cannot be listed")

// judged is a skill as a turn found it.
type judged struct {
	name  string
	s     *skill
	e     entry
	there bool
	h     Here
	// group tells that the zip in the root is the group's, or is none as the
	// group's is; path is the zip's, below the root, with the list list.
	path string
	list List
	// takes are the files of the zip that this machine carries, and not why
	// not the others.
	takes List
	not   map[string]string
	here  side
	group side
	do    act
	// waits says why it cannot be told, or not now; word, the owner's word that
	// it waits for.
	waits string
	word  Word
	// headless tells that it has files here, and no SKILL.md.
	headless bool
}

// ask makes j wait for a word of the owner's.
func (j *judged) ask(w Word) { j.waits, j.word = asks[w], w }

var asks = map[Word]string{
	ToKeep:   "it was changed here and on another machine: one of the two is to be kept",
	ToDelete: "gone with many others at once: not deleted on the other machines until it is let go",
	ToSend:   "changed with many others at once: not sent until it is let go",
	ToLetIn:  "it came from another machine, and waits for a word",
	ToMend:   "it has no " + Main + " here, and has other files of it",
}

// begin reads what is remembered, the zips and how they stand.
func (t *Turn) begin(ctx context.Context) error {
	var err error
	if t.m, err = loadMemory(t.Memory, t.Folder); err != nil {
		return err
	}
	return t.look(ctx)
}

// look reads the zips in the root and asks the group of them.
func (t *Turn) look(ctx context.Context) error {
	var err error
	dir, scan := filepath.Join(t.Root, filepath.FromSlash(Folder)), workspace.Scan{}
	if _, err := os.Stat(dir); err == nil { // else there is no zip yet
		if scan, err = (workspace.Scanner{Root: dir, MaxSize: 1 << 40, Own: true}).Scan(ctx, t.m.Packed); err != nil {
			return fmt.Errorf("skills: %w", err)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("skills: %w", err)
	}
	t.m.Packed = scan
	t.zips, t.copies = map[string]string{}, map[string][]string{}
	disk := map[string]string{}
	for _, f := range scan.Files {
		p := Folder + "/" + f.Path
		name, isCopy, ok := nameOf(p)
		if ok {
			disk[p] = f.Hash
		}
		switch {
		case !ok:
		case isCopy:
			t.copies[name] = append(t.copies[name], p)
		default:
			t.zips[p] = f.Hash
		}
	}
	known := map[string]reconcile.Known{}
	for name, s := range t.m.Skills {
		k := reconcile.Known{Deleting: s.Deleting}
		if s.Agreed != nil {
			k.Alike = s.Agreed.Zip
		}
		known[zipPath(name)] = k
	}
	if t.stands, err = t.Group.Stands(disk, known); err != nil {
		return err
	}
	return nil
}

// sweepAfter is how old a temporary file is that nobody is writing any more.
const sweepAfter = 10 * time.Minute

// sweep takes away what a turn that was cut left half written among the zips: no
// other program writes there while this one has the skills' lock.
func (t *Turn) sweep() {
	dir := filepath.Join(t.Root, filepath.FromSlash(Folder))
	des, _ := os.ReadDir(dir)
	for _, d := range des {
		if !strings.HasPrefix(d.Name(), atomicfile.TempPrefix) {
			continue
		}
		if info, err := d.Info(); err == nil && info.Mode().IsRegular() && time.Since(info.ModTime()) > sweepAfter {
			_ = os.Remove(filepath.Join(dir, d.Name()))
		}
	}
}

// names are the skills that are anywhere: in the folder, in the root, in the
// group, or remembered; by the fold of their names, with the name that the
// group or the memory has, or else the folder.
func (t *Turn) names(es map[string]entry) map[string]string {
	out := map[string]string{}
	for key, e := range es {
		out[key] = e.name
	}
	for _, name := range slices.Sorted(maps.Keys(t.m.Skills)) {
		out[workspace.Fold(name)] = name
	}
	for _, p := range slices.Sorted(maps.Keys(t.stands)) {
		if name, isCopy, ok := nameOf(p); ok && !isCopy {
			out[workspace.Fold(name)] = name
		}
	}
	return out
}

// judge tells how every skill is on both sides. out is set for the first half:
// what this machine put in the root and the group has not taken yet is then what
// the folder is held against.
func (t *Turn) judge(ctx context.Context, out bool) ([]*judged, error) {
	es, err := entries(t.Folder)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNoFolder, err)
	}
	names := t.names(es)
	var all []*judged
	for _, key := range slices.Sorted(maps.Keys(names)) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		j := &judged{name: names[key], path: zipPath(names[key])}
		j.e, j.there = es[key]
		j.s = t.m.of(j.name)
		t.judgeOne(ctx, j, out)
		all = append(all, j)
	}
	return all, nil
}

func (t *Turn) judgeOne(ctx context.Context, j *judged, out bool) {
	s := j.s
	if j.there && j.e.problem != "" {
		if !j.e.isSkill() && s.Agreed == nil && t.stands[j.path].Taken != reconcile.TakenFile && !j.e.link {
			j.there = false // a file, or a folder that is no skill
			return
		}
		j.waits = j.e.problem
		return
	}
	if t.twin(j.path) {
		j.waits = "another machine has one with its name but for capital letters or accents: one of the two is to be renamed"
		return
	}
	stand, known := t.stands[j.path]
	if !known { // not in the root, and never in the group
		stand.Settled = true
	}
	hash := t.zips[j.path]
	// What the root has, once it is the group's word.
	pending := s.Sending != nil && hash != "" && hash == s.File
	switch {
	case stand.Settled:
		t.settle(j, stand)
	case pending && out:
	default:
		j.waits = "its zip is still to be sent, or to arrive"
		if hash == "" && stand.Taken == reconcile.TakenFile {
			j.waits = "its zip was lost in the group's folder, and is to be put back"
		}
		return
	}
	if hash == "" {
		s.ZipHash, s.Zip, s.Clone = "", nil, false
	} else if j.waits = t.readZip(j, hash); j.waits != "" {
		return
	}
	agreed := s.Agreed
	if !stand.Settled {
		agreed = s.Sending
	}
	if j.there {
		h, err := t.Reader.Read(ctx, j.e.dir, s.Clone, s.Scan, agreedHere(agreed), j.list)
		if err != nil {
			j.waits = why(err)
			return
		}
		j.h, s.Scan = h, h.Scan
	} else {
		s.Scan = workspace.Scan{}
	}
	dir := filepath.Join(t.Folder, j.name)
	if j.there {
		dir = j.e.dir
	}
	if j.list != nil {
		var err error
		if j.takes, j.not, err = t.Reader.Takes(ctx, dir, j.list); err != nil {
			j.waits = why(err)
			return
		}
	}
	j.here, j.group = hereSide(agreed, j.h, j.there), groupSide(agreed, j.list)
	if up := s.Updating; up != nil {
		if j.group == same {
			j.waits = updatingNow // the updater's to end, and nobody else's
			return
		}
		// The group changed it meanwhile: the update is dropped, and what it
		// wrote may be written over by what comes, as what was coming.
		s.Coming, s.Updating = append(s.Coming, up.list()), nil
	}
	if j.group == same && stand.Settled {
		agreed.Zip = hash // the same list, which another machine packed
	}
	if j.group == same && j.there && behind(agreed, j) {
		j.group = changed
	}
	if j.here == changed && !j.h.List.HasMain() && stayed(j.h.foldedStays(), Main) == "" && s.Coming == nil && !s.Removing {
		if j.group == gone {
			// What is left here of one that was deleted elsewhere is no skill.
			j.here, j.do = none, forget
			return
		}
		j.ask(ToMend)
		j.headless = true
		return
	}
	j.do = decide(j.here, j.group, isAlike(j.h, j.takes))
	if j.do == bring && j.here == same && stand.Overruled {
		// What the folder has went to the group, and another machine's change,
		// made before it saw this one, was kept over it. What is here is as it was
		// agreed, and is a person's all the same.
		j.do = both
	}
}

// twin tells whether the group has another zip that is at path to a machine that
// ignores case: two skills made apart, of which one folder here is both.
func (t *Turn) twin(path string) bool {
	for p, stand := range t.stands {
		if _, isCopy, ok := nameOf(p); ok && !isCopy && p != path && stand.Taken == reconcile.TakenFile && workspace.Fold(p) == workspace.Fold(path) {
			return true
		}
	}
	return false
}

// behind tells whether the zip, which is as it was agreed, has something that is
// to come here, as this machine carries now what it did not then: a file that it
// held, and that the group changed meanwhile, or has from another machine; or, in
// a skill that nobody changed here, one that it never had.
func behind(agreed *Agreed, j *judged) bool {
	zip, has, stays := j.list.byFold(), j.h.List.byFold(), j.h.foldedStays()
	was := agreed.Here.byFold()
	for key, f := range was {
		g, inZip := zip[key]
		now, here := has[key]
		if inZip && here && g.Hash != f.Hash && g.Hash != now.Hash {
			return true
		}
	}
	for key, now := range has {
		g, inZip := zip[key]
		if _, had := was[key]; !had && inZip && g.Hash != now.Hash {
			return true
		}
	}
	return j.here == same && slices.ContainsFunc(j.takes, func(f File) bool {
		key := workspace.Fold(f.Path)
		_, here := has[key]
		_, had := was[key]
		return !here && !had && stayed(stays, f.Path) == ""
	})
}

// settle takes in what the group says of a zip, now that the root has it so.
func (t *Turn) settle(j *judged, stand reconcile.Stand) {
	s := j.s
	if s.Sending != nil {
		if stand.Taken == reconcile.TakenFile && t.zips[j.path] == s.File {
			s.Agreed = s.Sending
		}
		s.Sending, s.File, s.Over = nil, "", ""
	}
	if len(s.Deleting) > 0 && stand.Taken == reconcile.TakenGone {
		// Deleted, as this machine did: a skill that is here again is another.
		s.Agreed, s.Gone = nil, time.Time{}
	}
	s.Deleting = nil
	if stand.Taken == reconcile.TakenNever {
		s.Agreed = nil // another group's, or a state begun again
	}
}

// readZip puts in j the list of the zip that hashes to hash, and returns why it
// cannot.
func (t *Turn) readZip(j *judged, hash string) string {
	if j.s.ZipHash == hash {
		j.list = j.s.Zip
		return ""
	}
	z, err := OpenZip(filepath.Join(t.Root, filepath.FromSlash(j.path)))
	if err != nil {
		return why(err)
	}
	defer func() { _ = z.Close() }()
	j.s.ZipHash, j.s.Zip, j.s.Clone, j.list = hash, z.List, z.Clone, z.List
	return ""
}

func agreedHere(a *Agreed) List {
	if a == nil {
		return nil
	}
	return a.Here
}

// Out is the first half: what changed here goes to the root, which the group's
// cycle publishes. It deletes nothing of the skills folder and writes nothing
// there.
func (t *Turn) Out(ctx context.Context) (Report, error) {
	r := newReport()
	if err := t.begin(ctx); err != nil {
		return r, err
	}
	t.sweep()
	if err := t.repair(ctx, &r); err != nil {
		return r, err
	}
	all, err := t.judge(ctx, true)
	if err != nil {
		return r, err
	}
	r.Again = t.m.Again
	t.many(all, &r)
	for _, j := range all {
		if t.late(&r) {
			break
		}
		if err := t.out(j, &r); err != nil {
			return r, err
		}
		t.waits(j, &r)
	}
	t.m.Again = ""
	return r, t.end()
}

func (t *Turn) late(r *Report) bool {
	r.Late = r.Late || t.Late != nil && t.Late()
	return r.Late
}

func (t *Turn) save() error {
	t.stepping()
	return t.m.save()
}

func (t *Turn) stepping() {
	if t.step != nil {
		t.step()
	}
}

// end forgets the skills of which nothing is to be remembered, and saves.
func (t *Turn) end() error {
	maps.DeleteFunc(t.m.Skills, func(_ string, s *skill) bool {
		return s.Agreed == nil && s.Sending == nil && len(s.Deleting) == 0 && s.Coming == nil && !s.Removing && s.Asked == "" && len(s.Scan.Files) == 0 && s.ZipHash == "" && s.Waits == ""
	})
	return t.save()
}

// waits keeps why nothing is done of j, and says it.
func (t *Turn) waits(j *judged, r *Report) {
	if j.waits != j.s.Waits {
		j.s.Waits, j.s.Word, j.s.Since = j.waits, j.word, time.Time{}
		if j.waits != "" {
			j.s.Since = t.Reader.Now()
		}
	}
	if j.waits != "" {
		r.Waits[j.name] = j.waits
	}
}

// Mend puts back what the root lost or had damaged of the zips, on a machine whose
// skills are not kept alike with the group's: it changes nothing else.
func (t *Turn) Mend(ctx context.Context) error {
	if err := t.begin(ctx); err != nil {
		return err
	}
	r := newReport()
	return t.repair(ctx, &r)
}

// repair puts back the zips that the root lost and nobody deleted, and those
// that were damaged there, and looks again. One that is no skill's zip and is no
// version of the group goes in any case: while it is there nothing of its skill
// is looked at (48, 3).
func (t *Turn) repair(ctx context.Context, r *Report) error {
	paths := slices.Collect(maps.Keys(t.stands))
	for _, copies := range t.copies {
		paths = append(paths, copies...)
	}
	slices.Sort(paths)
	again := false
	for _, p := range slices.Compact(paths) {
		name, isCopy, ok := nameOf(p)
		stand := t.stands[p]
		if !ok || stand.Settled {
			continue
		}
		full, s := filepath.Join(t.Root, filepath.FromSlash(p)), t.m.Skills[name]
		if _, err := os.Lstat(full); err == nil {
			z, err := OpenZip(full)
			if err == nil {
				_ = z.Close()
			}
			if !errors.Is(err, ErrPack) {
				continue // still to be sent, or not to be read now
			}
			if err := os.Remove(full); err != nil {
				r.Waits[name] = "its zip was damaged in the group's folder: " + why(err)
				continue
			}
			if s != nil && !isCopy {
				s.Sending, s.File, s.Over = nil, "", ""
			}
			again = true
		} else if isCopy || stand.Deleting {
			continue
		}
		if stand.Taken != reconcile.TakenFile {
			continue
		}
		if err := t.Group.PutBack(ctx, p); err != nil {
			r.Waits[name] = "its zip was lost in the group's folder, and could not be put back: " + why(err)
			continue
		}
		again = true
	}
	if !again {
		return nil
	}
	return t.look(ctx)
}

// many holds back what is too much at once to be somebody's doing: skills gone,
// a minute ago or now, and skills changed.
func (t *Turn) many(all []*judged, r *Report) {
	if t.LetGo { // remembered, as one may wait for its minute still
		for _, j := range all {
			j.s.LetGo = j.s.LetGo || j.here == gone || j.do == send
		}
		return
	}
	agreed, there := 0, 0
	var goneNow, changedNow []*judged
	for _, j := range all {
		if j.there {
			there++
		}
		if j.s.Agreed == nil && j.s.Sending == nil {
			continue
		}
		agreed++
		switch {
		case j.waits != "" || j.s.LetGo:
		case j.here == gone:
			goneNow = append(goneNow, j)
		case j.do == send && (j.s.Brought == nil || j.s.Brought.Sum != ""): // an update from its author is none of somebody's
			changedNow = append(changedNow, j)
		}
	}
	n := len(goneNow)
	if n > manyGone || agreed >= fewAre && n*4 > agreed || n > 1 && there == 0 {
		for _, j := range goneNow {
			j.ask(ToDelete)
			r.ManyGone = append(r.ManyGone, j.name)
		}
	}
	if len(changedNow) > manyChanged {
		for _, j := range changedNow {
			j.ask(ToSend)
			r.ManyChanged = append(r.ManyChanged, j.name)
		}
	}
}

// out does of one skill what the first half does.
func (t *Turn) out(j *judged, r *Report) error {
	s := j.s
	defer func() {
		if s.Brought != nil && s.Brought.Sum != "" {
			r.Versions[j.name] = *s.Brought
		}
	}()
	if now := t.Reader.Now(); j.here != gone {
		s.Gone = time.Time{}
	} else if s.Gone.IsZero() || s.Gone.After(now) {
		s.Gone = now // held with others or not: the minute goes by
	}
	if j.waits == "" && j.here != gone && j.do != send {
		s.LetGo = false
	}
	if j.waits == "" && (s.Coming != nil || s.Removing) {
		return nil // what is there is half of what came: the second half's
	}
	if j.waits != "" {
		return nil
	}
	switch j.do {
	case send:
		if j.h.Young {
			j.waits = "it is being written here"
			return nil
		}
		return t.send(j, r, false)
	case drop:
		return t.drop(j, r)
	case agree:
		return t.agree(j)
	case forget:
		*s = skill{}
	}
	return nil
}

// agree notes that both are alike.
func (t *Turn) agree(j *judged) error {
	here, err := kept(j.s.Agreed, j.h)
	if err != nil {
		return err
	}
	s := j.s
	s.Agreed, s.Coming, s.Removing, s.Asked = &Agreed{Here: here, Group: j.list.Sum(), Zip: t.zips[j.path]}, nil, false, ""
	s.Brought = nil // what is agreed now is not what was brought, or is the group's already
	return nil
}

// send puts in the root the zip of what the folder has. word is set when the
// owner said that what is here is right.
func (t *Turn) send(j *judged, r *Report, word bool) error {
	s := j.s
	agreed := s.Agreed
	if s.Sending != nil {
		agreed = s.Sending
	}
	if word || j.group == gone || j.group == none {
		agreed = nil
	}
	l, old, err := merged(agreed, j.h, j.list, j.not)
	if err != nil {
		j.waits = why(err)
		return nil //nolint:nilerr // said, and the others go on
	}
	here, err := kept(agreed, j.h)
	if err != nil {
		return err
	}
	s.Asked = ""
	next := &Agreed{Here: here, Group: l.Sum(), Zip: t.zips[j.path]}
	if j.list != nil && next.Group == j.list.Sum() {
		// What changed here is what the zip has, or does not travel.
		if s.Sending != nil {
			s.Sending = next
		} else {
			s.Agreed = next
		}
		if s.Brought != nil && s.Brought.Sum == "" { // another machine brought the same version first
			s.Brought.Sum = next.Group
		}
		return nil
	}
	var was *Zip
	if len(old) > 0 {
		if was, err = OpenZip(filepath.Join(t.Root, filepath.FromSlash(j.path))); err != nil {
			j.waits = why(err)
			return nil //nolint:nilerr // said
		}
		defer func() { _ = was.Close() }()
	}
	clone, raw := s.Clone || isClone(j.e.dir), int64(0)
	open := func(f File) (io.ReadCloser, error) {
		from, err := was.Open, error(nil)
		if !old[f.Path] {
			from = func(f File) (io.ReadCloser, error) {
				return atomicfile.Open(filepath.Join(j.e.dir, filepath.FromSlash(f.Path)))
			}
		}
		r, err := from(f)
		if err != nil {
			return nil, err
		}
		return counted{r, &raw}, nil
	}
	if j.waits = refusal(l); j.waits == "" && s.TooLarge == next.Group {
		j.waits = tooLarge // as it was when it was found so
	}
	if j.waits != "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Join(t.Root, filepath.FromSlash(Folder)), 0o700); err != nil {
		return fmt.Errorf("skills: %w", err)
	}
	sum, size := sha256.New(), int64(0)
	p, err := atomicfile.PrepareFrom(filepath.Join(t.Root, filepath.FromSlash(j.path)), func(w io.Writer) error {
		n := counter{w: io.MultiWriter(w, sum)}
		defer func() { size = n.n }()
		return Pack(&n, l, clone, open)
	})
	if err != nil {
		// A file that changed as it was read, or is held by its program: the
		// next turn's.
		j.waits = why(err)
		return nil //nolint:nilerr // said
	}
	if size > MaxZip || raw > maxBytes { // no machine would take it
		p.Abort()
		s.TooLarge, j.waits = next.Group, tooLarge
		return nil
	}
	if was != nil {
		_ = was.Close()
	}
	// Noted before it is in place: cut between the two, the zip there is not
	// the one noted, and all is looked at again.
	next.Zip = sumOf(sum)
	if s.Sending == nil {
		s.Over = t.zips[j.path]
	}
	s.Sending, s.File, s.Deleting, s.LetGo = next, next.Zip, nil, false
	if s.Brought != nil && s.Brought.Sum == "" {
		s.Brought.Sum = next.Group // said until the group's record has it (Recorded)
	}
	if err := t.save(); err != nil {
		p.Abort()
		return err
	}
	t.stepping()
	if err := p.Commit(); err != nil {
		// The zip there is the one before, and not the one noted: the next turn
		// begins again with this skill, and the others go on.
		j.waits = why(err)
		return nil //nolint:nilerr // said
	}
	r.Sent[j.name] = len(l)
	return nil
}

// tooLarge is said of a skill whose zip is larger than MaxZip, or holds more than
// a zip that another machine takes.
var tooLarge = fmt.Sprintf("it is too large to travel: a zip of it has more than %d MB, or more than %d files or %d MB in it", int64(MaxZip)>>20, maxFiles, maxBytes>>20)

// refusal is why no machine would take a zip of l, "" when it would.
func refusal(l List) string {
	switch {
	case !l.HasMain(): // its own does not travel now, and the group has none
		return "its " + Main + " does not travel now, so nothing of it does"
	case noFileIsAFolder(l) != nil:
		return "a file of it is where the group has a folder, with files that do not travel from here"
	case len(l) > maxFiles:
		return tooLarge
	}
	return ""
}

// counted is a file being read that adds to n what is read of it.
type counted struct {
	io.ReadCloser
	n *int64
}

func (c counted) Read(p []byte) (int, error) {
	n, err := c.ReadCloser.Read(p)
	*c.n += int64(n)
	return n, err
}

type counter struct {
	w io.Writer
	n int64
}

func (c *counter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

// drop deletes the zip of a skill that is gone, once it has been for a while.
func (t *Turn) drop(j *judged, r *Report) error {
	s := j.s
	if t.Reader.Now().Sub(s.Gone) < goneFor {
		j.waits = "it is gone from here: it is deleted on the other machines in the next cycle, if it still is"
		return nil
	}
	// Noted before it goes: the group publishes no deletion that is not.
	s.Deleting = []string{t.zips[j.path]}
	if s.Over != "" {
		s.Deleting = append(s.Deleting, s.Over) // what the group has still
	}
	if err := t.save(); err != nil {
		return err
	}
	t.stepping()
	if err := os.Remove(filepath.Join(t.Root, filepath.FromSlash(j.path))); err != nil && !errors.Is(err, fs.ErrNotExist) {
		j.waits = why(err)
		return nil //nolint:nilerr // in use: the next turn's
	}
	r.Dropped = append(r.Dropped, j.name)
	return nil
}

// IsZip tells whether the file at path is a skill's zip.
func IsZip(path string) bool {
	z, err := OpenZip(path)
	if err != nil {
		return false
	}
	return z.Close() == nil
}

// Puts tells whether the file at p, a path below the group's root root, is what
// it should be to be published (reconcile.WorkspacePolicy): where the zips are, a
// skill's zip, with the name of one. One that was damaged there is not.
func Puts(root string) func(p string) bool {
	return func(p string) bool {
		if !strings.HasPrefix(p, Folder+"/") {
			return true
		}
		_, _, ok := nameOf(p)
		return ok && IsZip(filepath.Join(root, filepath.FromSlash(p)))
	}
}

// Deletes tells whether this machine deletes the zip at path, by what is
// remembered at file, "" for nothing: the group's cycle asks it before it
// publishes a deletion (reconcile.WorkspacePolicy), holds telling whether the
// version that would be deleted is the one with a hash. What is none of a skill's
// is not its to say.
func Deletes(file string) func(path string, holds func(sum [sha256.Size]byte) bool) bool {
	deleting := map[string][]string{}
	if data, err := atomicfile.ReadFile(file); err == nil {
		deleting = deletingIn(data)
	}
	return func(p string, holds func(sum [sha256.Size]byte) bool) bool {
		name, isCopy, ok := nameOf(p)
		return !ok || isCopy || slices.ContainsFunc(deleting[name], func(hash string) bool {
			sum, err := hex.DecodeString(hash)
			return err == nil && len(sum) == sha256.Size && holds([sha256.Size]byte(sum))
		})
	}
}

// In is the second half, after a cycle of the group that ended well: what the
// group has goes to the skills folder. In the root it deletes the copies that
// nobody needs, and puts back the zip of a skill that comes back.
func (t *Turn) In(ctx context.Context) (Report, error) {
	r := newReport()
	if err := t.begin(ctx); err != nil {
		return r, err
	}
	all, err := t.judge(ctx, false)
	if err != nil {
		return r, err
	}
	for _, j := range all {
		if t.late(&r) {
			break
		}
		t.dropEqualCopies(j)
		if err := t.in(ctx, j, &r); err != nil {
			return r, err
		}
		t.waits(j, &r)
	}
	if n := len(t.m.News); n > maxNews {
		t.m.News = t.m.News[n-maxNews:]
	}
	return r, t.end()
}

// dropEqualCopies deletes the conflict copies of a zip that have what it has: two
// machines made one change.
func (t *Turn) dropEqualCopies(j *judged) {
	if j.list == nil {
		return
	}
	for _, p := range t.copies[j.name] {
		full := filepath.Join(t.Root, filepath.FromSlash(p))
		z, err := OpenZip(full)
		if err != nil {
			continue
		}
		equal := z.List.Sum() == j.list.Sum()
		_ = z.Close()
		if equal {
			_ = os.Remove(full) // in use: another turn's
		}
	}
}

// in does of one skill what the second half does.
func (t *Turn) in(ctx context.Context, j *judged, r *Report) error {
	s := j.s
	if j.waits != "" {
		return nil
	}
	if s.Coming != nil || s.Removing {
		// Cut before: it goes on, whatever the folder looks like.
		switch {
		case j.list != nil:
			return t.bring(j, r, byItself)
		case j.there:
			return t.remove(ctx, j, r)
		default:
			*s = skill{}
			return nil
		}
	}
	switch j.do {
	case bring:
		return t.bring(j, r, byItself)
	case remove:
		return t.remove(ctx, j, r)
	case agree:
		return t.agree(j)
	case forget:
		*s = skill{}
	case both:
		j.ask(ToKeep)
		r.Both = append(r.Both, j.name)
	}
	return nil
}

// licence is how much a skill that comes may do.
type licence int

const (
	// byItself: nobody asked for it.
	byItself licence = iota
	// letIn: the owner asked for it. It is not held, and writes over nothing
	// that somebody wrote.
	letIn
	// over: the owner said that the group's is right, over what is here.
	over
)

// bring writes the group's skill in its folder.
func (t *Turn) bring(j *judged, r *Report, may licence) error {
	s := j.s
	resumed := s.Coming != nil || s.Removing
	// One that was let in and was cut goes on; another that came since waits.
	wasComing := slices.ContainsFunc(s.Coming, func(l List) bool { return l.Sum() == j.takes.Sum() })
	asked := s.Asked != "" && s.Asked == t.zips[j.path]
	// What was agreed here, and half deleted, comes back: it is no news.
	back := s.Removing && s.Agreed != nil && j.list.Sum() == s.Agreed.Group
	if t.Hold && !asked && !wasComing && !back {
		j.ask(ToLetIn)
		return nil
	}
	if j.h.Young && may == byItself && !resumed {
		j.waits = "it is being written here"
		return nil
	}
	z, err := OpenZip(filepath.Join(t.Root, filepath.FromSlash(j.path)))
	if err != nil {
		j.waits = why(err)
		return nil //nolint:nilerr // said
	}
	defer func() { _ = z.Close() }()
	if z.List.Sum() != j.list.Sum() {
		j.waits = "its zip changed while it was read"
		return nil
	}
	// Noted before the first file: what is there from now on is nobody's
	// change until all of it is. What was coming before, if it was cut and the
	// group has another now, is still to be told from a person's.
	if !wasComing {
		s.Coming = append(s.Coming, j.takes)
	}
	if !resumed {
		s.Ran = j.there && runs(j.h.List, openIn(j.e.dir))
	}
	if err := t.save(); err != nil {
		return err
	}
	c := coming{z: z, takes: j.takes, may: append([]List{agreedHere(s.Agreed)}, s.Coming...), force: may == over, resumed: resumed, step: t.stepping}
	dir := j.e.dir
	if !j.there {
		dir = filepath.Join(t.Folder, j.name)
	}
	edited, err := c.write(dir, j.h)
	if errors.Is(err, ErrEdited) { // and nothing was written, nor is it to go on
		s.Coming = nil
		j.ask(ToKeep)
		r.Both = append(r.Both, j.name)
		return t.save()
	}
	if err != nil {
		j.waits = "it did not all come yet: " + why(err)
		if errors.Is(err, ErrReadOnly) && !resumed { // nothing was written
			s.Coming = nil
			return t.save()
		}
		return nil //nolint:nilerr // said: the next turn goes on
	}
	if changedThere(s.Agreed, edited) {
		// It was cut, somebody wrote a file of it meanwhile, and what was coming
		// has that file too: all the rest is there, and the owner says.
		s.Coming, s.Removing = nil, false
		j.ask(ToKeep)
		r.Both = append(r.Both, j.name)
		return t.save()
	}
	n := News{Name: j.name, Kind: Changed, At: t.Reader.Now()}
	switch {
	case s.Agreed == nil:
		n.Kind = Came
	case j.here == gone:
		n.Kind = Stays
	}
	n.Runs = !s.Ran && runs(z.List, z.Open)
	here, err := t.brought(j)
	if err != nil {
		return err
	}
	s.Agreed, s.Coming, s.Removing, s.Asked = &Agreed{Here: here, Group: z.List.Sum(), Zip: t.zips[j.path]}, nil, false, ""
	s.Brought = nil // the group's came over what was brought
	if !asked {
		t.told(n, r)
	}
	return t.save()
}

// changedThere tells whether the group changed one of edited, files of a zip
// that somebody wrote here meanwhile, since what was agreed.
func changedThere(agreed *Agreed, edited []File) bool {
	was := agreedHere(agreed).byFold()
	return slices.ContainsFunc(edited, func(f File) bool { return was[workspace.Fold(f.Path)].Hash != f.Hash })
}

// brought are the files that the folder has of the zip once it is written: what
// this machine takes, but for what stays, which is as it was agreed.
func (t *Turn) brought(j *judged) (List, error) {
	stays := j.h.foldedStays()
	was := agreedHere(j.s.Agreed).byFold()
	var files []File
	for _, f := range j.takes {
		if stayed(stays, f.Path) != "" {
			old, ok := was[workspace.Fold(f.Path)]
			if !ok {
				continue
			}
			f = old
		}
		files = append(files, f)
	}
	return NewList(files)
}

func (t *Turn) told(n News, r *Report) {
	t.m.News = append(t.m.News, n)
	r.News = append(r.News, n)
}

// remove deletes from its folder a skill that the group deleted.
func (t *Turn) remove(ctx context.Context, j *judged, r *Report) error {
	s := j.s
	if j.h.Young && !s.Removing && s.Coming == nil {
		j.waits = "it is being written here"
		return nil
	}
	if !j.e.link && !s.Removing {
		// A file of it that does not travel now would be what is left of it,
		// and go again some day as a skill of one file.
		stays := j.h.foldedStays()
		for _, f := range agreedHere(s.Agreed) {
			if stays := stayed(stays, f.Path); stays != "" {
				j.waits = fmt.Sprintf("it was deleted on another machine, and is not here as %s does not travel now: %s", SaidPath(f.Path), stays)
				return nil
			}
		}
	}
	may := append([]List{agreedHere(s.Agreed)}, s.Coming...)
	if s.Removing && !j.e.link && writtenMeanwhile(j.h, may) {
		// It was cut, and somebody wrote a file of it since: a change is kept
		// over a deletion, and whole. What is gone of it comes back with the
		// next cycle, around that file.
		if err := t.Group.PutBack(ctx, j.path); err != nil {
			j.waits = "it was changed here while it was being deleted, and could not be brought back: " + why(err)
			return nil //nolint:nilerr // said: the next turn's
		}
		j.waits = "it was changed here while it was being deleted: it comes back whole"
		return nil
	}
	s.Removing, s.Ran = true, false // what comes back runs what it runs anew
	if err := t.save(); err != nil {
		return err
	}
	if err := takeAway(j.e, filepath.Join(t.Folder, j.e.name), j.h, t.stepping, may...); err != nil {
		j.waits = "it was not all deleted yet: " + why(err)
		return nil //nolint:nilerr // said: the next turn goes on
	}
	*s = skill{}
	t.told(News{Name: j.name, Kind: Deleted, At: t.Reader.Now()}, r)
	return t.save()
}

// writtenMeanwhile tells whether a file of a skill that was of one of the lists
// may is there and is another now.
func writtenMeanwhile(h Here, may []List) bool {
	c := coming{may: may}
	return slices.ContainsFunc(h.List, func(f File) bool {
		return !c.has(f) && slices.ContainsFunc(may, func(l List) bool { return hasFile(l, f.Path) })
	})
}

// Status is how a skill stands, as Look finds it.
type Status struct {
	Name string
	// Here and There tell that this machine's folder has it, and that the group
	// does.
	Here, There bool
	// Next is what the next turn does of it, "" for nothing.
	Next Next
	// Waits is why nothing is done of it, and Word the word that it waits for.
	Waits string
	Word  Word
	// Files and Bytes are what of it travels; Stays, what is there and does
	// not, and why, but for what is generated or a repository's.
	Files int
	Bytes int64
	Stays map[string]string
	// Link tells that its place is a link to a folder elsewhere; Plugin, that
	// it is a plugin of Claude Code's.
	Link, Plugin bool
	// Deleted tells that the group had it, and that it can be brought back.
	Deleted bool
}

// Next is what a turn is to do of a skill.
type Next string

// What the next turn does of a skill.
const (
	ToGo       Next = "go"         // it goes to the group, new or changed
	ToCome     Next = "come"       // it comes from it
	ToGoAway   Next = "go away"    // it is deleted here, as it was elsewhere
	ToBeGone   Next = "be deleted" // it is deleted elsewhere, as it is gone here
	ToBeChosen Next = "be chosen"  // it differs on both sides
)

// Look tells how every skill stands, and what the next turn would do. It writes
// nothing, nor is what it read remembered.
func (t *Turn) Look(ctx context.Context) ([]Status, error) {
	if err := t.begin(ctx); err != nil {
		return nil, err
	}
	all, err := t.judge(ctx, true)
	if err != nil {
		return nil, err
	}
	r := newReport()
	t.many(all, &r)
	out := make([]Status, 0, len(all))
	for _, j := range all {
		s := Status{Name: j.name, Here: j.there && (j.e.isSkill() || j.s.Agreed != nil), There: t.zips[j.path] != "", Waits: j.waits, Word: j.word,
			Files: len(j.h.List), Stays: map[string]string{}, Link: j.e.link, Plugin: hasFile(j.h.List, pluginFile), Deleted: t.stands[j.path].Taken == reconcile.TakenGone}
		if s.Waits == "" {
			s.Waits, s.Word = j.s.Waits, j.s.Word // what the last turn found, as it is still so
			if j.do == leave {
				s.Waits, s.Word = "", ""
			}
		}
		travels := j.h.List.byFold()
		for _, f := range j.h.Scan.Files {
			if _, ok := travels[workspace.Fold(f.Path)]; ok {
				s.Bytes += f.Size
			}
		}
		for _, n := range slices.Concat(j.h.Scan.Held, j.h.Scan.Problems) {
			if n.Why != workspace.Derived && n.Why != workspace.Repository && n.Why != workspace.Litter {
				s.Stays[n.Path] = j.h.Stays[strings.TrimSuffix(n.Path, "/")]
			}
		}
		if s.Next = nexts[j.do]; !s.Here && !s.There && !s.Deleted && s.Waits == "" && s.Next == "" {
			continue // no skill's place
		}
		out = append(out, s)
	}
	return out, nil
}

var nexts = map[act]Next{send: ToGo, bring: ToCome, remove: ToGoAway, drop: ToBeGone, both: ToBeChosen}

// ErrWord reports a word of the owner's that cannot be done: why is said.
var ErrWord = errors.New("skills: not done")

// Keep ends a skill changed on both sides by the owner's word: with here, what
// this machine's folder has goes to the group; else what the group has comes
// here, over what is there. The conflict copies of its zip go. It is also how one
// that waits for a word is let in. What is put in the root is for a cycle to
// send.
func (t *Turn) Keep(ctx context.Context, name string, here bool) (Report, error) {
	r := newReport()
	j, err := t.one(ctx, name, here)
	if err != nil {
		return r, err
	}
	switch {
	case j.waits != "" && (here || !j.headless):
		return r, fmt.Errorf("%w: %s: %s", ErrWord, SaidName(j.name), j.waits)
	case here && (!j.there || !j.h.List.HasMain()):
		return r, fmt.Errorf("%w: there is no skill %s here", ErrWord, SaidName(j.name))
	case !here && j.list == nil:
		return r, fmt.Errorf("%w: the group has no skill %s", ErrWord, SaidName(j.name))
	case here:
		j.s.Coming, j.s.Removing = nil, false
		err = t.send(j, &r, true)
	default:
		if err := t.keep(j); err != nil {
			return r, err
		}
		j.waits, j.word, j.s.Asked = "", "", t.zips[j.path]
		err = t.bring(j, &r, over)
	}
	if err == nil && j.waits != "" {
		err = fmt.Errorf("%w: %s: %s", ErrWord, SaidName(j.name), j.waits)
	}
	if err != nil {
		return r, err
	}
	for _, p := range t.copies[j.name] {
		if err := os.Remove(filepath.Join(t.Root, filepath.FromSlash(p))); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return r, fmt.Errorf("skills: %w", err)
		}
	}
	t.waits(j, &r)
	return r, t.end()
}

// keep puts what the folder has of j in a zip of Kept: the group may have no
// version of it, and the owner's word is about to write over it.
func (t *Turn) keep(j *judged) error {
	if !j.there || len(j.h.List) == 0 || t.Kept == "" {
		return nil
	}
	if err := os.MkdirAll(t.Kept, 0o700); err != nil {
		return fmt.Errorf("skills: %w", err)
	}
	p, err := atomicfile.PrepareFrom(filepath.Join(t.Kept, j.name+"-"+t.Reader.Now().Format("20060102-150405")+zipExt), func(w io.Writer) error {
		return Pack(w, j.h.List, false, func(f File) (io.ReadCloser, error) {
			return atomicfile.Open(filepath.Join(j.e.dir, filepath.FromSlash(f.Path)))
		})
	})
	if err != nil {
		return fmt.Errorf("%w: what is here of %s could not be kept first: %s", ErrWord, SaidName(j.name), why(err))
	}
	if err := p.Commit(); err != nil {
		return fmt.Errorf("skills: %w", err)
	}
	return nil
}

// Restore brings back a skill that is gone from here: from the zip that is in
// the root still, or else the last that the group had, which is put there for a
// cycle to send, and so for every machine; In brings it to its folder then. It
// writes over nothing: a file that is there and that the zip has otherwise stops
// it, and any other stays.
func (t *Turn) Restore(ctx context.Context, name string) (Report, error) {
	r := newReport()
	j, err := t.one(ctx, name, false)
	if err != nil {
		return r, err
	}
	switch {
	case j.headless:
		return r, fmt.Errorf("%w: %s: %s: --keep %[2]s --group brings what the group has, and keeps what is here as a zip first", ErrWord, SaidName(j.name), j.waits)
	case j.here != gone && j.here != none:
		return r, fmt.Errorf("%w: %s is here", ErrWord, SaidName(j.name))
	case j.list != nil && j.waits == "":
		j.s.Gone, j.s.Asked = time.Time{}, t.zips[j.path]
		if err := t.bring(j, &r, letIn); err != nil {
			return r, err
		}
		if j.waits != "" {
			return r, fmt.Errorf("%w: %s: %s", ErrWord, SaidName(j.name), j.waits)
		}
	case t.zips[j.path] == "":
		if err := t.Group.PutBack(ctx, j.path); err != nil {
			return r, err
		}
		if err := t.look(ctx); err != nil {
			return r, err
		}
		*j.s = skill{Asked: t.zips[j.path]}
	default:
		return r, fmt.Errorf("%w: %s: %s", ErrWord, SaidName(j.name), j.waits)
	}
	return r, t.end()
}

// one judges the skill name alone, found by its fold.
func (t *Turn) one(ctx context.Context, name string, out bool) (*judged, error) {
	if err := t.begin(ctx); err != nil {
		return nil, err
	}
	all, err := t.judge(ctx, out)
	if err != nil {
		return nil, err
	}
	for _, j := range all {
		if workspace.Fold(j.name) == workspace.Fold(name) {
			return j, nil
		}
	}
	return nil, fmt.Errorf("%w: there is no skill %s, here or in the group", ErrWord, name)
}
