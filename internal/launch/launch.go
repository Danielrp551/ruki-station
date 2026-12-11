// Package launch reads and checks what a profile's launcher is told to do,
// and builds the environment and command line it starts Claude Code with
// (design 33, step 14d).
//
// A launcher is one small program, copied once per profile as
// <launcher>.exe with a <launcher>.launch beside it. The .launch names the
// real program by absolute path and the profile's config folder, or none
// for the default profile, whose launcher leaves the variable unset.
package launch

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"
)

// The names below are part of a format or a protocol: a .launch file and the
// environment between a launcher and what it starts. They are pinned by
// digest in names_test.go.
const (
	// Ext is the extension of the file beside each launcher.
	Ext = ".launch"
	// ExplainVar, set to 1, makes a launcher say what it would do and exit
	// with ExplainCode, starting nothing.
	ExplainVar = "RUKI_LAUNCH_EXPLAIN"
	// ParentVar carries a launcher's process id to what it starts, so that a
	// launcher started directly by a launcher refuses (design 34, finding 6).
	ParentVar = "RUKI_LAUNCH_PARENT"
	// DepthVar counts the launchers between a terminal and the program, so
	// that launchers starting each other through another program also stop
	// (design 33, the code review of its first commit).
	DepthVar = "RUKI_LAUNCH_DEPTH"
	// sealedField is reserved for step 14h's sealed secrets; a .launch
	// holding it is refused until then, so no secret is half wired.
	sealedField = "env_sealed"
)

// Claude Code's own names.
const (
	// ConfigVar names a profile's config folder; unset means the default.
	ConfigVar = "CLAUDE_CONFIG_DIR"
	// SessionVar is set in every process a Claude Code session starts.
	SessionVar = "CLAUDECODE"
)

// Format is the one .launch format this launcher reads.
const Format = 1

// Exit codes of a launcher that starts nothing.
const (
	// RefusedCode: the .launch, the program or the start was refused.
	RefusedCode = 127
	// ExplainCode: explain mode said what it would do (never 0, so a script
	// cannot take an explanation for a run: design 34, finding 18).
	ExplainCode = 3
)

// MaxDepth is the most launchers one start may pass through: a session
// started by a launcher, an agent in it starting "claude", a subagent doing
// the same, are a few; more is a loop.
const MaxDepth = 8

// MaxCommandLine is the longest command line Windows starts a program with,
// in UTF-16 units, its terminating NUL left out.
const MaxCommandLine = 32766

// File is what a .launch says.
type File struct {
	// Format is Format.
	Format int `json:"format"`
	// Tool is the kind of program started; "claude" today.
	Tool string `json:"tool"`
	// Program is the real program, by absolute path.
	Program string `json:"program"`
	// ConfigDir is the profile's config folder by absolute path, or empty for
	// the default profile: the variable is then removed, never set to the
	// default folder (milestone 4, R12).
	ConfigDir string `json:"config_dir"`
	// Unset names variables removed from the program's environment.
	Unset []string `json:"unset"`
}

// IsDefault says whether f starts the default profile.
func (f File) IsDefault() bool { return f.ConfigDir == "" }

// maxFile bounds a .launch read: a few hundred bytes are expected.
const maxFile = 64 << 10

// Read reads and checks the .launch at path.
func Read(path string) (File, error) {
	fh, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return File{}, fmt.Errorf("there is no launcher's file at %s", path)
	}
	if err != nil {
		var pe *fs.PathError
		if errors.As(err, &pe) {
			err = pe.Err
		}
		return File{}, fmt.Errorf("reading %s: %w", path, err)
	}
	defer func() { _ = fh.Close() }()
	data, err := io.ReadAll(io.LimitReader(fh, maxFile+1))
	if err != nil {
		return File{}, fmt.Errorf("reading %s: %w", path, err)
	}
	if len(data) > maxFile {
		return File{}, fmt.Errorf("%s is larger than a launcher's file can be", path)
	}
	f, err := Parse(data)
	if err != nil {
		return File{}, fmt.Errorf("%s: %w", path, err)
	}
	return f, nil
}

