package render

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/big"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/Danielrp551/ruki-station/internal/aiconfig"
	"github.com/Danielrp551/ruki-station/internal/decl"
)

// Values is a settings file, or what the layers give, as it is compared: by
// pointer, each setting's canonical JSON; each element of a list, at its own
// pointer, as inList; and, at its list's pointer, a list that is there with
// no element, where that says something, as emptyList. Every reference to
// this machine's home is the sentinel.
type Values map[string]string

const (
	inList    = "in"
	emptyList = "[]"
)

// outside are the settings 14e neither writes nor captures: plugins and
// marketplaces are installed by Claude Code's own commands (step 14f).
var outside = map[string]bool{"enabledPlugins": true, "extraKnownMarketplaces": true}

// top is the name of the top member a pointer is in.
func top(ptr string) string {
	parts, err := decl.Tokens(ptr)
	if err != nil {
		return ""
	}
	return parts[0]
}

// machineKey tells whether the setting at ptr is kept by each machine for
// itself.
func machineKey(ptr string) bool { return slices.Contains(aiconfig.MachineKeys, top(ptr)) }

// listOf returns the list an element's pointer is in and the element, ok
// false when ptr is no element's.
func listOf(ptr string) (set, element string, ok bool) {
	parts, err := decl.Tokens(ptr)
	if err != nil || len(parts) != 3 {
		return "", "", false
	}
	return decl.Pointer(parts[:2]...), parts[2], true
}

// emptyLists are the lists that say something with no element in them
// (decl.KeepsEmpty), by pointer.
var emptyLists = map[string]bool{"/autoMode/allow": true, "/autoMode/soft_deny": true, "/autoMode/hard_deny": true,
	"/autoMode/environment": true}

// listKey is the list of emptyLists that ptr is, or is an element of; "" for
// any other pointer.
func listKey(ptr string) string {
	if emptyLists[ptr] {
		return ptr
	}
	if set, _, ok := listOf(ptr); ok && emptyLists[set] {
		return set
	}
	return ""
}

// valuesOf are a settings layer's, as written.
func valuesOf(units map[string]string, sets map[string][]string) Values {
	v := Values{}
	for ptr, value := range units {
		v.put(ptr, value)
	}
	for set, elements := range sets {
		if emptyLists[set] && len(elements) == 0 {
			v.put(set, emptyList)
		}
		for _, e := range elements {
			v.put(set+decl.Pointer(e), inList)
		}
	}
	return v
}

// values are what the layers give, as written in them.
func (d Desired) values() Values {
	units := map[string]string{}
	for ptr, g := range d.Units {
		units[ptr] = g.Value
	}
	sets := map[string][]string{}
	for set, elements := range d.Sets {
		sets[set] = slices.Collect(maps.Keys(elements))
	}
	return valuesOf(units, sets)
}

func (v Values) put(ptr, value string) {
	if !outside[top(ptr)] {
		v[ptr] = value
	}
}

// compared is v with every reference to the home as the sentinel, and the
// pointers that are written otherwise in v, by what they are in it. A layer
// can name this machine's home as it is: another machine, whose home it is
// not, captured it so.
func compared(v Values, home Home) (Values, map[string][]string) {
	out, spelled := Values{}, map[string][]string{}
	for _, ptr := range keys(v) {
		p, value := comparedOne(ptr, v[ptr], home)
		out[p] = value
		if p != ptr {
			spelled[p] = append(spelled[p], ptr)
		}
	}
	return out, spelled
}

// comparedOne is a pointer and its value, as compared has them.
func comparedOne(ptr, value string, home Home) (string, string) {
	if parts, err := decl.Tokens(ptr); err == nil {
		for i, p := range parts {
			var out string
			if json.Unmarshal([]byte(home.Tokenize(quote(p))), &out) == nil {
				parts[i] = out
			}
		}
		ptr = decl.Pointer(parts...)
	}
	out := home.Tokenize(value)
	if out != value {
		// A member's name may have changed its place.
		if c, err := decl.Canonical(ptr, []byte(out)); err == nil && c != "" {
			out = c
		}
	}
	return ptr, out
}

// keys are the pointers of all of vs, sorted.
func keys(vs ...Values) []string {
	all := map[string]bool{}
	for _, v := range vs {
		for ptr := range v {
			all[ptr] = true
		}
	}
	return slices.Sorted(maps.Keys(all))
}

// same tells whether two values are one: the app writes a number again in
// its own way (1.0 as 1, 1e2 as 100), which is no change.
func same(a, b string) bool { return a == b || normal(a) == normal(b) }

// number is a number in a canonical text that its plain form may not be: one
// with a fraction, an exponent or a minus.
var number = regexp.MustCompile(`-?[0-9]+(?:\.[0-9]+)?(?:[eE][+-]?[0-9]+)?`)

// normal is a canonical value with each number in one form.
func normal(v string) string {
	var b strings.Builder
	for i := 0; i < len(v); {
		if v[i] == '"' {
			j := skip([]byte(v), i)
			b.WriteString(v[i:j])
			i = j
			continue
		}
		if v[i] == '-' || v[i] >= '0' && v[i] <= '9' {
			n := number.FindString(v[i:])
			if n == "" {
				n = v[i : i+1]
			}
			b.WriteString(plainNumber(n))
			i += len(n)
			continue
		}
		b.WriteByte(v[i])
		i++
	}
	return b.String()
}

// plainNumber writes n as the fraction it is; a number with a great exponent
// is left as written, as no setting holds one and its fraction would not fit.
func plainNumber(n string) string {
	if i := strings.IndexAny(n, "eE"); i >= 0 {
		if e, err := strconv.Atoi(strings.TrimPrefix(n[i+1:], "+")); err != nil || e > 400 || e < -400 {
			return n
		}
	}
	r, ok := new(big.Rat).SetString(n)
	if !ok {
		return n
	}
	return r.RatString()
}

