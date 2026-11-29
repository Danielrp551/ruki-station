package migrate

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/pathspell"
)

func TestParseTasksReadsWhatSchtasksPrints(t *testing.T) {
	t.Parallel()
	out := []byte("\r\n<Tasks>\r\n<!-- \\ShopDailyReport -->\r\n" +
		`<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">` +
		`<RegistrationInfo><Description>Daily report, caf` + "\xe9" + `</Description><URI>\ShopDailyReport</URI></RegistrationInfo>` +
		`<Actions Context="Author"><Exec><Command>C:\tmp\pw\daily-report.cmd</Command><Arguments>--quiet</Arguments><WorkingDirectory>C:\tmp\pw</WorkingDirectory></Exec></Actions></Task>` +
		"\r\n<!-- \\Microsoft\\Windows\\Defrag -->\r\n" +
		`<Task xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task"><RegistrationInfo><URI>\Microsoft\Windows\Defrag</URI></RegistrationInfo><Actions><Exec><Command>defrag.exe</Command></Exec></Actions></Task>` +
		`<Task xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task"><RegistrationInfo><URI>\OnlyCOM</URI></RegistrationInfo><Actions><ComHandler><ClassId>{x}</ClassId></ComHandler></Actions></Task>` +
		"\r\n</Tasks>\r\n")
	tasks, err := parseTasks(out)
	if err != nil {
		t.Fatalf("parseTasks: %v", err)
	}
	want := taskAction{Command: `C:\tmp\pw\daily-report.cmd`, Arguments: "--quiet", WorkingDirectory: `C:\tmp\pw`}
	if len(tasks) != 1 || len(tasks[`\ShopDailyReport`]) != 1 || tasks[`\ShopDailyReport`][0] != want {
		t.Errorf("parseTasks = %+v, want only the user's task with its action", tasks)
	}
}

// Found after a real migration: a scheduled task ran a .cmd that ran a .mjs
// beside it, which read its credentials from a moved folder and recreated
// that folder to write its report. Warp's saved layouts opened tabs in moved
// folders. Both are found, the scripts and layouts rewritten, the task named.
func TestPlanFindsLaunchersAndScheduledTasks(t *testing.T) {
	t.Parallel()
	f := newApplyFixture(t)
	root := filepath.Dir(f.home)

	layout := filepath.Join(f.home, "AppData", "Roaming", "warp", "WarpPreview", "data", "launch_configurations", "sessions.yaml")
	write(t, layout, "windows:\n  - tabs:\n      - title: PRIORITIES\n        layout:\n          cwd: '"+f.from+"'\n")

	pw := filepath.Join(root, "tmp", "pw")
	cmd := filepath.Join(pw, "daily-report.cmd")
	write(t, cmd, "node daily-report.mjs\r\n")
	mjs := filepath.Join(pw, "daily-report.mjs")
	write(t, mjs, "const SEC = '"+filepath.ToSlash(f.from)+"/shop/secrets';\n")
	write(t, filepath.Join(pw, "unrelated.mjs"), "console.log(1)\n")
	tasks := func() (map[string][]taskAction, error) {
		return map[string][]taskAction{
			`\ShopDailyReport`: {{Command: cmd, WorkingDirectory: pw}},
			`\Backup`:          {{Command: `C:\tools\backup.exe`, Arguments: `"` + f.from + `"`}},
			`\Unrelated`:       {{Command: `C:\tools\other.exe`}},
		}, nil
	}

	opts := Options{Home: f.home, From: f.from, To: f.to, tasks: tasks}
	p, err := Build(opts)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	kinds := map[string]string{}
	for _, r := range p.Rewrites {
		kinds[strings.ToLower(r.Path)] = r.Kind
	}
	for _, want := range []string{layout, mjs} {
		if kinds[strings.ToLower(want)] != KindLauncher {
			t.Errorf("%s planned as %q, want %q", want, kinds[strings.ToLower(want)], KindLauncher)
		}
	}
	byName := map[string]ScheduledTask{}
	for _, task := range p.Tasks {
		byName[task.Name] = task
	}
	if got := byName[`\ShopDailyReport`]; len(got.Files) != 1 || !strings.EqualFold(got.Files[0], mjs) || got.NamesFolder {
		t.Errorf("the report task = %+v, want it to run beside %s", got, mjs)
	}
	if got := byName[`\Backup`]; !got.NamesFolder {
		t.Errorf("the backup task = %+v, want its action reported as naming the folder", got)
	}
	if _, ok := byName[`\Unrelated`]; ok || len(p.Tasks) != 2 {
		t.Errorf("Tasks = %+v, want only the two the move affects", p.Tasks)
	}

	ao := applyOpts(t, f)
	ao.tasks = tasks
	if _, err := Apply(ao); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	for _, path := range []string{layout, mjs} {
		if got := read(t, path); pathspell.Count(got, f.from).Total() != 0 || pathspell.Count(got, f.to).Total() == 0 {
			t.Errorf("%s after the move: %q, want it to name %s", path, got, f.to)
		}
	}
}

// The scheduler's tasks are the running user's. A plan for another home
// folder, a copy or a test, does not ask the scheduler.
func TestTasksAreOnlyReadForTheRunningUsersHome(t *testing.T) {
	t.Parallel()
	tasks, err := tasksFor(t.TempDir(), nil)
	if err != nil || tasks != nil {
		t.Errorf("tasksFor(another home) = %v, %v; want none", tasks, err)
	}
}
