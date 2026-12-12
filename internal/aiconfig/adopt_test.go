package aiconfig

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/link"
	"github.com/Danielrp551/ruki-station/internal/pathspell"
)

// Every spelling of the home becomes the sentinel in the same spelling, a
// name that only begins like the home stays, and rendering on another home
// writes that home back in each spelling (design, milestone 4, R6).
func TestTokensKeepEachSpellingAcrossHomes(t *testing.T) {
	t.Parallel()
	const laptop, pc = `C:\Users\Owner`, `C:\Users\USER`
	text := strings.Join([]string{
		`C:\Users\Owner\bin\a.ps1`,
		`"C:\\Users\\Owner\\bin"`,
		`"cmd": "\"C:\\\\Users\\\\Owner\\\\x\""`,
		`C:/Users/Owner/.claude/agents`,
		`Read(//c/Users/Owner/notes/**)`,
		`/mnt/c/Users/Owner/x`,
		`C--Users-Owner-src`,
		`C:\Users\OwnerData\keep`,
	}, "\n")
	tokens, counts := Tokenize(text, laptop)
	if strings.Contains(tokens, `Users\Owner\`) || strings.Contains(tokens, "Users/Owner/") || !strings.Contains(tokens, `C:\Users\OwnerData\keep`) {
		t.Errorf("tokenized:\n%s", tokens)
	}
	for _, want := range []string{`Z:\RUKI-HOME\bin\a.ps1`, `Z:\\RUKI-HOME\\bin`, `Z:\\\\RUKI-HOME\\\\x`, `Z:/RUKI-HOME/.claude`,
		`//z/RUKI-HOME/notes`, `/mnt/z/RUKI-HOME/x`, `Z--RUKI-HOME-src`} {
		if !strings.Contains(tokens, want) {
			t.Errorf("no %s in:\n%s", want, tokens)
		}
	}
	if counts.Total() != 7 {
		t.Errorf("counts %v", counts)
	}
	if back := Render(tokens, laptop); back != text {
		t.Errorf("the laptop's own home back:\n%s\nwant\n%s", back, text)
	}
	onPC := Render(tokens, pc)
	for _, want := range []string{`C:\Users\USER\bin\a.ps1`, `C:\\Users\\USER\\bin`, `C:/Users/USER/.claude`, `//c/Users/USER/notes`,
		`/mnt/c/Users/USER/x`, `C--Users-USER-src`, `C:\Users\OwnerData\keep`} {
		if !strings.Contains(onPC, want) {
			t.Errorf("no %s rendered on the PC:\n%s", want, onPC)
		}
	}
}

func TestTokensOnAPosixHome(t *testing.T) {
	t.Parallel()
	text := "/home/me/x /home/mex /home/me"
	tokens, counts := Tokenize(text, "/home/me")
	if tokens != "/RUKI-HOME/x /home/mex /RUKI-HOME" || counts.Total() != 2 {
		t.Errorf("tokenized %q, %v", tokens, counts)
	}
	if back := Render(tokens, "/home/me"); back != text {
		t.Errorf("back %q", back)
	}
}

