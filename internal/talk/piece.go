// Package talk keeps Claude Code's conversations alike on every machine
// (design 67, milestone 5). What a conversation adds is cut into pieces that
// never change once made; the conversations group carries them as files of
// its root; each machine puts them back together.
//
// A piece is one file of the root: a header that says where it goes, and the
// bytes it adds, compressed. A file of a conversation is a chain of pieces,
// each naming by its digest the content it follows, so that two machines that
// have the same pieces have the same bytes, and two that went on apart have
// two chains from one point.
package talk

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/klauspost/compress/zstd"
)

// Magic begins every piece file: a reader that does not find it takes the
// file for none of its own.
const Magic = "ruki piece 1\n"

// MaxPiece is the most bytes of a conversation one piece holds, so that a
// first sending that is cut goes on where it was (design 67, "Pieces").
const MaxPiece = 16 << 20

// maxHeader is the most bytes a header may take.
const maxHeader = 64 << 10

// Extension ends the name of every piece file.
const Extension = ".piece"

// The kinds of file.
const (
	// Grow is a file that only grows at its end: a conversation, a
	// subagent's. Its pieces add to what was there.
	Grow = "grow"
	// Whole is any other file of a conversation's folder: written whole,
	// each time made again from its first byte.
	Whole = "whole"
)

// Header says what a piece is.
type Header struct {
	// File is the path of the file below the projects folder, with slashes:
	// <project>/<session>.jsonl, or a file of <project>/<session>/.
	File string `json:"file"`
	// Kind is Grow or Whole.
	Kind string `json:"kind"`
	// After is the digest of the content this piece follows, in hex; empty
	// for the first piece of a chain.
	After string `json:"after,omitempty"`
	// Offset is where the piece begins in the file, its content's size.
	Offset int64 `json:"offset"`
	// Size is how many bytes the piece adds.
	Size int64 `json:"size"`
	// Own is the digest of the bytes of this piece alone, in hex.
	Own string `json:"own"`
	// Sum is the digest of the file's content up to the piece's end, in hex.
	Sum string `json:"sum"`
	// Anew tells a first piece cut because the file was written anew: it had
	// other bytes before its end, or another identity, or was shorter.
	Anew bool `json:"anew,omitempty"`
	// Mtime is a whole file's time, in nanoseconds since 1970: of two
	// chains of one whole file, the one of the later time is the file.
	Mtime int64 `json:"mtime,omitempty"`
	// Machine is the machine that cut it.
	Machine string `json:"machine"`
	// Time is when it was cut, in seconds since 1970.
	Time int64 `json:"time"`
	// Said are the kinds of line that were said in it, by Said; none if
	// nothing was.
	Said []string `json:"said,omitempty"`
	// First is the time written on its first line that was said.
	First string `json:"first,omitempty"`
}

// hexSum is the form of a digest in hex.
var hexSum = regexp.MustCompile(`^[0-9a-f]{64}$`)

// machineID is the form of a machine id.
var machineID = regexp.MustCompile(`^[0-9a-f]{32}$`)

// check tells whether h can be a header: a piece of another's making is read
// as data, and a path in it must never lead out of where it is put.
func (h Header) check() error {
	if err := CheckFile(h.File); err != nil {
		return err
	}
	switch {
	case h.Kind != Grow && h.Kind != Whole:
		return fmt.Errorf("talk: a piece of an unknown kind %q", h.Kind)
	case h.After != "" && !hexSum.MatchString(h.After):
		return errors.New("talk: a piece follows no digest")
	case !hexSum.MatchString(h.Own) || !hexSum.MatchString(h.Sum):
		return errors.New("talk: a piece with no digest")
	case h.Offset < 0 || h.Size <= 0 || h.Size > MaxPiece || h.Offset > 1<<50:
		return fmt.Errorf("talk: a piece of %d bytes at %d", h.Size, h.Offset)
	case (h.After == "") != (h.Offset == 0):
		return errors.New("talk: a piece whose place and what it follows disagree")
	case h.Kind == Whole && h.Mtime == 0:
		return errors.New("talk: a piece of a whole file with no time")
	case !machineID.MatchString(h.Machine):
		return errors.New("talk: a piece of no machine")
	}
	return nil
}

// CheckFile tells whether file can be the path of a file of a conversation
// below the projects folder: relative, with slashes, no part empty, dotted,
// or with a character that a Windows name may not have.
func CheckFile(file string) error {
	if file == "" || len(file) > 400 || strings.ContainsAny(file, "\\:*?\"<>|\x00") || path.IsAbs(file) || path.Clean(file) != file {
		return fmt.Errorf("talk: %q is no path of a conversation", file)
	}
	parts := strings.Split(file, "/")
	if len(parts) < 2 {
		return fmt.Errorf("talk: %q is in no project", file)
	}
	for _, p := range parts {
		if p == "" || p == "." || p == ".." || strings.HasSuffix(p, ".") || strings.HasSuffix(p, " ") || reserved.MatchString(p) {
			return fmt.Errorf("talk: %q is no path of a conversation", file)
		}
	}
	return nil
}