// Parse reads a .launch's bytes: one JSON object of the known fields and no
// other, the format this launcher reads, a tool it knows, a program, and no
// variable to remove that the launcher sets itself. A leading byte order
// mark, as PowerShell 5.1 writes UTF-8, is passed over.
func Parse(data []byte) (File, error) {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return File{}, fmt.Errorf("not a launcher's file: %w", err)
	}
	if _, ok := fields[sealedField]; ok {
		return File{}, errors.New("it names sealed secrets, which this launcher does not set yet")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var f File
	if err := dec.Decode(&f); err != nil {
		return File{}, fmt.Errorf("not a launcher's file: %w", err)
	}
	switch {
	case f.Format != Format:
		return File{}, fmt.Errorf("its format is %d; this launcher reads format %d", f.Format, Format)
	case f.Tool != "claude":
		return File{}, fmt.Errorf("its tool is %q; this launcher starts claude", f.Tool)
	case f.Program == "":
		return File{}, errors.New("it names no program")
	}
	for _, name := range f.Unset {
		if name == "" || strings.ContainsAny(name, "=\x00") {
			return File{}, fmt.Errorf("%q is not a variable's name", name)
		}
		for _, own := range []string{ConfigVar, ParentVar, DepthVar} {
			if strings.EqualFold(name, own) {
				return File{}, fmt.Errorf("it removes %s, which the launcher sets itself", own)
			}
		}
	}
	return f, nil
}

