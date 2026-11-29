package migrate

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
)

// Claude Code keeps one entry per project folder in the "projects" object of
// ~/.claude.json, keyed by the folder's path. A migration that makes two keys
// equal, such as .../BILLING/REPOS and .../BILLING/repos, which Windows treats as
// one folder, leaves a JSON object with a duplicate key, and Claude Code keeps
// whichever it reads last. The owner chooses which to keep, and the others are
// cut out here, byte for byte, so the rest of the file is exactly as it was.

// jsonMember is one member of a JSON object: Start is the opening quote of its
// key and End the byte after its value.
type jsonMember struct {
	Key        string
	Start, End int
}

var errNotObject = errors.New("migrate: not a JSON object")

// objectMembers lists the members of the JSON object that starts at
// data[start], in order.
func objectMembers(data []byte, start int) ([]jsonMember, error) {
	if start >= len(data) || data[start] != '{' {
		return nil, errNotObject
	}
	var out []jsonMember
	i := skipSpace(data, start+1)
	if i < len(data) && data[i] == '}' {
		return out, nil
	}
	for {
		if i >= len(data) || data[i] != '"' {
			return nil, fmt.Errorf("migrate: expected a key at byte %d", i)
		}
		keyEnd, err := stringEnd(data, i)
		if err != nil {
			return nil, err
		}
		var key string
		if err := json.Unmarshal(data[i:keyEnd], &key); err != nil {
			return nil, err
		}
		j := skipSpace(data, keyEnd)
		if j >= len(data) || data[j] != ':' {
			return nil, fmt.Errorf("migrate: expected ':' at byte %d", j)
		}
		valueEnd, err := valueEnd(data, skipSpace(data, j+1))
		if err != nil {
			return nil, err
		}
		out = append(out, jsonMember{Key: key, Start: i, End: valueEnd})
		i = skipSpace(data, valueEnd)
		switch {
		case i < len(data) && data[i] == ',':
			i = skipSpace(data, i+1)
		case i < len(data) && data[i] == '}':
			return out, nil
		default:
			return nil, fmt.Errorf("migrate: expected ',' or '}' at byte %d", i)
		}
	}
}

// projectsObject returns the members of the "projects" object of a Claude
// Code state file, or false when the file has none.
func projectsObject(data []byte) ([]jsonMember, bool) {
	top, err := objectMembers(data, skipSpace(data, 0))
	if err != nil {
		return nil, false
	}
	for _, m := range top {
		if m.Key != "projects" {
			continue
		}
		colon := bytes.IndexByte(data[m.Start:m.End], ':')
		if colon < 0 {
			return nil, false
		}
		start := skipSpace(data, m.Start+colon+1)
		members, err := objectMembers(data, start)
		if err != nil {
			return nil, false
		}
		return members, true
	}
	return nil, false
}

// removeProject cuts the entry keyed exactly key out of the "projects" object,
// with the comma that separated it from a neighbour, and reports whether it
// was there. Everything else keeps its bytes.
func removeProject(data []byte, key string) ([]byte, bool) {
	members, ok := projectsObject(data)
	if !ok {
		return data, false
	}
	for i, m := range members {
		if m.Key != key {
			continue
		}
		var cutFrom, cutTo int
		switch {
		case i+1 < len(members):
			// Up to the next key, taking the comma and the next key's
			// indentation; the next key keeps this one's indentation.
			cutFrom, cutTo = m.Start, members[i+1].Start
		case i > 0:
			// The last member: from the end of the one before, taking the
			// comma and this member's indentation.
			cutFrom, cutTo = members[i-1].End, m.End
		default:
			cutFrom, cutTo = m.Start, m.End
		}
		out := make([]byte, 0, len(data)-(cutTo-cutFrom))
		out = append(out, data[:cutFrom]...)
		out = append(out, data[cutTo:]...)
		return out, true
	}
	return data, false
}

func skipSpace(data []byte, i int) int {
	for i < len(data) {
		switch data[i] {
		case ' ', '\t', '\n', '\r':
			i++
		default:
			return i
		}
	}
	return i
}

// stringEnd returns the byte after the JSON string that starts at data[i].
func stringEnd(data []byte, i int) (int, error) {
	for j := i + 1; j < len(data); j++ {
		switch data[j] {
		case '\\':
			j++
		case '"':
			return j + 1, nil
		}
	}
	return 0, fmt.Errorf("migrate: unterminated string at byte %d", i)
}

// valueEnd returns the byte after the JSON value that starts at data[i].
func valueEnd(data []byte, i int) (int, error) {
	dec := json.NewDecoder(bytes.NewReader(data[i:]))
	var v json.RawMessage
	if err := dec.Decode(&v); err != nil {
		return 0, fmt.Errorf("migrate: reading the value at byte %d: %w", i, err)
	}
	return i + int(dec.InputOffset()), nil
}
