package launch

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/link"
)

func TestParseReadsAWellFormedFile(t *testing.T) {
	t.Parallel()
	f, err := Parse([]byte(`{"format": 1, "tool": "claude", "program": "C:\\p\\claude.exe",
		"config_dir": "C:\\Users\\u\\.claude-work", "unset": ["CLAUDE_CODE_PLUGIN_CACHE_DIR"]}`))
	if err != nil {
		t.Fatal(err)
	}
	want := File{Format: 1, Tool: "claude", Program: `C:\p\claude.exe`, ConfigDir: `C:\Users\u\.claude-work`,
		Unset: []string{"CLAUDE_CODE_PLUGIN_CACHE_DIR"}}
	if f.Program != want.Program || f.ConfigDir != want.ConfigDir || !slices.Equal(f.Unset, want.Unset) || f.IsDefault() {
		t.Errorf("got %+v, want %+v", f, want)
	}
}

func TestParseRefusesWhatItDoesNotKnow(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ data, says string }{
		"not json":        {`format=1`, "not a launcher's file"},
		"an array":        {`[1]`, "not a launcher's file"},
		"unknown field":   {`{"format":1,"tool":"claude","program":"p","shell":"cmd"}`, "unknown field"},
		"sealed secrets":  {`{"format":1,"tool":"claude","program":"p","env_sealed":{}}`, "sealed secrets"},
		"two values":      {`{"format":1,"tool":"claude","program":"p"} {}`, "not a launcher's file"},
		"another format":  {`{"format":2,"tool":"claude","program":"p"}`, "format is 2"},
		"no format":       {`{"tool":"claude","program":"p"}`, "format is 0"},
		"another tool":    {`{"format":1,"tool":"codex","program":"p"}`, `tool is "codex"`},
		"no program":      {`{"format":1,"tool":"claude"}`, "no program"},
		"an empty unset":  {`{"format":1,"tool":"claude","program":"p","unset":[""]}`, "not a variable"},
		"an unset with =": {`{"format":1,"tool":"claude","program":"p","unset":["A=B"]}`, "not a variable"},
		"unsetting the profile": {`{"format":1,"tool":"claude","program":"p","unset":["claude_config_dir"]}`,
			"sets itself"},
		"unsetting the parent": {`{"format":1,"tool":"claude","program":"p","unset":["Ruki_Launch_Parent"]}`, "sets itself"},
		"unsetting the depth":  {`{"format":1,"tool":"claude","program":"p","unset":["RUKI_LAUNCH_DEPTH"]}`, "sets itself"},
	} {
		if _, err := Parse([]byte(tc.data)); err == nil || !strings.Contains(err.Error(), tc.says) {
			t.Errorf("%s: got %v, want an error saying %q", name, err, tc.says)
		}
	}
}

func TestEncodeReadsBack(t *testing.T) {
	t.Parallel()
	for _, f := range []File{
		{Format: Format, Tool: "claude", Program: `C:\p\claude.exe`},
		{Format: Format, Tool: "claude", Program: `C:\p\claude.exe`, ConfigDir: `C:\u\.claude-w`, Unset: []string{"A", "B"}},
	} {
		data, err := Encode(f)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasSuffix(string(data), "}\n") || !strings.Contains(string(data), `"unset": [`) {
			t.Errorf("encoded as %q", data)
		}
		g, err := Parse(data)
		if err != nil {
			t.Fatalf("%q: %v", data, err)
		}
		if g.Program != f.Program || g.ConfigDir != f.ConfigDir || len(g.Unset) != len(f.Unset) {
			t.Errorf("%+v read back as %+v", f, g)
		}
	}
}

func TestLookupIgnoresCaseAndOddEntries(t *testing.T) {
	t.Parallel()
	env := []string{"=C:=C:\\x", "NOEQUALS", "Path=a", "claude_config_dir=C:\\c"}
	if v, ok := Lookup(env, "CLAUDE_CONFIG_DIR"); !ok || v != `C:\c` {
		t.Errorf("got %q %v", v, ok)
	}
	if v, ok := Lookup(env, "=c:"); !ok || v != `C:\x` {
		t.Errorf("a hidden drive entry: got %q %v", v, ok)
	}
	if _, ok := Lookup(env, "NOEQUALS"); ok {
		t.Error("an entry with no '=' was read as a variable")
	}
}

