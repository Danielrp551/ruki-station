package main

import (
	"bufio"
	"errors"
	"io"
	"strings"
	"unicode/utf8"
)

// What a hook of Claude Code's is told, read key by key (research 79, S4):
// the prompt is the input's last key (R1) and may be longer than any limit
// one would put on the whole, so every string is read as it goes, and only
// its first bytes are kept: the prompt's first 256, the others' 32 KB. A
// value of another kind is passed over.

// talkInput is what is kept of a hook's input.
type talkInput struct {
	SessionID, TranscriptPath, Event string
	// Source is why a session starts, Reason why one ends, Trigger what
	// asked for a /compact.
	Source, Reason, Trigger string
	// Prompt is the first bytes of what was typed.
	Prompt string
	// Cwd is the folder the session runs in.
	Cwd string
}

const (
	promptKept = 256
	valueKept  = 32 << 10
	// inputMost is the most read of an input: past it, it is not read whole.
	inputMost = 64 << 20
)

var errInput = errors.New("ruki-station: the hook's input does not read")

// readTalkInput reads a hook's input, one JSON object.
func readTalkInput(r io.Reader) (talkInput, error) {
	br := bufio.NewReaderSize(io.LimitReader(r, inputMost), 16<<10)
	var in talkInput
	// A byte order mark, as some writers put before UTF-8, is passed over.
	if b, err := br.Peek(3); err == nil && string(b) == "\xef\xbb\xbf" {
		_, _ = br.Discard(3)
	}
	c, err := nextByte(br)
	if err != nil || c != '{' {
		return in, errInput
	}
	for first := true; ; first = false {
		c, err := nextByte(br)
		if err != nil {
			return in, errInput
		}
		if c == '}' {
			return in, nil
		}
		if !first {
			if c != ',' {
				return in, errInput
			}
			if c, err = nextByte(br); err != nil {
				return in, errInput
			}
		}
		if c != '"' {
			return in, errInput
		}
		key, err := readJSONString(br, 256)
		if err != nil {
			return in, err
		}
		if c, err := nextByte(br); err != nil || c != ':' {
			return in, errInput
		}
		c, err = nextByte(br)
		if err != nil {
			return in, errInput
		}
		if c != '"' {
			if err := br.UnreadByte(); err != nil {
				return in, err
			}
			if err := skipJSONValue(br); err != nil {
				return in, err
			}
			continue
		}
		keep := valueKept
		if key == "prompt" {
			keep = promptKept
		}
		v, err := readJSONString(br, keep)
		if err != nil {
			return in, err
		}
		switch key {
		case "session_id":
			in.SessionID = v
		case "transcript_path":
			in.TranscriptPath = v
		case "hook_event_name":
			in.Event = v
		case "source":
			in.Source = v
		case "reason":
			in.Reason = v
		case "trigger":
			in.Trigger = v
		case "prompt":
			in.Prompt = v
		case "cwd":
			in.Cwd = v
		}
	}
}

// nextByte is the next byte that is not white space.
func nextByte(br *bufio.Reader) (byte, error) {
	for {
		c, err := br.ReadByte()
		if err != nil {
			return 0, err
		}
		switch c {
		case ' ', '\t', '\r', '\n':
			continue
		}
		return c, nil
	}
}

// readJSONString reads a string whose opening quote was read, up to its
// closing one, and keeps at most keep bytes of it, whole characters: from the
// first that does not fit, none.
func readJSONString(br *bufio.Reader, keep int) (string, error) {
	var b strings.Builder
	full := false
	put := func(r rune) {
		if full || b.Len()+utf8.RuneLen(r) > keep {
			full = true
			return
		}
		b.WriteRune(r)
	}
	for {
		c, err := br.ReadByte()
		if err != nil {
			return "", errInput
		}
		switch {
		case c == '"':
			return b.String(), nil
		case c == '\\':
			e, err := br.ReadByte()
			if err != nil {
				return "", errInput
			}
			switch e {
			case '"', '\\', '/':
				put(rune(e))
			case 'b':
				put('\b')
			case 'f':
				put('\f')
			case 'n':
				put('\n')
			case 'r':
				put('\r')
			case 't':
				put('\t')
			case 'u':
				r, err := readHex4(br)
				if err != nil {
					return "", err
				}
				if r >= 0xd800 && r < 0xdc00 {
					// A pair's first half: the second follows as \uXXXX, or it
					// is a half alone, and the escape after it is its own.
					if lo, ok := lowHalf(br); ok {
						_, _ = br.Discard(6)
						r = 0x10000 + (r-0xd800)<<10 + (lo - 0xdc00)
					} else {
						r = utf8.RuneError
					}
				}
				if !utf8.ValidRune(r) {
					r = utf8.RuneError
				}
				put(r)
			default:
				return "", errInput
			}
		case c < 0x20:
			return "", errInput
		case c < utf8.RuneSelf:
			put(rune(c))
		default:
			// A character of more bytes: kept whole, or not at all.
			if err := br.UnreadByte(); err != nil {
				return "", err
			}
			r, _, err := br.ReadRune()
			if err != nil {
				return "", errInput
			}
			put(r)
		}
	}
}

// lowHalf is the second half of a pair, as the next six bytes write it,
// unread; false when they are not one.
func lowHalf(br *bufio.Reader) (rune, bool) {
	a, err := br.Peek(6)
	if err != nil || a[0] != '\\' || a[1] != 'u' {
		return 0, false
	}
	var r rune
	for _, c := range a[2:] {
		switch {
		case c >= '0' && c <= '9':
			r = r<<4 | rune(c-'0')
		case c >= 'a' && c <= 'f':
			r = r<<4 | rune(c-'a'+10)
		case c >= 'A' && c <= 'F':
			r = r<<4 | rune(c-'A'+10)
		default:
			return 0, false
		}
	}
	return r, r >= 0xdc00 && r < 0xe000
}

func readHex4(br *bufio.Reader) (rune, error) {
	var r rune
	for range 4 {
		c, err := br.ReadByte()
		if err != nil {
			return 0, errInput
		}
		switch {
		case c >= '0' && c <= '9':
			r = r<<4 | rune(c-'0')
		case c >= 'a' && c <= 'f':
			r = r<<4 | rune(c-'a'+10)
		case c >= 'A' && c <= 'F':
			r = r<<4 | rune(c-'A'+10)
		default:
			return 0, errInput
		}
	}
	return r, nil
}

// skipJSONValue passes over one value that is no string: an object, a list,
// a number, true, false or null. What follows it is left to be read.
func skipJSONValue(br *bufio.Reader) error {
	c, err := nextByte(br)
	if err != nil {
		return errInput
	}
	if c != '{' && c != '[' {
		// A scalar: its letters and digits.
		for n := 0; ; n++ {
			if !scalarByte(c) {
				if n == 0 {
					return errInput
				}
				return br.UnreadByte()
			}
			if c, err = br.ReadByte(); err != nil {
				return errInput
			}
		}
	}
	for depth := 1; depth > 0; {
		if c, err = br.ReadByte(); err != nil {
			return errInput
		}
		switch c {
		case '"':
			if _, err := readJSONString(br, 0); err != nil {
				return err
			}
		case '{', '[':
			depth++
		case '}', ']':
			depth--
		}
	}
	return nil
}

// scalarByte tells a byte of a number, true, false or null.
func scalarByte(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '-' || c == '+' || c == '.'
}
