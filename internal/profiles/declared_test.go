package profiles

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/decl"
)

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// putDecl writes the declaration at rel in root.
func putDecl(t *testing.T, root, rel, text string) {
	t.Helper()
	write(t, filepath.Join(root, filepath.FromSlash(rel)), text)
}

// conflicted returns the declaration at rel merged from base and two sides
// that changed it two ways: a unit in conflict.
func conflicted(t *testing.T, rel, base, a, b string) string {
	t.Helper()
	out, err := decl.Merge(rel, []byte(base), []byte(a), []byte(b))
	if err != nil {
		t.Fatal(err)
	}
	cs, err := decl.Conflicts(rel, out)
	if err != nil || len(cs) == 0 {
		t.Fatalf("no conflict made: %v %s", err, out)
	}
	return string(out)
}

const machineID = "m1"

func enabledRel() string { return "machines/" + machineID + "/profiles.json" }

// Declared reads the profiles this machine enables, sorted by id, as the
// root declares them.
func TestDeclaredReadsTheRoot(t *testing.T) {
	root := t.TempDir()
	putDecl(t, root, enabledRel(), `{"default": ".claude", "work": ".claude-work"}`)
	putDecl(t, root, "profiles/default/profile.json", `{"default": true, "folder": ".claude", "launcher": "claude", "shared": ["projects"]}`)
	// A person's edit may begin with a byte order mark.
	putDecl(t, root, "profiles/work/profile.json", "\xef\xbb\xbf"+`{"folder": ".claude-work", "launcher": "claude-work", "links": {"agents": "Z:\\RUKI-HOME\\.claude\\agents"}}`)
	// Another machine's profiles are not this one's.
	putDecl(t, root, "machines/m2/profiles.json", `{"codex": ".claude-codex"}`)
	got, err := Declared(root, machineID)
	if err != nil {
		t.Fatal(err)
	}
	want := []Profile{{ID: "default", Folder: ".claude", Default: true, Launcher: "claude", Shared: []string{"projects"}},
		{ID: "work", Folder: ".claude-work", Launcher: "claude-work", Links: map[string]string{"agents": `Z:\RUKI-HOME\.claude\agents`}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
}

// A profile whose launcher cannot be made as declared keeps its shared
// folders and links: the layout read needs them (found by the independent
// review of step 14d's third commit).
func TestDeclaredKeepsTheLayoutOfAProfileWithAProblem(t *testing.T) {
	root := t.TempDir()
	putDecl(t, root, enabledRel(), `{"codex": ".claude-codex"}`)
	putDecl(t, root, "profiles/codex/profile.json", `{"folder": ".claude-codex", "launcher": "con", "links": {"agents": "a"}, "shared": ["projects"]}`)
	got, err := Declared(root, machineID)
	if err != nil || len(got) != 1 {
		t.Fatalf("%+v %v", got, err)
	}
	if p := got[0]; p.Problem == "" || !slices.Equal(p.Shared, []string{"projects"}) || p.Links["agents"] != "a" {
		t.Errorf("got %+v", p)
	}
}

// A declaration's shared folders and links are read as the group writes
// them; a link in conflict is said, and is no launcher's concern.
func TestDeclaredReadsSharedFoldersAndLinks(t *testing.T) {
	rel := "profiles/codex/profile.json"
	base := `{"folder": ".claude-codex", "launcher": "claude-codex", "links": {"agents": "a", "x": "b"}, "shared": ["projects", "sessions"]}`
	for _, c := range []struct {
		name, text, problem string
		links               []string
	}{
		{"a link in conflict", conflicted(t, rel, base, strings.Replace(base, `"a"`, `"a1"`, 1), strings.Replace(base, `"a"`, `"a2"`, 1)), "", []string{"agents"}},
		{"shared as no list", `{"folder": ".claude-codex", "launcher": "claude-codex", "shared": "projects"}`, "a set is a list of strings", nil},
		{"links as no map", `{"folder": ".claude-codex", "launcher": "claude-codex", "links": ["a"]}`, "links is not an object", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			putDecl(t, root, enabledRel(), `{"codex": ".claude-codex"}`)
			putDecl(t, root, rel, c.text)
			got, err := Declared(root, machineID)
			if err != nil || len(got) != 1 {
				t.Fatalf("%+v %v", got, err)
			}
			p := got[0]
			if c.problem != "" {
				if !strings.Contains(p.Problem, c.problem) {
					t.Errorf("problem %q", p.Problem)
				}
				return
			}
			if p.Problem != "" || !slices.Equal(p.LinksInConflict, c.links) || p.Links["x"] != "b" || !slices.Equal(p.Shared, []string{"projects", "sessions"}) {
				t.Errorf("got %+v", p)
			}
		})
	}
}

// A root that declares nothing for this machine is said so.
func TestDeclaredNeedsThisMachinesProfiles(t *testing.T) {
	root := t.TempDir()
	if _, err := Declared(root, machineID); !errors.Is(err, ErrNoProfiles) || !strings.Contains(err.Error(), "--machine-only") {
		t.Errorf("no profiles.json: %v", err)
	}
	putDecl(t, root, enabledRel(), `{}`)
	if _, err := Declared(root, machineID); !errors.Is(err, ErrNoProfiles) {
		t.Errorf("an empty profiles.json: %v", err)
	}
	putDecl(t, root, enabledRel(), `[1]`)
	if _, err := Declared(root, machineID); err == nil {
		t.Error("a profiles.json that is no object was read")
	}
}

// Each way a profile's declaration keeps a launcher from being made is its
// problem, said; the other profiles are read.
func TestDeclaredSaysEachProblem(t *testing.T) {
	work := `{"folder": ".claude-work", "launcher": "claude-work"}`
	for _, c := range []struct {
		name, enabled, profile, want string
	}{
		{"no profile.json", `{"work": ".claude-work"}`, "", "profiles/work/profile.json is not in the config root"},
		{"another folder", `{"work": ".claude-work"}`, `{"folder": ".claude-other", "launcher": "claude-work"}`, "names the folder .claude-work, profiles/work/profile.json names .claude-other"},
		{"another case", `{"work": ".claude-work"}`, `{"folder": ".Claude-work", "launcher": "claude-work"}`, "names the folder .claude-work"},
		{"no folder", `{"work": ".claude-work"}`, `{"launcher": "claude-work"}`, "names no folder"},
		{"no folder in profiles.json", `{"work": ""}`, work, "names no folder for it"},
		{"a folder that is no string", `{"work": 3}`, work, "names no folder for it"},
		{"the id of another folder", `{"work2": ".claude-work"}`, work, "is not the folder of the id work2"},
		{"an id in upper case", `{"Work": ".claude-work"}`, work, `names "Work", which is no profile's id`},
		{"an id that is a path", `{"../../outside": ".claude-work"}`, work, `names "../../outside", which is no profile's id`},
		{"a default that is not", `{"work": ".claude-work"}`, `{"default": true, "folder": ".claude-work", "launcher": "claude-work"}`, "says default is true"},
		{"default as text", `{"work": ".claude-work"}`, `{"default": "no", "folder": ".claude-work", "launcher": "claude-work"}`, "no true or false"},
		{"no launcher", `{"work": ".claude-work"}`, `{"folder": ".claude-work"}`, "names no launcher"},
		{"an empty launcher", `{"work": ".claude-work"}`, `{"folder": ".claude-work", "launcher": ""}`, "names no launcher"},
		{"a device", `{"work": ".claude-work"}`, `{"folder": ".claude-work", "launcher": "con"}`, "a device's name"},
		{"a device with a dot", `{"work": ".claude-work"}`, `{"folder": ".claude-work", "launcher": "LPT1.x"}`, "a device's name"},
		{"an exe", `{"work": ".claude-work"}`, `{"folder": ".claude-work", "launcher": "claude.exe"}`, "holds .exe or .launch"},
		{"a launch", `{"work": ".claude-work"}`, `{"folder": ".claude-work", "launcher": "a.launch.b"}`, "holds .exe or .launch"},
		{"a dash first", `{"work": ".claude-work"}`, `{"folder": ".claude-work", "launcher": "-claude"}`, "is not letters"},
		{"a dot last", `{"work": ".claude-work"}`, `{"folder": ".claude-work", "launcher": "claude."}`, "is not letters"},
		{"a separator", `{"work": ".claude-work"}`, `{"folder": ".claude-work", "launcher": "a\\claude"}`, "is not letters"},
		{"too long", `{"work": ".claude-work"}`, `{"folder": ".claude-work", "launcher": "` + strings.Repeat("a", 65) + `"}`, "is not letters"},
		{"not JSON", `{"work": ".claude-work"}`, `{"folder": `, "profile.json"},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			putDecl(t, root, enabledRel(), c.enabled)
			if c.profile != "" {
				for _, id := range []string{"work", "Work", "work2"} {
					putDecl(t, root, "profiles/"+id+"/profile.json", c.profile)
				}
			}
			got, err := Declared(root, machineID)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != 1 || !strings.Contains(got[0].Problem, c.want) {
				t.Errorf("got %+v, want a problem with %q", got, c.want)
			}
		})
	}
	// The longest name and one of one letter are names.
	for _, name := range []string{strings.Repeat("a", 64), "c", "claude-v1.2", "Claude_W"} {
		if err := checkName(name); err != nil {
			t.Errorf("%q: %v", name, err)
		}
	}
}

