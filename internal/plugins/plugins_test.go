package plugins

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/Danielrp551/ruki-station/internal/render"
)

// records are as Claude Code 2.1.346 writes them.
const records = `{
  "version": 2,
  "plugins": {
    "versioned@m": [
      {"scope": "user", "installPath": "C:\\c\\plugins\\cache\\m\\versioned\\1.0.0", "version": "1.0.0", "installedAt": "2026-12-13T06:01:37.196Z",
       "lastUpdated": "2026-12-13T06:01:37.196Z", "gitCommitSha": "00cd29d2e8c8e981817ea6993cebee3d9024b6a8", "entryDeclarations": {"strict": true, "relativeSource": "./p1"}},
      {"scope": "project", "projectPath": "C:\\home", "installPath": "C:\\c\\plugins\\cache\\m\\versioned\\1.0.0", "version": "1.0.0", "installedAt": "2026-12-11T22:59:23.572Z"}
    ],
    "needed@m": [{"scope": "user", "version": "af885a322532", "installedAt": "2026-12-13T06:57:03.920Z", "auto": true}],
    "home@m": [{"scope": "project", "projectPath": "C:\\home", "version": "1.0.0", "installedAt": "2026-12-11T22:59:23.572Z"}]
  }
}`

const known = `{"m": {"source": {"source": "github", "repo": "o/m"}, "installLocation": "C:\\c\\plugins\\marketplaces\\m", "lastUpdated": "2026-12-13T06:01:36.161Z", "autoUpdate": true}}`

func profile(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, text := range files {
		path := filepath.Join(dir, "plugins", name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestReadRecords(t *testing.T) {
	r, err := Read(profile(t, map[string]string{"installed_plugins.json": records, "known_marketplaces.json": known}))
	if err != nil {
		t.Fatal(err)
	}
	i, ok := r.User("versioned@m")
	if !ok || i.Version != "1.0.0" || i.Commit[:8] != "00cd29d2" || i.At != "2026-12-13T06:01:37.196Z" || i.Auto || len(r.Installed["versioned@m"]) != 2 {
		t.Errorf("versioned: %+v", r.Installed["versioned@m"])
	}
	if i, _ := r.User("needed@m"); !i.Auto {
		t.Error("needed came by itself")
	}
	if _, ok := r.User("home@m"); ok {
		t.Error("home is for one project")
	}
	p := r.ForLook("")
	if len(p.Installed) != 2 || p.Installed["versioned@m"] == "" || !p.Known["m"] || len(p.Aside) > 0 {
		t.Errorf("for a look: %+v", p)
	}
}

func TestNoRecordsAreNone(t *testing.T) {
	for _, files := range []map[string]string{{}, {"installed_plugins.json": `{"version":2,"plugins":{}}`}, {"installed_plugins.json": `{"version":2}`, "known_marketplaces.json": `{}`}} {
		r, err := Read(profile(t, files))
		if err != nil || len(r.Installed)+len(r.Known) != 0 || r.Installed == nil || r.Known == nil {
			t.Errorf("%v: %+v, %v", files, r, err)
		}
	}
}

func TestRecordsThatDoNotRead(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"empty":             {"installed_plugins.json": ""},
		"zeros":             {"installed_plugins.json": "\x00\x00\x00"},
		"cut":               {"installed_plugins.json": records[:200]},
		"another format":    {"installed_plugins.json": `{"version":3,"plugins":{}}`},
		"no format":         {"installed_plugins.json": `{"plugins":{}}`},
		"another shape":     {"installed_plugins.json": `{"version":2,"plugins":{"a@m":{"scope":"user"}}}`},
		"a list":            {"installed_plugins.json": `[]`},
		"markets cut":       {"known_marketplaces.json": known[:20]},
		"markets a list":    {"known_marketplaces.json": `[]`},
		"markets with mark": {"known_marketplaces.json": "\xef\xbb\xbf" + known}, // Claude Code does not read it either
	} {
		if _, err := Read(profile(t, files)); !errors.Is(err, ErrRecords) || errors.Is(err, ErrNoMarkets) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for _, text := range []string{"", "\x00\x00", " \r\n"} {
		if _, err := Read(profile(t, map[string]string{"installed_plugins.json": records, "known_marketplaces.json": text})); !errors.Is(err, ErrNoMarkets) || !errors.Is(err, ErrRecords) {
			t.Errorf("%q: %v", text, err)
		}
	}
}

func TestRecordsMadeAgain(t *testing.T) {
	dir := profile(t, map[string]string{"installed_plugins.json": records, "installed_plugins.unreadable.1.kept": "x", "installed_plugins.set-aside.2.json": "x"})
	r, err := Read(dir)
	if err != nil || !slices.Equal(r.Aside, []string{"installed_plugins.unreadable.1.kept"}) || !slices.Equal(r.ForLook("").Aside, r.Aside) {
		t.Fatalf("%v, %v", r.Aside, err)
	}
}

// Claude Code marks the files of a plugin that nothing names any more with
// when it did.
func TestWhenAPluginWasLeft(t *testing.T) {
	r, err := Read(profile(t, map[string]string{"installed_plugins.json": records,
		"cache/m/versioned/0.9.0/.orphaned_at": "1797153334404", // it has a record
		"cache/m/gone/1.0.0/.orphaned_at":      "1797153334404",
		"cache/m/gone/1.1.0/.orphaned_at":      "1797153335000\n",
		"cache/m/gone/1.2.0/.orphaned_at":      "1797153334405",
		"cache/m/odd/1.0.0/.orphaned_at":       "yesterday",
		"cache/m/there/1.0.0/plugin.json":      "{}",
		"cache/m/.orphaned_at":                 "1"}))
	if err != nil {
		t.Fatal(err)
	}
	left := r.ForLook("").Left
	if len(left) != 2 || !left["gone@m"].Equal(time.UnixMilli(1797153335000)) || time.Since(left["odd@m"]) > time.Hour {
		t.Errorf("%v", left)
	}
}

func TestWhereAFolderIs(t *testing.T) {
	root := t.TempDir()
	in := filepath.Join(root, "ventures", "d")
	if err := os.MkdirAll(in, 0o700); err != nil {
		t.Fatal(err)
	}
	other := t.TempDir()
	cases := map[string]render.Folder{
		in:                               render.Everywhere,
		filepath.Join(root, "gone"):      render.Missing,
		root:                             render.Here,
		other:                            render.Here,
		filepath.Join(other, "gone"):     render.Missing,
		"":                               render.Never,
		"plugins":                        render.Never,
		filepath.Join("..", "plugins"):   render.Never,
		"//host/share/d":                 render.Never,
		in + "/../../../" + "elsewhere!": render.Missing,
	}
	if runtime.GOOS == "windows" {
		cases[`\\host\share\d`] = render.Never
		cases[`\\?\`+in] = render.Never
		cases[`\\.\pipe\x`] = render.Never
		cases[`C:relative`] = render.Never
		cases[`\rooted`] = render.Never
		cases[`C:\Windows\NUL`] = render.Never
		cases[filepath.Join(root, "con", "d")] = render.Never
	}
	for path, want := range cases {
		if got := Place(path, root); got != want {
			t.Errorf("%q is %v, not %v", path, got, want)
		}
	}
	if got := Place(in, ""); got != render.Here {
		t.Errorf("with no workspace: %v", got)
	}
}
