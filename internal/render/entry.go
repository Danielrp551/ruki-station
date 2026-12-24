package render

import (
	"encoding/json"
	"fmt"
	"slices"

	"github.com/Danielrp551/ruki-station/internal/decl"
)

// PutEntry returns raw, a settings file, with entry, a handler's JSON, in the
// hooks of event: where one of its own is already, or in a group of its own
// after the others; "" takes it away. ours tells the handlers that are this
// entry, as it is or as another release wrote it. Every byte of the file but
// those stays as it was, and all of them when it is there as it should be.
func PutEntry(raw []byte, event, entry string, ours func(handler string) bool) ([]byte, error) {
	return PutEntryFor(raw, event, "", entry, ours)
}

// PutEntryFor is PutEntry for the matcher groups of event that match matcher:
// one there in a group of another is put in a group of its own, with it. ""
// is any group (research 79: /compact's hook is for "manual" alone).
func PutEntryFor(raw []byte, event, matcher, entry string, ours func(handler string) bool) ([]byte, error) {
	raw, p, top, err := opened(raw, verbatim{})
	if err != nil {
		return nil, err
	}
	changed := false
	groups := func(value []byte, depth int) ([]byte, error) {
		out, did, err := p.entry(value, matcher, entry, ours, depth)
		changed = changed || did
		return out, err
	}
	// in changes one member of an object, and takes it away once it is empty.
	out, _, err := p.object(raw, top, 1, func(name string, value []byte) ([]byte, bool, error) {
		if name != "hooks" {
			return nil, false, nil
		}
		if len(value) == 0 {
			if entry == "" {
				return nil, true, nil
			}
			value = []byte("{}")
		}
		if value[0] != '{' {
			return nil, false, fmt.Errorf("%w: hooks is no object", errPatch)
		}
		v, left, err := p.object(value, scan(value, 0), 2, func(name string, value []byte) ([]byte, bool, error) {
			if name != event {
				return nil, false, nil
			}
			v, err := groups(value, 2)
			return v, true, err
		}, []string{event})
		if left == 0 && changed && err == nil {
			v = nil
		}
		return v, true, err
	}, []string{"hooks"})
	if err != nil {
		return nil, err
	}
	return closed(raw, top, out)
}

// entry returns value, an event's list of matcher groups or nil, with entry in
// it once, in a group of matcher, and nothing of ours beside: nil when nothing
// is left of it. did tells whether that changes it.
func (p patcher) entry(value []byte, matcher, entry string, ours func(string) bool, depth int) (out []byte, did bool, err error) {
	if len(value) == 0 {
		if entry == "" {
			return nil, false, nil
		}
		value = []byte("[]")
		did = true
	}
	if value[0] != '[' {
		return nil, false, fmt.Errorf("%w: an event's hooks are no list", errPatch)
	}
	want, err := decl.Canonical("/hooks/x", []byte("["+entry+"]"))
	if err != nil {
		return nil, false, fmt.Errorf("render: %w", err)
	}
	is := func(handler []byte) bool {
		c, err := decl.Canonical("/hooks/x", slices.Concat([]byte("["), handler, []byte("]")))
		return err == nil && c == want
	}
	there := false
	s := scan(value, 0)
	var texts []piece
	for i, g := range s.parts {
		text, left, took := value[g.value:g.end], 1, false
		fits := matcher == "" || matcherOf(text) == matcher
		if text[0] == '{' {
			text, left, err = p.object(text, scan(text, 0), depth+2, func(name string, list []byte) ([]byte, bool, error) {
				if name != "hooks" || len(list) == 0 || list[0] != '[' {
					return nil, false, nil
				}
				hs := scan(list, 0)
				var keep []piece
				for j, h := range hs.parts {
					handler := list[h.value:h.end]
					if ours(string(handler)) {
						if entry != "" && !there && fits && is(handler) {
							there = true
						} else {
							took = true
							continue
						}
					}
					keep = append(keep, piece{list[h.start:h.end], hs.tail(list, j)})
				}
				if !took {
					return nil, false, nil
				}
				if len(keep) == 0 {
					return []byte("[]"), true, nil
				}
				return p.join(list, hs, keep, depth+3), true, nil
			}, nil)
			if err != nil {
				return nil, false, err
			}
		}
		did = did || took
		if took && left > 0 && emptyGroup(text) {
			continue // it was this entry's alone
		}
		texts = append(texts, piece{slices.Concat(value[g.start:g.value], text), s.tail(value, i)})
	}
	if entry != "" && !there {
		did = true
		group := p.value(`{"hooks":[`+entry+`]}`, depth+1)
		if matcher != "" {
			group = p.value(`{"matcher":`+quote(matcher)+`,"hooks":[`+entry+`]}`, depth+1)
		}
		texts = append(texts, piece{text: slices.Concat(p.lead(value, s, depth+1), group)})
	}
	if len(texts) == 0 && did {
		return nil, true, nil
	}
	return p.join(value, s, texts, depth+1), did, nil
}

// matcherOf is a matcher group's matcher, "" for none.
func matcherOf(text []byte) string {
	var g struct {
		Matcher string `json:"matcher"`
	}
	_ = json.Unmarshal(text, &g)
	return g.Matcher
}

// emptyGroup tells whether a matcher group has no handler.
func emptyGroup(text []byte) bool {
	var g struct {
		Hooks []json.RawMessage `json:"hooks"`
	}
	return json.Unmarshal(text, &g) == nil && len(g.Hooks) == 0
}
