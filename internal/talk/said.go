package talk

import (
	"bytes"
	"encoding/json"
	"regexp"
	"sort"
	"strings"
)

// A line of a conversation, as far as this package reads it. Every other
// field is left alone.
type line struct {
	Type              string          `json:"type"`
	Subtype           string          `json:"subtype"`
	Content           json.RawMessage `json:"content"`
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

// localCommand is how the lines of a command begin: what a person typed after
// a slash, and what Claude Code said of it.
var localCommand = regexp.MustCompile(`^\s*<(command-name|command-message|command-args|local-command-caveat|local-command-stdout|local-command-stderr)[ >]`)

// commandOutput is how a local command's output begins: what Claude Code
// answered by itself.
var commandOutput = regexp.MustCompile(`^\s*<local-command-(stdout|stderr)[ >]`)

// invocation tells a person's own line of a command typed after a slash: a
// user line, not meta, that names the command. A local command's is followed
// by its output, which Claude Code writes itself; a prompt command's (a skill,
// a command of a person's own) is sent to the model with the person's words,
// and is said.
func (l line) invocation() bool {
	if l.Type != "user" || l.IsMeta || l.IsCompactSummary {
		return false
	}
	text, tool := l.text()
	return !tool && localCommand.MatchString(text) && !commandOutput.MatchString(text) && strings.Contains(text, "<command-name>")
}

// output tells a local command's output, a user line's or a system line's, by
// its text.
func (l line) output() bool {
	switch l.Type {
	case "user":
		text, tool := l.text()
		return !tool && commandOutput.MatchString(text)
	case "system":
		var c string
		return json.Unmarshal(l.Content, &c) == nil && commandOutput.MatchString(c)
	}
	return false
}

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
// read is no line of a message: Claude Code lives with such lines too. A
// command's own line is said unless the next message line in b is a local
// command's output: a prompt command's words go to the model (found by the
// second review of 15b2a). One whose next line is not in b is said: what
// cannot be told is never taken for silent.
func Read(b []byte) Reading {
	var r Reading
	kinds := map[string]bool{}
	var ls []line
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
		ls = append(ls, l)
	}
	for i, l := range ls {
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
		k := l.said()
		if k == "" && l.invocation() && !answeredBy(ls[i+1:]) {
			k = "user"
		}
		if k != "" {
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

// answeredBy tells whether a local command's output comes in rest before a
// person's line or an assistant's: past attachments, system lines, and user
// lines of no person (meta, a task's, a peer's), which Claude Code may write
// between a command and its output (found by the third review of 15b2a, in
// real files of 2.1.301 to 2.1.305: /effort, an attachment, then its output).
func answeredBy(rest []line) bool {
	for _, l := range rest {
		switch {
		case !l.message():
		case l.output():
			return true
		case l.ends():
			return false
		}
	}
	return false
}

// ends tells a line that ends the looking for a command's output: a person's
// line, another command's, or an assistant's.
func (l line) ends() bool {
	return l.Type == "assistant" || l.said() != "" || l.invocation()
}
