package render

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/Danielrp551/ruki-station/internal/decl"
)

// Home writes the machine's home folder as declarations have it, and back,
// in a text of JSON (aiconfig.Home).
type Home interface {
	Tokenize(text string) string
	Render(text string) string
}

// Edit is what a settings file must hold otherwise, as declarations say it:
// pointers and values with the home as the sentinel.
type Edit struct {
	// Units are settings to write, by pointer, each its JSON; "" takes the
	// setting away.
	Units map[string]string
	// Lists are lists of rules to change, by pointer.
	Lists map[string]ListEdit
}

// ListEdit changes a list: elements taken out, each wherever it is, and
// elements added last. Left with none, the list goes, unless Keep.
type ListEdit struct {
	Add, Remove []string
	Keep        bool
}

// errPatch reports a file this program cannot patch: not the strict JSON of
// a settings file, which is damage, never patched (design 35, "The patch").
var errPatch = errors.New("render: the settings file is not one this program can change")

// Patch returns raw, a settings file, with e made in it, and every byte it
// does not change as it was: the members' order, the numbers and strings as
// written, the line ends, a byte order mark. What is new goes last, sorted,
// in the file's own indentation. A nil raw is a new file.
func Patch(raw []byte, e Edit, home Home) ([]byte, error) {
	raw, p, top, err := opened(raw, home)
	if err != nil {
		return nil, err
	}
	// What changes, by the top member it is in.
	whole := map[string]string{}
	inside := map[string]Edit{}
	in := func(name string) Edit {
		if _, ok := inside[name]; !ok {
			inside[name] = Edit{Units: map[string]string{}, Lists: map[string]ListEdit{}}
		}
		return inside[name]
	}
	for ptr, v := range e.Units {
		switch parts, err := decl.Tokens(ptr); {
		case err != nil || len(parts) > 2:
			return nil, fmt.Errorf("render: %s names no setting of a settings file", ptr)
		case len(parts) == 1:
			whole[parts[0]] = v
		default:
			in(parts[0]).Units[parts[1]] = v
		}
	}
	for ptr, l := range e.Lists {
		parts, err := decl.Tokens(ptr)
		if err != nil || len(parts) != 2 {
			return nil, fmt.Errorf("render: %s names no list of a settings file", ptr)
		}
		in(parts[0]).Lists[parts[1]] = l
	}
	out, _, err := p.object(raw, top, 1, func(name string, value []byte) ([]byte, bool, error) {
		if v, ok := whole[name]; ok {
			return p.value(v, 1), true, nil
		}
		sub, ok := inside[name]
		if !ok {
			return nil, false, nil
		}
		if len(value) == 0 {
			value = []byte("{}")
		}
		if value[0] != '{' {
			return nil, false, fmt.Errorf("%w: %s is no object", errPatch, name)
		}
		v, left, err := p.object(value, scan(value, 0), 2, func(name string, value []byte) ([]byte, bool, error) {
			if v, ok := sub.Units[name]; ok {
				return p.value(v, 2), true, nil
			}
			if l, ok := sub.Lists[name]; ok {
				return p.list(value, l, 2)
			}
			return nil, false, nil
		}, slices.Concat(slices.Collect(maps.Keys(sub.Units)), slices.Collect(maps.Keys(sub.Lists))))
		if left == 0 && err == nil {
			v = nil // emptied by the edit, or never there
		}
		return v, true, err
	}, slices.Concat(slices.Collect(maps.Keys(whole)), slices.Collect(maps.Keys(inside))))
	if err != nil {
		return nil, err
	}
	return closed(raw, top, out)
}

// opened reads raw, a settings file, to be patched: its text, a new file's
// for nil, how it is written, and its members.
func opened(raw []byte, home Home) ([]byte, patcher, span, error) {
	if raw == nil {
		raw = []byte("{}\n")
	}
	at := bytes.IndexByte(raw, '{')
	if body := bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf")); at < 0 || !json.Valid(body) || len(bytes.TrimSpace(raw[:at])) > 0 && !bytes.Equal(bytes.TrimSpace(raw[:at]), []byte("\xef\xbb\xbf")) {
		return nil, patcher{}, span{}, errPatch
	}
	p := patcher{home: home, newline: "\n", unit: "  "}
	if bytes.Contains(raw, []byte("\r\n")) {
		p.newline = "\r\n"
	}
	top := scan(raw, at)
	if len(top.parts) > 0 {
		lead := string(raw[top.parts[0].start:top.parts[0].key])
		if i := strings.LastIndexByte(lead, '\n'); i >= 0 && i+1 < len(lead) {
			p.unit = lead[i+1:]
		}
	}
	return raw, p, top, nil
}

