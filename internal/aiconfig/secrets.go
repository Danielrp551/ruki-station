package aiconfig

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// How adoption tells a secret from a value that may travel (design,
// milestone 4, R14). A value is a secret by the name it is given (an env
// variable, a header, a flag, a URL parameter, a tool's password option) or
// by its look (a password in a URL, a key's known prefix, an authorization
// credential, a long random string). The rules lean to secrecy: a value taken
// for a secret by mistake is sealed or kept on its machine, which costs
// little; a secret taken for a value is shown and carried. No rule finds
// every secret; adoption says what it took and how it looked.

// secretWords are the words that make a name a secret's. A name is split into
// words at '_', '-', '.', spaces and case changes: MY_API_TOKEN, x-api-key and
// exaApiKey all end in a secret word.
var secretWords = map[string]bool{"TOKEN": true, "SECRET": true, "SECRETS": true, "PASSWORD": true, "PASSWD": true,
	"PASS": true, "PWD": true, "PW": true, "PASSPHRASE": true, "APIKEY": true, "KEY": true, "AUTH": true,
	"AUTHORIZATION": true, "CREDENTIAL": true, "CREDENTIALS": true, "COOKIE": true, "BEARER": true, "PRIVATE": true,
	"DSN": true, "PAT": true, "WEBHOOK": true, "HEADER": true, "HEADERS": true, "SIG": true, "SIGNATURE": true}

// weakWords make a name a secret's in an env variable's name (DB_PASS,
// MYSQL_PWD, OTEL_EXPORTER_OTLP_HEADERS) but not in free text, where they are
// words of commit messages, branches, test names and curl's headers (auth:
// fix login, test_auth.py::TestLogin, --header "Accept: json").
var weakWords = map[string]bool{"AUTH": true, "PASS": true, "PWD": true, "PW": true, "PRIVATE": true, "HEADER": true,
	"HEADERS": true}

// alwaysSecret are the words that make a name a secret's whatever its last
// word: a webhook's or a DSN's URL is itself the credential
// (SLACK_WEBHOOK_URL).
var alwaysSecret = map[string]bool{"WEBHOOK": true, "DSN": true}

// secretEnds are the endings that make one word a secret's, as PGPASSWORD.
var secretEnds = []string{"PASSWORD", "PASSWD", "PASSPHRASE", "TOKEN", "SECRET", "APIKEY"}

// notSecretLast are the last words that make a name a secret's setting rather
// than the secret: AUTH_TYPE, TOKEN_LIMIT, API_KEY_FILE, AWS_ACCESS_KEY_ID,
// --password-stdin.
var notSecretLast = map[string]bool{"TYPE": true, "MODE": true, "METHOD": true, "PROVIDER": true, "URL": true,
	"URI": true, "ENDPOINT": true, "HOST": true, "PORT": true, "FILE": true, "PATH": true, "DIR": true, "NAME": true,
	"ID": true, "LIMIT": true, "LIMITS": true, "COUNT": true, "ENABLED": true, "DISABLED": true, "HELPER": true,
	"FORMAT": true, "SCOPE": true, "SCOPES": true, "LENGTH": true, "SIZE": true, "TTL": true, "TIMEOUT": true,
	"EXPIRY": true, "PREFIX": true, "STDIN": true}

// secretKey tells whether a name's value is a secret: the name of an env
// variable, a header, a server's env.
func secretKey(name string) bool {
	words := nameWords(name)
	if len(words) == 0 {
		return false
	}
	for _, w := range words {
		if alwaysSecret[w] {
			return true
		}
	}
	if notSecretLast[words[len(words)-1]] {
		return false
	}
	for _, w := range words {
		if secretWords[w] || endsSecret(w) {
			return true
		}
	}
	return false
}

func endsSecret(w string) bool {
	for _, end := range secretEnds {
		if strings.HasSuffix(w, end) {
			return true
		}
	}
	return false
}

// textKey tells whether a name found in free text, a command or a rule, is a
// secret's: by a word that names one there, or written as an env variable.
func textKey(name string) bool {
	if !secretKey(name) {
		return false
	}
	if envStyle.MatchString(name) {
		return true
	}
	for _, w := range nameWords(name) {
		if secretWords[w] && !weakWords[w] || endsSecret(w) {
			return true
		}
	}
	return false
}

// envStyle is a name written in capitals, as env variables and connection
// strings' keys are: DB_PASS, PWD.
var envStyle = regexp.MustCompile(`^[A-Z][A-Z0-9_]+$`)

// passwordName tells a name whose value is a password whatever its shape:
// --password hunter, password: hunter.
func passwordName(name string) bool {
	words := nameWords(name)
	if len(words) == 0 {
		return false
	}
	switch words[len(words)-1] {
	case "PASSWORD", "PASSWD", "PASSPHRASE", "PWD", "PW":
		return true
	}
	return false
}

