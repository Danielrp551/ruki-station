package migrate

import (
	"net/url"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/pathspell"
)

// fakeVenv lays out the parts of a virtual environment a plan reads: its
// pyvenv.cfg, an activate script naming its folder, and, for each project,
// the PEP 610 record of an editable install of it.
func fakeVenv(t *testing.T, dir, python string, editable map[string]string) {
	t.Helper()
	write(t, filepath.Join(dir, "pyvenv.cfg"), "home = "+filepath.Dir(python)+"\ninclude-system-site-packages = false\nexecutable = "+python+"\n")
	write(t, filepath.Join(dir, "Scripts", "activate.bat"), "set VIRTUAL_ENV="+dir+"\n")
	for name, project := range editable {
		info := filepath.Join(dir, "Lib", "site-packages", name+"-1.0.dist-info")
		u := url.URL{Scheme: "file", Path: "/" + strings.TrimPrefix(filepath.ToSlash(project), "/")}
		write(t, filepath.Join(info, "direct_url.json"), `{"dir_info": {"editable": true}, "url": "`+u.String()+`"}`)
		write(t, filepath.Join(info, "METADATA"), "Metadata-Version: 2.1\nName: "+name+"\nVersion: 1.0\n")
	}
}

// Found in a real move: an environment inside the moved folder kept an
// editable install of its own project, so `import app` failed afterwards, and
// the advice the plan printed began with `pip freeze`, which stops with
// WinError 267 once an editable project's folder is gone. An environment in
// another workspace with an editable install from the moved folder breaks
// the same way.
func TestPlanGivesEachAffectedEnvironmentStepsThatWork(t *testing.T) {
	t.Parallel()
	f := newApplyFixture(t)
	root := filepath.Dir(f.home)
	python := filepath.Join(root, "Python312", "python.exe")

	project := filepath.Join(f.from, "app-stack", "backend")
	inside := filepath.Join(project, ".venv")
	fakeVenv(t, inside, python, map[string]string{"backend": project})

	other := filepath.Join(root, "src", "acme", "clinics")
	transcript(t, filepath.Join(f.projects, pathspell.ProjectKey(other), "c1.jsonl"), other)
	outside := filepath.Join(other, "tools", "env")
	fakeVenv(t, outside, python, map[string]string{"pipelines": filepath.Join(f.from, "pipelines"), "unrelated": filepath.Join(other, "lib")})

	p, err := Build(Options{Home: f.home, From: f.from, To: f.to})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	byPath := map[string]VirtualEnv{}
	for _, v := range p.VirtualEnvs {
		byPath[strings.ToLower(v.Path)] = v
	}
	in, ok := byPath[strings.ToLower(inside)]
	if !ok || in.Outside || in.Python != python || len(in.Editable) != 1 || in.Editable[0].Name != "backend" {
		t.Fatalf("VirtualEnvs = %+v, want %s inside the move, made from %s, with its editable install", p.VirtualEnvs, inside, python)
	}
	out, ok := byPath[strings.ToLower(outside)]
	if !ok || !out.Outside || len(out.Editable) != 1 || out.Editable[0].Name != "pipelines" {
		t.Fatalf("VirtualEnvs = %+v, want %s outside the move with only the install from the moved folder", p.VirtualEnvs, outside)
	}

	newDir := MapPath(inside, f.from, f.to)
	steps := strings.Join(in.RebuildSteps(newDir, f.from, f.to), "\n")
	for _, want := range []string{
		"-m pip list --format=freeze --exclude-editable",
		python + " -m venv " + newDir,
		"-m pip install --no-deps -e " + MapPath(project, f.from, f.to),
		"delete " + newDir + "-old",
	} {
		if !strings.Contains(steps, want) {
			t.Errorf("steps for %s miss %q:\n%s", newDir, want, steps)
		}
	}
	if strings.Contains(steps, "pip freeze") {
		t.Errorf("steps still use pip freeze, which fails once an editable project moved:\n%s", steps)
	}
	outSteps := out.RebuildSteps(outside, f.from, f.to)
	if len(outSteps) != 1 || !strings.HasSuffix(outSteps[0], "--no-deps -e "+filepath.Join(f.to, "pipelines")) {
		t.Errorf("steps for an environment outside the move = %v, want only its editable install repeated", outSteps)
	}
}

func TestEditableLocationReadsFileURLs(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cases := map[string]string{
		`{"dir_info":{"editable":true},"url":"file:///opt/my%20proj"}`: filepath.Clean(filepath.FromSlash("/opt/my proj")),
		`{"dir_info":{"editable":false},"url":"file:///opt/x"}`:        "",
		`{"url":"https://example.com/x.whl"}`:                          "",
	}
	if runtime.GOOS == "windows" {
		cases[`{"dir_info":{"editable":true},"url":"file:///C:/Users/me/OneDrive/Documents/WORK/CLINICS-WORK/assistant_v2"}`] =
			`C:\Users\me\OneDrive\Documents\WORK\CLINICS-WORK\assistant_v2`
	}
	for body, want := range cases {
		p := filepath.Join(dir, "direct_url.json")
		write(t, p, body)
		got, ok := editableLocation(p)
		if got != want || ok != (want != "") {
			t.Errorf("editableLocation(%s) = %q, %v; want %q", body, got, ok, want)
		}
	}
}