// digest names a value without saying it: "" for none.
func digest(v string) string {
	if v == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(normal(v)))
	return hex.EncodeToString(sum[:8])
}

// nameOf is what a state remembers a setting or a rule by: a rule by its
// list and a digest, since one that held a credential may be gone from the
// file while the state is kept.
func nameOf(ptr string) string {
	set, e, ok := listOf(ptr)
	if !ok {
		return ptr
	}
	sum := sha256.Sum256([]byte(e))
	return set + "#" + hex.EncodeToString(sum[:8])
}

// Name is a pointer as it may be said: an element by its list alone, and a
// setting without a name that is not plainly one, as any text of the file
// may hold a credential, or words for whoever reads them.
func Name(ptr string) string {
	if set, _, ok := listOf(ptr); ok {
		return set + ", a rule"
	}
	parts, err := decl.Tokens(ptr)
	if err != nil {
		return "a setting"
	}
	for i, p := range parts {
		if !aiconfig.PlainName(p) {
			parts[i] = "..."
		}
	}
	return "/" + strings.Join(parts, "/")
}

// ruleName is a rule as nameOf has it.
var ruleName = regexp.MustCompile(`^(/[^/]+/[^/]+)#[0-9a-f]{16}$`)

// sayName is what a state remembers a setting or a rule by, as it may be
// said.
func sayName(name string) string {
	if m := ruleName.FindStringSubmatch(name); m != nil {
		return Name(m[1]) + ", a rule"
	}
	return Name(name)
}

var (
	// ErrDamaged reports a settings file that is not to be read for a capture
	// nor written over: it does not read as strict JSON of a settings file's
	// shapes, or nothing is left of it.
	ErrDamaged = errors.New("render: the settings file is damaged")
	// ErrUnreadable reports a settings file that reads but cannot be compared
	// with the declarations without changing what it says.
	ErrUnreadable = errors.New("render: the settings file holds what cannot be compared")
)

// live is a settings file read.
type live struct {
	// values are what is compared, and hooks each event's hooks whole, with
	// the parts of them that are not: kept here, or Ruki's own.
	values Values
	hooks  Values
	left   map[string][]leftOut
	// apart are the settings and rules left out of the comparison, by their
	// pointers, as written: they hold the sentinel's own name, so what they
	// say cannot be told from a home's, or they are an event's hooks that
	// look like a credential and are no list to take it out of. outside are
	// those of another step's, as written.
	apart, outside Values
}

// rule tells whether there is one in the list at pointer list.
func (v Values) rule(list string) bool {
	for ptr := range v {
		if ptr != list && listKey(ptr) == list {
			return true
		}
	}
	return false
}

// settingsPath is a path whose declaration has a settings file's shapes.
const settingsPath = "profiles/x/settings.json"

// readLive reads raw, a settings file, as declarations would have it: its
// hooks whole, apart what cannot be compared, and outside what another step's.
func readLive(raw []byte, home Home) (v, apart, out Values, err error) {
	body := strings.TrimPrefix(string(raw), "\xef\xbb\xbf")
	if strings.Trim(body, "\x00") == "" {
		return nil, nil, nil, fmt.Errorf("%w: it is empty, or all zero bytes", ErrDamaged)
	}
	if !utf8.ValidString(body) {
		return nil, nil, nil, fmt.Errorf("%w: it is not written in UTF-8", ErrUnreadable)
	}
	var members map[string]json.RawMessage
	if err := json.Unmarshal([]byte(body), &members); err != nil {
		return nil, nil, nil, fmt.Errorf("%w: %w", ErrDamaged, err)
	}
	l, err := decl.Read(settingsPath, []byte(body))
	if err != nil {
		// Not why: it names the member, which may be a credential.
		return nil, nil, nil, fmt.Errorf("%w: a member is there twice, or is not of a settings file's shape", ErrDamaged)
	}
	if loneSurrogate(body) {
		return nil, nil, nil, fmt.Errorf("%w: a character written as half of one (\\ud800 to \\udfff alone)", ErrUnreadable)
	}
	if _, ok := members[decl.Reserved]; ok {
		return nil, nil, nil, fmt.Errorf("%w: a member named %s, which only declarations have", ErrUnreadable, decl.Reserved)
	}
	v, apart, out = Values{}, Values{}, Values{}
	for ptr, value := range l.Units {
		if outside[top(ptr)] {
			out[ptr] = value
		}
	}
	for ptr, value := range valuesOf(l.Units, l.Sets) {
		if aiconfig.HoldsSentinel(ptr) || aiconfig.HoldsSentinel(value) {
			apart[ptr] = value
			continue
		}
		p, val := comparedOne(ptr, value, home)
		v[p] = val
	}
	return v, apart, out, nil
}

// surrogate is an escape of a UTF-16 surrogate where a text begins.
var surrogate = regexp.MustCompile(`^\\u[dD][89a-fA-F][0-9a-fA-F]{2}`)

// loneSurrogate tells whether text, valid JSON, writes half of a character:
// Go's decoder makes every one the same replacement character, so two would
// compare as equal, and be written back as it.
func loneSurrogate(text string) bool {
	high := func(i int) bool { return strings.ContainsRune("89abAB", rune(text[i+3])) }
	for i := 0; i < len(text); {
		switch {
		case text[i] != '\\':
			i++
		case !surrogate.MatchString(text[i:]):
			i += 2 // another escape, a backslash's own among them
		case !high(i) || !surrogate.MatchString(text[i+6:]) || high(i+6):
			return true
		default:
			i += 12
		}
	}
	return false
}