// Encode writes f as a .launch: indented JSON, fields in a fixed order,
// ending with a newline.
func Encode(f File) ([]byte, error) {
	if f.Unset == nil {
		f.Unset = []string{}
	}
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// name is an environment entry's name: what comes before its first '=' that
// is not its first byte (Windows keeps entries such as "=C:=C:\x").
func name(entry string) string {
	if i := strings.IndexByte(entry[min(1, len(entry)):], '='); i >= 0 {
		return entry[:i+min(1, len(entry))]
	}
	return entry
}

// Lookup finds name in environ without regard to case, as Windows does.
func Lookup(environ []string, key string) (string, bool) {
	for _, e := range slices.Backward(environ) {
		if n := name(e); len(n) < len(e) && strings.EqualFold(n, key) {
			return e[len(n)+1:], true
		}
	}
	return "", false
}

// Env is the environment the program starts with: environ without the
// profile variable (any case), the names f unsets and the launcher's own
// markers; then the profile's folder, this launcher's process id as the
// parent marker, and the depth, one more than the launcher was started at.
//
// The default profile's launcher started inside a Claude Code session keeps
// an inherited profile variable as it is (design 33, D14d-6): an agent's
// shell that runs "claude" reaches the real program today with the session's
// own profile, and a launcher first on PATH must not switch it to another.
func Env(environ []string, f File, pid int) []string {
	_, inSession := Lookup(environ, SessionVar)
	keepProfile := f.IsDefault() && inSession
	drop := func(n string) bool {
		if strings.EqualFold(n, ParentVar) || strings.EqualFold(n, DepthVar) {
			return true
		}
		if strings.EqualFold(n, ConfigVar) {
			return !keepProfile
		}
		return slices.ContainsFunc(f.Unset, func(u string) bool { return strings.EqualFold(n, u) })
	}
	out := make([]string, 0, len(environ)+2)
	for _, e := range environ {
		if !drop(name(e)) {
			out = append(out, e)
		}
	}
	if !f.IsDefault() {
		out = append(out, ConfigVar+"="+f.ConfigDir)
	}
	return append(out, ParentVar+"="+strconv.Itoa(pid), DepthVar+"="+strconv.Itoa(Depth(environ)+1))
}

// Depth is how many launchers the process with environ was started
// through; a value that is not a count reads as the most, so it refuses.
func Depth(environ []string) int {
	v, ok := Lookup(environ, DepthVar)
	if !ok {
		return 0
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return MaxDepth
	}
	return n
}

// StartedByLauncher says whether the parent marker in environ names the
// given parent process: this launcher was started directly by a launcher.
func StartedByLauncher(environ []string, parentPID int) bool {
	v, ok := Lookup(environ, ParentVar)
	return ok && v == strconv.Itoa(parentPID)
}

// CommandLine is the command line the program starts with: the program,
// quoted, then the launcher's own command line after its own name, as it
// came (re-quoting parsed arguments can change what a quoted one means:
// design 34, findings 1 and 16).
//
// raw is the launcher's command line as Windows gave it, and self the
// launcher's path. Where its own name ends is read as Go reads os.Args,
// except for a line that begins with self unquoted although self holds a
// blank, as a raw caller may write it: its name is then self whole, not
// self's first word. A line whose own name cannot be told is refused.
func CommandLine(program, raw, self string) (string, error) {
	tail, err := cutProgram(raw, self)
	if err != nil {
		return "", err
	}
	line := `"` + program + `"`
	if tail != "" {
		line += " " + tail
	}
	if n := len(utf16.Encode([]rune(line))); n > MaxCommandLine {
		return "", fmt.Errorf("the command line would be %d characters long; Windows starts a program with at most %d", n, MaxCommandLine)
	}
	return line, nil
}

// cutProgram returns what follows the launcher's own name on a command
// line, its leading blanks left out. Refused, because where the arguments
// begin cannot be told: a line that begins with a blank (it names no
// program), and one whose first word holds a quote once read (cmd accepts
// "<folder>\"name.exe, which programs read in two ways).
func cutProgram(raw, self string) (string, error) {
	if raw == "" {
		return "", nil
	}
	if raw[0] == ' ' || raw[0] == '\t' {
		return "", errors.New("the command line begins with a blank, so it names no program")
	}
	if strings.ContainsAny(self, " \t") && len(raw) >= len(self) && strings.EqualFold(raw[:len(self)], self) &&
		(len(raw) == len(self) || raw[len(self)] == ' ' || raw[len(self)] == '\t') {
		return strings.TrimLeft(raw[len(self):], " \t"), nil
	}
	first, rest := readNextArg(raw)
	if bytes.ContainsRune(first, '"') {
		return "", errors.New("the launcher's own name on the command line holds a quote, so where the arguments begin cannot be told")
	}
	return strings.TrimLeft(rest, " \t"), nil
}

// SplitCommandLine splits a Windows command line into arguments the way Go
// reads its own (os.Args), which follows the C runtime's rules.
func SplitCommandLine(cmd string) []string {
	var args []string
	for len(cmd) > 0 {
		if cmd[0] == ' ' || cmd[0] == '\t' {
			cmd = cmd[1:]
			continue
		}
		var arg []byte
		arg, cmd = readNextArg(cmd)
		args = append(args, string(arg))
	}
	return args
}

// readNextArg splits a command line into its next argument and the rest.
// It is Go's own (os/exec_windows.go, go1.26), kept here so the cut and the
// check read a line exactly as os.Args was read.
func readNextArg(cmd string) (arg []byte, rest string) {
	var b []byte
	var inquote bool
	var nslash int
	for ; len(cmd) > 0; cmd = cmd[1:] {
		c := cmd[0]
		switch c {
		case ' ', '\t':
			if !inquote {
				return appendBackslashes(b, nslash), cmd[1:]
			}
		case '"':
			b = appendBackslashes(b, nslash/2)
			if nslash%2 == 0 {
				// The "prior to 2008" rule for a doubled quote inside quotes.
				if inquote && len(cmd) > 1 && cmd[1] == '"' {
					b = append(b, c)
					cmd = cmd[1:]
				}
				inquote = !inquote
			} else {
				b = append(b, c)
			}
			nslash = 0
			continue
		case '\\':
			nslash++
			continue
		}
		b = appendBackslashes(b, nslash)
		nslash = 0
		b = append(b, c)
	}
	return appendBackslashes(b, nslash), ""
}

func appendBackslashes(b []byte, n int) []byte {
	for ; n > 0; n-- {
		b = append(b, '\\')
	}
	return b
}
