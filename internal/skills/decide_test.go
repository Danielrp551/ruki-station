package skills

import (
	"slices"
	"testing"
)

// Every cell of the table of design 46. Those that cannot be, as something
// agreed on one side alone, are left alone.
func TestDecide(t *testing.T) {
	want := map[[2]side][2]act{ // not alike, alike
		{fresh, none}:      {send, send},
		{changed, same}:    {send, send},
		{changed, gone}:    {send, send},
		{none, fresh}:      {bring, bring},
		{gone, changed}:    {bring, bring},
		{same, changed}:    {bring, agree},
		{fresh, fresh}:     {both, agree},
		{changed, changed}: {both, agree},
		{gone, same}:       {drop, drop},
		{same, gone}:       {remove, remove},
		{gone, gone}:       {forget, forget},
	}
	for here := none; here <= gone; here++ {
		for group := none; group <= gone; group++ {
			cell := want[[2]side{here, group}]
			if got := decide(here, group, false); got != cell[0] {
				t.Errorf("here %d, group %d: %d, want %d", here, group, got, cell[0])
			}
			if got := decide(here, group, true); got != cell[1] {
				t.Errorf("here %d, group %d, alike: %d, want %d", here, group, got, cell[1])
			}
		}
	}
}

func hereOf(t *testing.T, files map[string]string, stays ...string) Here {
	t.Helper()
	h := Here{List: listOf(t, files), Stays: map[string]string{}}
	for _, p := range stays {
		h.Stays[p] = "for a reason"
	}
	return h
}

func TestHowAFolderIsAgainstWhatWasAgreed(t *testing.T) {
	was := &Agreed{Here: listOf(t, map[string]string{"SKILL.md": "m", "a": "1", "b/c": "2"})}
	type files = map[string]string
	for name, c := range map[string]struct {
		agreed *Agreed
		files  files
		stays  []string
		there  bool
		want   side
	}{
		"never, not there":              {nil, nil, nil, false, none},
		"never, there":                  {nil, files{"SKILL.md": "m"}, nil, true, fresh},
		"never, with no SKILL.md":       {nil, files{"a": "1"}, nil, true, none},
		"never, SKILL.md below":         {nil, files{"a/SKILL.md": "1"}, nil, true, none},
		"as agreed":                     {was, files{"SKILL.md": "m", "a": "1", "b/c": "2"}, nil, true, same},
		"as agreed, by case":            {was, files{"skill.md": "m", "A": "1", "B/c": "2"}, nil, true, same},
		"one changed":                   {was, files{"SKILL.md": "m", "a": "other", "b/c": "2"}, nil, true, changed},
		"one more":                      {was, files{"SKILL.md": "m", "a": "1", "b/c": "2", "d": ""}, nil, true, changed},
		"one gone":                      {was, files{"SKILL.md": "m", "a": "1"}, nil, true, changed},
		"one swapped for another":       {was, files{"SKILL.md": "m", "a": "1", "d": "2"}, nil, true, changed},
		"one that stays":                {was, files{"SKILL.md": "m", "a": "1"}, []string{"b/c"}, true, same},
		"one in a folder that stays":    {was, files{"SKILL.md": "m", "a": "1"}, []string{"B"}, true, same},
		"one stays, another gone":       {was, files{"SKILL.md": "m"}, []string{"b"}, true, changed},
		"another stays, not of it":      {was, files{"SKILL.md": "m", "a": "1"}, []string{"d"}, true, changed},
		"the folder gone":               {was, nil, nil, false, gone},
		"all of it gone":                {was, nil, nil, true, gone},
		"all gone but what never went":  {was, nil, []string{"node_modules"}, true, gone},
		"all gone but one that stays":   {was, nil, []string{"a"}, true, changed},
		"all gone, with something else": {was, files{"z": "new"}, nil, true, changed},
	} {
		t.Run(name, func(t *testing.T) {
			if got := hereSide(c.agreed, hereOf(t, c.files, c.stays...), c.there); got != c.want {
				t.Errorf("got %d, want %d", got, c.want)
			}
		})
	}
}

