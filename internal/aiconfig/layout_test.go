package aiconfig

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/decl"
)

const layoutMachine = "0123456789abcdef0123456789abcdef"

func TestProfileID(t *testing.T) {
	t.Parallel()
	for folder, want := range map[string]string{".claude": "default", ".claude-work": "work", ".claude-Work-2": "work-2",
		".claude-": "", ".claudex": "", "claude-work": "", ".claude-.": "", ".claude-..": "", ".claude-a b": "", ".claude--x": ""} {
		if got := ProfileID(folder); got != want {
			t.Errorf("%s: %q, want %q", folder, got, want)
		}
	}
}

// The layout holds every declaration in normal form, the files carried,
// this machine's layers and its profiles, and no secret value.
func TestLayoutPublishesTheDeclarations(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.adoptSetUp()
	d, err := Adopt(m.home)
	if err != nil {
		t.Fatal(err)
	}
	out, err := Layout(&d, m.home, layoutMachine, false, "")
	if err != nil {
		t.Fatal(err)
	}
	mine := "machines/" + layoutMachine + "/"
	for _, want := range []string{"shared/settings.json", "skills/locked.json", "skills/clones.json", "global/files/CLAUDE.md",
		"global/files/rules/a.md", "profiles/default/profile.json", "profiles/default/settings.json", "profiles/default/local.json",
		"profiles/default/mcp.json", "profiles/default/launch-env.json", "profiles/default/files/agents/x.md",
		"profiles/a/profile.json", "profiles/b/settings.json", mine + "default/settings.json", mine + "a/local.json", mine + "profiles.json"} {
		if _, ok := out[want]; !ok {
			t.Errorf("the layout lacks %s: %v", want, slices.Sorted(maps.Keys(out)))
		}
	}
	for rel, data := range out {
		if decl.Declaration(rel) && !decl.IsNormal(rel, data) {
			t.Errorf("%s is not in normal form:\n%s", rel, data)
		}
		for _, secret := range []string{"sk-abcdefghijklmnopqrstuv", "tok-1", `"v1"`, `"v2"`, "ghp_abcdefghijklmnopqrstuvwxyz0123"} {
			if strings.Contains(string(data), secret) {
				t.Errorf("%s holds %s", rel, secret)
			}
		}
	}
	var enabled map[string]string
	if err := json.Unmarshal(out[mine+"profiles.json"], &enabled); err != nil || enabled["default"] != ".claude" || enabled["a"] != ".claude-a" || len(enabled) != 3 {
		t.Errorf("profiles.json: %s, %v", out[mine+"profiles.json"], err)
	}
	if got := string(out["profiles/default/launch-env.json"]); !strings.Contains(got, "settings.json env MY_SERVICE_TOKEN") {
		t.Errorf("launch-env.json: %s", got)
	}
	if len(d.Blocking) != 0 {
		t.Errorf("blocking: %v", d.Blocking)
	}
}

// --machine-only writes this machine's layers alone; --profile one
// profile's declarations and this machine's layers of it.
func TestLayoutOfPartsOnly(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.adoptSetUp()
	d, err := Adopt(m.home)
	if err != nil {
		t.Fatal(err)
	}
	out, err := Layout(&d, m.home, layoutMachine, true, "")
	if err != nil {
		t.Fatal(err)
	}
	for rel := range out {
		if !strings.HasPrefix(rel, "machines/"+layoutMachine+"/") {
			t.Errorf("machine only wrote %s", rel)
		}
	}
	out, err = Layout(&d, m.home, layoutMachine, false, "a")
	if err != nil {
		t.Fatal(err)
	}
	for rel := range out {
		if !strings.HasPrefix(rel, "profiles/a/") && !strings.HasPrefix(rel, "machines/"+layoutMachine+"/a/") &&
			rel != "machines/"+layoutMachine+"/profiles.json" {
			t.Errorf("one profile wrote %s", rel)
		}
	}
	if got := string(out["machines/"+layoutMachine+"/profiles.json"]); !strings.Contains(got, `"a"`) || strings.Contains(got, `"default"`) {
		t.Errorf("one profile's profiles.json: %s", got)
	}
	if _, err := Layout(&d, m.home, layoutMachine, false, "nobody"); err == nil {
		t.Error("a profile this machine lacks was laid out")
	}
}

