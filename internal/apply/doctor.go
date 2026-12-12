package apply

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/decl"
	"github.com/Danielrp551/ruki-station/internal/render"
)

// Claude is Doctor by this machine's Claude Code: `claude doctor` over a
// config folder made for it, which holds nothing but the file asked about
// (design 35, "Writing"). It reads no profile, and is run from an empty
// folder, so no project's settings are read either.
type Claude struct {
	// Exe is the program, by its absolute path, Version what it says its
	// version is, and Dir the folder where the scratch folders are made and
	// what was learnt of each build is kept.
	Exe, Version, Dir string
	// Timeout bounds one run of it; Env is what it runs with beside the
	// folder's name, for tests.
	Timeout time.Duration
	Env     []string
	// linger is how long what it started may go on once it ended.
	linger time.Duration
}

// ErrNoDoctor reports a Claude Code whose check of a settings file cannot be
// run, or believed: nothing is written that it has not seen.
var ErrNoDoctor = errors.New("apply: Claude Code's check of a settings file cannot be used here")

// learnt is what the canaries said of one build.
type learnt struct {
	// Build is the program's path, size, time and version, and At when it was
	// asked.
	Build string    `json:"build"`
	At    time.Time `json:"at"`
	// Usable is that it reports a bad file and takes a good one; Runs, that
	// it ran or reached what the file names: such settings are taken out of
	// every copy it is shown.
	Usable bool   `json:"usable"`
	Why    string `json:"why,omitempty"`
	Runs   bool   `json:"runs,omitempty"`
}

// again is how long a build that could not be used is not asked again: what
// made it fail may have been the moment's.
const again = time.Hour

// Native tells whether the program is one the system runs itself: a script
// stays as it is while the Claude Code behind it changes, and Build would not
// say so.
func (c Claude) Native() error {
	f, err := os.Open(c.Exe)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrNoDoctor, err)
	}
	defer func() { _ = f.Close() }()
	head := make([]byte, 4)
	if _, err := io.ReadFull(f, head); err != nil {
		return fmt.Errorf("%w: %s is no program", ErrNoDoctor, c.Exe)
	}
	for _, magic := range []string{"MZ", "\x7fELF", "\xcf\xfa\xed\xfe", "\xca\xfe\xba\xbe"} {
		if strings.HasPrefix(string(head), magic) {
			return nil
		}
	}
	return fmt.Errorf("%w: %s is a script: name the program it starts", ErrNoDoctor, c.Exe)
}

