package aiconfig

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"github.com/Danielrp551/ruki-station/internal/workspace"
)

// What apply captures of a profile's settings is published with nobody
// reading it first (design 35, D14e-10), where adoption's proposal is read by
// a person. So what looks like a credential is judged here by adoption's
// rules and by more, which lean further to secrecy (S3): a value taken for a
// secret by mistake waits on its machine until the owner says it is none,
// once; a secret taken for a value is published for good. Adoption's own
// rules stay as they are: what they let through is declared already, and is
// not judged again here.

var (
	// hexKey, commitOrID and base32Key are credentials' shapes that are also
	// a digest's, a commit's, an id's: taken only where a name that says none
	// of those is given one.
	hexKey     = regexp.MustCompile(`^(?:[0-9a-f]{32,}|[0-9A-F]{32,})$`)
	commitOrID = regexp.MustCompile(`^(?i:[0-9a-f]{40}|[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})$`)
	base32Key  = regexp.MustCompile(`^[A-Z2-7]{16,}=*$`)
	// base64Run is a run of standard base64, which longRun cuts at each '+'
	// and '/'.
	base64Run = regexp.MustCompile(`[A-Za-z0-9+/]{32,}={0,2}`)
	// uriToken is a URL's userinfo with no password: https://<token>@host,
	// as a code host takes a token.
	uriToken = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://([^/\s:@"'<>]{16,})@`)
	// hexPrefixed are keys known by a prefix, the rest of them hex, beside
	// those adoption knows.
	hexPrefixed = regexp.MustCompile(`\b(?:shp(?:at|ca|pa|ss)_[0-9a-f]{32}|do[opr]_v1_[0-9a-f]{64}|sbp_[0-9a-f]{40}|fc-[0-9a-f]{32}|tvly-[A-Za-z0-9-]{20,}|lin_api_[A-Za-z0-9]{32,}|glsa_[A-Za-z0-9]{32}_[0-9a-f]{8}|nvapi-[A-Za-z0-9_-]{32,}|xai-[A-Za-z0-9]{32,})`)
	// commandPasswords are the options of common tools that take a password
	// with no secret's name, beside those adoption knows.
	commandPasswords = []*regexp.Regexp{
		regexp.MustCompile(`\bdocker\s+login\b[^|;&\n]*?\s-p[ \t=]+["']?([^\s"']+)`),
		regexp.MustCompile(`\bcurl\b[^|;&\n]*?\s(?:-u|--user)[ \t]+["']?([0-9A-Za-z_-]{16,}):["'\s]`),
		regexp.MustCompile(`\bhtpasswd\b[^|;&\n]*?\s-[A-Za-z]*b[A-Za-z]*\s+\S+\s+\S+\s+["']?([^\s"')]+)`),
		regexp.MustCompile(`(?:^|[\s"'])pass:([^\s"')]+)`),
		regexp.MustCompile(`\becho\s+(?:-n\s+)?["']?([^\s"'|]{8,})["']?\s*\|[^|;&\n]*--password-stdin`),
	}
)

// settingWords are the words that make a name with a secret's word in it a
// switch's or a size's, when what it is given is one:
// CLAUDE_CODE_SKIP_BEDROCK_AUTH=1, API_KEY_HELPER_TTL_MS=3600000. programWords,
// last in a name, make it a program's or a socket's, when it is given a path:
// SSH_AUTH_SOCK=/tmp/agent.sock.
var (
	settingWords = map[string]bool{"SKIP": true, "DISABLE": true, "ENABLE": true, "USE": true, "TTL": true, "MS": true,
		"SECONDS": true, "MINUTES": true, "HOURS": true, "DAYS": true, "INTERVAL": true, "DEBOUNCE": true, "MAX": true, "MIN": true}
	programWords = map[string]bool{"SOCK": true, "HELPER": true}
	switchOrSize = regexp.MustCompile(`^(?i:true|false|yes|no|on|off|\d{1,9})$`)
	aPath        = regexp.MustCompile(`^(?:~|\.{0,2}[/\\]|[A-Za-z]:[/\\])`)
	// aFile is an object's name in a store (aws s3api get-object --key a/b.txt).
	aFile = regexp.MustCompile(`^[\w.-]+(?:/[\w.-]+)*/[\w-]+\.[a-z][a-z0-9]{1,4}$`)
)