// wordy tells a value made mostly of words, as a commit message's
// (TokenProvider2 refactor), from a key.
func wordy(v string) bool {
	worded := 0
	for _, w := range words.FindAllString(v, -1) {
		worded += len(w)
	}
	return worded*10 >= len(v)*6
}

// nameWords splits a name into upper-case words.
func nameWords(name string) []string {
	var words []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			words = append(words, strings.ToUpper(string(cur)))
			cur = cur[:0]
		}
	}
	rs := []rune(name)
	for i, r := range rs {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			flush()
			continue
		}
		if i > 0 && unicode.IsUpper(r) && len(cur) > 0 {
			prev := rs[i-1]
			nextLower := i+1 < len(rs) && unicode.IsLower(rs[i+1])
			if unicode.IsLower(prev) || unicode.IsDigit(prev) || unicode.IsUpper(prev) && nextLower {
				flush()
			}
		}
		cur = append(cur, r)
	}
	flush()
	return words
}

// standsFor matches a value that stands for a secret kept elsewhere: $VAR,
// ${VAR}, $(command), %VAR%, <placeholder>. A '%' before two hex digits is
// a URL's escape, part of the value, and a '$' before a digit is a
// character.
var standsFor = regexp.MustCompile(`^(?:\$[{(A-Za-z_]|%[A-Za-z_][A-Za-z0-9_]*%|<[^>]*>$)`)

// literal tells whether a value given to a secret's name is the secret
// itself, rather than what stands for one or a pattern (*).
func literal(v string) bool {
	v = strings.Trim(v, `"'`)
	// An authorization's scheme before what stands for the credential
	// (Bearer $token) is no credential.
	if word, rest, ok := strings.Cut(v, " "); ok && schemeWord(word) {
		v = strings.TrimSpace(rest)
	}
	return hasDefault(v) || strings.Trim(v, "*") != "" && !standsFor.MatchString(v) && !schemeWord(v)
}

// hasDefault tells whether a reference in v has a default that is a value: it is
// written there as any other, and given when the variable is not there.
func hasDefault(v string) bool {
	return slices.ContainsFunc(reference.FindAllStringSubmatch(v, -1), func(m []string) bool { return m[1] != "" && literal(m[1]) })
}

func schemeWord(w string) bool {
	return strings.EqualFold(w, "bearer") || strings.EqualFold(w, "basic") || strings.EqualFold(w, "token")
}

// givenValue tells whether a value given to a secret's name in free text is
// one: a literal, not a path (/x, ./x, ~/x), another flag (-x) nor the rest
// of a separator (test.py::Test), six characters or more; and, unless it is
// assigned (NAME=value), shaped as a key rather than a word: "auth:
// refactor" and "--token placeholder" give none.
func givenValue(v string, assignedTo bool) bool {
	v = strings.Trim(v, `"'`)
	if !literal(v) || strings.ContainsAny(v[:1], ":/.~-") || len(v) < 6 {
		return false
	}
	return assignedTo || keyShaped(v)
}

// keyShaped tells a key from a word: a key has digits, or both letter cases,
// or is long.
func keyShaped(v string) bool {
	upper, lower, digit := false, false, false
	for _, c := range v {
		switch {
		case c >= 'A' && c <= 'Z':
			upper = true
		case c >= 'a' && c <= 'z':
			lower = true
		case c >= '0' && c <= '9':
			digit = true
		}
	}
	return digit || upper && lower || len(v) >= 16
}