// closed is raw with out in the place of its object, top.
func closed(raw []byte, top span, out []byte) ([]byte, error) {
	out = slices.Concat(raw[:top.start], out, raw[top.end:])
	if !json.Valid(bytes.TrimPrefix(out, []byte("\xef\xbb\xbf"))) {
		return nil, errors.New("render: the patched file would not read: not written")
	}
	return out, nil
}

// part is a member of an object, or an element of an array: start is where
// its text begins, after the bracket or comma before it, key where its name
// does (an element's, where its value does), value and end its value's span,
// and next the comma or bracket after it.
type part struct{ start, key, value, end, next int }

// piece is a part's text as it goes back, and the space after it, before the
// comma; the last part's goes before the closing bracket, whatever is last
// then.
type piece struct{ text, tail []byte }

func (s span) tail(raw []byte, i int) []byte {
	if i == len(s.parts)-1 {
		return nil
	}
	return raw[s.parts[i].end:s.parts[i].next]
}

// span is an object or an array in a text of JSON, from its bracket to after
// the closing one.
type span struct {
	start, end int
	parts      []part
}

// scan takes apart the object or array that begins at i of raw, which is
// valid JSON.
func scan(raw []byte, i int) span {
	s := span{start: i}
	object := raw[i] == '{'
	i++
	for {
		p := part{start: i}
		i = space(raw, i)
		if raw[i] == '}' || raw[i] == ']' {
			s.end = i + 1
			return s
		}
		p.key = i
		if object {
			i = space(raw, skip(raw, i)) + 1 // the colon
			i = space(raw, i)
		}
		p.value = i
		i = skip(raw, i)
		p.end = i
		i = space(raw, i)
		p.next = i
		s.parts = append(s.parts, p)
		if raw[i] != ',' {
			s.end = i + 1
			return s
		}
		i++
	}
}

func space(raw []byte, i int) int {
	for i < len(raw) && (raw[i] == ' ' || raw[i] == '\t' || raw[i] == '\r' || raw[i] == '\n') {
		i++
	}
	return i
}

// skip returns where the value that begins at i of raw ends.
func skip(raw []byte, i int) int {
	depth := 0
	for ; i < len(raw); i++ {
		switch raw[i] {
		case '"':
			for i++; raw[i] != '"'; i++ {
				if raw[i] == '\\' {
					i++
				}
			}
		case '{', '[':
			depth++
			continue
		case '}', ']':
			depth--
		case ' ', '\t', '\r', '\n', ',', ':':
			continue
		default:
			for i+1 < len(raw) && !bytes.ContainsRune([]byte(" \t\r\n,:]}"), rune(raw[i+1])) {
				i++
			}
		}
		if depth == 0 {
			return i + 1
		}
	}
	return i
}

type patcher struct {
	home          Home
	newline, unit string
}

// object returns the text of the object s of raw with each member change
// says changed, and how many members it has then. change is given a member's
// name, as declarations write it, and its value, nil for one of names the
// object lacks; it returns the value's new text, nil to take the member
// away, and whether it changes it.
func (p patcher) object(raw []byte, s span, depth int, change func(name string, value []byte) ([]byte, bool, error), names []string) ([]byte, int, error) {
	var texts []piece
	seen := map[string]bool{}
	for i, m := range s.parts {
		name, err := p.text(raw[m.key:skip(raw, m.key)])
		if err != nil {
			return nil, 0, err
		}
		seen[name] = true
		v, changed, err := change(name, raw[m.value:m.end])
		switch {
		case err != nil:
			return nil, 0, err
		case !changed:
			texts = append(texts, piece{raw[m.start:m.end], s.tail(raw, i)})
		case v != nil:
			texts = append(texts, piece{slices.Concat(raw[m.start:m.value], v), s.tail(raw, i)})
		}
	}
	slices.Sort(names)
	for _, name := range slices.Compact(names) {
		if seen[name] {
			continue
		}
		v, _, err := change(name, nil)
		if err != nil {
			return nil, 0, err
		}
		if v == nil {
			continue
		}
		key := p.home.Render(quote(name))
		texts = append(texts, piece{text: slices.Concat(p.lead(raw, s, depth), []byte(key+": "), v)})
	}
	return p.join(raw, s, texts, depth), len(texts), nil
}