// notKeyWords are the words that make a name one of a commit, a digest, an
// id, a version or a thing an id names, whose value is written as a key is
// and is none. A name ending in one of notSecretLast (ID, NAME, PATH...) is
// none either.
var notKeyWords = map[string]bool{"SHA": true, "SHA1": true, "SHA256": true, "SHA512": true, "MD5": true, "HASH": true,
	"DIGEST": true, "CHECKSUM": true, "FINGERPRINT": true, "THUMBPRINT": true, "ETAG": true, "COMMIT": true, "REV": true,
	"REVISION": true, "REF": true, "BASE": true, "HEAD": true, "ONTO": true, "PARENT": true, "OID": true, "TAG": true, "VERSION": true,
	"UUID": true, "GUID": true, "ID": true, "IDS": true, "RESUME": true, "SESSION": true, "EXPECTED": true, "EDIT": true,
	"SUBSCRIPTION": true, "TENANT": true, "PROJECT": true, "SERVICE": true, "DATABASE": true, "IMAGE": true, "CONTAINER": true,
	"ACCOUNT": true, "APP": true, "BUILD": true, "RUN": true, "JOB": true, "TASK": true, "TRACE": true, "REQUEST": true}

// aSetting tells whether what is given to a name with a secret's word in it
// is a setting all the same: the name says which, and the value is one.
func aSetting(name, value string) bool {
	words, value := nameWords(name), strings.Trim(value, `"'`)
	switch {
	case len(words) == 0 || passwordName(name):
		return false
	case switchOrSize.MatchString(value):
		return slices.ContainsFunc(words, func(w string) bool { return settingWords[w] })
	case aPath.MatchString(value):
		return programWords[words[len(words)-1]]
	}
	return len(words) == 1 && words[0] == "KEY" && aFile.MatchString(value)
}

// settingsOnly tells whether all that text gives to name is a setting.
func settingsOnly(text, name string) bool {
	given := 0
	for _, re := range []*regexp.Regexp{nameSep, flagSep} {
		for _, m := range re.FindAllStringSubmatchIndex(text, -1) {
			if strings.TrimLeft(text[m[2]:m[3]], "-") != strings.TrimLeft(name, "-") {
				continue
			}
			if given++; !aSetting(name, valueAt(text, m[1])) {
				return false
			}
		}
	}
	return given > 0
}

// namesAKey tells whether name may be a key's: not one of a digest's, an
// id's, a commit's.
func namesAKey(name string) bool {
	words := nameWords(name)
	if len(words) == 0 || notSecretLast[words[len(words)-1]] {
		return false
	}
	return !slices.ContainsFunc(words, func(w string) bool { return notKeyWords[w] })
}

// variableOrHeader tells whether a name is written as an env variable's or a
// header's (MY_THING, X-Thing), which take a key more often than a commit or
// an id.
func variableOrHeader(name string) bool {
	return envStyle.MatchString(name) || strings.Contains(name, "-") && name != strings.ToLower(name)
}

// opaque tells a value written as a key may be, with no letter case mixed:
// hex, base32, and, given to a variable or a header, a commit or an id. A
// run of a few characters repeated is none.
func opaque(name, v string) bool {
	v = strings.Trim(v, `"'`)
	switch {
	case commitOrID.MatchString(v):
		if !variableOrHeader(name) {
			return false
		}
	case hexKey.MatchString(v):
	case base32Key.MatchString(v) && strings.ContainsAny(v, "234567") && strings.ContainsAny(v, "ABCDEFGHIJKLMNOPQRSTUVWXYZ"):
	default:
		return false
	}
	distinct := map[rune]bool{}
	for _, r := range v {
		distinct[r] = true
	}
	return len(distinct) >= 8
}

// base64Key tells a run of standard base64 that may be a key from a path,
// which is one too: of its parts between '/' and '+', those that mix both
// letter cases and digits throughout, as a random one does and a folder's
// name, a word or a hash in hex does not, make 24 characters or more.
// Measured (design 35, S3): without the parts, one command in seven of a
// day's work was taken for a key, for its paths.
func base64Key(run string) bool {
	mixed := 0
	for _, part := range strings.FieldsFunc(run, func(r rune) bool { return r == '/' || r == '+' || r == '=' }) {
		upper, lower, digit, changes, last := false, false, false, 0, 0
		for _, c := range part {
			class := 0
			switch {
			case c >= 'A' && c <= 'Z':
				upper, class = true, 1
			case c >= 'a' && c <= 'z':
				lower, class = true, 2
			default:
				digit, class = true, 3
			}
			if last != 0 && class != last {
				changes++
			}
			last = class
		}
		if upper && lower && digit && changes*3 >= len(part) && !wordy(part) {
			mixed += len(part)
		}
	}
	return mixed >= 24
}