// A unit a launcher needs that is in conflict is its profile's problem until
// a person resolves it.
func TestDeclaredRefusesAConflict(t *testing.T) {
	rel := "profiles/work/profile.json"
	base := `{"folder": ".claude-work", "launcher": "claude-work"}`
	for _, member := range []string{"launcher", "folder", "default"} {
		a, b := base, base
		switch member {
		case "launcher":
			a, b = strings.Replace(base, `"claude-work"`, `"claude-w1"`, 1), strings.Replace(base, `"claude-work"`, `"claude-w2"`, 1)
		case "folder":
			a, b = strings.Replace(base, `".claude-work"`, `".claude-w1"`, 1), strings.Replace(base, `".claude-work"`, `".claude-w2"`, 1)
		case "default":
			a, b = `{"default": true, "folder": ".claude-work", "launcher": "claude-work"}`, `{"default": false, "folder": ".claude-work", "launcher": "claude-work"}`
		}
		root := t.TempDir()
		putDecl(t, root, enabledRel(), `{"work": ".claude-work"}`)
		putDecl(t, root, rel, conflicted(t, rel, base, a, b))
		got, err := Declared(root, machineID)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || !strings.Contains(got[0].Problem, "holds its "+member+" in conflict") {
			t.Errorf("%s in conflict: %+v", member, got)
		}
	}
	// Another unit in conflict is no launcher's concern.
	root := t.TempDir()
	putDecl(t, root, enabledRel(), `{"work": ".claude-work"}`)
	putDecl(t, root, rel, conflicted(t, rel, `{"folder": ".claude-work", "launcher": "claude-work", "links": {"a": "x"}}`,
		`{"folder": ".claude-work", "launcher": "claude-work", "links": {"a": "y"}}`, `{"folder": ".claude-work", "launcher": "claude-work", "links": {"a": "z"}}`))
	if got, err := Declared(root, machineID); err != nil || len(got) != 1 || got[0].Problem != "" || got[0].Launcher != "claude-work" {
		t.Errorf("a link in conflict: %+v %v", got, err)
	}
	// A profile's folder in conflict in profiles.json.
	root = t.TempDir()
	putDecl(t, root, enabledRel(), conflicted(t, enabledRel(), `{"work": ".claude-work"}`, `{"work": ".claude-w1"}`, `{"work": ".claude-w2"}`))
	putDecl(t, root, rel, base)
	if got, err := Declared(root, machineID); err != nil || len(got) != 1 || got[0].ID != "work" || !strings.Contains(got[0].Problem, "holds its folder in conflict") {
		t.Errorf("profiles.json in conflict: %+v %v", got, err)
	}
	// A conflict a person resolved by hand, the value written beside it: the
	// next cycle settles it, said (found by the independent review).
	byHand := strings.Replace(conflicted(t, enabledRel(), `{"work": ".claude-work"}`, `{"work": ".claude-w1"}`, `{"work": ".claude-w2"}`), "{", `{"work": ".claude-w1",`, 1)
	putDecl(t, root, enabledRel(), byHand)
	if _, err := Declared(root, machineID); err == nil || !strings.Contains(err.Error(), "resolved by hand, the next config sync settles that") {
		t.Errorf("profiles.json resolved by hand: %v", err)
	}
	putDecl(t, root, enabledRel(), `{"work": ".claude-work"}`)
	putDecl(t, root, rel, strings.Replace(conflicted(t, rel, base, strings.Replace(base, `"claude-work"`, `"claude-w1"`, 1),
		strings.Replace(base, `"claude-work"`, `"claude-w2"`, 1)), "{", `{"launcher": "claude-w1",`, 1))
	if got, err := Declared(root, machineID); err != nil || len(got) != 1 || !strings.Contains(got[0].Problem, "resolved by hand") {
		t.Errorf("profile.json resolved by hand: %+v %v", got, err)
	}
}