func TestHowAZipIsAgainstWhatWasAgreed(t *testing.T) {
	l := listOf(t, map[string]string{"SKILL.md": "m"})
	other := listOf(t, map[string]string{"SKILL.md": "n"})
	was := &Agreed{Group: l.Sum()}
	for _, c := range []struct {
		agreed *Agreed
		l      List
		want   side
	}{{nil, nil, none}, {nil, l, fresh}, {was, nil, gone}, {was, l, same}, {was, other, changed}} {
		if got := groupSide(c.agreed, c.l); got != c.want {
			t.Errorf("%v, %v: %d, want %d", c.agreed, c.l, got, c.want)
		}
	}
}

// A new zip has what is here, and what this machine does not carry as the zip
// before has it: never less because this machine does not see it.
func TestANewZipKeepsWhatThisMachineDoesNotCarry(t *testing.T) {
	agreed := &Agreed{Here: listOf(t, map[string]string{"SKILL.md": "m", "a": "1", "gone": "g", "held": "before"})}
	zip := listOf(t, map[string]string{"SKILL.md": "m", "a": "1", "gone": "g", "held": "before", "render": "theirs", "new": "theirs"})
	h := hereOf(t, map[string]string{"SKILL.md": "m2", "a": "1", "mine": "x", "NEW": "mine"}, "held", "render")
	l, old, err := merged(agreed, h, zip, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := listOf(t, map[string]string{"SKILL.md": "m2", "a": "1", "mine": "x", "NEW": "mine", "held": "before", "render": "theirs"})
	if !slices.Equal(l, want) {
		t.Errorf("got %v, want %v", l, want)
	}
	if len(old) != 2 || !old["held"] || !old["render"] {
		t.Errorf("from the zip before: %v", old)
	}
	after, err := kept(agreed, h)
	if want := listOf(t, map[string]string{"SKILL.md": "m2", "a": "1", "mine": "x", "NEW": "mine", "held": "before"}); err != nil || !slices.Equal(after, want) {
		t.Errorf("agreed to be here: %v, %v, want %v", after, err, want)
	}
	// What is here is right, by the owner's word: of the other, what this
	// machine would carry and has not is out, and only that.
	l2, old, err := merged(nil, h, zip, map[string]string{"new": "", "gone": "git ignores it"})
	want2 := listOf(t, map[string]string{"SKILL.md": "m2", "a": "1", "mine": "x", "NEW": "mine", "held": "before", "render": "theirs", "gone": "g"})
	if err != nil || !slices.Equal(l2, want2) || len(old) != 3 {
		t.Errorf("by a word: %v, from before %v, %v; want %v", l2, old, err, want2)
	}
	bare := hereOf(t, map[string]string{"SKILL.md": "m"})
	if l, _, err := merged(nil, bare, zip, nil); err != nil || !slices.Equal(l, bare.List) {
		t.Errorf("with nothing that it does not carry: %v, %v", l, err)
	}
	// What was not here when they were alike is not gone from here.
	if l, _, err := merged(&Agreed{Here: bare.List}, bare, zip, nil); err != nil || len(l) != len(zip) {
		t.Errorf("what was never here: %v, %v", l, err)
	}
	// What was agreed, is not here and is nowhere said to stay, is gone: the
	// zip has it no more.
	if slices.ContainsFunc(l, func(f File) bool { return f.Path == "gone" }) {
		t.Error("a file deleted here is in the new zip")
	}
}

func TestAlike(t *testing.T) {
	takes := listOf(t, map[string]string{"SKILL.md": "m", "a": "1"})
	for name, c := range map[string]struct {
		h     Here
		takes List
		want  bool
	}{
		"the same":                     {hereOf(t, map[string]string{"skill.md": "m", "A": "1"}), takes, true},
		"one more here":                {hereOf(t, map[string]string{"SKILL.md": "m", "a": "1", "b": ""}), takes, false},
		"one less here":                {hereOf(t, map[string]string{"SKILL.md": "m"}), takes, false},
		"one less, as it stays":        {hereOf(t, map[string]string{"SKILL.md": "m"}, "a"), takes, true},
		"another content":              {hereOf(t, map[string]string{"SKILL.md": "m", "a": "2"}), takes, false},
		"nothing of it travels":        {hereOf(t, nil), nil, false},
		"nothing of it but what stays": {hereOf(t, nil, "SKILL.md", "a"), takes, false},
	} {
		if got := isAlike(c.h, c.takes); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}