// reserved are the names Windows keeps for devices, with any extension.
var reserved = regexp.MustCompile(`(?i)^(con|prn|aux|nul|com[0-9\x{b9}\x{b2}\x{b3}]|lpt[0-9\x{b9}\x{b2}\x{b3}])(\..*)?$`)

// Name is where a piece is kept below the group's root: in a folder of its
// file, named by its digest, by what it follows (or, for a whole file, its
// time) and by its machine, so that two pieces never make one file with two
// contents: two machines that cut the same bytes, one that cut the same
// content twice from other points, a whole file that came back to what it
// was.
func (h Header) Name() string {
	link := "00000000"
	switch {
	case h.Kind == Whole:
		link = fmt.Sprintf("t%x", h.Mtime)
	case h.After != "":
		link = h.After[:8]
	}
	return h.File + "/" + h.Sum[:32] + "-" + link + "-" + h.Machine[:8] + Extension
}

// Encode returns the piece file of h over content: Magic, the header as one
// line of JSON, and the content compressed.
func Encode(h Header, content []byte) ([]byte, error) {
	if int64(len(content)) != h.Size {
		return nil, fmt.Errorf("talk: a piece of %d bytes says %d", len(content), h.Size)
	}
	if own := sha256.Sum256(content); hex.EncodeToString(own[:]) != h.Own {
		return nil, errors.New("talk: a piece whose bytes are not its own")
	}
	if err := h.check(); err != nil {
		return nil, err
	}
	head, err := json.Marshal(h)
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	b.WriteString(Magic)
	b.Write(head)
	b.WriteByte('\n')
	w, err := zstd.NewWriter(&b, zstd.WithEncoderConcurrency(1), zstd.WithWindowSize(1<<23))
	if err != nil {
		return nil, err
	}
	if _, err := w.Write(content); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// ReadHeader reads the header of the piece file r begins.
func ReadHeader(r io.Reader) (Header, error) {
	br := bufio.NewReaderSize(r, 4096)
	return readHeader(br)
}

func readHeader(br *bufio.Reader) (Header, error) {
	magic := make([]byte, len(Magic))
	if _, err := io.ReadFull(br, magic); err != nil || string(magic) != Magic {
		return Header{}, errors.New("talk: no piece")
	}
	var line []byte
	for {
		part, more, err := br.ReadLine()
		if err != nil {
			return Header{}, fmt.Errorf("talk: a piece with no header: %w", err)
		}
		line = append(line, part...)
		if len(line) > maxHeader {
			return Header{}, errors.New("talk: a piece's header is too long")
		}
		if !more {
			break
		}
	}
	var h Header
	d := json.NewDecoder(bytes.NewReader(line))
	d.DisallowUnknownFields()
	if err := d.Decode(&h); err != nil {
		return Header{}, fmt.Errorf("talk: a piece's header does not read: %w", err)
	}
	return h, h.check()
}

// Decode reads a whole piece file: its header, and its content, checked
// against the header's size and digest.
func Decode(r io.Reader) (Header, []byte, error) {
	br := bufio.NewReaderSize(r, 64<<10)
	h, err := readHeader(br)
	if err != nil {
		return Header{}, nil, err
	}
	z, err := zstd.NewReader(br, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxWindow(1<<23), zstd.WithDecoderMaxMemory(MaxPiece+1))
	if err != nil {
		return Header{}, nil, err
	}
	defer z.Close()
	content, err := io.ReadAll(io.LimitReader(z, h.Size+1))
	if err != nil {
		return Header{}, nil, fmt.Errorf("talk: a piece's bytes do not read: %w", err)
	}
	if int64(len(content)) != h.Size {
		return Header{}, nil, fmt.Errorf("talk: a piece of %d bytes holds %d", h.Size, len(content))
	}
	if own := sha256.Sum256(content); hex.EncodeToString(own[:]) != h.Own {
		return Header{}, nil, errors.New("talk: a piece's bytes are not what it says")
	}
	return h, content, nil
}

// Sendable tells whether the file at path below root is a piece whole and where
// its header says it is, its bytes what they say: only such a file is a
// piece to send, and a piece damaged in the root is never sent as an edit.
func Sendable(root, path string) bool {
	if !strings.HasSuffix(path, Extension) {
		return false
	}
	f, err := os.Open(filepath.Join(root, filepath.FromSlash(path)))
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	h, _, err := Decode(f)
	return err == nil && h.Name() == path
}