func TestEnvSetsOrRemovesTheProfile(t *testing.T) {
	t.Parallel()
	named := File{Format: 1, Tool: "claude", Program: "p", ConfigDir: `C:\u\.claude-w`, Unset: []string{"CLAUDE_CODE_PLUGIN_CACHE_DIR"}}
	def := File{Format: 1, Tool: "claude", Program: "p", Unset: []string{"CLAUDE_CODE_PLUGIN_CACHE_DIR"}}
	parent := []string{"Path=x", "claude_config_dir=C:\\elsewhere", "claude_code_plugin_cache_dir=C:\\cache",
		"ruki_launch_parent=1", "KEEP=1"}
	for label, tc := range map[string]struct {
		f       File
		environ []string
		profile string // "" means none
	}{
		"named":                           {named, parent, `C:\u\.claude-w`},
		"default":                         {def, parent, ""},
		"default inside a session":        {def, append(slices.Clone(parent), "CLAUDECODE=1"), `C:\elsewhere`},
		"default inside a session, unset": {def, []string{"CLAUDECODE=1"}, ""},
		"named inside a session":          {named, append(slices.Clone(parent), "CLAUDECODE=1"), `C:\u\.claude-w`},
	} {
		got := Env(tc.environ, tc.f, 42)
		var profiles []string
		for _, e := range got {
			if strings.EqualFold(name(e), ConfigVar) {
				profiles = append(profiles, e[len(ConfigVar)+1:])
			}
		}
		switch {
		case tc.profile == "" && len(profiles) != 0:
			t.Errorf("%s: the profile variable is there: %q", label, profiles)
		case tc.profile != "" && !slices.Equal(profiles, []string{tc.profile}):
			t.Errorf("%s: the profile variable is %q, want exactly %q", label, profiles, tc.profile)
		}
		if _, ok := Lookup(got, "CLAUDE_CODE_PLUGIN_CACHE_DIR"); ok {
			t.Errorf("%s: an unset name, in another case, is still there", label)
		}
		if v, _ := Lookup(got, ParentVar); v != "42" || slices.Contains(got, "ruki_launch_parent=1") {
			t.Errorf("%s: the parent marker is %q (%q)", label, v, got)
		}
		if slices.Contains(tc.environ, "KEEP=1") && (!slices.Contains(got, "Path=x") || !slices.Contains(got, "KEEP=1")) {
			t.Errorf("%s: the rest of the environment was not kept: %q", label, got)
		}
	}
}

func TestParsePassesOverAByteOrderMark(t *testing.T) {
	t.Parallel()
	f, err := Parse([]byte("\xef\xbb\xbf" + `{"format":1,"tool":"claude","program":"p"}`))
	if err != nil || f.Program != "p" {
		t.Errorf("a file PowerShell 5.1 wrote as UTF-8 was refused: %v", err)
	}
}

func TestDepthCountsTheLaunchersPassed(t *testing.T) {
	t.Parallel()
	for env, want := range map[string]int{"": 0, "RUKI_LAUNCH_DEPTH=3": 3, "ruki_launch_depth=5": 5,
		"RUKI_LAUNCH_DEPTH=x": MaxDepth, "RUKI_LAUNCH_DEPTH=-1": MaxDepth} {
		if got := Depth([]string{env}); got != want {
			t.Errorf("%q: depth %d, want %d", env, got, want)
		}
	}
	got := Env([]string{"ruki_launch_depth=2"}, File{Program: "p"}, 7)
	if v, _ := Lookup(got, DepthVar); v != "3" || slices.Contains(got, "ruki_launch_depth=2") {
		t.Errorf("the depth passed on is %q in %q, want 3 alone", v, got)
	}
	if v, _ := Lookup(Env(nil, File{Program: "p"}, 7), DepthVar); v != "1" {
		t.Errorf("a first launcher passes on depth %q, want 1", v)
	}
}

func TestStartedByLauncher(t *testing.T) {
	t.Parallel()
	if !StartedByLauncher([]string{"RUKI_LAUNCH_PARENT=10"}, 10) {
		t.Error("a launcher started by the launcher of pid 10 was not told")
	}
	if StartedByLauncher([]string{"RUKI_LAUNCH_PARENT=10"}, 11) || StartedByLauncher(nil, 10) {
		t.Error("a launcher started by something else, here a session the launcher started, was refused")
	}
}

func TestCommandLinePutsTheProgramFirstAndTheArgumentsAsTheyCame(t *testing.T) {
	t.Parallel()
	prog := `C:\Users\u\.local\bin\claude.exe`
	for _, tc := range []struct{ raw, want string }{
		{`claude`, `"` + prog + `"`},
		{`claude --resume abc`, `"` + prog + `" --resume abc`},
		{`"C:\Program Files\L\claude.exe" -p "hello world"`, `"` + prog + `" -p "hello world"`},
		{`"C:\L"\claude-w.exe   "say \"hi\""	x`, `"` + prog + `" "say \"hi\""	x`},
		{`claude a&echo ^ %USERNAME% ""`, `"` + prog + `" a&echo ^ %USERNAME% ""`},
		{`claude "trail\\"`, `"` + prog + `" "trail\\"`},
		{`claude ñandú 日本`, `"` + prog + `" ñandú 日本`},
	} {
		args := SplitCommandLine(tc.raw)
		got, err := CommandLine(prog, tc.raw, `C:\L\claude-w.exe`)
		if err != nil {
			t.Errorf("%q: %v", tc.raw, err)
			continue
		}
		if got != tc.want {
			t.Errorf("%q gave\n %q, want\n %q", tc.raw, got, tc.want)
		}
		if back := SplitCommandLine(got); back[0] != prog || !slices.Equal(back[1:], args[1:]) {
			t.Errorf("%q: the child would read %q, not the program and %q", tc.raw, back, args[1:])
		}
	}
}