func (m machine) adoptSetUp() {
	m.t.Helper()
	home := filepath.ToSlash(m.home)
	m.write(".claude/settings.json", `{"model": "opus", "theme": "dark", "language": "es",
		"permissions": {"allow": ["Bash(ls)", "Bash(curl -H 'x-api-key: sk-abcdefghijklmnopqrstuv' https://x)"]},
		"env": {"MY_SERVICE_TOKEN": "tok-1", "INNOCENT": "ghp_abcdefghijklmnopqrstuvwxyz0123", "EDITOR": "code"},
		"statusLine": {"type": "command", "command": "`+home+`/.claude/line.sh"}}`)
	m.write(".claude/settings.local.json", `{"hooks": {"Stop": [{"hooks": [{"type": "command", "command": "\"`+strings.ReplaceAll(m.home, `\`, `\\\\`)+`\\\\hook.ps1\""}]}]}}`)
	m.write(".claude.json", `{"userID": "id", "mcpServers": {
		"one": {"type": "http", "url": "https://x.invalid/mcp?key=sk-abcdefghijklmnopqrstuv", "headers": {"X-Api-Key": "v1", "Ok": "${ALREADY}"}},
		"two": {"command": "`+home+`/bin/two.exe", "env": {"API_KEY": "v2", "LEVEL": "3"}}}}`)
	m.write(".claude/CLAUDE.md", "# Me\n@C:/elsewhere/notes.md\n@./local.md\n")
	m.write(".claude/rules/a.md", "a rule\n")
	m.write(".claude/agents/x.md", "an agent\n")
	m.dir(".claude/sessions")
	shared := m.dir("shared/projects")
	m.link(".claude/projects", shared)

	m.write(".claude-a/settings.json", `{"language": "es", "permissions": {"allow": ["Bash(ls)"]}}`)
	m.link(".claude-a/projects", shared)
	m.link(".claude-a/sessions", filepath.Join(m.home, ".claude", "sessions"))
	m.link(".claude-a/agents", filepath.Join(m.home, ".claude", "agents"))
	m.write(".claude-b/settings.json", `{"language": "es", "permissions": {"allow": ["Bash(ls)"]}}`)
	m.dir(".claude-b/projects")

	m.write(".agents/.skill-lock.json", `{"version": 3, "skills": {"locked": {"source": "o/r", "sourceType": "github", "skillFolderHash": "abc"}}}`)
	m.write(".agents/skills/locked/SKILL.md", "x")
	m.write(".agents/skills/cloned/.git/config", "[core]\n\tbare = false\n[remote \"origin\"]\n\turl = https://example.invalid/cloned.git\n")
	m.write(".agents/skills/mine/SKILL.md", "mine")
	m.write(".agents/skills/synced/x/SKILL.md", "account")
}

func TestAdoptProposesDeclarations(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.adoptSetUp()
	d, err := Adopt(m.home)
	if err != nil {
		t.Fatal(err)
	}
	var def, a, b ProfileDecl
	for _, p := range d.Profiles {
		switch p.Name {
		case ".claude":
			def = p
		case ".claude-a":
			a = p
		case ".claude-b":
			b = p
		}
	}
	if !def.Default || def.Launcher != "claude" || a.Launcher != "claude-a" {
		t.Errorf("profiles %+v", d.Profiles)
	}
	if _, ok := def.Machine["model"]; !ok || def.Machine["theme"] == nil || def.Settings["model"] != nil {
		t.Errorf("machine keys: %v; own %v", keys(def.Machine), keys(def.Settings))
	}
	if allow := string(def.Settings["permissions"]); strings.Contains(allow, "sk-") || !strings.Contains(allow, "Bash(ls)") {
		t.Errorf("permissions %s", allow)
	}
	if !slices.ContainsFunc(d.Warnings, func(w string) bool { return strings.Contains(w, ".claude: settings.json permissions: 1 values") }) {
		t.Errorf("a dropped permission not said: %v", d.Warnings)
	}
	env := string(def.Settings["env"])
	if strings.Contains(env, "MY_SERVICE_TOKEN") || strings.Contains(env, "INNOCENT") || !strings.Contains(env, "EDITOR") {
		t.Errorf("env %s", env)
	}
	vars := map[string]string{}
	for _, s := range def.Secrets {
		vars[s.Where] = s.Var
	}
	for where, v := range map[string]string{"settings.json env MY_SERVICE_TOKEN": "MY_SERVICE_TOKEN", "settings.json env INNOCENT": "INNOCENT",
		"mcp one header X-Api-Key": "RUKI_MCP_ONE_X_API_KEY", "mcp two env API_KEY": "RUKI_MCP_TWO_API_KEY"} {
		if vars[where] != v {
			t.Errorf("secret %s: %q, all %v", where, vars[where], vars)
		}
	}
	one := string(def.MCP["one"])
	if !strings.Contains(one, `"X-Api-Key":"${RUKI_MCP_ONE_X_API_KEY}"`) || !strings.Contains(one, `"Ok":"${ALREADY}"`) || strings.Contains(one, "sk-") {
		t.Errorf("server one %s", one)
	}
	// The test's home is a Windows path on Windows and a POSIX one elsewhere,
	// each with its own sentinel.
	slash, hook, tokens := "Z:/RUKI-HOME", `Z:\\\\RUKI-HOME\\\\hook.ps1`, map[string]int{"forward-slash": 2, "json-inside-json": 1}
	if runtime.GOOS != "windows" {
		slash, hook, tokens = PosixSentinel, PosixSentinel+`\\\\hook.ps1`, map[string]int{"forward-slash": 3}
	}
	if two := string(def.MCP["two"]); !strings.Contains(two, slash+"/bin/two.exe") || !strings.Contains(two, `"LEVEL":"3"`) {
		t.Errorf("server two %s", two)
	}
	if line := string(def.Settings["statusLine"]); !strings.Contains(line, slash+"/.claude/line.sh") {
		t.Errorf("status line %s", line)
	}
	if hooks := string(def.Local["hooks"]); !strings.Contains(hooks, hook) {
		t.Errorf("local hooks %s", hooks)
	}
	for spelling, n := range tokens {
		if def.Tokens[spelling] != n {
			t.Errorf("tokens %v, want %v", def.Tokens, tokens)
		}
	}
	globals := []string{}
	for _, f := range d.Global {
		globals = append(globals, f.Path)
	}
	if !slices.Equal(globals, []string{"CLAUDE.md", "rules/a.md"}) || len(def.Files) != 1 || def.Files[0].Path != "agents/x.md" {
		t.Errorf("global %v, files %v", globals, def.Files)
	}
	imports := 0
	for _, w := range d.Warnings {
		if strings.Contains(w, "imports C:/elsewhere/notes.md") {
			imports++
		}
	}
	if imports != 1 {
		t.Errorf("an absolute import said %d times: %v", imports, d.Warnings)
	}
	if a.Links["agents"] != filepath.Join(Sentinel, ".claude", "agents") && a.Links["agents"] != PosixSentinel+"/.claude/agents" {
		t.Errorf("a's agents link %q", a.Links["agents"])
	}
	if !slices.Contains(b.NotShared, "projects") || !slices.Contains(b.NotShared, "sessions") || slices.Contains(a.NotShared, "projects") {
		t.Errorf("not shared: a %v, b %v", a.NotShared, b.NotShared)
	}
	if !slices.Equal(d.Candidates, []string{"language"}) {
		t.Errorf("candidates %v", d.Candidates)
	}
	sk := d.Skills
	if len(sk.Locked) != 1 || sk.Clones["cloned"] != "https://example.invalid/cloned.git" || len(sk.HandMade) != 1 || sk.HandMade[0].Path != "mine" ||
		!slices.Equal(sk.Left, []string{"synced"}) {
		t.Errorf("skills %+v", sk)
	}
	data, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"tok-1", "ghp_", "sk-abc", `"v1"`, `"v2"`} {
		if strings.Contains(string(data), value) {
			t.Errorf("a secret value %s reached the declarations", value)
		}
	}
	// Every list says [] when empty, as 14a settled.
	if strings.Contains(string(data), ":null") {
		t.Errorf("a list says null: %s", data)
	}
}

// Keys that widen or name what a profile may do are never candidates for
// the shared layer, even with one value in every profile (R4).
func TestCandidatesLeaveOutWhatWidens(t *testing.T) {
	t.Parallel()
	same := map[string]json.RawMessage{"permissions": json.RawMessage(`{"allow":["Bash(ls)"]}`), "hooks": json.RawMessage(`{}`),
		"sandbox": json.RawMessage(`{"enabled":true}`), "language": json.RawMessage(`"es"`), "cleanupPeriodDays": json.RawMessage(`30`)}
	other := map[string]json.RawMessage{"permissions": json.RawMessage(`{ "allow": [ "Bash(ls)" ] }`), "hooks": json.RawMessage(`{}`),
		"sandbox": json.RawMessage(`{"enabled":true}`), "language": json.RawMessage(`"es"`), "cleanupPeriodDays": json.RawMessage(`31`)}
	got := candidates([]ProfileDecl{{Settings: same}, {Settings: other}})
	if !slices.Equal(got, []string{"language"}) {
		t.Errorf("candidates %v", got)
	}
}

func TestWriteTreeWritesANewFolderOnly(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.adoptSetUp()
	d, err := Adopt(m.home)
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "proposal")
	if err := WriteTree(d, m.home, "this-machine", out); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"shared/settings.json", "global/files/CLAUDE.md", "skills/locked.json", "profiles/default/settings.json",
		"machines/this-machine/default/settings.json", "profiles/default/launch-env.json", "profiles/a/profile.json",
		"proposal/candidates.json", "proposal/blocking.json"} {
		if _, err := os.Stat(filepath.Join(out, filepath.FromSlash(rel))); err != nil {
			t.Errorf("%s: %v", rel, err)
		}
	}
	if err := WriteTree(d, m.home, "this-machine", out); err == nil {
		t.Error("a folder that is not empty was written into")
	}
	// An empty folder that exists, named with a trailing separator, is
	// written into, and no partial folder is left beside it.
	parent := t.TempDir()
	empty := filepath.Join(parent, "empty")
	if err := os.Mkdir(empty, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := WriteTree(d, m.home, "this-machine", empty+string(filepath.Separator)); err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(parent); err != nil || len(entries) != 1 {
		t.Errorf("beside the proposal: %v %v", entries, err)
	}
	if _, err := os.Stat(filepath.Join(empty, "proposal", "warnings.json")); err != nil {
		t.Error(err)
	}
}

func keys[V any](m map[string]V) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// A setting holding a credential goes whole, but for those made of entries:
// a permission rule goes alone, a hook alone and the matcher it leaves with
// no hook, a marketplace by its name. A rule that forbids or asks, left out,
// is said: it widens what the profile may do elsewhere.
func TestDropSecretsLeavesWholeEntries(t *testing.T) {
	t.Parallel()
	key := fake("sk-ant-api03-", 8)
	hooks := `{"PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "command", "command": "curl -H 'x-api-key: ` + key + `' x"}]},
		{"matcher": "Edit", "hooks": [{"type": "command", "command": "fmt.sh"}, {"type": "command", "command": "run ` + key + `"}]}],
		"Stop": [{"matcher": "` + key + `", "hooks": [{"type": "command", "command": "ok.sh"}]}]}`
	kept, n, found, _ := dropSecrets("hooks", json.RawMessage(hooks))
	if n != 3 || string(kept) != `{"PreToolUse":[{"hooks":[{"command":"fmt.sh","type":"command"}],"matcher":"Edit"}],"Stop":[]}` || len(found) == 0 {
		t.Errorf("hooks: %d %s %v", n, kept, found)
	}
	for key, v := range map[string]string{
		"statusLine":   `{"type": "command", "command": "KEY=` + key + ` line.sh"}`,
		"apiKeyHelper": `"echo ` + key + `"`,
		// A setting of settings goes whole: a sandbox without its proxy, a
		// marketplace without its source would not be what was declared.
		"sandbox":       `{"enabled": true, "network": {"httpProxy": "http://u:Pw0rd9@proxy:8080"}}`,
		"modelSettings": `{"opus": {"headers": {"x-api-key": "` + key + `"}}}`,
	} {
		if kept, n, _, _ := dropSecrets(key, json.RawMessage(v)); n != 1 || kept != nil {
			t.Errorf("%s: %d %s", key, n, kept)
		}
	}
	markets := `{"mine": {"source": {"source": "git", "url": "https://u:Pw0rd9@git.example/m.git"}}, "open": {"source": {"source": "github", "repo": "o/r"}}}`
	if kept, n, _, _ := dropSecrets("extraKnownMarketplaces", json.RawMessage(markets)); n != 1 || string(kept) != `{"open":{"source":{"repo":"o/r","source":"github"}}}` {
		t.Errorf("marketplaces: %d %s", n, kept)
	}
	only := `{"mine": {"source": {"source": "git", "url": "https://u:Pw0rd9@git.example/m.git"}}}`
	if kept, n, _, _ := dropSecrets("extraKnownMarketplaces", json.RawMessage(only)); n != 1 || kept != nil {
		t.Errorf("the only marketplace: %d %s", n, kept)
	}
	perms := `{"allow": ["Bash(ls)", "Bash(x --api-key ` + key + `)"], "deny": ["Bash(rm -rf /)"]}`
	if kept, n, _, narrowed := dropSecrets("permissions", json.RawMessage(perms)); n != 1 || len(narrowed) != 0 ||
		string(kept) != `{"allow":["Bash(ls)"],"deny":["Bash(rm -rf /)"]}` {
		t.Errorf("permissions: %d %s %v", n, kept, narrowed)
	}
	perms = `{"allow": ["Bash(x ` + key + `)"], "deny": ["Bash(curl -H 'x-api-key: ` + key + `' evil)"], "ask": ["Bash(git push)"]}`
	if kept, n, _, narrowed := dropSecrets("permissions", json.RawMessage(perms)); n != 2 || !slices.Equal(narrowed, []string{"deny"}) ||
		string(kept) != `{"allow":[],"ask":["Bash(git push)"],"deny":[]}` {
		t.Errorf("permissions that forbid: %d %s %v", n, kept, narrowed)
	}
	if kept, n, _, _ := dropSecrets("x", json.RawMessage(`{"allow": ["Bash(ls)"], "n": 12345678901234567890}`)); n != 0 || !strings.Contains(string(kept), "12345678901234567890") {
		t.Errorf("a value with no credential: %d %s", n, kept)
	}
}

// A deny rule left out for its credential is to settle before publishing,
// and the text says so.
func TestDenyRuleWithACredentialBlocks(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.write(".claude/settings.json", `{"permissions": {"deny": ["Bash(curl -H 'x-api-key: `+fake("sk-ant-api03-", 8)+`' x)"]}}`)
	d, err := Adopt(m.home)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Blocking) != 1 || !strings.Contains(d.Blocking[0], ".claude: settings.json permissions.deny") {
		t.Errorf("blocking %v", d.Blocking)
	}
}

// What the review found carried reaches no declaration: in permission rules,
// settings env, an MCP server's url, args and env, a clone's remote. The
// values are made up; keys with a provider's look are put together at run
// time.
func TestAdoptCarriesNoCredential(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	hfKey, stripeKey, ghs := fake("hf_", 11), fake("sk_live_", 8), fake("ghs_", 11)
	pathKey, argKey, cmdKey := fake("ghp_", 11), fake("glpat-", 8), fake("xoxb-", 6)
	m.write(".claude/settings.json", `{"permissions": {"allow": [
		"Bash(python x.py --mongo-uri 'mongodb+srv://admin:Hunter2pass@cluster0.abcde.mongodb.net/db')",
		"Bash(HF_TOKEN=`+hfKey+` python train.py)",
		"Bash(SECRET_KEY=\"Sec4etValue\" python manage.py)",
		"Bash(curl -H 'Authorization: Bearer 3f9a2b7c1d8e4f6a0b5c9d2e7f1a3b4c' https://api.x)",
		"Bash(stripe charges list --api-key `+stripeKey+`)",
		"mcp__task-master-ai__get_tasks", "Skill(ask-questions-if-underspecified)"]},
		"env": {"OTEL_EXPORTER_OTLP_HEADERS": "Authorization=Bearer abcdef0123456789abcdef", "DATABASE_URL": "postgres://u:Pw0rd!@db/x",
			"DB_PASS": "Pw0rd!", "MAX_THINKING_TOKENS": "32000", "GIT_AUTHOR_NAME": "Owner"}}`)
	m.write(".claude.json", `{"mcpServers": {
		"exa": {"type": "http", "url": "https://mcp.exa.ai/mcp?exaApiKey=0f1e2d3c-4b5a-6978-8a9b-0c1d2e3f4a5b&tools=web"},
		"smithery": {"command": "npx", "args": ["-y", "@smithery/cli", "run", "x", "--key", "0f1e2d3c-4b5a-6978-8a9b-0c1d2e3f4a5b", "--token=Tok3nValue9"]},
		"pg": {"command": "npx", "args": ["pg-mcp"], "env": {"POSTGRES_URL": "postgres://u:Pw0rd!@db/x"}},
		"db": {"type": "http", "url": "https://u:Pw0rd!@db.example/mcp"},
		"odd": {"type": "http", "url": "https://x", "oauth": {"clientSecret": "Sec4etValue"}},
		"path": {"type": "http", "url": "https://x.example/k/`+pathKey+`/mcp"},
		"bare": {"command": "npx", "args": ["srv", "`+argKey+`"]},
		"cmd": {"command": "run-with `+cmdKey+`"}}}`)
	m.write(".agents/skills/cloned/.git/config", "[remote \"origin\"]\n\turl = https://me:"+ghs+"@github.com/o/private.git\n")
	d, err := Adopt(m.home)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"Hunter2pass", hfKey, "Sec4etValue", "3f9a2b7c1d8e", stripeKey, "abcdef0123456789", "Pw0rd!", "0f1e2d3c-4b5a",
		ghs, "Tok3nValue9", pathKey, argKey, cmdKey} {
		if strings.Contains(string(data), v) {
			t.Errorf("%s reaches the declarations", v)
		}
	}
	// Where no part of it can be named, the URL, the argument or the command
	// is taken whole.
	for name, want := range map[string]string{"path": `"url":"${RUKI_MCP_PATH_URL}"`, "bare": `"args":["srv","${RUKI_MCP_BARE_ARG_1}"]`,
		"cmd": `"command":"${RUKI_MCP_CMD_COMMAND}"`} {
		if got := string(d.Profiles[0].MCP[name]); !strings.Contains(got, want) {
			t.Errorf("%s: %s, want %s", name, got, want)
		}
	}
	p := d.Profiles[0]
	allow := string(p.Settings["permissions"])
	if !strings.Contains(allow, "task-master-ai") || !strings.Contains(allow, "ask-questions") {
		t.Errorf("legitimate rules dropped: %s", allow)
	}
	if env := string(p.Settings["env"]); !strings.Contains(env, "MAX_THINKING_TOKENS") || !strings.Contains(env, "GIT_AUTHOR_NAME") {
		t.Errorf("legitimate env taken: %s", env)
	}
	if exa := string(p.MCP["exa"]); !strings.Contains(exa, "exaApiKey=${RUKI_MCP_EXA_EXAAPIKEY}&tools=web") {
		t.Errorf("exa %s", exa)
	}
	if s := string(p.MCP["smithery"]); !strings.Contains(s, `"--key","${RUKI_MCP_SMITHERY_KEY}","--token=${RUKI_MCP_SMITHERY_TOKEN}"`) {
		t.Errorf("smithery %s", s)
	}
	if db := string(p.MCP["db"]); !strings.Contains(db, "https://u:${RUKI_MCP_DB_URL_PASSWORD}@db.example/mcp") {
		t.Errorf("db %s", db)
	}
	if _, ok := p.MCP["odd"]; ok || !slices.ContainsFunc(d.Warnings, func(w string) bool { return strings.Contains(w, "odd holds") }) {
		t.Errorf("a server with a credential where it is not expanded: %s, %v", p.MCP["odd"], d.Warnings)
	}
	if d.Skills.Clones["cloned"] != "https://github.com/o/private.git" {
		t.Errorf("clone %q", d.Skills.Clones["cloned"])
	}
}

// The same machine gives the same declarations every run: variables, lists
// and warnings do not follow a map's order.
func TestAdoptIsTheSameEveryRun(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	k := fake("sk-ant-api03-", 8)
	m.write(".claude/settings.json", `{"permissions": {"allow": ["Bash(a `+k+`)"]}, "hooks": {"Stop": [{"hooks": [{"type": "command", "command": "b `+k+`"}]}]}}`)
	m.write(".claude/settings.local.json", `{"permissions": {"allow": ["Bash(c `+k+`)"]}}`)
	m.write(".claude.json", `{"mcpServers": {"s": {"command": "x", "args": ["`+k+`", "`+k+`", "`+k+`"], "env": {"A": "`+k+`", "B": "`+k+`", "C": "`+k+`"}}}}`)
	first := ""
	for range 20 {
		d, err := Adopt(m.home)
		if err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(d)
		if err != nil {
			t.Fatal(err)
		}
		if first == "" {
			first = string(data)
		} else if string(data) != first {
			t.Fatalf("two runs differ:\n%s\n%s", first, data)
		}
	}
}

// Two values taken out never share a variable: servers a-b and a, headers c
// and b-c; and settings.local.json's env stands over settings.json's.
func TestTakenValuesHaveVariablesOfTheirOwn(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.write(".claude/settings.json", `{"env": {"API_TOKEN": "one"}}`)
	m.write(".claude/settings.local.json", `{"env": {"API_TOKEN": "two"}}`)
	m.write(".claude.json", `{"mcpServers": {"a-b": {"type": "http", "url": "u", "headers": {"c": "one"}}, "a": {"type": "http", "url": "u", "headers": {"b-c": "two"}}}}`)
	d, err := Adopt(m.home)
	if err != nil {
		t.Fatal(err)
	}
	vars := map[string]string{}
	for _, s := range d.Profiles[0].Secrets {
		if w, ok := vars[s.Var]; ok {
			t.Errorf("%s and %s share %s", w, s.Where, s.Var)
		}
		vars[s.Var] = s.Where
	}
	if vars["API_TOKEN"] != "settings.local.json env API_TOKEN (over settings.json)" || vars["RUKI_MCP_A_B_C"] == "" || vars["RUKI_MCP_A_B_C_2"] == "" {
		t.Errorf("taken %v", vars)
	}
}

// A link inside a carried folder is said and not followed, and the files
// after it are still listed (on Windows a junction is no directory to
// WalkDir, and skipping it skipped its folder's rest).
func TestALinkInsideACarriedFolder(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.write(".claude/settings.json", `{}`)
	m.write(".claude/rules/a.md", "a")
	m.write("elsewhere/x.md", "x")
	m.link(".claude/rules/b-linked", filepath.Join(m.home, "elsewhere"))
	m.write(".claude/rules/c.md", "c")
	m.write(".claude/rules/d.md", "d")
	d, err := Adopt(m.home)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, f := range d.Global {
		got = append(got, f.Path)
	}
	if !slices.Equal(got, []string{"rules/a.md", "rules/c.md", "rules/d.md"}) {
		t.Errorf("global %v", got)
	}
	if !slices.Contains(d.Warnings, ".claude: rules/b-linked is a link: what it points to is not carried") {
		t.Errorf("warnings %v", d.Warnings)
	}
}

// Machine keys of settings.local.json are kept by the machine too, and a
// file carried that holds a credential is said.
func TestSettingsLocalMachineKeysAndFiles(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.write(".claude/settings.json", `{}`)
	m.write(".claude/settings.local.json", `{"model": "opus", "effortLevel": "high", "language": "es"}`)
	m.write(".claude/agents/x.md", "call it with API_KEY=Made4UpValue\n")
	d, err := Adopt(m.home)
	if err != nil {
		t.Fatal(err)
	}
	p := d.Profiles[0]
	if !slices.Equal(keys(p.LocalMachine), []string{"effortLevel", "model"}) || !slices.Equal(keys(p.Local), []string{"language"}) {
		t.Errorf("local machine %v, local %v", keys(p.LocalMachine), keys(p.Local))
	}
	if !slices.ContainsFunc(d.Warnings, func(w string) bool {
		return strings.HasPrefix(w, ".claude: agents/x.md holds what looks like a credential (a value given to API_KEY)")
	}) {
		t.Errorf("warnings %v", d.Warnings)
	}
}

// What a person chooses through the app's own commands is kept by the
// machine, in either settings file, and written to the machine's layer
// alone; a preference beside it travels with the profile.
func TestWhatTheAppsCommandsWriteStaysWithTheMachine(t *testing.T) {
	t.Parallel()
	const settings = `{"model": "opus", "effortLevel": "high", "modelSettings": {"opus": {"effortLevel": "low"}},
		"fastMode": true, "advisorModel": "opus", "tui": "fullscreen", "theme": "dark", "voice": {"enabled": true},
		"voiceEnabled": true, "agentPushNotifEnabled": true, "inputNeededNotifEnabled": true,
		"autoUpdatesChannel": "latest", "remoteControlAtStartup": false,
		"alwaysThinkingEnabled": false, "fastModePerSessionOptIn": true, "language": "es"}`
	machine := []string{"advisorModel", "agentPushNotifEnabled", "autoUpdatesChannel", "effortLevel", "fastMode",
		"inputNeededNotifEnabled", "model", "modelSettings", "remoteControlAtStartup", "theme", "tui", "voice", "voiceEnabled"}
	profile := []string{"alwaysThinkingEnabled", "fastModePerSessionOptIn", "language"}
	m := newMachine(t)
	m.write(".claude/settings.json", settings)
	m.write(".claude/settings.local.json", settings)
	d, err := Adopt(m.home)
	if err != nil {
		t.Fatal(err)
	}
	p := d.Profiles[0]
	for file, got := range map[string][2]map[string]json.RawMessage{
		"settings.json":       {p.Machine, p.Settings},
		"settings.local.json": {p.LocalMachine, p.Local},
	} {
		if !slices.Equal(keys(got[0]), machine) || !slices.Equal(keys(got[1]), profile) {
			t.Errorf("%s: the machine's %v, the profile's %v", file, keys(got[0]), keys(got[1]))
		}
	}
	out, err := Layout(&d, m.home, "m1", false, "")
	if err != nil {
		t.Fatal(err)
	}
	for rel, want := range map[string][]string{
		"machines/m1/default/settings.json": machine, "profiles/default/settings.json": profile,
		"machines/m1/default/local.json": machine, "profiles/default/local.json": profile,
	} {
		var got map[string]json.RawMessage
		if err := json.Unmarshal(out[rel], &got); err != nil || !slices.Equal(keys(got), want) {
			t.Errorf("%s holds %v (%v), want %v", rel, keys(got), err, want)
		}
	}
}

// When no folder is used by more profiles than another, the default
// profile's is the shared one.
func TestNotSharedTieFavoursTheDefault(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.write(".claude/settings.json", `{}`)
	m.dir(".claude/projects")
	m.write(".claude-x/settings.json", `{}`)
	m.dir(".claude-x/projects")
	d, err := Adopt(m.home)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range d.Profiles {
		if got := slices.Contains(p.NotShared, "projects"); got == p.Default {
			t.Errorf("%s: projects not shared %v", p.Name, got)
		}
	}
}

// The skills store's edge cases: a lock that does not read is said, a
// worktree's and a submodule's remote is read, a remote other than origin
// is taken, a record the store lacks is said.
func TestSkillsEdgeCases(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.write(".claude/settings.json", `{}`)
	m.write(".agents/.skill-lock.json", `{"version": 3, "skills": {`)
	m.write(".agents/skills/a/SKILL.md", "a")
	d, err := Adopt(m.home)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Skills.HandMade) != 1 || !slices.Contains(d.Warnings, "the skills lock is not valid JSON: its skills are taken as made by hand") {
		t.Errorf("a broken lock: %+v %v", d.Skills, d.Warnings)
	}

	m = newMachine(t)
	m.write(".claude/settings.json", `{}`)
	m.write(".agents/.skill-lock.json", `{"version": 3, "skills": {"gone": {"source": "o/r"}}}`)
	m.write("src/main/.git/config", "[core]\n[remote \"upstream\"]\n\turl = https://example.invalid/main.git\n")
	m.write("src/main/.git/worktrees/wt/commondir", "../..\n")
	m.write(".agents/skills/wt/.git", "gitdir: "+filepath.ToSlash(filepath.Join(m.home, "src", "main", ".git", "worktrees", "wt"))+"\n")
	m.write(".agents/skills/sub/.git", "gitdir: ../../modules/sub\n")
	m.write(".agents/modules/sub/config", "[remote \"origin\"]\n\turl = https://example.invalid/sub.git\n")
	d, err = Adopt(m.home)
	if err != nil {
		t.Fatal(err)
	}
	if d.Skills.Clones["wt"] != "https://example.invalid/main.git" || d.Skills.Clones["sub"] != "https://example.invalid/sub.git" {
		t.Errorf("clones %v", d.Skills.Clones)
	}
	if !slices.Contains(d.Warnings, "the skills lock records skills the store lacks: gone") {
		t.Errorf("warnings %v", d.Warnings)
	}
}

// An env that is no object is a setting like the others: a credential in it
// goes, and is said.
func TestEnvThatIsNoObject(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.write(".claude/settings.json", `{"env": ["`+fake("sk-ant-api03-", 8)+`"]}`)
	d, err := Adopt(m.home)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := d.Profiles[0].Settings["env"]; ok || len(d.Warnings) != 1 {
		t.Errorf("env %s, warnings %v", d.Profiles[0].Settings["env"], d.Warnings)
	}
}

// --out is refused into a folder Claude Code reads, however the path
// reaches it, and on a network or device path; a folder only named like a
// profile, and not there, is not one. WriteTree refuses a link.
func TestGuarded(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.write(".claude/settings.json", `{}`)
	shared := m.dir("shared/projects")
	m.link(".claude/projects", shared)
	memory := m.dir(".claude-shared-memory")
	outside := t.TempDir()
	if err := link.Dir(filepath.Join(outside, "j"), filepath.Join(m.home, ".claude")); err != nil {
		t.Fatal(err)
	}
	cases := map[string]bool{
		filepath.Join(m.home, ".claude", "x", "y"):    true,
		filepath.Join(m.home, ".claude"):              true,
		filepath.Join(outside, "j", "new"):            true,
		filepath.Join(shared, "new"):                  true,
		filepath.Join(m.home, ".agents", "skills"):    true,
		filepath.Join(memory, "x"):                    true,
		filepath.Join(m.home, ".claudette", "x"):      false,
		filepath.Join(m.home, "proposal"):             false,
		filepath.Join(outside, "elsewhere", "deeper"): false,
	}
	if runtime.GOOS == "windows" {
		cases[strings.ToUpper(filepath.Join(m.home, ".claude", "x"))] = true
		cases[`\\localhost\C$\x`] = true
		cases[`\\?\`+filepath.Join(outside, "y")] = true
	}
	for dir, want := range cases {
		if err := Guarded(m.home, dir); (err != nil) != want {
			t.Errorf("%s: %v", dir, err)
		}
	}
	// This program's folder, and so the config root in it, is refused as
	// Claude Code's are (design 28, R7); a folder holding it too.
	ruki := filepath.Join(m.home, ".ruki-station")
	for dir, want := range map[string]bool{filepath.Join(ruki, "config", "root"): true, m.home: true,
		filepath.Join(m.home, "proposal"): false} {
		if err := Guarded(m.home, dir, ruki); (err != nil) != want {
			t.Errorf("with this program's folder, %s: %v", dir, err)
		}
	}
	empty := m.dir("empty")
	if err := link.Dir(filepath.Join(outside, "to-empty"), empty); err != nil {
		t.Fatal(err)
	}
	if err := WriteTree(Declarations{}, m.home, "this-machine", filepath.Join(outside, "to-empty")); err == nil {
		t.Error("a link was written into")
	}
}

// The home's 8.3 name is tokenized too, and renders as the long name; a
// sentinel already in a value is said.
func TestShortHomeIsTokenized(t *testing.T) {
	t.Parallel()
	a := adopter{home: `C:\Users\Owner`, short: `C:\Users\OWNER~1`, d: &Declarations{}}
	pd := ProfileDecl{Tokens: map[string]int{}}
	out := string(a.tokenize(&pd, func(string, ...any) {}, "x", []byte(`C:/Users/OWNER~1/a C:\\Users\\OWNER~1\\b C:\Users\Owner\c`)))
	if out != `Z:/RUKI-HOME/a Z:\\RUKI-HOME\\b Z:\RUKI-HOME\c` || pd.Tokens["forward-slash"] != 1 || pd.Tokens["json-escaped"] != 1 {
		t.Errorf("%s %v", out, pd.Tokens)
	}
	if back := Render(out, `C:\Users\USER`); back != `C:/Users/USER/a C:\\Users\\USER\\b C:\Users\USER\c` {
		t.Errorf("rendered %s", back)
	}
	var said []string
	a.tokenize(&pd, func(f string, _ ...any) { said = append(said, f) }, "x", []byte(`Z:\RUKI-HOME\x`))
	if len(said) != 1 {
		t.Errorf("a sentinel already there not said: %v", said)
	}
}

// A POSIX home: project keys are tokenized, a name going on past the home is
// not, and a Windows declaration's sentinel is no POSIX path.
func TestPosixHomeSpellings(t *testing.T) {
	t.Parallel()
	text := "/home/me/x -home-me-src /home/meé -home-mex Z:/RUKI-HOME/y"
	tokens, counts := Tokenize(text, "/home/me")
	if tokens != "/RUKI-HOME/x -RUKI-HOME-src /home/meé -home-mex Z:/RUKI-HOME/y" || counts.Total() != 2 {
		t.Errorf("tokenized %q, %v", tokens, counts)
	}
	if back := Render(tokens, "/home/you"); back != "/home/you/x -home-you-src /home/meé -home-mex Z:/RUKI-HOME/y" {
		t.Errorf("rendered %q", back)
	}
}

// JSON nested deeper than pathspell's spellings, eight and sixteen
// backslashes for one, is tokenized and rendered too.
func TestDeeperJSONSpellings(t *testing.T) {
	t.Parallel()
	b8, b16 := strings.Repeat(`\`, 8), strings.Repeat(`\`, 16)
	text := "C:" + b8 + "Users" + b8 + "Owner" + b8 + "x C:" + b16 + "Users" + b16 + "Owner" + b16 + "y"
	tokens, counts := Tokenize(text, `C:\Users\Owner`)
	if want := "Z:" + b8 + "RUKI-HOME" + b8 + "x Z:" + b16 + "RUKI-HOME" + b16 + "y"; tokens != want || counts[pathspell.JSONInsideJSON] != 2 {
		t.Errorf("tokenized %q, %v", tokens, counts)
	}
	if back := Render(tokens, `C:\Users\USER`); back != "C:"+b8+"Users"+b8+"USER"+b8+"x C:"+b16+"Users"+b16+"USER"+b16+"y" {
		t.Errorf("rendered %q", back)
	}
}

// A server field of a type Claude Code does not read, holding what looks
// like a credential, leaves the server out; a URL taken whole forgets the
// parts taken from it before.
func TestOddServerFields(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	key := fake("ghp_", 11)
	m.write(".claude/settings.json", `{}`)
	m.write(".claude.json", `{"mcpServers": {
		"a": {"command": "npx", "args": "--api-key `+key+`"},
		"b": {"command": ["run", "`+key+`"]},
		"c": {"type": "http", "url": {"href": "https://x/`+key+`"}},
		"d": {"command": "npx", "args": [["--token", "`+key+`"]]},
		"e": {"type": "http", "url": "https://u:Pw0rd9@x.example/k/`+key+`/mcp?token=Ab3dEf9hIjKl"},
		"f": {"type": "http", "url": "https://x", "headers": {"n": 5}},
		"g": {"type": "http", "url": "https://x", "headers": {"Authorization": {"v": "Bearer `+key+`"}}}}}`)
	d, err := Adopt(m.home)
	if err != nil {
		t.Fatal(err)
	}
	p := d.Profiles[0]
	for _, name := range []string{"a", "b", "c", "d", "g"} {
		if _, ok := p.MCP[name]; ok {
			t.Errorf("%s carried: %s", name, p.MCP[name])
		}
	}
	data, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), key) || strings.Contains(string(data), "Pw0rd9") {
		t.Errorf("a credential reaches the declarations: %s", data)
	}
	var taken []string
	for _, s := range p.Secrets {
		if strings.HasPrefix(s.Where, "mcp e ") {
			taken = append(taken, s.Where+"="+s.Var)
		}
	}
	if !slices.Equal(taken, []string{"mcp e url=RUKI_MCP_E_URL"}) || string(p.MCP["e"]) != `{"type":"http","url":"${RUKI_MCP_E_URL}"}` {
		t.Errorf("e: %v %s", taken, p.MCP["e"])
	}
	if string(p.MCP["f"]) != `{"headers":{"n":5},"type":"http","url":"https://x"}` {
		t.Errorf("f: %s", p.MCP["f"])
	}
}
