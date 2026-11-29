package migrate

import (
	"bufio"
	"bytes"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

// A Python virtual environment records absolute paths and cannot be moved:
// its activate scripts and the launchers pip writes (pip.exe and the like)
// name its folder, and an editable install names the project it was installed
// from. After a real move, two environments inside the moved folder kept
// working through python -m, but an editable install of the project itself
// left `import app` failing, and the advice the plan printed, starting with
// `pip freeze`, failed too: pip freeze stops with WinError 267 once an
// editable project's folder is gone. `pip list --format=freeze
// --exclude-editable` does not, and that, verified end to end, is what the
// plan now advises. An environment outside the move that installed a project
// from inside it in editable mode breaks the same way, and only needs that
// install repeated from the new place.

// VirtualEnv is a Python virtual environment the move affects.
type VirtualEnv struct {
	// Path is where the environment is: in a plan, at its place before the
	// move.
	Path string
	// Python is the interpreter it was made from, as its pyvenv.cfg records.
	Python string `json:",omitempty"`
	// Editable are its editable installs of projects inside the moved folder.
	Editable []Editable `json:",omitempty"`
	// Outside marks an environment outside the move, which stays where it is
	// and only needs its editable installs repeated.
	Outside bool `json:",omitempty"`
}

// Editable is one editable install: a project installed so that its source
// folder is imported in place.
type Editable struct {
	Name string
	// Location is the project's folder as the install recorded it.
	Location string
}

// pyvenvConfig reads the key = value lines of a pyvenv.cfg.
func pyvenvConfig(dir string) map[string]string {
	out := map[string]string{}
	f, err := os.Open(filepath.Join(dir, "pyvenv.cfg"))
	if err != nil {
		return out
	}
	defer func() { _ = f.Close() }() // read only
	s := bufio.NewScanner(f)
	for s.Scan() {
		if k, v, ok := strings.Cut(s.Text(), "="); ok {
			out[strings.ToLower(strings.TrimSpace(k))] = strings.TrimSpace(v)
		}
	}
	return out
}

// venvPython is the interpreter an environment was made from: the executable
// recorded by Python 3.11 and later, or the one in the recorded home folder.
func venvPython(dir string) string {
	cfg := pyvenvConfig(dir)
	if exe := cfg["executable"]; exe != "" {
		return exe
	}
	if home := cfg["home"]; home != "" {
		name := "python3"
		if runtime.GOOS == "windows" {
			name = "python.exe"
		}
		return filepath.Join(home, name)
	}
	return ""
}

// venvEditables lists the editable installs of an environment whose project
// folder is root or inside it, from the direct_url.json that pip writes in
// each installed distribution's metadata (PEP 610).
func venvEditables(dir, root string) []Editable {
	var sites []string
	sites = append(sites, filepath.Join(dir, "Lib", "site-packages"))
	posix, _ := filepath.Glob(filepath.Join(dir, "lib", "python*", "site-packages"))
	sites = append(sites, posix...)
	var out []Editable
	for _, site := range sites {
		infos, _ := filepath.Glob(filepath.Join(site, "*.dist-info"))
		for _, info := range infos {
			loc, ok := editableLocation(filepath.Join(info, "direct_url.json"))
			if !ok || !strings.EqualFold(loc, root) && !within(loc, root) {
				continue
			}
			out = append(out, Editable{Name: distName(info), Location: loc})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// editableLocation reads a direct_url.json and returns the project folder of
// an editable install.
func editableLocation(path string) (string, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	var d struct {
		URL     string `json:"url"`
		DirInfo struct {
			Editable bool `json:"editable"`
		} `json:"dir_info"`
	}
	if json.Unmarshal(b, &d) != nil || !d.DirInfo.Editable {
		return "", false
	}
	u, err := url.Parse(d.URL)
	if err != nil || u.Scheme != "file" {
		return "", false
	}
	p := u.Path
	// A Windows file URL carries its drive after a slash, as in /C:/x, and
	// the path starts at the drive letter.
	if len(p) >= 3 && p[0] == '/' && p[2] == ':' {
		p = p[1:]
	}
	return filepath.Clean(filepath.FromSlash(p)), true
}

// distName is a distribution's name from its METADATA, or from the name of
// its .dist-info folder when that cannot be read.
func distName(info string) string {
	if b, err := os.ReadFile(filepath.Join(info, "METADATA")); err == nil {
		for _, line := range bytes.Split(b, []byte("\n")) {
			if name, ok := bytes.CutPrefix(line, []byte("Name:")); ok {
				return strings.TrimSpace(string(name))
			}
		}
	}
	name := strings.TrimSuffix(filepath.Base(info), ".dist-info")
	if i := strings.LastIndexByte(name, '-'); i > 0 {
		name = name[:i]
	}
	return name
}

// RebuildSteps are the commands that recreate an environment inside the
// moved folder at its new place, or, for one outside, repeat its editable
// installs from the new place. dir is where the environment is after the
// move, and from and to the move itself.
func (v VirtualEnv) RebuildSteps(dir, from, to string) []string {
	py := filepath.Join(dir, "Scripts", "python")
	if runtime.GOOS != "windows" {
		py = filepath.Join(dir, "bin", "python")
	}
	var steps []string
	if !v.Outside {
		req := dir + "-requirements.txt"
		base := v.Python
		if base == "" {
			base = "python"
		}
		steps = append(steps,
			quoteArg(py)+" -m pip list --format=freeze --exclude-editable > "+quoteArg(req),
			"rename "+quoteArg(dir)+" to "+quoteArg(dir+"-old"),
			quoteArg(base)+" -m venv "+quoteArg(dir),
			quoteArg(py)+" -m pip install -r "+quoteArg(req))
	}
	for _, e := range v.Editable {
		steps = append(steps, quoteArg(py)+" -m pip install --no-deps -e "+quoteArg(mapPath(e.Location, from, to)))
	}
	if !v.Outside {
		steps = append(steps, "once it works, delete "+quoteArg(dir+"-old")+" and "+quoteArg(dir+"-requirements.txt"))
	}
	return steps
}

func quoteArg(s string) string {
	if strings.ContainsAny(s, " \t&()") {
		return `"` + s + `"`
	}
	return s
}

// MapPath is where path is after moving the folder from to the folder to:
// itself when it is outside from.
func MapPath(path, from, to string) string { return mapPath(path, from, to) }