// captureSecretsIn names the ways text may hold a secret, by rule and name,
// never by value: adoption's, and those above.
func captureSecretsIn(text string) []string {
	var found []string
	add := func(s string) {
		if s = sayable(s); !slices.Contains(found, s) {
			found = append(found, s)
		}
	}
	for _, s := range secretsIn(text) {
		if _, name, ok := strings.Cut(s, " given to "); ok && settingsOnly(text, name) {
			continue
		}
		add(s)
	}
	given := func(name, value string) {
		if namesAKey(name) && opaque(name, value) {
			add("a value written as a key, given to " + name)
		}
	}
	for _, m := range nameSep.FindAllStringSubmatchIndex(text, -1) {
		given(text[m[2]:m[3]], valueAt(text, m[1]))
	}
	for _, m := range flagSep.FindAllStringSubmatchIndex(text, -1) {
		if name := text[m[2]:m[3]]; len(name) > 1 { // docker logs -f <id>
			given(name, valueAt(text, m[1]))
		}
	}
	for _, m := range param.FindAllStringSubmatch(text, -1) {
		given(m[1], m[2])
	}
	for _, m := range setValue.FindAllStringSubmatch(text, -1) {
		given(m[1], m[2])
	}
	for _, m := range uriToken.FindAllStringSubmatch(text, -1) {
		if literal(m[1]) && keyShaped(m[1]) && strings.ContainsAny(m[1], "0123456789") {
			add("a token in a URL")
		}
	}
	if hexPrefixed.MatchString(text) {
		add("a key known by its prefix")
	}
	for _, re := range commandPasswords {
		for _, m := range re.FindAllStringSubmatch(text, -1) {
			if literal(m[1]) {
				add("a password given to a command")
			}
		}
	}
	for _, run := range base64Run.FindAllString(text, -1) {
		if base64Key(run) {
			add("a long random string")
		}
	}
	// What the config group's scan takes for a credential holds the whole
	// layer, whatever it is (design 28, R8): it cannot be captured.
	if workspace.Sniff([]byte(text)) {
		add("what the group's scan takes for one")
	}
	slices.Sort(found)
	return found
}

// sayable is a way a secret was found, as it may be said: without a name
// that is itself written as a key, as "curl -u <key>:<key>" reads as a value
// given to a name.
func sayable(way string) string {
	for _, before := range []string{" given to ", "a URL parameter "} {
		if head, name, ok := strings.Cut(way, before); ok && name != "a command" && !PlainName(strings.TrimLeft(name, "-")) {
			return head + before + "whose name looks like one too"
		}
	}
	return way
}

var (
	// plainName is how a setting, a variable or a flag is named, and keyName
	// one that is written as a key in one letter case.
	plainName = regexp.MustCompile(`^[A-Za-z0-9_$][A-Za-z0-9._@:$-]{0,59}$`)
	keyName   = regexp.MustCompile(`^(?i:[0-9a-f-]{20,}|[a-z2-7]*[2-7][a-z2-7]*[2-7][a-z2-7]{14,})$`)
)

// PlainName tells whether a name found in a file may be said: it is written
// as a setting's is, not as a key, nor as words for whoever reads them.
func PlainName(name string) bool {
	return plainName.MatchString(name) && !keyName.MatchString(name) && !prefixed.MatchString(name) && !hexPrefixed.MatchString(name) &&
		(len(name) < 24 || !randomLooking(name))
}

// ElementSecrets names the ways a rule of a list, or another element of a
// set, looks like it holds a credential; none when it may be published.
func ElementSecrets(element string) []string { return captureSecretsIn(element) }

