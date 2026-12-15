package skills

import (
	"slices"

	"github.com/Danielrp551/ruki-station/internal/workspace"
)

// Agreed is a skill as it was when this machine and the group were last alike.
type Agreed struct {
	// Here are the files that its folder had; Group is the sum of the zip's
	// list. They are not of the same files when this machine does not carry
	// something of it: that stays as the group has it.
	Here  List   `json:"here"`
	Group string `json:"group"`
	// Zip is the hash of the zip that they were alike at: what the group says
	// of this machine's version is asked by it.
	Zip string `json:"zip"`
}

// side is how a skill is on one side against what was agreed.
type side int

const (
	none    side = iota // not there, and nothing was agreed
	fresh               // there, and nothing was agreed
	same                // as agreed
	changed             // agreed, and another now
	gone                // agreed, and not there
)

// act is what becomes of a skill.
type act int

const (
	leave  act = iota // nothing is to be done
	agree             // both are alike: it is noted
	send              // the folder goes to the group
	drop              // the zip is deleted
	bring             // the zip comes to the folder
	remove            // the folder's files are deleted
	forget            // both are gone: what was agreed is forgotten
	both              // changed on both sides: the owner says
)

// decide is the table of design 46: what becomes of a skill that is so here and
// so in the group. alike tells that the two hold the same, as far as this
// machine carries it.
func decide(here, group side, alike bool) act {
	agreed := func(otherwise act) act {
		if alike {
			return agree
		}
		return otherwise
	}
	switch [2]side{here, group} {
	case [2]side{fresh, none}, [2]side{changed, same}, [2]side{changed, gone}:
		return send // over a deletion a change is kept, as the engine keeps it
	case [2]side{none, fresh}, [2]side{gone, changed}:
		return bring
	case [2]side{same, changed}:
		return agreed(bring)
	case [2]side{fresh, fresh}, [2]side{changed, changed}:
		return agreed(both)
	case [2]side{gone, same}:
		return drop
	case [2]side{same, gone}:
		return remove
	case [2]side{gone, gone}:
		return forget
	}
	return leave
}

// hereSide tells how the folder is against what was agreed, nil for nothing.
// there tells that the folder is there. What is there and does not travel now is
// as it was agreed: it is not gone, nor changed.
func hereSide(agreed *Agreed, h Here, there bool) side {
	if agreed == nil {
		if there && h.List.HasMain() {
			return fresh
		}
		return none
	}
	if !there {
		return gone
	}
	has, stays := h.List.byFold(), h.foldedStays()
	missing, differs := 0, false
	for _, f := range agreed.Here {
		now, ok := has[workspace.Fold(f.Path)]
		switch {
		case ok:
			differs = differs || now.Hash != f.Hash
		case stayed(stays, f.Path) == "":
			missing++
		}
	}
	if missing == len(agreed.Here) && len(h.List) == 0 {
		return gone
	}
	was := agreed.Here.byFold()
	more := slices.ContainsFunc(h.List, func(f File) bool { _, ok := was[workspace.Fold(f.Path)]; return !ok })
	if missing > 0 || differs || more {
		return changed
	}
	return same
}

// groupSide tells how a zip with the list l, nil for none, is against what was
// agreed.
func groupSide(agreed *Agreed, l List) side {
	switch {
	case agreed == nil && l == nil:
		return none
	case agreed == nil:
		return fresh
	case l == nil:
		return gone
	case l.Sum() == agreed.Group:
		return same
	}
	return changed
}

// merged are the files of a new zip: what the folder has, and, of the zip
// before, what this machine does not carry, which is not its to change: what
// is here and stays, what it would not write (not, by path), and what was not
// here when they were last alike. With nothing agreed, as when the owner says
// that what is here is right, the last says nothing: a file of the other that
// this machine would carry and has not is left out. Those that come from the
// zip before are in old, by path.
func merged(agreed *Agreed, h Here, zip List, not map[string]string) (l List, old map[string]bool, err error) {
	has, stays := h.List.byFold(), h.foldedStays()
	var was map[string]File
	if agreed != nil {
		was = agreed.Here.byFold()
	}
	files := slices.Clone([]File(h.List))
	old = map[string]bool{}
	for _, f := range zip {
		key := workspace.Fold(f.Path)
		if _, ok := has[key]; ok {
			continue
		}
		_, ours := was[key]
		if stayed(stays, f.Path) == "" && not[f.Path] == "" && (ours || agreed == nil) {
			continue // this machine carries it, and it is not here
		}
		files = append(files, f)
		old[f.Path] = true
	}
	l, err = NewList(files)
	return l, old, err
}

// kept are the files that the folder is agreed to have once its list is h's:
// those, and what was agreed and does not travel now.
func kept(agreed *Agreed, h Here) (List, error) {
	if agreed == nil {
		return h.List, nil
	}
	has, stays := h.List.byFold(), h.foldedStays()
	files := slices.Clone([]File(h.List))
	for _, f := range agreed.Here {
		if _, ok := has[workspace.Fold(f.Path)]; !ok && stayed(stays, f.Path) != "" {
			files = append(files, f)
		}
	}
	return NewList(files)
}

// isAlike tells whether the folder has what it would have of the zip: takes are
// the files of the zip that this machine carries.
func isAlike(h Here, takes List) bool {
	stays := h.foldedStays()
	takes = slices.DeleteFunc(slices.Clone(takes), func(f File) bool { return stayed(stays, f.Path) != "" })
	return len(takes) > 0 && takes.Sum() == h.List.Sum()
}