var (
	// uriPassword is a URL's userinfo with a password: mongodb+srv://u:p@h,
	// and redis://:p@h with no user.
	uriPassword = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://[^/\s:@"'<>]*:([^/\s@"'<>]+)@`)
	// prefixed are keys and tokens known by their prefix. Each must start a
	// word: "ask-questions" is no "sk-" key.
	prefixed = regexp.MustCompile(`(sk-(?:ant|proj|svcacct|admin)-[A-Za-z0-9_-]{20,}|sk-[A-Za-z0-9_-]{20,}|[sr]k_(?:live|test)_[A-Za-z0-9]{16,}|gh[pousr]_[A-Za-z0-9]{30,}|github_pat_[A-Za-z0-9_]{30,}|glpat-[A-Za-z0-9_-]{20,}|xox[abeprs]-[A-Za-z0-9-]{10,}|hf_[A-Za-z0-9]{30,}|A[KS]IA[0-9A-Z]{16}|AIza[0-9A-Za-z_-]{35}|eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}|npm_[A-Za-z0-9]{36}|pypi-[A-Za-z0-9_-]{50,}|SG\.[A-Za-z0-9_-]{16,}\.[A-Za-z0-9_-]{16,}|r8_[A-Za-z0-9]{30,}|gsk_[A-Za-z0-9]{40,}|pplx-[A-Za-z0-9]{40,}|-----BEGIN [A-Z ]*PRIVATE KEY-----|https://hooks\.slack\.com/services/[A-Za-z0-9/_-]{20,}|https://(?:canary\.|ptb\.)?discord(?:app)?\.com/api/webhooks/[0-9]+/[A-Za-z0-9_-]{20,})`)
	// authorization is the credential after an Authorization header's
	// scheme, any scheme: Bearer, Basic, Token, Key, SSWS...
	authorization = regexp.MustCompile(`(?i)\bauthorization["']?[ \t]*[:=][ \t]*["']?[A-Za-z-]+[ \t]+([^\s"']+)`)
	// scheme is a bearer or basic credential anywhere: Bearer abc...
	scheme = regexp.MustCompile(`(?i)\b(?:bearer|basic)[ \t]+([A-Za-z0-9._~+/=-]{16,})`)
	// nameSep is a name a value is given to: NAME=, NAME:, "name":. The value
	// is read after it, so a value holding another assignment
	// (--build-arg=NPM_TOKEN=x, $env:TOKEN='x') is read again for it.
	nameSep = regexp.MustCompile(`([A-Za-z_][A-Za-z0-9_.-]*)["']?[ \t]*([:=])([ \t]*)`)
	// flagSep is a command's flag a value is given to: --name value,
	// --name=value.
	flagSep = regexp.MustCompile(`(?:^|[\s"'(])--?([A-Za-z][A-Za-z0-9_-]*)(=|[ \t]+)`)
	// param is a URL's parameter, in its query or its fragment.
	param = regexp.MustCompile(`[?&#;]([A-Za-z0-9_.-]+)=([^&#;\s"']+)`)
	// longRun is a run of base64url characters long enough to be a key.
	longRun = regexp.MustCompile(`[A-Za-z0-9_-]{32,}`)
	// words are the words of an identifier: a capital and lower case
	// letters, or three lower case letters and more.
	words = regexp.MustCompile(`[A-Z][a-z]{2,}|[a-z]{3,}`)
	// toolPasswords are the options of common tools that take a password
	// with no secret's name: curl -u user:password, mysql -pPassword,
	// sqlcmd -P password, sshpass -p password; and a connection string's
	// Pwd=.
	toolPasswords = []*regexp.Regexp{
		regexp.MustCompile(`\bcurl\b[^|;&\n]*?\s(?:-u|--user)[ \t]+["']?[^\s"':]*:([^\s"'@]+)`),
		regexp.MustCompile(`\bmysql(?:dump|admin)?\b[^|;&\n]*?\s-p([^\s"'-][^\s"']*)`),
		regexp.MustCompile(`\bsqlcmd\b[^|;&\n]*?\s-P[ \t]+["']?([^\s"']+)`),
		regexp.MustCompile(`\bsshpass\b[^|;&\n]*?\s-p[ \t]*["']?([^\s"']+)`),
		regexp.MustCompile(`(?i)(?:^|[;"'\s{])(?:pwd|password)[ \t]*=[ \t]*([^;"'\s}]+)`),
	}
	// setValue is a value set by name: set NAME value, setx NAME value, aws
	// configure set NAME value, SetEnvironmentVariable("NAME", "value").
	setValue = regexp.MustCompile(`(?i)(?:\bsetx?[ \t]+|SetEnvironmentVariable\(\s*["'])([A-Za-z_][A-Za-z0-9_.-]*)["']?(?:[ \t]+|\s*,\s*)["']?([^\s"',)]+)`)
)