// UnitSecrets names the ways the setting at the pointer whose tokens are
// parts, holding value (JSON), looks like it holds a credential, by rule and
// name; none when it may be published. A variable of env is a secret by its
// name whatever it holds, as adoption takes it, but for a switch or a size.
// Of an event's hooks, SplitHooks says which.
func UnitSecrets(parts []string, value string) []string {
	x, err := decode(json.RawMessage(value))
	if err != nil {
		return []string{"it does not read"}
	}
	var found []string
	add := func(list ...string) {
		for _, s := range list {
			if s = sayable(s); !slices.Contains(found, s) {
				found = append(found, s)
			}
		}
	}
	name := ""
	for _, p := range parts {
		add(captureSecretsIn(p)...) // a secret may be a name
		name = p
	}
	if v, _ := x.(string); len(parts) == 2 && parts[0] == "env" && secretKey(name) && !aSetting(name, v) {
		add("a value given to " + name)
	}
	// judge judges a value given to name: what a command or a person wrote
	// there, and the name it has. A whole setting with a space in it is a
	// command (awsAuthRefresh: "aws sso login"), where the rules above look.
	judge := func(name, v string) {
		add(captureSecretsIn(v)...)
		command := len(parts) == 1 && name == parts[0] && strings.Contains(v, " ")
		switch {
		case namesAKey(name) && opaque(name, v),
			secretKey(name) && !aSetting(name, v) && !command && (givenValue(v, true) || passwordName(name) && literal(v)):
			add("a value given to " + name)
		}
	}
	var walk func(name string, x any)
	walk = func(name string, x any) {
		switch t := x.(type) {
		case string:
			judge(name, t)
		case json.Number:
			judge(name, t.String())
		case map[string]any:
			for k, v := range t {
				add(captureSecretsIn(k)...)
				walk(k, v)
			}
			// A command in exec form: "command": "docker", "args": ["login", "-p", "x"].
			if command, ok := t["command"].(string); ok {
				if args, ok := t["args"].([]any); ok {
					add(captureSecretsIn(oneLine(append([]any{command}, args...)))...)
				}
			}
		case []any:
			for _, e := range t {
				walk(name, e)
			}
			add(captureSecretsIn(oneLine(t))...) // "--password", "x"
		}
	}
	walk(name, x)
	// A setting as the layer holds it: what the group's scan reads.
	if workspace.Sniff([]byte(`"` + name + `": ` + value)) {
		add("what the group's scan takes for one")
	}
	slices.Sort(found)
	return found
}

// oneLine are the texts of a list, as one command.
func oneLine(list []any) string {
	var out []string
	for _, e := range list {
		if s, ok := e.(string); ok {
			out = append(out, s)
		}
	}
	return strings.Join(out, " ")
}

// LeftOut is a part of an event's hooks kept on this machine: one handler of
// a matcher group, or the whole group (Handler -1), by their places in the
// live value; Group -1 is the value itself, when it is no list of groups.
// Found are the ways it looks like it holds a credential.
type LeftOut struct {
	Group, Handler int
	Found          []string
}

// SplitHooks takes out of value, an event's hooks (JSON), each handler that
// looks like it holds a credential, and the whole group when what it matches
// does: kept is the rest, "" when there is none, and left where each was. A
// part for which known answers true, given its canonical JSON (a handler's; a
// group's without its handlers; the value's, when it is no list), is judged
// no more: it is declared, or was applied, already.
func SplitHooks(value string, known func(part string) bool) (kept string, left []LeftOut, err error) {
	x, err := decode(json.RawMessage(value))
	if err != nil {
		return "", nil, err
	}
	judge := func(x any) []string {
		part := string(canonical(x))
		if known != nil && known(part) {
			return nil
		}
		return UnitSecrets(nil, part)
	}
	groups, ok := x.([]any)
	if !ok {
		if found := judge(x); len(found) > 0 {
			return "", []LeftOut{{Group: -1, Handler: -1, Found: found}}, nil
		}
		return value, nil, nil
	}
	stay := []any{}
	for i, g := range groups {
		group, isGroup := g.(map[string]any)
		handlers, isList := group["hooks"].([]any)
		if !isGroup || !isList {
			if found := judge(g); len(found) > 0 {
				left = append(left, LeftOut{Group: i, Handler: -1, Found: found})
			} else {
				stay = append(stay, g)
			}
			continue
		}
		rest := map[string]any{}
		for k, v := range group {
			if k != "hooks" {
				rest[k] = v
			}
		}
		if len(rest) > 0 {
			if found := judge(rest); len(found) > 0 {
				left = append(left, LeftOut{Group: i, Handler: -1, Found: found})
				continue
			}
		}
		here := []any{}
		for j, h := range handlers {
			if found := judge(h); len(found) > 0 {
				left = append(left, LeftOut{Group: i, Handler: j, Found: found})
			} else {
				here = append(here, h)
			}
		}
		if len(here) == 0 && len(handlers) > 0 {
			continue // none of it stays
		}
		group["hooks"] = here
		stay = append(stay, group)
	}
	switch {
	case len(left) == 0:
		return value, nil, nil
	case len(stay) == 0:
		return "", left, nil
	}
	return string(canonical(stay)), left, nil
}