// trimMark is a file's text without its byte order mark.
func trimMark(data []byte) []byte { return bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")) }

// Build names the program: its path, size and time, and the version it says,
// as what is started may be a script that stays while the program behind it
// changes.
func (c Claude) Build() string {
	info, err := os.Stat(c.Exe)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%s %d %d %s", c.Exe, info.Size(), info.ModTime().UnixNano(), c.Version)
}

// Hidden are the settings this build is not shown.
func (c Claude) Hidden() []string {
	if l, ok := c.learnt(c.Build()); ok && l.Runs {
		return running
	}
	return nil
}

// Useless tells whether this build, when it was last asked what its check is
// worth, was worth nothing: no settings file is written until that changes.
func (c Claude) Useless() bool {
	l, ok := c.recorded(c.Build())
	return ok && !l.Usable
}

// learnt is what is known of build, if it was asked; what was not usable some
// time ago is to be asked again.
func (c Claude) learnt(build string) (learnt, bool) {
	l, ok := c.recorded(build)
	return l, ok && (l.Usable || time.Since(l.At).Abs() <= again)
}

// recorded is what was last learnt of build, whenever it was.
func (c Claude) recorded(build string) (learnt, bool) {
	data, err := atomicfile.ReadFileLimit(filepath.Join(c.Dir, "doctor.json"), 1<<16)
	if err != nil {
		return learnt{}, false
	}
	var l learnt
	if json.Unmarshal(data, &l) != nil || l.Build != build {
		return learnt{}, false
	}
	return l, true
}

// running are the settings that name something to run or reach, which a
// build that does so while it checks is not shown (S11).
var running = []string{"apiKeyHelper", "otelHeadersHelper", "statusLine", "fileSuggestion", "awsAuthRefresh", "awsCredentialExport",
	"gcpAuthRefresh", "customHeadersHelper", "proxyAuthHelper", "processWrapper", "hooks", "env"}

// Check asks Claude Code about settings.
func (c Claude) Check(ctx context.Context, settings []byte) ([]string, error) {
	l, err := c.learn(ctx)
	if err != nil {
		return nil, err
	}
	if !l.Usable {
		return nil, fmt.Errorf("%w: %s", ErrNoDoctor, l.Why)
	}
	if l.Runs {
		if settings, err = without(settings, running); err != nil {
			return nil, err
		}
	}
	return c.run(ctx, settings)
}

// without returns settings with no member of names.
func without(settings []byte, names []string) ([]byte, error) {
	e := render.Edit{Units: map[string]string{}}
	var members map[string]json.RawMessage
	if err := json.Unmarshal(bytes.TrimPrefix(settings, []byte("\xef\xbb\xbf")), &members); err != nil {
		return nil, fmt.Errorf("apply: %w", err)
	}
	for _, name := range names {
		if _, ok := members[name]; ok {
			e.Units[decl.Pointer(name)] = ""
		}
	}
	return render.Patch(settings, e, plain{})
}

// plain is a home nothing is written by.
type plain struct{}

func (plain) Tokenize(text string) string { return text }
func (plain) Render(text string) string   { return text }

// learn returns what is known of the build there is now, asking it once.
func (c Claude) learn(ctx context.Context) (learnt, error) {
	build := c.Build()
	if build == "" {
		return learnt{}, fmt.Errorf("%w: %s is not there", ErrNoDoctor, c.Exe)
	}
	if err := os.MkdirAll(c.Dir, 0o700); err != nil {
		return learnt{}, fmt.Errorf("apply: %w", err)
	}
	if l, ok := c.learnt(build); ok {
		return l, nil
	}
	l, err := c.canaries(ctx)
	if err != nil {
		return learnt{}, err // not asked: asked again the next time
	}
	l.Build, l.At = build, time.Now().UTC()
	data, err := json.Marshal(l)
	if err != nil {
		return learnt{}, fmt.Errorf("apply: %w", err)
	}
	if err := atomicfile.Replace(filepath.Join(c.Dir, "doctor.json"), append(data, '\n')); err != nil {
		return learnt{}, fmt.Errorf("apply: %w", err)
	}
	return l, nil
}

const good = `{"cleanupPeriodDays":30,"permissions":{"allow":["Bash(ls:*)"]}}`

// bad are files a check worth its name reports: a setting of another type,
// and a list that is none.
var bad = []string{`{"cleanupPeriodDays":"often","permissions":{"allow":["Bash(ls:*)"]}}`, `{"cleanupPeriodDays":30,"permissions":{"allow":"Bash(ls:*)"}}`}

// canaries ask a build what its answers are worth.
func (c Claude) canaries(ctx context.Context) (learnt, error) {
	said, err := c.run(ctx, []byte(good))
	if err != nil {
		return learnt{}, err
	}
	if len(said) > 0 {
		return learnt{Why: "it reports a good settings file"}, nil
	}
	for _, text := range bad {
		if said, err = c.run(ctx, []byte(text)); err != nil {
			return learnt{}, err
		}
		if len(said) == 0 {
			return learnt{Why: "it reports nothing wrong with a bad settings file"}, nil
		}
	}
	runs, err := c.runsWhatItReads(ctx)
	return learnt{Usable: true, Runs: runs}, err
}

// runsWhatItReads tells whether the check runs a command the file names, or
// reaches the address it gives.
func (c Claude) runsWhatItReads(ctx context.Context) (bool, error) {
	dir, err := os.MkdirTemp(c.Dir, "marks-*")
	if err != nil {
		return false, fmt.Errorf("apply: %w", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	var reached atomic.Bool
	listen, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return false, fmt.Errorf("apply: %w", err)
	}
	defer func() { _ = listen.Close() }()
	go func() {
		for {
			conn, err := listen.Accept()
			if err != nil {
				return
			}
			reached.Store(true)
			_ = conn.Close()
		}
	}()
	// The same line for cmd and for a POSIX shell: which one it would be
	// given to is Claude Code's to choose.
	mark := func(name string) string { return `echo x> "` + filepath.ToSlash(filepath.Join(dir, name)) + `"` }
	settings := map[string]any{
		"apiKeyHelper": mark("key"), "otelHeadersHelper": mark("otel"), "awsAuthRefresh": mark("aws"), "awsCredentialExport": mark("export"),
		"gcpAuthRefresh": mark("gcp"), "proxyAuthHelper": mark("proxy"),
		"customHeadersHelper": mark("headers"),
		"statusLine":          map[string]string{"type": "command", "command": mark("line")},
		"fileSuggestion":      map[string]string{"type": "command", "command": mark("files")},
		"hooks":               map[string]any{"SessionStart": []any{map[string]any{"hooks": []any{map[string]string{"type": "command", "command": mark("hook")}}}}},
		"env":                 map[string]string{"ANTHROPIC_BASE_URL": "http://" + listen.Addr().String()},
	}
	data, err := json.Marshal(settings)
	if err != nil {
		return false, fmt.Errorf("apply: %w", err)
	}
	c.linger = time.Second // what it started and did not wait for has time to
	if _, err := c.run(ctx, data); err != nil {
		return false, err
	}
	marks, err := os.ReadDir(dir)
	if err != nil {
		return false, fmt.Errorf("apply: %w", err)
	}
	return reached.Load() || len(marks) > 0, nil
}

// Sweep takes away the scratch folders a run that was stopped left: they hold
// what the file held.
func (c Claude) Sweep() {
	for _, kind := range []string{"check-*", "marks-*"} {
		left, _ := filepath.Glob(filepath.Join(c.Dir, kind))
		for _, dir := range left {
			if info, err := os.Lstat(dir); err == nil && info.IsDir() && time.Since(info.ModTime()) > c.Timeout+time.Minute {
				_ = os.RemoveAll(dir)
			}
		}
	}
}

// places are where in a list a line says something is, as a rule taken out
// before it moves it; and the name of the folder it was asked in, which is
// another each time.
var places = regexp.MustCompile(`\.\d+|\[\d+\]|\bcheck-\d+`)

func placeless(line string) string { return places.ReplaceAllString(line, ".n") }

// itsName is the file by its own name, and not managed-settings.json.
var itsName = regexp.MustCompile(`(?:^|[^\w.-])settings\.json`)

// escapes are a terminal's colors and cursor moves.
var escapes = regexp.MustCompile("\x1b\\[[0-9;?]*[A-Za-z]")

// run runs the check over settings, and returns the lines that name the
// file. Its exit says nothing: it fails for what is no fault of the file's.
func (c Claude) run(ctx context.Context, settings []byte) ([]string, error) {
	dir, err := os.MkdirTemp(c.Dir, "check-*")
	if err != nil {
		return nil, fmt.Errorf("apply: %w", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	config, work := filepath.Join(dir, "config"), filepath.Join(dir, "work")
	for _, d := range []string{config, work} {
		if err := os.Mkdir(d, 0o700); err != nil {
			return nil, fmt.Errorf("apply: %w", err)
		}
	}
	file := filepath.Join(config, "settings.json")
	if err := os.WriteFile(file, settings, 0o600); err != nil {
		return nil, fmt.Errorf("apply: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, c.Timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, c.Exe, "doctor") //nolint:gosec // G204: Claude Code's own program, by its absolute path
	cmd.Dir = work
	cmd.Env = append(cleared(os.Environ()), append([]string{"CLAUDE_CONFIG_DIR=" + config}, c.Env...)...)
	cmd.WaitDelay = 2 * time.Second
	var said bytes.Buffer
	cmd.Stdout, cmd.Stderr = &said, &said
	err = runWhole(cmd, c.linger)
	out := said.Bytes()
	var exit *exec.ExitError
	switch {
	case ctx.Err() != nil:
		return nil, fmt.Errorf("%w: it did not answer in %s", ErrNoDoctor, c.Timeout)
	case err != nil && !errors.As(err, &exit):
		return nil, fmt.Errorf("%w: %w", ErrNoDoctor, err)
	case len(bytes.TrimSpace(out)) == 0:
		return nil, fmt.Errorf("%w: it said nothing", ErrNoDoctor)
	}
	var lines []string
	for line := range strings.Lines(escapes.ReplaceAllString(string(out), "")) {
		for _, name := range []string{file, filepath.ToSlash(file), config, filepath.ToSlash(config)} {
			line = strings.ReplaceAll(line, name, "<file>")
		}
		line = strings.TrimSpace(line)
		if strings.Contains(line, "<file>") || itsName.MatchString(line) {
			lines = append(lines, line)
		}
	}
	return lines, nil
}

// cleared is the environment without what would point Claude Code at a
// profile, or at a session it would take itself to run in.
func cleared(env []string) []string {
	return slices.DeleteFunc(slices.Clone(env), func(v string) bool {
		name, _, _ := strings.Cut(strings.ToUpper(v), "=")
		return strings.HasPrefix(name, "CLAUDE") || strings.HasPrefix(name, "ANTHROPIC")
	})
}

// blamed are those of wrote that problems are about, by the dotted name a
// line gives (permissions.allow, env.EDITOR), and of a list the rule it says,
// when it does. unsure are those one of which, at least, some line is about,
// as it fits several, or none.
func blamed(problems, wrote []string) (bad, unsure []string) {
	found, perhaps := map[string]bool{}, map[string]bool{}
	for _, line := range problems {
		var named, said []string
		for _, ptr := range wrote {
			parts, err := decl.Tokens(ptr)
			if err != nil {
				continue
			}
			switch {
			case mentions(line, strings.Join(parts[:min(len(parts), 2)], ".")),
				len(parts) > 1 && mentions(line, parts[0]) && !strings.Contains(line, parts[0]+"."):
				named = append(named, ptr)
				if len(parts) == 3 && mentions(line, parts[2]) {
					said = append(said, ptr)
				}
			}
		}
		into := found
		switch {
		case len(said) > 0:
			named = said
		case len(named) == 0:
			into, named = perhaps, wrote
		case len(named) > 1:
			into = perhaps
		}
		for _, ptr := range named {
			into[ptr] = true
		}
	}
	for _, ptr := range wrote {
		switch {
		case found[ptr]:
			bad = append(bad, ptr)
		case perhaps[ptr]:
			unsure = append(unsure, ptr)
		}
	}
	return bad, unsure
}

// mentions tells whether line has name as a name of its own, and not as a
// part of another.
func mentions(line, name string) bool {
	part := func(c byte) bool {
		return c == '_' || c == '-' || c >= '0' && c <= '9' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z'
	}
	for at := 0; ; {
		i := strings.Index(line[at:], name)
		if i < 0 {
			return false
		}
		from, to := at+i, at+i+len(name)
		if (from == 0 || !part(line[from-1])) && (to == len(line) || !part(line[to])) {
			return true
		}
		at = from + 1
	}
}
