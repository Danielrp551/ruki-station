package migrate

import (
	"encoding/xml"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/Danielrp551/ruki-station/internal/pathspell"
)

// KindLauncher is a file that starts work in a folder: a terminal's saved
// layout, or a script a scheduled task runs.
const KindLauncher = "launcher"

// Work is also started from outside every workspace. After the real
// migrations, Warp's saved launch configurations opened 17 tabs in folders
// that no longer existed, each resuming a session the new folder holds, and
// a scheduled task that sends a daily report read its credentials and wrote
// its report under a moved folder, recreating it. Neither file is Claude
// Code's, and neither lives in a workspace.

// launcherGlobs are the files, relative to the home folder, where terminals
// keep the folders they open: Warp's launch configurations, on Windows for
// each release channel and on macOS and Linux, and Windows Terminal's
// settings, both packaged and unpackaged.
var launcherGlobs = []string{
	filepath.Join("AppData", "Roaming", "warp", "*", "data", "launch_configurations", "*.yaml"),
	filepath.Join(".warp", "launch_configurations", "*.yaml"),
	filepath.Join("AppData", "Local", "Packages", "Microsoft.WindowsTerminal*", "LocalState", "settings.json"),
	filepath.Join("AppData", "Local", "Microsoft", "Windows Terminal", "settings.json"),
}

// ScheduledTask is a task of the operating system's scheduler that the move
// affects.
type ScheduledTask struct {
	Name string
	// NamesFolder reports that the task's own action names the folder. That
	// definition belongs to the scheduler and is not rewritten here.
	NamesFolder bool `json:",omitempty"`
	// Files are the scripts beside what the task runs that mention the
	// folder. They are rewritten with the rest.
	Files []string `json:",omitempty"`
}

// taskAction is one program a scheduled task starts.
type taskAction struct {
	Command, Arguments, WorkingDirectory string
}

// parseTasks reads the document schtasks /query /xml ONE prints: a <Tasks>
// root holding one <Task> per task. schtasks writes in the console's code
// page, not always UTF-8, so bytes that are not UTF-8 are replaced first; a
// path written with them cannot match a folder anyway. The tasks Windows
// itself keeps, under \Microsoft\, are left out.
func parseTasks(out []byte) (map[string][]taskAction, error) {
	var doc struct {
		Tasks []struct {
			URI  string       `xml:"RegistrationInfo>URI"`
			Exec []taskAction `xml:"Actions>Exec"`
		} `xml:"Task"`
	}
	text := strings.ToValidUTF8(string(out), "?")
	if err := xml.Unmarshal([]byte(text), &doc); err != nil {
		return nil, err
	}
	tasks := map[string][]taskAction{}
	for _, t := range doc.Tasks {
		if t.URI == "" || strings.HasPrefix(strings.ToLower(t.URI), `\microsoft\`) || len(t.Exec) == 0 {
			continue
		}
		tasks[t.URI] = append(tasks[t.URI], t.Exec...)
	}
	return tasks, nil
}

// tasksFor returns the scheduled tasks of the user whose home folder is home.
// The scheduler's tasks are those of the user running this tool, so a plan
// for another home folder, a copy or a test, has none unless given some.
func tasksFor(home string, given func() (map[string][]taskAction, error)) (map[string][]taskAction, error) {
	if given != nil {
		return given()
	}
	real, err := os.UserHomeDir()
	if err != nil || !strings.EqualFold(filepath.Clean(real), filepath.Clean(home)) {
		return nil, nil //nolint:nilerr // no user to ask means no tasks to report
	}
	return scheduledTasks()
}

// planLaunchers counts references in the terminals' saved layouts and in the
// scripts scheduled tasks run, and reports the tasks.
func (p *Plan) planLaunchers(home string, given func() (map[string][]taskAction, error)) {
	planned := p.plannedSet()
	for _, g := range launcherGlobs {
		files, _ := filepath.Glob(filepath.Join(home, g))
		for _, f := range files {
			if k := strings.ToLower(filepath.Clean(f)); !planned[k] {
				planned[k] = true
				p.countFile(f, KindLauncher)
			}
		}
	}
	tasks, err := tasksFor(home, given)
	if err != nil {
		p.Warnings = append(p.Warnings, "cannot read the scheduled tasks ("+err.Error()+"); one that runs a script naming the folder will keep the old path")
		return
	}
	names := make([]string, 0, len(tasks))
	for name := range tasks {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		actions := tasks[name]
		t := ScheduledTask{Name: name}
		for _, a := range actions {
			if pathspell.Count(a.Command+" "+a.Arguments+" "+a.WorkingDirectory, p.From).Total() > 0 {
				t.NamesFolder = true
			}
			for _, dir := range p.scriptDirs(a, home) {
				t.Files = append(t.Files, p.countScripts(dir, planned)...)
			}
		}
		if t.NamesFolder || len(t.Files) > 0 {
			p.Tasks = append(p.Tasks, t)
		}
	}
}

// pathInAction matches an absolute Windows path in a task's command line,
// quoted or not.
var pathInAction = regexp.MustCompile(`"([A-Za-z]:\\[^"]+)"|([A-Za-z]:\\[^\s"]+)`)

// scriptDirs are the folders a task's action runs from: those of the files
// its command and arguments name, and its working directory. Left out are
// the system's own folders, which hold the programs tasks start, such as
// cmd.exe; the home folder, the folders above it and the drive roots, which
// hold a user's files rather than one task's scripts (an independent review
// found a task running a script from the home folder making the plan rewrite
// unrelated files there); Claude Code's state and the journals; and the
// folder being moved, whose files are rewritten as the tree.
func (p *Plan) scriptDirs(a taskAction, home string) []string {
	var dirs []string
	add := func(dir string) {
		dir = filepath.Clean(dir)
		for _, sys := range []string{os.Getenv("SystemRoot"), os.Getenv("ProgramFiles"), os.Getenv("ProgramFiles(x86)"), os.Getenv("ProgramData")} {
			if sys != "" && (strings.EqualFold(dir, sys) || within(dir, sys)) {
				return
			}
		}
		if filepath.Dir(dir) == dir || strings.EqualFold(dir, filepath.Clean(home)) || within(home, dir) || p.inState(dir) || p.inMove(dir) {
			return
		}
		for _, d := range dirs {
			if strings.EqualFold(d, dir) {
				return
			}
		}
		dirs = append(dirs, dir)
	}
	for _, m := range pathInAction.FindAllStringSubmatch(a.Command+" "+a.Arguments, -1) {
		path := m[1] + m[2]
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
			add(filepath.Dir(path))
		}
	}
	if a.WorkingDirectory != "" {
		if info, err := os.Stat(a.WorkingDirectory); err == nil && info.IsDir() {
			add(a.WorkingDirectory)
		}
	}
	return dirs
}

// countScripts counts references in the text files directly inside dir, the
// scripts a task's program sits among and usually calls, and returns those
// that mention the folder.
func (p *Plan) countScripts(dir string, planned map[string]bool) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if !e.Type().IsRegular() {
			continue
		}
		path := filepath.Join(dir, e.Name())
		k := strings.ToLower(filepath.Clean(path))
		if planned[k] {
			if p.kindOf(path) == KindLauncher {
				out = append(out, path)
			}
			continue
		}
		planned[k] = true
		if info, err := e.Info(); err == nil && info.Size() > maxInMemory {
			if isText(path) {
				p.Unscanned = append(p.Unscanned, path)
			}
			continue
		}
		before := len(p.Rewrites)
		p.countFile(path, KindLauncher)
		if len(p.Rewrites) > before {
			out = append(out, path)
		}
	}
	return out
}
