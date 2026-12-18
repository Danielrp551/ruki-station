package skills

import (
	"errors"
	"regexp"
	"strings"
	"syscall"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/github"
	"github.com/Danielrp551/ruki-station/internal/workspace"
)

// What is said of a skill is read by Claude, and the names in one are its
// author's, or another machine's: a name is said only when it is plainly one,
// with no space to make words with, nor letters of a script that needs none, and
// an error is said by its kind.
var (
	plainName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,63}$`)
	plainPath = regexp.MustCompile(`^[\p{Latin}0-9_./@+-]{1,120}$`)
)

// SaidName is a skill's name when it may be said.
func SaidName(name string) string {
	if plainName.MatchString(name) {
		return name
	}
	return "one whose name is not plain"
}

// SaidPath is the path of a file of a skill when it may be said.
func SaidPath(path string) string {
	if plainPath.MatchString(path) {
		return path
	}
	return "a file whose name is not plain"
}

// inFile is an error of a file of a skill, by its path.
type inFile struct {
	path string
	err  error
}

func (e inFile) Error() string { return "skills: " + e.path + ": " + e.err.Error() }

func (e inFile) Unwrap() error { return e.err }

// ErrReadOnly reports a file that a skill coming or going would replace or
// delete, and that its owner made read-only.
var ErrReadOnly = errors.New("skills: a file of it is read-only here")

// why says an error as a reason to wait: its kind, and the file that it is of.
func why(err error) string {
	if off, ok := errors.AsType[putOffError](err); ok {
		return off.Why
	}
	out := kindOf(err)
	if f, ok := errors.AsType[inFile](err); ok {
		out += ": " + SaidPath(f.path)
	}
	return out
}

func kindOf(err error) string {
	for _, k := range []struct {
		is   error
		said string
	}{
		{ErrEdited, "a file of it was changed here meanwhile"},
		{github.ErrMoved, "its repository moved"},
		{github.ErrGone, "it is not in its repository any more"},
		{github.ErrLimited, "GitHub's requests of this hour are kept for other uses"},
		{github.ErrUnreachable, "GitHub did not answer"},
		{github.ErrAnswer, "GitHub's answer did not read"},
		{ErrChanged, "a file of it changed while it was read"},
		{ErrReadOnly, "a file of it is read-only here"},
		{ErrPack, "its zip does not read as a skill's"},
		{ErrGit, "it is a git clone, and git did not answer"},
		{workspace.ErrBusy, "a file of it is in use"},
		{workspace.ErrRefused, "a file of it cannot be written here"},
	} {
		if errors.Is(err, k.is) {
			return k.said
		}
	}
	if atomicfile.InUse(err) {
		return "a file of it is in use"
	}
	if errno, ok := errors.AsType[syscall.Errno](err); ok {
		return "the system says: " + strings.TrimSuffix(errno.Error(), ".")
	}
	return "it could not be done now"
}

const notRead = "could not be read now"

// problemSaid is the kind of what the scanner says of a path that it cannot
// take: the names, and the system's words, that are in it are not said.
func problemSaid(problem string) string {
	for _, k := range []struct{ has, said string }{
		{"one file to Windows or macOS", "another there has its name but for capital letters or accents"},
		{"is a link or a junction", "is a link, which is not followed"},
		{"neither a file nor a folder", "is neither a file nor a folder"},
		{"changed while", "changed while it was read"},
		{"could not be", notRead},
		{workspace.ErrPath.Error(), "its name is one that some machine cannot hold"},
	} {
		if strings.Contains(problem, k.has) {
			return k.said
		}
	}
	if problem == "" {
		return ""
	}
	return "cannot be taken as it is"
}