// What the layout cannot publish blocks it: two folders of one id, and a
// file the workspace's rules would hold by its name or its content (R8).
func TestLayoutBlocksWhatTheRulesWouldHold(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.adoptSetUp()
	m.write(".claude-default/settings.json", `{"language": "es"}`)
	m.write(".claude-b/agents/.env", "A=1\n")
	m.write(".claude-b/agents/key.md", "-----BEGIN OPENSSH PRIVATE KEY-----\nabc\n")
	// A folder its own ignore file empties, as the scan reads it (found by
	// the independent review of step 14c4).
	m.write(".claude-b/commands/.gitignore", "*\n")
	m.write(".claude-b/commands/a.md", "a command\n")
	m.write(".claude-b/settings.json", `{"language": "es", "$ruki": {"conflicts": {}}}`)
	m.write(".claude-c/settings.json", `{"permissions": {"allow": "Bash(ls)"}}`)
	m.write(".claude-a b/settings.json", `{}`)
	d, err := Adopt(m.home)
	if err != nil {
		t.Fatal(err)
	}
	out, err := Layout(&d, m.home, layoutMachine, false, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"give one id, default", "profiles/b/files/agents/.env: the config cycle would hold it",
		"profiles/b/files/agents/key.md: the config cycle would hold it", "profiles/b/files/commands/a.md: the config cycle would hold it",
		"profiles/b/settings.json holds a setting named $ruki", "profiles/c/settings.json is no declaration as adopted",
		"profiles .claude-a b give no id"} {
		if !slices.ContainsFunc(d.Blocking, func(b string) bool { return strings.Contains(b, want) }) {
			t.Errorf("blocking lacks %q: %v", want, d.Blocking)
		}
	}
	// What is held is never copied, as into --out.
	for _, rel := range []string{"profiles/b/files/agents/.env", "profiles/b/files/agents/key.md", "profiles/b/files/commands/a.md",
		"profiles/default/settings.json"} {
		if _, ok := out[rel]; ok {
			t.Errorf("%s is laid out", rel)
		}
	}
}

// A carried file too large blocks, said, instead of failing the adoption.
func TestLayoutBlocksALargeFile(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.adoptSetUp()
	m.write(".claude/agents/big.md", strings.Repeat("x", maxFile+1))
	d, err := Adopt(m.home)
	if err != nil {
		t.Fatal(err)
	}
	out, err := Layout(&d, m.home, layoutMachine, false, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := out["profiles/default/files/agents/big.md"]; ok || !slices.ContainsFunc(d.Blocking, func(b string) bool {
		return strings.Contains(b, "big.md is") && strings.Contains(b, "more than a carried file may be")
	}) {
		t.Errorf("a large file: %v", d.Blocking)
	}
}

// A home with one profile and no skills lays out empty skills' lists, and
// nothing blocks (found by the mutations of step 14c4: none was written as
// null, which no declaration is).
func TestLayoutOfOneBareProfile(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.write(".claude/settings.json", `{"language": "es"}`)
	d, err := Adopt(m.home)
	if err != nil {
		t.Fatal(err)
	}
	out, err := Layout(&d, m.home, layoutMachine, false, "")
	if err != nil || len(d.Blocking) != 0 {
		t.Fatalf("blocking %v, %v", d.Blocking, err)
	}
	for _, rel := range []string{"skills/locked.json", "skills/clones.json", "shared/settings.json"} {
		if got := string(out[rel]); strings.TrimSpace(got) != "{}" {
			t.Errorf("%s: %q", rel, got)
		}
	}
}

// Declarations made elsewhere than Adopt, with no maps at all, lay out as
// empty declarations, never as null (found by the mutations of step 14c4).
func TestLayoutOfNoDeclarations(t *testing.T) {
	t.Parallel()
	d := Declarations{}
	out, err := Layout(&d, t.TempDir(), layoutMachine, false, "")
	if err != nil || len(d.Blocking) != 0 {
		t.Fatalf("blocking %v, %v", d.Blocking, err)
	}
	for _, rel := range []string{"shared/settings.json", "skills/locked.json", "skills/clones.json", "machines/" + layoutMachine + "/profiles.json"} {
		if got := string(out[rel]); strings.TrimSpace(got) != "{}" {
			t.Errorf("%s: %q", rel, got)
		}
	}
}