func TestCommandLineRefusesWhatItCannotPassOnUnchanged(t *testing.T) {
	t.Parallel()
	prog := `C:\p\claude.exe`
	self := `C:\L\claude-w.exe`
	if _, err := CommandLine(prog, " --resume abc", self); err == nil {
		t.Error("a command line beginning with a blank was passed on")
	}
	if _, err := CommandLine(prog, `"C:\L\"claude-w.exe --resume abc`, self); err == nil || !strings.Contains(err.Error(), "quote") {
		t.Errorf("a line whose own name holds a quote once read: %v", err)
	}
	long := "claude " + strings.Repeat("x", MaxCommandLine)
	if _, err := CommandLine(prog, long, self); err == nil || !strings.Contains(err.Error(), "at most") {
		t.Errorf("a command line too long for Windows: %v", err)
	}
	fits := "claude " + strings.Repeat("x", MaxCommandLine-len(prog)-3)
	if _, err := CommandLine(prog, fits, self); err != nil {
		t.Errorf("the longest command line Windows takes was refused: %v", err)
	}
}

// A raw caller may write the launcher's path unquoted although it holds a
// blank; its own name is then the whole path, not its first word, which
// would reach the program as a stray first argument, a prompt to Claude Code.
func TestCommandLineTakesAnUnquotedPathWithABlankWhole(t *testing.T) {
	t.Parallel()
	prog := `C:\p\claude.exe`
	self := `C:\Program Files\L\claude-w.exe`
	for raw, want := range map[string]string{
		self + ` --resume abc`:               `"` + prog + `" --resume abc`,
		strings.ToUpper(self) + "\t-p x":     `"` + prog + `" -p x`,
		self:                                 `"` + prog + `"`,
		`"` + self + `" --resume abc`:        `"` + prog + `" --resume abc`,
		`C:\Program Files\L\claude-w.exex a`: `"` + prog + `" Files\L\claude-w.exex a`,
	} {
		got, err := CommandLine(prog, raw, self)
		if err != nil || got != want {
			t.Errorf("%q gave %q (%v), want %q", raw, got, err, want)
		}
	}
}