// list returns value, a list of strings or nil, with l made in it, nil when
// the list goes.
func (p patcher) list(value []byte, l ListEdit, depth int) ([]byte, bool, error) {
	if len(value) == 0 {
		value = []byte("[]")
	}
	if value[0] != '[' {
		return nil, false, fmt.Errorf("%w: a list of rules is no list", errPatch)
	}
	s := scan(value, 0)
	var texts []piece
	there := map[string]bool{}
	for i, e := range s.parts {
		text, err := p.text(value[e.value:e.end])
		if err != nil {
			return nil, false, err
		}
		if slices.Contains(l.Remove, text) {
			continue
		}
		there[text] = true
		texts = append(texts, piece{value[e.start:e.end], s.tail(value, i)})
	}
	for _, e := range slices.Sorted(slices.Values(l.Add)) {
		if !there[e] {
			there[e] = true
			texts = append(texts, piece{text: slices.Concat(p.lead(value, s, depth+1), []byte(p.home.Render(quote(e))))})
		}
	}
	if len(texts) == 0 && !l.Keep {
		return nil, true, nil
	}
	return p.join(value, s, texts, depth+1), true, nil
}

// text reads a JSON string as declarations write it: its home as the
// sentinel.
func (p patcher) text(raw []byte) (string, error) {
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", fmt.Errorf("%w: a name or a rule is no string", errPatch)
	}
	if err := json.Unmarshal([]byte(p.home.Tokenize(quote(s))), &s); err != nil {
		return "", fmt.Errorf("%w: %w", errPatch, err)
	}
	return s, nil
}

// lead is the space before a part added to s: what the last one has, or a
// new line at depth.
func (p patcher) lead(raw []byte, s span, depth int) []byte {
	if n := len(s.parts); n > 0 {
		return raw[s.parts[n-1].start:s.parts[n-1].key]
	}
	return []byte(p.newline + strings.Repeat(p.unit, depth))
}

// join writes the parts back between the brackets of s, with the space s had
// before the closing one.
func (p patcher) join(raw []byte, s span, texts []piece, depth int) []byte {
	var b bytes.Buffer
	b.WriteByte(raw[s.start])
	for i, t := range texts {
		b.Write(t.text)
		if i < len(texts)-1 {
			b.Write(t.tail)
			b.WriteByte(',')
		}
	}
	switch n := len(s.parts); {
	case len(texts) == 0 && n == 0:
		b.Write(raw[s.start+1 : s.end-1])
	case len(texts) == 0:
	case n > 0:
		b.Write(raw[s.parts[n-1].end : s.end-1])
	default:
		b.WriteString(p.newline + strings.Repeat(p.unit, depth-1))
	}
	b.WriteByte(raw[s.end-1])
	return b.Bytes()
}

// value writes v, a declaration's JSON, as the file writes a member's value
// at depth, the home in place of the sentinel; nil for no value.
func (p patcher) value(v string, depth int) []byte {
	if v == "" {
		return nil
	}
	var b bytes.Buffer
	if err := json.Indent(&b, []byte(p.home.Render(v)), strings.Repeat(p.unit, depth), p.unit); err != nil {
		return []byte(v) // no JSON: the patched file does not read, and is refused
	}
	return bytes.ReplaceAll(b.Bytes(), []byte("\n"), []byte(p.newline))
}

// quote writes s as JSON, '<', '>' and '&' as they are.
func quote(s string) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s) // a string always encodes
	return strings.TrimSuffix(b.String(), "\n")
}