// valueAt reads the value that starts at i: quoted, to its closing quote;
// otherwise to a space or a character that ends a value in a command.
func valueAt(text string, i int) string {
	for i < len(text) && text[i] == '\\' {
		i++
	}
	if i < len(text) && (text[i] == '"' || text[i] == '\'') {
		q := text[i]
		rest := text[i+1:]
		if j := strings.IndexByte(rest, q); j >= 0 {
			rest = rest[:j]
		}
		return strings.TrimRight(rest, `\`)
	}
	j := i
	for j < len(text) && !strings.ContainsRune(" \t\r\n\"'&|;)<>,`", rune(text[j])) {
		j++
	}
	return strings.TrimRight(text[i:j], `\`)
}

// secretsIn names the ways text holds a secret, by rule and name, never by
// value; none when it holds none.
func secretsIn(text string) []string {
	var found []string
	add := func(s string) {
		if !slices.Contains(found, s) {
			found = append(found, s)
		}
	}
	for _, m := range uriPassword.FindAllStringSubmatch(text, -1) {
		if literal(m[1]) {
			scheme, _, _ := strings.Cut(m[0], ":")
			add("a password in a " + strings.ToLower(scheme) + " URL")
		}
	}
	for _, loc := range prefixed.FindAllStringIndex(text, -1) {
		if startsWord(text, loc[0]) {
			add("a key known by its prefix")
		}
	}
	for _, m := range authorization.FindAllStringSubmatch(text, -1) {
		if literal(m[1]) && len(m[1]) >= 8 {
			add("an authorization credential")
		}
	}
	for _, m := range scheme.FindAllStringSubmatch(text, -1) {
		if literal(m[1]) && !strings.ContainsAny(m[1][:1], "-/.~") && keyShaped(m[1]) && strings.ContainsAny(m[1], "0123456789") {
			add("an authorization credential")
		}
	}
	for _, m := range nameSep.FindAllStringSubmatchIndex(text, -1) {
		name, sep, space := text[m[2]:m[3]], text[m[4]:m[5]], text[m[6]:m[7]]
		value := valueAt(text, m[1])
		if !textKey(name) || !givenValue(value, sep == "=" && space == "") {
			continue
		}
		// "token: TokenProvider2 refactor" is a commit message's subject: a
		// lower case word, a colon, a space and words.
		prose := sep == ":" && space != "" && name == strings.ToLower(name) && !strings.Contains(name, "-")
		if prose && !passwordName(name) && wordy(value) {
			continue
		}
		add("a value given to " + name)
	}
	for _, m := range flagSep.FindAllStringSubmatchIndex(text, -1) {
		name, sep := text[m[2]:m[3]], text[m[4]:m[5]]
		if textKey(name) && givenValue(valueAt(text, m[1]), sep == "=" || passwordName(name)) {
			add("a value given to --" + name)
		}
	}
	for _, m := range param.FindAllStringSubmatch(text, -1) {
		if textKey(m[1]) && givenValue(m[2], true) {
			add("a URL parameter " + m[1])
		}
	}
	for _, re := range toolPasswords {
		for _, m := range re.FindAllStringSubmatch(text, -1) {
			if literal(m[1]) {
				add("a password given to a command")
			}
		}
	}
	for _, m := range setValue.FindAllStringSubmatch(text, -1) {
		if textKey(m[1]) && givenValue(m[2], true) {
			add("a value given to " + m[1])
		}
	}
	for _, run := range longRun.FindAllString(text, -1) {
		if randomLooking(run) {
			add("a long random string")
		}
	}
	slices.Sort(found)
	return found
}

// LooksSecret tells whether text holds a secret by its look.
func LooksSecret(text string) bool { return looksSecret(text) }

// looksSecret tells whether text holds a secret by its look.
func looksSecret(text string) bool { return len(secretsIn(text)) > 0 }

// startsWord tells whether a match at i begins a word rather than continuing
// one.
func startsWord(text string, i int) bool {
	if i == 0 {
		return true
	}
	c := text[i-1]
	return (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '_' && c != '-'
}

// randomLooking tells a key from a long name. A key mixes upper and lower
// case letters and digits throughout: a random one changes class at about
// three characters in five, and little of it reads as words. A name
// (TestAdoptV2HandlesS3AndK8sConfigs), a hash written in hex or a GUID does
// not. Measured on simulated keys and names (research 25, 14b): these
// bounds take about 95 in 100 random keys of 32 to 64 characters and none
// of the names tried.
func randomLooking(s string) bool {
	upper, lower, digit, changes := 0, 0, 0, 0
	last := 0
	for _, c := range s {
		class := 0
		switch {
		case c >= 'A' && c <= 'Z':
			upper, class = upper+1, 1
		case c >= 'a' && c <= 'z':
			lower, class = lower+1, 2
		case c >= '0' && c <= '9':
			digit, class = digit+1, 3
		}
		if last != 0 && class != last {
			changes++
		}
		last = class
	}
	if upper < 3 || lower < 3 || digit < 3 || changes*3 < len(s) {
		return false
	}
	worded := 0
	for _, w := range words.FindAllString(s, -1) {
		worded += len(w)
	}
	return worded*10 < len(s)*6
}

// reference matches a ${VAR} reference, which Claude Code expands, with its
// default.
var reference = regexp.MustCompile(`\$\{[A-Za-z_][A-Za-z0-9_]*(?::-([^}]*))?\}`)

// onlyReferences tells whether a value carries nothing but references and
// the word before a credential: "${TOKEN}", "Bearer ${TOKEN}".
func onlyReferences(v string) bool {
	if !strings.Contains(v, "${") || hasDefault(v) {
		return false
	}
	rest := strings.TrimSpace(reference.ReplaceAllString(v, ""))
	return rest == "" || strings.EqualFold(rest, "bearer") || strings.EqualFold(rest, "basic") || strings.EqualFold(rest, "token")
}