func TestSplitCommandLineReadsAsWindowsDoes(t *testing.T) {
	t.Parallel()
	for raw, want := range map[string][]string{
		`a b`:               {"a", "b"},
		`  a   b  `:         {"a", "b"},
		`"a b" c`:           {"a b", "c"},
		`a\\b "c\"d"`:       {`a\\b`, `c"d`},
		`"a\\" b`:           {`a\`, "b"},
		`"a""b"`:            {`a"b`},
		`""`:                {""},
		"a\tb":              {"a", "b"},
		`"C:\L"\claude.exe`: {`C:\L\claude.exe`},
	} {
		if got := SplitCommandLine(raw); !slices.Equal(got, want) {
			t.Errorf("%q read as %q, want %q", raw, got, want)
		}
	}
}

// fakeProgram writes a file that starts like a Windows program.
func fakeProgram(t *testing.T, path string, body string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("MZ"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestCheckRefusesALauncherAsTheProgram(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	self := fakeProgram(t, filepath.Join(dir, "L", "claude-w.exe"), "launcher")
	real := fakeProgram(t, filepath.Join(dir, "R", "claude.exe"), "the real program")
	profile := filepath.Join(dir, "profile")
	if err := os.Mkdir(profile, 0o755); err != nil {
		t.Fatal(err)
	}
	ok := File{Format: 1, Tool: "claude", Program: real, ConfigDir: profile}
	if err := Check(ok, self); err != nil {
		t.Fatalf("the real program was refused: %v", err)
	}
	if err := Check(File{Format: 1, Tool: "claude", Program: real}, self); err != nil {
		t.Fatalf("the default profile was refused: %v", err)
	}

	beside := fakeProgram(t, filepath.Join(dir, "B", "claude-x.exe"), "another launcher")
	if err := os.WriteFile(filepath.Join(dir, "B", "claude-x.launch"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	copyOfSelf := fakeProgram(t, filepath.Join(dir, "C", "claude.exe"), "launcher")
	script := filepath.Join(dir, "S", "claude.cmd")
	fakeProgram(t, script, "")
	notAProgram := filepath.Join(dir, "N", "claude.exe")
	if err := os.MkdirAll(filepath.Dir(notAProgram), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(notAProgram, []byte("@echo off"), 0o644); err != nil {
		t.Fatal(err)
	}
	inMyFolder := fakeProgram(t, filepath.Join(dir, "L", "claude.exe"), "something else")
	// The same folder spelled otherwise: through a link to it, and, where
	// names ignore case, in upper case.
	linked := filepath.Join(dir, "LL")
	if err := link.Dir(linked, filepath.Join(dir, "L")); err != nil {
		t.Fatal(err)
	}
	inMyFolderLinked := filepath.Join(linked, "claude.exe")
	folder := filepath.Join(dir, "F.exe")
	if err := os.Mkdir(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	upper := strings.TrimSuffix(self, ".exe") + ".EXE"

	for name, tc := range map[string]struct {
		f    File
		says string
	}{
		"relative program":         {File{Program: `bin\claude.exe`}, "absolute"},
		"a script":                 {File{Program: script}, "not an .exe"},
		"missing":                  {File{Program: filepath.Join(dir, "none.exe")}, "does not exist"},
		"a folder":                 {File{Program: folder}, "not a file"},
		"not a program":            {File{Program: notAProgram}, "not a Windows program"},
		"a launcher":               {File{Program: beside}, "launcher's file is beside it"},
		"itself":                   {File{Program: self}, "launcher"},
		"itself in another case":   {File{Program: upper}, ""},
		"in its folder":            {File{Program: inMyFolder}, "own folder"},
		"in its folder, linked":    {File{Program: inMyFolderLinked}, "own folder"},
		"a copy of itself":         {File{Program: copyOfSelf}, "copy of it"},
		"a relative profile":       {File{Program: real, ConfigDir: `.claude-w`}, "not an absolute path"},
		"a missing profile":        {File{Program: real, ConfigDir: filepath.Join(dir, "gone")}, "not a folder that exists"},
		"a profile that is a file": {File{Program: real, ConfigDir: real}, "not a folder that exists"},
	} {
		err := Check(tc.f, self)
		if name == "itself in another case" {
			// Only where names ignore case is it the same file.
			if runtime.GOOS == "windows" && err == nil {
				t.Errorf("%s: started", name)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), tc.says) {
			t.Errorf("%s: got %v, want an error saying %q", name, err, tc.says)
		}
	}
}

// A launcher whose own file is not there for a moment, as when config
// launchers --apply moves it aside and puts the new one in its place, waits
// for it; one whose file stays gone is refused, said (found in step 14d's
// third commit). Not parallel: it sets selfPatience.
func TestCheckWaitsAMomentForItsOwnFile(t *testing.T) {
	dir := t.TempDir()
	self := filepath.Join(dir, "L", "claude-w.exe")
	real := fakeProgram(t, filepath.Join(dir, "R", "claude.exe"), "the real program")
	if err := os.MkdirAll(filepath.Dir(self), 0o755); err != nil {
		t.Fatal(err)
	}
	old := selfPatience
	t.Cleanup(func() { selfPatience = old })
	selfPatience = 2 * time.Second
	put := make(chan error, 1)
	go func() {
		time.Sleep(300 * time.Millisecond)
		put <- os.WriteFile(self, []byte("MZthe next launcher"), 0o755)
	}()
	err := Check(File{Format: 1, Tool: "claude", Program: real}, self)
	if werr := <-put; werr != nil {
		t.Fatal(werr)
	}
	if err != nil {
		t.Errorf("a launcher put back in a moment: %v", err)
	}
	selfPatience = 100 * time.Millisecond
	if err := Check(File{Format: 1, Tool: "claude", Program: real}, filepath.Join(dir, "L", "gone.exe")); err == nil || !strings.Contains(err.Error(), "whose own file cannot be read") {
		t.Errorf("a launcher whose file stays gone: %v", err)
	}
}

func TestFileForCutsExeInAnyCase(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		filepath.Join("L", "claude-w.exe"): filepath.Join("L", "claude-w.launch"),
		filepath.Join("L", "claude-w.EXE"): filepath.Join("L", "claude-w.launch"),
		filepath.Join("L", "claude-w"):     filepath.Join("L", "claude-w.launch"),
	} {
		if got := FileFor(in); got != want {
			t.Errorf("FileFor(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestInHomeComparesFoldersByIdentity(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	sub := filepath.Join(home, "w")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if !InHome(home, home) || !InHome(filepath.Join(sub, ".."), home) {
		t.Error("the home folder, spelled otherwise, was not told")
	}
	if InHome(sub, home) || InHome("", home) || InHome(home, "") {
		t.Error("another folder was taken for the home")
	}
}
