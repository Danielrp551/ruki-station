package talk

import (
	"bytes"
	"encoding/json"
	"regexp"
	"sort"
)

// A line of a conversation, as far as this package reads it. Every other
// field is left alone.
type line struct {
	Type              string          `json:"type"`
	UUID              string          `json:"uuid"`
	Parent            *string         `json:"parentUuid"`
	IsMeta            bool            `json:"isMeta"`
	IsSidechain       bool            `json:"isSidechain"`
	IsCompactSummary  bool            `json:"isCompactSummary"`
	IsAPIErrorMessage bool            `json:"isApiErrorMessage"`
	Timestamp         string          `json:"timestamp"`
	Origin            json.RawMessage `json:"origin"`
	Message           struct {
		Model   string          `json:"model"`
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

// localCommand is how the lines of a local command begin: what a person
// typed after a slash that Claude Code answered by itself, and what it said.
var localCommand = regexp.MustCompile(`^\s*<(command-name|command-message|command-args|local-command-caveat|local-command-stdout|local-command-stderr)[ >]`)

// message tells a line of the chain of messages: one that names its parent,
// and that Claude Code shows.
func (l line) message() bool {
	switch l.Type {
	case "user", "assistant", "system", "attachment", "progress":
		return l.UUID != "" && !l.IsSidechain
	}
	return false
}

// said tells the kind of what was said in l, empty if nothing was (design
// 67, "Pieces"): an assistant's line that Claude Code did not make up, or a
// user's line that a person typed. What a loop, a task or another session
// starts is not said; the model's answer to it is.
func (l line) said() string {
	switch l.Type {
	case "assistant":
		if l.Message.Model == "<synthetic>" || l.IsAPIErrorMessage {
			return ""
		}
		return "assistant"
	case "user":
		if l.IsMeta || l.IsCompactSummary {
			return ""
		}
		text, tool := l.text()
		if tool || localCommand.MatchString(text) {
			return ""
		}
		switch l.origin() {
		case "", "human":
			return "user"
		}
	}
	return ""
}

// text returns the first text of l's content, and whether it holds a tool's
// result.
func (l line) text() (string, bool) {
	c := l.Message.Content
	if len(c) == 0 {
		return "", false
	}
	if c[0] == '"' {
		var s string
		_ = json.Unmarshal(c, &s)
		return s, false
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(c, &blocks) != nil {
		return "", false
	}
	text, tool := "", false
	for _, b := range blocks {
		switch b.Type {
		case "tool_result":
			tool = true
		case "text":
			if text == "" {
				text = b.Text
			}
		}
	}
	return text, tool
}

// origin returns the kind of l's origin: a person's, a peer's, a task's.
func (l line) origin() string {
	if len(l.Origin) == 0 || bytes.Equal(l.Origin, []byte("null")) {
		return ""
	}
	if l.Origin[0] == '"' {
		var s string
		_ = json.Unmarshal(l.Origin, &s)
		return s
	}
	var o struct {
		Kind string `json:"kind"`
	}
	_ = json.Unmarshal(l.Origin, &o)
	if o.Kind == "" {
		return "other"
	}
	return o.Kind
}

// Reading tells what the lines of some bytes are: what was said in them,
// and the chain of their messages.
type Reading struct {
	// Said are the kinds of what was said, sorted.
	Said []string
	// First is the time on the first line said.
	First string
	// Parent is what the first message names as its parent; FirstParentSet
	// tells whether there was a first message at all.
	Parent         string
	FirstParentSet bool
	// UUIDs are the messages' own ids.
	UUIDs map[string]bool
}

// Read reads the lines of b, which ends at a line's end. A line that does not
// read is no line of a message: Claude Code lives with such lines too.
func Read(b []byte) Reading {
	var r Reading
	kinds := map[string]bool{}
	for len(b) > 0 {
		i := bytes.IndexByte(b, '\n')
		var raw []byte
		if i < 0 {
			raw, b = b, nil
		} else {
			raw, b = b[:i], b[i+1:]
		}
		if len(bytes.TrimSpace(raw)) == 0 || raw[0] != '{' {
			continue
		}
		var l line
		if json.Unmarshal(raw, &l) != nil {
			continue
		}
		if l.message() {
			if !r.FirstParentSet {
				r.FirstParentSet = true
				if l.Parent != nil {
					r.Parent = *l.Parent
				}
			}
			if r.UUIDs == nil {
				r.UUIDs = map[string]bool{}
			}
			r.UUIDs[l.UUID] = true
		}
		if k := l.said(); k != "" {
			if r.First == "" {
				r.First = l.Timestamp
			}
			kinds[k] = true
		}
	}
	for k := range kinds {
		r.Said = append(r.Said, k)
	}
	sort.Strings(r.Said)
	return r
}
