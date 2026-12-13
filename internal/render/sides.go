package render

import "errors"

// ErrSecret reports a value that looks like a credential: it is never shown.
var ErrSecret = errors.New("render: it looks like a credential, so it is not shown")

// Sides are what the file and the layers have of a thing that waits, "" for
// nothing, with this machine's home as it is: for its owner to choose from.
type Sides struct {
	Live, Declared string
	// Conflict is the layer that holds it in conflict, its values told by a
	// look at that file; "" when none does.
	Conflict string
}

// SidesOf returns the sides of h. What looks like a credential, on either of
// them, is not among them.
func SidesOf(in Input, h Held) (Sides, error) {
	if h.Part != "" || len(h.Found) > 0 {
		return Sides{}, ErrSecret
	}
	d, err := Combine(in.Layers)
	if err != nil {
		return Sides{}, err
	}
	says, _ := compared(d.values(), in.Home)
	file, err := readFile(in.Live, in.Home, in.Policy.Ours, true, says)
	if err != nil {
		return Sides{}, err
	}
	for _, v := range []string{file.values[h.Pointer], says[h.Pointer]} {
		if LooksSecretAt(h.Pointer, v) {
			return Sides{}, ErrSecret
		}
	}
	side := func(values Values) string {
		v := values[h.Pointer]
		if _, rule, ok := listOf(h.Pointer); ok && v != "" {
			v = quote(rule)
		}
		return in.Home.Render(v)
	}
	out := Sides{Live: side(file.values), Declared: side(says)}
	// One a layer above settles is in no conflict, whatever the one below has.
	for l, layer := range d.layers {
		if d.Undecided[h.Pointer] && layer.Undecided[h.Pointer] {
			out.Conflict = in.Layers[l].Path
		}
	}
	return out, nil
}

// LooksSecretAt tells whether value, canonical, looks like a credential as the
// value of the setting at pointer: of an event, whether any handler of it
// does, one that the layers have too.
func LooksSecretAt(pointer, value string) bool {
	if len(secretsOf(pointer, value)) > 0 {
		return true
	}
	if !isHooks(pointer) || value == "" {
		return false
	}
	_, left, odd, err := split(value, nil)
	return err != nil || odd || len(left) > 0
}

// Holds counts how many of the settings and rules of says a settings file has,
// whatever it says of each. An error matches ErrDamaged or ErrUnreadable.
func Holds(raw []byte, home Home, says Values) (int, error) {
	l, err := readFile(raw, home, nil, true, says)
	if err != nil {
		return 0, err
	}
	n := 0
	for ptr := range says {
		if l.values[ptr] != "" || l.apart[ptr] != "" {
			n++
		}
	}
	return n, nil
}
