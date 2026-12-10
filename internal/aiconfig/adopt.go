package aiconfig

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/Danielrp551/ruki-station/internal/claudestate"
	"github.com/Danielrp551/ruki-station/internal/link"
	"github.com/Danielrp551/ruki-station/internal/pathspell"
)

// Sentinel is the folder that stands for a machine's home in a declaration
// (design, milestone 4, R6): every reference to the home, in every spelling
// a tool writes it (C:\Users\me, C:/Users/me, /c/Users/me as permission rules
// write it, doubled backslashes inside a string, a project key), is written
// as this folder in the same spelling, and rendering writes the machine's own
// home back the same way. A home with no backslash (Linux, macOS) stands as
// PosixSentinel.
const (
	Sentinel      = `Z:\` + sentinelName
	PosixSentinel = "/" + sentinelName
)

// sentinelName is the name in both sentinels. A value that already holds
// it, in any case, is warned of: rendering would read it as the home.
const sentinelName = "RUKI-HOME"

// mcpEnvPrefix starts the name of each variable an MCP server's secret is
// taken out to. Published declarations refer to those variables by name, and
// each machine must set them under that name.
const mcpEnvPrefix = "RUKI_MCP_"

// MachineKeys are the settings each machine keeps for itself in a profile
// (design, milestone 4, R5): what a person changes there through the app,
// as the model or the effort, would otherwise conflict on every use.
var MachineKeys = []string{"model", "effortLevel", "modelSettings", "tui", "theme", "voice", "voiceEnabled",
	"agentPushNotifEnabled", "inputNeededNotifEnabled", "autoUpdatesChannel", "remoteControlAtStartup"}

// profileFiles are the files and folders of a profile that are carried as
// files (design, milestone 4, R13); in the default profile, CLAUDE.md and
// rules/ are the global layer every profile reads (decision M4-2).
var profileFiles = []string{"CLAUDE.md", "rules", "commands", "agents", "output-styles", "workflows", "themes",
	"agent-memory", "keybindings.json"}

// neverShared are the settings adoption never proposes for the shared layer
// (R4): they widen or name what a profile may do, run, reach or log in as.
var neverShared = map[string]bool{"permissions": true, "hooks": true, "env": true, "autoMode": true,
	"enabledPlugins": true, "extraKnownMarketplaces": true, "apiKeyHelper": true, "statusLine": true, "sandbox": true,
	"enableAllProjectMcpServers": true, "enabledMcpjsonServers": true, "disabledMcpjsonServers": true,
	"allowedMcpServers": true, "deniedMcpServers": true, "awsAuthRefresh": true, "awsCredentialExport": true,
	"otelHeadersHelper": true, "forceLoginMethod": true, "forceLoginOrgUUID": true}

// Declarations are what adopt proposes from a machine's profiles.
type Declarations struct {
	// Global are the default profile's CLAUDE.md and rules/: every profile
	// reads them (decision M4-2).
	Global []File `json:"global"`
	// Shared is the shared layer, empty at adoption (R4); Candidates are the
	// keys whose value is one in every profile, which the owner may promote.
	Shared     map[string]json.RawMessage `json:"shared"`
	Candidates []string                   `json:"candidates"`
	Profiles   []ProfileDecl              `json:"profiles"`
	Skills     SkillsDecl                 `json:"skills"`
	Warnings   []string                   `json:"warnings"`
	// Blocking are what must be settled before these declarations can be
	// published (step 14c): carried as they are, they would widen what a
	// profile may do on another machine.
	Blocking []string `json:"blocking"`
}

// ProfileDecl is one profile's declarations.
type ProfileDecl struct {
	Name    string `json:"name"`
	Folder  string `json:"folder"`
	Default bool   `json:"default"`
	// Shared are the folders it links to the shared ones (M4-1); Links its
	// other top-level links, kept as they are, by the folder they point to
	// under the home.
	Shared []string          `json:"shared"`
	Links  map[string]string `json:"links"`
	// NotShared are the folders decision M4-1 shares that it does not yet
	// share with most profiles: its own, or none.
	NotShared []string `json:"notShared"`
	// Launcher is the name of the launcher Ruki would make for it (M4-5).
	Launcher string `json:"launcher"`
	// Settings is its own layer of settings.json and Machine the keys this
	// machine keeps of it (R5); Local and LocalMachine the same of its
	// settings.local.json; MCP its user-scope servers. Every reference to the
	// home is the sentinel; secrets are out.
	Settings     map[string]json.RawMessage `json:"settings"`
	Machine      map[string]json.RawMessage `json:"machine"`
	Local        map[string]json.RawMessage `json:"local"`
	LocalMachine map[string]json.RawMessage `json:"localMachine"`
	MCP          map[string]json.RawMessage `json:"mcp"`
	// Secrets are the values taken out, by where they were and the
	// environment variable a launcher sets for them (M4-6).
	Secrets []Secret `json:"secrets"`
	// Tokens counts the home references written as the sentinel, per
	// spelling.
	Tokens map[string]int `json:"tokens"`
	// Files are the profile's files carried as files.
	Files []File `json:"files"`
}

// Secret is a value taken out of a declaration.
type Secret struct {
	// Where is "settings.json env NAME", or "mcp SERVER header NAME", "mcp
	// SERVER env NAME", "mcp SERVER url parameter NAME", "mcp SERVER args
	// --flag"...; Var the environment variable that stands for it.
	Where string `json:"where"`
	Var   string `json:"var"`
}

// File is a file carried as a file, relative to its profile folder.
type File struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
}

// SkillsDecl are the skills to reinstall and to carry.
type SkillsDecl struct {
	// Locked are the skills CLI's lock entries, by name, as it records them.
	Locked map[string]json.RawMessage `json:"locked"`
	// Clones are skills that are git clones, by name, with their remote.
	Clones map[string]string `json:"clones"`
	// HandMade are the other skills of the store, carried as files; Size
	// their bytes.
	HandMade []File `json:"handMade"`
	// Left are the store's entries left out, as the account's synced
	// skills.
	Left []string `json:"left"`
}

// adopter reads one machine.
type adopter struct {
	// home is the machine's home; short its 8.3 name, when Windows gives it
	// one, which some files spell instead.
	home, short string
	d           *Declarations
}

// Adopt proposes declarations from the profiles under home. It reads, and
// writes nothing.
func Adopt(home string) (Declarations, error) {
	d := Declarations{Shared: map[string]json.RawMessage{}}
	found, err := claudestate.Profiles(home)
	if err != nil {
		return d, err
	}
	a := adopter{home: home, short: shortName(home), d: &d}
	for _, p := range found {
		pd, err := a.profile(p)
		if err != nil {
			return d, err
		}
		d.Profiles = append(d.Profiles, pd)
	}
	d.Candidates = candidates(d.Profiles)
	notShared(found, d.Profiles)
	d.Skills = a.skills()
	d.lists()
	return d, nil
}

// lists gives every list a value, so --json says [] rather than null.
func (d *Declarations) lists() {
	d.Global, d.Candidates, d.Warnings, d.Blocking = nonNil(d.Global), nonNil(d.Candidates), nonNil(d.Warnings), nonNil(d.Blocking)
	d.Skills.HandMade, d.Skills.Left = nonNil(d.Skills.HandMade), nonNil(d.Skills.Left)
	for i := range d.Profiles {
		p := &d.Profiles[i]
		p.Shared, p.NotShared, p.Secrets, p.Files = nonNil(p.Shared), nonNil(p.NotShared), nonNil(p.Secrets), nonNil(p.Files)
	}
}

func (a *adopter) profile(p claudestate.Profile) (ProfileDecl, error) {
	pd := ProfileDecl{Name: p.Name, Folder: p.Name, Default: p.Name == ".claude", Links: map[string]string{},
		Settings: map[string]json.RawMessage{}, Machine: map[string]json.RawMessage{}, Local: map[string]json.RawMessage{},
		LocalMachine: map[string]json.RawMessage{}, MCP: map[string]json.RawMessage{}, Tokens: map[string]int{}}
	warn := func(format string, args ...any) {
		a.d.Warnings = append(a.d.Warnings, p.Name+": "+fmt.Sprintf(format, args...))
	}
	pd.Launcher = "claude"
	if !pd.Default {
		pd.Launcher = "claude-" + strings.TrimPrefix(p.Name, ".claude-")
	}
	// Links: the shared ones by name, the others with their target.
	entries, err := os.ReadDir(p.ConfigDir)
	if err != nil {
		return pd, err
	}
	for _, e := range entries {
		target, linked := link.Target(filepath.Join(p.ConfigDir, e.Name()))
		if !linked {
			continue
		}
		if slices.Contains(Shared, e.Name()) {
			pd.Shared = append(pd.Shared, e.Name())
			continue
		}
		pd.Links[e.Name()] = string(a.tokenize(&pd, warn, "the link "+e.Name(), []byte(target)))
	}
	// Settings, settings.json before settings.local.json, which overrides it:
	// secrets out, the home tokenized, machine keys apart.
	for _, file := range []string{"settings.json", "settings.local.json"} {
		settings, why := readJSON(filepath.Join(p.ConfigDir, file), maxFile)
		switch {
		case why == "missing":
			continue
		case why != "":
			warn("%s does not read (%s): nothing of it is proposed", file, why)
			continue
		}
		into, machine := pd.Settings, pd.Machine
		if file == "settings.local.json" {
			into, machine = pd.Local, pd.LocalMachine
		}
		for _, k := range slices.Sorted(maps.Keys(settings)) {
			v := settings[k]
			if k == "env" && isObject(v) {
				v = pd.takeEnv(file, v)
			} else {
				// A setting other than env is never expanded: a reference
				// cannot stand for a secret in it, so the entry holding one is
				// left out, and said (found on the laptop: permission rules
				// holding a password and keys).
				kept, n, found, narrowed := dropSecrets(k, v)
				if n > 0 {
					warn("%s %s: %d values that look like a credential (%s) left out, with the entries holding them; they stay on this machine",
						file, k, n, strings.Join(found, ", "))
				}
				for _, list := range narrowed {
					a.d.Blocking = append(a.d.Blocking, fmt.Sprintf("%s: %s %s.%s: rules left out for holding what looks like a credential; "+
						"without them the profile would be allowed elsewhere what they %s: rewrite them, with no credential, before publishing",
						p.Name, file, k, list, map[string]string{"deny": "forbid", "ask": "ask about"}[list]))
				}
				if n > 0 {
					if kept == nil {
						continue
					}
					v = kept
				}
			}
			v = a.tokenize(&pd, warn, file+" "+k, v)
			if slices.Contains(MachineKeys, k) {
				machine[k] = v
				continue
			}
			into[k] = v
		}
	}
	// MCP servers: values Claude Code expands become references a launcher
	// sets.
	if state, why := readJSON(p.StateFile, maxState); why == "" {
		var servers map[string]json.RawMessage
		if v, ok := state["mcpServers"]; ok && json.Unmarshal(v, &servers) == nil {
			for _, name := range slices.Sorted(maps.Keys(servers)) {
				if raw, ok := pd.server(warn, name, servers[name]); ok {
					pd.MCP[name] = a.tokenize(&pd, warn, "the MCP server "+name, raw)
				}
			}
		}
	} else if why != "missing" {
		warn("%s does not read (%s): its MCP servers are not proposed", p.StateFile, why)
	}
	// Files carried as files.
	var mine []File
	for _, name := range profileFiles {
		path := filepath.Join(p.ConfigDir, name)
		if _, linked := link.Target(path); linked {
			continue
		}
		files, links := walkFiles(path, name)
		for _, l := range links {
			warn("%s is a link: what it points to is not carried", l)
		}
		mine = append(mine, files...)
		if pd.Default && (name == "CLAUDE.md" || name == "rules") {
			a.d.Global = append(a.d.Global, files...)
			continue
		}
		pd.Files = append(pd.Files, files...)
	}
	for _, f := range mine {
		data, err := readLimited(filepath.Join(p.ConfigDir, filepath.FromSlash(f.Path)), maxFile)
		if err != nil {
			continue
		}
		if found := secretsIn(string(data)); len(found) > 0 {
			warn("%s holds what looks like a credential (%s): carried as a file, it would travel as it is, encrypted", f.Path, strings.Join(found, ", "))
		}
		if strings.HasSuffix(strings.ToLower(f.Path), ".md") {
			for _, m := range importLine.FindAllSubmatch(data, -1) {
				warn("%s imports %s by an absolute path", f.Path, m[1])
			}
		}
	}
	slices.Sort(pd.Shared)
	slices.SortFunc(pd.Secrets, func(a, b Secret) int { return strings.Compare(a.Where, b.Where) })
	return pd, nil
}

func isObject(v json.RawMessage) bool {
	t := bytes.TrimSpace(v)
	return len(t) > 0 && t[0] == '{'
}

// tokenize writes every reference to the home in v as the sentinel, in the
// spelling it had, and counts them; the home's 8.3 name, when Windows gives
// it one, is written as the sentinel too, which renders as the long name.
func (a *adopter) tokenize(pd *ProfileDecl, warn func(string, ...any), where string, v []byte) json.RawMessage {
	if bytes.Contains(bytes.ToUpper(v), []byte(sentinelName)) {
		warn("%s already holds %s, which rendering would read as the home", where, sentinelName)
	}
	// The short name first: '~' ends a folder's name for pathspell, so the
	// long name, were it the short one's stem, would claim part of it.
	out, counts := string(v), pathspell.Counts{}
	if a.short != "" && !strings.EqualFold(a.short, a.home) {
		out, counts = Tokenize(out, a.short)
	}
	out, more := Tokenize(out, a.home)
	for i := range counts {
		counts[i] += more[i]
	}
	for i, n := range counts {
		if n > 0 {
			pd.Tokens[pathspell.Spelling(i).String()] += n
		}
	}
	return json.RawMessage(out)
}

// Tokenize writes every reference to home in text as the sentinel.
func Tokenize(text, home string) (string, pathspell.Counts) {
	if !strings.Contains(home, `\`) {
		return posixRewrite(text, home, PosixSentinel)
	}
	out, counts := pathspell.Rewrite(text, home, Sentinel)
	out, deeper := pathspell.Rewrite(out, deepen(home), deepen(Sentinel))
	counts[pathspell.JSONInsideJSON] += deeper.Total()
	return out, counts
}

// deepen writes a Windows path as JSON inside JSON writes it, four
// backslashes for one. pathspell's spellings of that are the deeper
// nestings, eight and sixteen backslashes, which a permission rule holding a
// command's JSON inside a JSON string has (found on the laptop); they count
// as json-inside-json.
func deepen(path string) string { return strings.ReplaceAll(path, `\`, `\\\\`) }

// Render writes home back where text has the sentinel: Tokenize's inverse,
// in each reference's spelling.
func Render(text, home string) string {
	if !strings.Contains(home, `\`) {
		out, _ := posixRewrite(text, PosixSentinel, home)
		return out
	}
	out, _ := pathspell.Rewrite(text, Sentinel, home)
	out, _ = pathspell.Rewrite(out, deepen(Sentinel), deepen(home))
	return out
}

// posixRewrite replaces the folder from by the folder to, for a home with no
// drive and no backslash: as a path (forward slashes) and as a Claude Code
// project key (-home-me).
func posixRewrite(text, from, to string) (string, pathspell.Counts) {
	var counts pathspell.Counts
	text, counts[pathspell.ForwardSlash] = posixReplace(text, from, to, false)
	text, counts[pathspell.ClaudeKey] = posixReplace(text, pathspell.ProjectKey(from), pathspell.ProjectKey(to), true)
	return text, counts
}

// posixReplace replaces from by to where it begins and ends a folder's name.
// A match right after a drive (Z:/RUKI-HOME, the Windows sentinel's
// forward-slash spelling) is not a POSIX path.
func posixReplace(text, from, to string, key bool) (string, int) {
	n := 0
	var b strings.Builder
	for i := 0; ; {
		j := strings.Index(text[i:], from)
		if j < 0 {
			b.WriteString(text[i:])
			break
		}
		start, end := i+j, i+j+len(from)
		before := start == 0 || !nameByte(text[start-1]) && !afterDrive(text, start)
		after := end == len(text) || !nameByte(text[end]) || key && text[end] == '-'
		b.WriteString(text[i:start])
		if before && after {
			b.WriteString(to)
			n++
		} else {
			b.WriteString(from)
		}
		i = end
	}
	return b.String(), n
}

// afterDrive tells whether text has a drive (a letter and a colon, after no
// name) right before i.
func afterDrive(text string, i int) bool {
	if i < 2 || text[i-1] != ':' {
		return false
	}
	c := text[i-2]
	letter := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
	return letter && (i == 2 || !nameByte(text[i-3]))
}

// nameByte tells whether c can be part of a folder's name; the bytes of a
// multibyte UTF-8 character can.
func nameByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-' || c == '.' || c >= 0x80
}

// takeEnv takes out of a settings env the variables named as secrets, or
// whose value looks like one: settings env values are literal, so a launcher
// sets them instead (M4-6). settings.local.json's value overrides
// settings.json's, and so its secret stands for both.
func (pd *ProfileDecl) takeEnv(file string, v json.RawMessage) json.RawMessage {
	var env map[string]json.RawMessage
	if json.Unmarshal(v, &env) != nil {
		return v
	}
	for _, name := range slices.Sorted(maps.Keys(env)) {
		text := string(env[name])
		var s string
		if json.Unmarshal(env[name], &s) == nil {
			text = s
		}
		if !secretKey(name) && !looksSecret(text) {
			continue
		}
		delete(env, name)
		where := file + " env " + name
		if i := slices.IndexFunc(pd.Secrets, func(s Secret) bool { return s.Var == name }); i >= 0 {
			pd.Secrets[i].Where = where + " (over settings.json)"
			continue
		}
		pd.Secrets = append(pd.Secrets, Secret{Where: where, Var: name})
	}
	return canonical(env)
}

// secret records a value taken out of an MCP server and gives the reference
// that stands for it. Variables are named after the server and the field;
// two that would share a name (servers a-b and a, headers c and b-c) are told
// apart by a number, in the order the servers and fields are read, which is
// fixed.
func (pd *ProfileDecl) secret(where, name string) string {
	name = envName(name)
	taken := func(v string) bool { return slices.ContainsFunc(pd.Secrets, func(s Secret) bool { return s.Var == v }) }
	v := name
	for n := 2; taken(v); n++ {
		v = name + "_" + strconv.Itoa(n)
	}
	pd.Secrets = append(pd.Secrets, Secret{Where: where, Var: v})
	return "${" + v + "}"
}

// server takes the secrets out of one user-scope MCP server. Claude Code
// expands ${VAR} in a server's command, args, env, url and headers, so a
// secret there becomes a reference; a secret in any other field, or in one
// of those of a type Claude Code does not read (args as a string, a command
// as a list), cannot, and leaves the server out.
func (pd *ProfileDecl) server(warn func(string, ...any), name string, raw json.RawMessage) (json.RawMessage, bool) {
	x, err := decode(raw)
	s, isMap := x.(map[string]any)
	if err != nil || !isMap {
		if looksSecret(string(raw)) {
			warn("the MCP server %s is not an object and holds what looks like a credential: it is left out", name)
			return nil, false
		}
		return raw, true
	}
	prefix := mcpEnvPrefix + name + "_"
	where := "mcp " + name + " "
	for _, field := range slices.Sorted(maps.Keys(s)) {
		handled := false
		switch field {
		case "headers", "env":
			if m, ok := s[field].(map[string]any); ok {
				handled = true
				for _, k := range slices.Sorted(maps.Keys(m)) {
					v, ok := m[k].(string)
					if !ok {
						handled = handled && !looksSecret(string(canonical(m[k])))
						continue
					}
					if onlyReferences(v) || field == "env" && !secretKey(k) && !looksSecret(v) {
						continue
					}
					// Every header is taken: headers carry the credentials.
					m[k] = pd.secret(where+strings.TrimSuffix(field, "s")+" "+k, prefix+k)
				}
			}
		case "url":
			if u, ok := s[field].(string); ok {
				handled = true
				s[field] = pd.cleanURL(where+"url", prefix, u)
			}
		case "args":
			if args, ok := s[field].([]any); ok {
				handled = pd.cleanArgs(where+"args", prefix, args)
			}
		case "command":
			if c, ok := s[field].(string); ok {
				handled = true
				if looksSecret(c) {
					s[field] = pd.secret(where+"command", prefix+"COMMAND")
				}
			}
		}
		if handled {
			continue
		}
		if found := secretsIn(string(canonical(s[field]))); len(found) > 0 {
			warn("the MCP server %s holds what looks like a credential (%s) in %s, where Claude Code expands no reference: it is left out",
				name, strings.Join(found, ", "), field)
			return nil, false
		}
	}
	return canonical(s), true
}

// cleanURL takes a server's URL's password and secret parameters out; a URL
// that still looks secret is taken whole, and the parts taken before are
// forgotten.
func (pd *ProfileDecl) cleanURL(where, prefix, u string) string {
	before := len(pd.Secrets)
	if m := uriPassword.FindStringSubmatchIndex(u); len(m) == 4 && literal(u[m[2]:m[3]]) {
		u = u[:m[2]] + pd.secret(where+" password", prefix+"URL_PASSWORD") + u[m[3]:]
	}
	u = param.ReplaceAllStringFunc(u, func(p string) string {
		m := param.FindStringSubmatch(p)
		if !secretKey(m[1]) || !literal(m[2]) {
			return p
		}
		return p[:1] + m[1] + "=" + pd.secret(where+" parameter "+m[1], prefix+m[1])
	})
	if looksSecret(u) {
		pd.Secrets = pd.Secrets[:before]
		return pd.secret(where, prefix+"URL")
	}
	return u
}

// cleanArgs takes the secrets out of a server's arguments: the value after a
// secret's flag (--api-key value, --api-key=value) and any argument that looks
// like a secret. An argument that is no string is not read by Claude Code;
// holding what looks like a secret, it says the arguments cannot be cleaned.
func (pd *ProfileDecl) cleanArgs(where, prefix string, args []any) bool {
	for i, x := range args {
		arg, ok := x.(string)
		if !ok {
			if looksSecret(string(canonical(x))) {
				return false
			}
			continue
		}
		if onlyReferences(arg) {
			continue
		}
		if i > 0 {
			if prev, ok := args[i-1].(string); ok && strings.HasPrefix(prev, "-") && !strings.Contains(prev, "=") {
				flag := strings.TrimLeft(prev, "-")
				if secretKey(flag) && literal(arg) && !strings.HasPrefix(arg, "-") {
					args[i] = pd.secret(where+" "+prev, prefix+flag)
					continue
				}
			}
		}
		if flag, value, ok := strings.Cut(arg, "="); ok && strings.HasPrefix(flag, "-") {
			if name := strings.TrimLeft(flag, "-"); secretKey(name) && literal(value) {
				args[i] = flag + "=" + pd.secret(where+" "+flag, prefix+name)
				continue
			}
		}
		if looksSecret(arg) {
			args[i] = pd.secret(where+" "+strconv.Itoa(i), prefix+"ARG_"+strconv.Itoa(i))
		}
	}
	return true
}

// dropSecrets leaves out of a setting's value what holds what looks like a
// credential: a setting never expands a reference. A setting is one entry,
// and goes whole, but for those made of entries: a permission rule goes
// alone, a hook alone and with it the matcher it leaves with no hook, a
// marketplace by its name. It says how many strings looked like a
// credential and how; kept is nil when nothing of the setting is left, and
// narrowed names the permission lists that lost a rule which forbids or asks
// (deny, ask): leaving one out widens what the profile may do elsewhere.
func dropSecrets(key string, v json.RawMessage) (kept json.RawMessage, n int, found, narrowed []string) {
	x, err := decode(v)
	if err != nil {
		return v, 0, nil, nil
	}
	// holds counts every string in x that looks like a credential.
	var holds func(x any) bool
	holds = func(x any) bool {
		h := false
		switch t := x.(type) {
		case string:
			f := secretsIn(t)
			if len(f) == 0 {
				return false
			}
			n++
			for _, s := range f {
				if !slices.Contains(found, s) {
					found = append(found, s)
				}
			}
			return true
		case map[string]any:
			for _, k := range slices.Sorted(maps.Keys(t)) {
				h = holds(t[k]) || h
			}
		case []any:
			for _, e := range t {
				h = holds(e) || h
			}
		}
		return h
	}
	out := x
	m, isMap := x.(map[string]any)
	switch {
	case key == "permissions" && isMap:
		for _, list := range slices.Sorted(maps.Keys(m)) {
			rules, ok := m[list].([]any)
			if !ok {
				if holds(m[list]) {
					delete(m, list)
				}
				continue
			}
			left := make([]any, 0, len(rules))
			for _, r := range rules {
				if !holds(r) {
					left = append(left, r)
				} else if (list == "deny" || list == "ask") && !slices.Contains(narrowed, list) {
					narrowed = append(narrowed, list)
				}
			}
			m[list] = left
		}
	case key == "hooks" && isMap:
		for _, event := range slices.Sorted(maps.Keys(m)) {
			groups, ok := m[event].([]any)
			if !ok {
				if holds(m[event]) {
					delete(m, event)
				}
				continue
			}
			left := make([]any, 0, len(groups))
			for _, g := range groups {
				gm, isGroup := g.(map[string]any)
				hooks, isList := gm["hooks"].([]any)
				if !isGroup || !isList {
					if !holds(g) {
						left = append(left, g)
					}
					continue
				}
				rest := false
				for _, f := range slices.Sorted(maps.Keys(gm)) {
					if f != "hooks" {
						rest = holds(gm[f]) || rest
					}
				}
				kept := make([]any, 0, len(hooks))
				for _, h := range hooks {
					if !holds(h) {
						kept = append(kept, h)
					}
				}
				if rest || len(kept) == 0 && len(hooks) > 0 {
					continue
				}
				gm["hooks"] = kept
				left = append(left, gm)
			}
			m[event] = left
		}
	case key == "extraKnownMarketplaces" && isMap:
		for _, name := range slices.Sorted(maps.Keys(m)) {
			if holds(m[name]) {
				delete(m, name)
			}
		}
		if len(m) == 0 {
			out = nil
		}
	default:
		if holds(x) {
			out = nil
		}
	}
	if n == 0 {
		return v, 0, nil, nil
	}
	slices.Sort(found)
	if out == nil {
		return nil, n, found, narrowed
	}
	return canonical(out), n, found, narrowed
}

// decode reads JSON keeping numbers as they are written.
func decode(v json.RawMessage) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(v))
	dec.UseNumber()
	var x any
	err := dec.Decode(&x)
	return x, err
}

// envName makes an environment variable's name: upper case letters, digits
// and underscores.
func envName(s string) string {
	b := []byte(strings.ToUpper(s))
	for i, c := range b {
		if (c < 'A' || c > 'Z') && (c < '0' || c > '9') {
			b[i] = '_'
		}
	}
	return string(b)
}

// canonical encodes v with its keys sorted, as declarations are kept.
// '&', '<' and '>' are kept as they are: a URL's parameters read as written.
func canonical(v any) json.RawMessage {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n"))
}

// Encode writes v as indented JSON, '&', '<' and '>' kept as they are, as
// declarations are shown and written.
func Encode(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// walkFiles lists the regular files at path, a file or a folder, relative
// to its profile, and the links inside it, which are not followed.
func walkFiles(path, rel string) (files []File, links []string) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, nil
	}
	if info.Mode().IsRegular() {
		return []File{{Path: filepath.ToSlash(rel), Size: info.Size()}}, nil
	}
	if !info.IsDir() {
		return nil, nil
	}
	_ = filepath.WalkDir(path, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return nil //nolint:nilerr // a file that does not read is not listed
		}
		r, _ := filepath.Rel(path, p)
		name := filepath.ToSlash(filepath.Join(rel, r))
		if _, linked := link.Target(p); linked && p != path || e.Type()&fs.ModeSymlink != 0 {
			// A junction is no directory to WalkDir, which does not enter
			// it; SkipDir here would skip the rest of its folder.
			links = append(links, name)
			return nil
		}
		if i, err := e.Info(); err == nil && i.Mode().IsRegular() {
			files = append(files, File{Path: name, Size: i.Size()})
		}
		return nil
	})
	return files, links
}

// importLine matches an @ import of an absolute path in a CLAUDE.md or rule.
var importLine = regexp.MustCompile(`(?m)(?:^|\s)@((?:[A-Za-z]:[\\/]|/)[^\s]+)`)

// candidates are the keys of the profile layer whose value is the same in
// every profile, apart from those that widen or name what a profile may do.
func candidates(profiles []ProfileDecl) []string {
	if len(profiles) < 2 {
		return nil
	}
	var out []string
	for k, v := range profiles[0].Settings {
		if neverShared[k] {
			continue
		}
		same := true
		for _, p := range profiles[1:] {
			if w, ok := p.Settings[k]; !ok || !jsonEqual(v, w) {
				same = false
				break
			}
		}
		if same {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}

func jsonEqual(a, b json.RawMessage) bool {
	x, errX := decode(a)
	y, errY := decode(b)
	if errX != nil || errY != nil {
		return bytes.Equal(a, b)
	}
	return bytes.Equal(canonical(x), canonical(y))
}

// skills reads the skills store: the lock's entries to reinstall, git clones
// by their remote, the others as files, the account's synced skills left out.
func (a *adopter) skills() SkillsDecl {
	out := SkillsDecl{Locked: map[string]json.RawMessage{}, Clones: map[string]string{}}
	warn := func(format string, args ...any) { a.d.Warnings = append(a.d.Warnings, fmt.Sprintf(format, args...)) }
	data, err := readLimited(filepath.Join(a.home, ".agents", ".skill-lock.json"), maxFile)
	var lock skillLock
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		warn("the skills lock does not read (%v): its skills are taken as made by hand", err)
	case json.Unmarshal(data, &lock) != nil:
		warn("the skills lock is not valid JSON: its skills are taken as made by hand")
	}
	for _, name := range slices.Sorted(maps.Keys(lock.Skills)) {
		if found := secretsIn(string(lock.Skills[name])); len(found) > 0 {
			warn("the skills lock's record of %s holds what looks like a credential (%s): it is left out of the lock", name, strings.Join(found, ", "))
			continue
		}
		out.Locked[name] = lock.Skills[name]
	}
	store := filepath.Join(a.home, ".agents", "skills")
	entries, err := os.ReadDir(store)
	if err != nil {
		return out
	}
	present := map[string]bool{}
	for _, e := range entries {
		name := e.Name()
		present[name] = true
		if _, ok := out.Locked[name]; ok {
			continue
		}
		if strings.EqualFold(name, "synced") {
			out.Left = append(out.Left, name)
			continue
		}
		dir := filepath.Join(store, name)
		if remote := gitRemote(dir); remote != "" {
			clean, changed := cleanRemote(remote)
			switch {
			case looksSecret(clean):
				warn("the skill %s is a clone whose remote holds what looks like a credential: it is left out", name)
				continue
			case changed:
				warn("the skill %s is a clone whose remote names a user or a credential: it is left out of the remote", name)
			}
			out.Clones[name] = clean
			continue
		}
		var size int64
		files, _ := walkFiles(dir, name)
		for _, f := range files {
			size += f.Size
		}
		out.HandMade = append(out.HandMade, File{Path: name, Size: size})
	}
	var missing []string
	for name := range out.Locked {
		if !present[name] {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		slices.Sort(missing)
		warn("the skills lock records skills the store lacks: %s", strings.Join(missing, ", "))
	}
	return out
}

// gitRemote reads a clone's remote, origin or else the first, from its git
// config, without git. A worktree's or a submodule's .git is a file naming
// its git folder; a worktree's config is its main clone's.
func gitRemote(dir string) string {
	gitDir := filepath.Join(dir, ".git")
	info, err := os.Lstat(gitDir)
	if err != nil {
		return ""
	}
	if info.Mode().IsRegular() {
		data, err := readLimited(gitDir, 4096)
		if err != nil {
			return ""
		}
		rest, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir:")
		if !ok {
			return ""
		}
		gitDir = filepath.FromSlash(strings.TrimSpace(rest))
		if !filepath.IsAbs(gitDir) {
			gitDir = filepath.Join(dir, gitDir)
		}
	}
	config := filepath.Join(gitDir, "config")
	if data, err := readLimited(filepath.Join(gitDir, "commondir"), 4096); err == nil {
		common := filepath.FromSlash(strings.TrimSpace(string(data)))
		if !filepath.IsAbs(common) {
			common = filepath.Join(gitDir, common)
		}
		config = filepath.Join(common, "config")
	}
	data, err := readLimited(config, 1<<20)
	if err != nil {
		return ""
	}
	section, first := "", ""
	for _, line := range strings.Split(string(data), "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "[") {
			section = t
			continue
		}
		key, v, ok := strings.Cut(t, "=")
		if !ok || strings.TrimSpace(key) != "url" || !strings.HasPrefix(section, "[remote ") {
			continue
		}
		v = strings.TrimSpace(v)
		if section == `[remote "origin"]` {
			return v
		}
		if first == "" {
			first = v
		}
	}
	return first
}

// cleanRemote leaves the user and password out of an http remote, which a
// clone made with a token carries.
func cleanRemote(remote string) (string, bool) {
	u, err := url.Parse(remote)
	if err != nil || u.User == nil || u.Scheme != "http" && u.Scheme != "https" {
		return remote, false
	}
	u.User = nil
	return u.String(), true
}

// WriteTree writes the declarations into dir, a folder that does not exist
// yet or is empty, as the files a person reads: one folder per profile with
// its layers, its MCP servers, the names of its secrets and its files; the
// shared layer; the global files; the skills. Secrets' values are never in d.
// The files are written into a new folder beside dir, which then takes its
// place, so a failure leaves dir as it was.
//
// It writes the config root's layout of d (Layout), as adoption would
// publish it, with this machine's layers under machines/<machine>/, and
// beside it, under proposal/, what is not published: the candidates for the
// shared layer, the warnings, what blocks, and the skills made by hand.
func WriteTree(d Declarations, home, machine, dir string) (err error) {
	// A trailing separator would put the new folder inside dir.
	dir = filepath.Clean(dir)
	// A link would be replaced by the folder written: refused.
	if _, linked := link.Target(dir); linked {
		return fmt.Errorf("aiconfig: %s is a link", dir)
	}
	entries, err := os.ReadDir(dir)
	switch {
	case err == nil && len(entries) > 0:
		return fmt.Errorf("aiconfig: %s is not empty", dir)
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(filepath.Dir(dir), filepath.Base(dir)+".partial-")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(tmp)
		}
	}()
	put := func(rel string, v any) error {
		path := filepath.Join(tmp, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		var b bytes.Buffer
		if err := Encode(&b, v); err != nil {
			return err
		}
		return os.WriteFile(path, b.Bytes(), 0o600)
	}
	layout, err := Layout(&d, home, machine, false, "")
	if err != nil {
		return err
	}
	// Judged by Layout before, as the preview is, it says each once.
	var seen []string
	for _, b := range d.Blocking {
		if !slices.Contains(seen, b) {
			seen = append(seen, b)
		}
	}
	d.Blocking = seen
	for rel, data := range layout {
		path := filepath.Join(tmp, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			return err
		}
	}
	type entry struct {
		rel string
		v   any
	}
	for _, w := range []entry{
		{"proposal/candidates.json", nonNil(d.Candidates)},
		{"proposal/warnings.json", nonNil(d.Warnings)},
		{"proposal/blocking.json", nonNil(d.Blocking)},
		{"proposal/skills-hand-made.json", nonNil(d.Skills.HandMade)},
	} {
		if err := put(w.rel, w.v); err != nil {
			return err
		}
	}
	if err := os.Remove(dir); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return os.Rename(tmp, dir)
}

// nonNil gives an empty list for none, so a file says [] rather than null.
func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// notShared says, for each profile, the folders of Shared it does not share
// with most profiles: the folder most profiles use is the shared one, and on
// a tie the default profile's.
func notShared(found []claudestate.Profile, decls []ProfileDecl) {
	for _, name := range Shared {
		real := make([]string, len(found))
		count := map[string]int{}
		def := ""
		for i, p := range found {
			if r, err := claudestate.RealPath(filepath.Join(p.ConfigDir, name)); err == nil {
				real[i] = filepath.Clean(r)
				count[real[i]]++
				if decls[i].Default {
					def = real[i]
				}
			}
		}
		most := ""
		for _, folder := range slices.Sorted(maps.Keys(count)) {
			if count[folder] > count[most] || count[folder] == count[most] && folder == def {
				most = folder
			}
		}
		for i := range decls {
			if real[i] == "" || real[i] != most {
				decls[i].NotShared = append(decls[i].NotShared, name)
			}
		}
	}
}

// Guarded says why dir, a folder that may not exist yet, is no place for a
// proposal, or nil: it is inside a folder Claude Code reads (a profile, a
// folder a profile links to, any folder of the home named .claude..., as the
// memory folder projects link to, or the skills store), or it is a network
// or device path, which resolves to no local folder to compare. Paths are
// compared as the file system resolves them, through links, junctions and
// short names.
//
// also are other folders refused the same way, as this program's own, whose
// config root a proposal must never be written into (design 28, R7).
func Guarded(home, dir string, also ...string) error {
	real := resolve(dir)
	for _, p := range []string{dir, real} {
		if strings.HasPrefix(p, `\\`) || strings.HasPrefix(p, "//") {
			return fmt.Errorf("%s is a network or device path", dir)
		}
	}
	var guarded []string
	if entries, err := os.ReadDir(home); err == nil {
		for _, e := range entries {
			if strings.HasPrefix(strings.ToLower(e.Name()), ".claude") {
				guarded = append(guarded, filepath.Join(home, e.Name()))
			}
		}
	}
	if profiles, err := claudestate.Profiles(home); err == nil {
		for _, p := range profiles {
			guarded = append(guarded, p.ConfigDir)
			if entries, err := os.ReadDir(p.ConfigDir); err == nil {
				for _, e := range entries {
					if _, linked := link.Target(filepath.Join(p.ConfigDir, e.Name())); linked {
						guarded = append(guarded, filepath.Join(p.ConfigDir, e.Name()))
					}
				}
			}
		}
	}
	guarded = append(guarded, filepath.Join(home, ".agents"))
	for _, a := range also {
		if within(real, resolve(a)) || within(resolve(a), real) {
			return fmt.Errorf("%s and %s, this program's, hold one another", dir, a)
		}
	}
	for _, g := range guarded {
		// A guarded folder not made yet is guarded where it would be.
		if within(real, resolve(g)) {
			return fmt.Errorf("%s is in %s, which Claude Code reads", dir, g)
		}
	}
	return nil
}

// resolve gives the real path of a folder that may not exist yet: its
// nearest existing parent's, with the rest of the path after it.
func resolve(dir string) string {
	rest := ""
	for p := filepath.Clean(dir); ; {
		if r, err := claudestate.RealPath(p); err == nil {
			return filepath.Join(r, rest)
		}
		parent := filepath.Dir(p)
		if parent == p {
			return filepath.Clean(dir)
		}
		rest = filepath.Join(filepath.Base(p), rest)
		p = parent
	}
}

// within tells whether path is folder or inside it, letter case aside.
func within(path, folder string) bool {
	path, folder = filepath.Clean(path), filepath.Clean(folder)
	if strings.EqualFold(path, folder) {
		return true
	}
	return len(path) > len(folder) && strings.EqualFold(path[:len(folder)], folder) &&
		(path[len(folder)] == filepath.Separator || strings.HasSuffix(folder, string(filepath.Separator)))
}
