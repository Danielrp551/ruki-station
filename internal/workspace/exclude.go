package workspace

import (
	"bytes"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// Reason says why a file or a folder is left out of the class, or that it
// is kept.
type Reason int

const (
	// Kept is synchronized.
	Kept Reason = iota
	// Repository is kept by a version control system: git keeps it.
	Repository
	// Derived is made from other files, and made again where needed:
	// virtual environments, installed packages, caches.
	Derived
	// Litter is what editors and systems leave beside files: lock files,
	// thumbnails, half-made downloads and copies.
	Litter
	// Secret is a credential, a key or a browser's store of them: it never
	// leaves its machine.
	Secret
	// MachineOwn is a machine's own state, Claude Code's settings and locks
	// among it: another machine has its own.
	MachineOwn
	// Ignored is left out by a rule of the ignore file.
	Ignored
	// Remote is a remote's folder, which a folder remote, or a server's,
	// keeps: its objects are encrypted, and synchronized already.
	Remote
	// TooLarge is a file larger than the size kept (design, step 9): held
	// as the rules hold, rather than unknown for ever.
	TooLarge
	// CopiedRoot is a folder holding a root's marker (RootMarker): another
	// workspace root, copied in (design, step 9, revision item 5).
	CopiedRoot
)

func (r Reason) String() string {
	switch r {
	case Kept:
		return "kept"
	case Repository:
		return "a repository"
	case Derived:
		return "made from other files"
	case Litter:
		return "left by an editor or the system"
	case Secret:
		return "a secret, which never leaves its machine"
	case MachineOwn:
		return "this machine's own"
	case Ignored:
		return "ignored by " + IgnoreFile
	case Remote:
		return "a remote's folder, which synchronization keeps"
	case TooLarge:
		return "larger than the size kept"
	case CopiedRoot:
		return "another workspace root, copied in (it holds " + RootMarker + ")"
	}
	return fmt.Sprintf("Reason(%d)", int(r))
}

// IgnoreFile is the file, at a workspace root, whose rules leave more out.
// It is synchronized like any other file, and no rule leaves it out.
const IgnoreFile = ".rukiignore"

// IsIgnoreFile tells whether p, a path below the root with "/", is the
// root's ignore file, by its fold.
func IsIgnoreFile(p string) bool { return Fold(p) == Fold(IgnoreFile) }

// RootMarker is the file, at a workspace root, that names the group and the
// machine whose root it is (design, step 9, revision item 6). It is this
// machine's own: never synchronized, and a folder below a root that holds
// one is another root, copied in.
const RootMarker = ".ruki-root"

// Entry is a name in a folder, as a scan lists it.
type Entry struct {
	Name string
	Dir  bool
}

// Names are judged by their fold (path.go): Thumbs.db is thumbs.DB.

// repositoryFolders are kept by a version control system.
var repositoryFolders = names(".git", ".svn", ".hg", ".jj", ".bzr")

// derivedFolders are folders named so only by the tools that make them.
// Folders whose names are also given to work (build, dist, env, temp,
// cache) are told by a marker, or left to the ignore file.
var derivedFolders = names("node_modules", "__pycache__", ".pytest_cache", ".mypy_cache", ".ruff_cache",
	".tox", ".nox", ".gradle", ".terraform", ".next", ".nuxt", ".parcel-cache", ".turbo", "site-packages",
	".ipynb_checkpoints", ".venv", ".angular", ".svelte-kit", ".dart_tool", ".expo", ".wrangler",
	".pnpm-store", ".yarn", ".stversions", "_cacache", "node-compile-cache", ".cache", "conda-meta")

// secretFolders hold credentials by their name. The owner writes in
// Spanish too.
var secretFolders = names("secret", "secrets", ".secrets", "secreto", "secretos", "credential", "credentials", //nolint:misspell // secretos is Spanish
	".credentials", "credenciales", "keys", ".ssh", ".gnupg", ".aws", ".azure", ".kube", ".docker", "gcloud",
	".cloudflared", ".auth", "auth_info_baileys", ".wwebjs_auth")

// machineFolders hold a machine's own state: .claude is Claude Code's, with
// settings, locks and scheduled tasks of this machine; the others are
// editors' and tools' state of this machine.
var machineFolders = names(".claude", ".vs", ".idea", ".history", ".rproj.user", ".databricks", ".playwright-mcp",
	// The system's own, at a volume's root or a mount's: a recycle bin and
	// trashes, with what the person deleted, and the volume's indexes.
	// Found by the independent review of step 8b.
	"$recycle.bin", "system volume information", ".trashes", ".trash", ".fseventsd", ".spotlight-v100")

// cacheDirTag is how a CACHEDIR.TAG file starts, by its specification
// (https://bford.info/cachedir/): the cache it marks may be thrown away.
var cacheDirTag = []byte("Signature: 8a477f597d28d172789f06886806bc55")

// folderName returns why a folder of that name is left out, whatever it
// holds, or Kept.
func folderName(name string) Reason {
	key := Fold(name)
	switch {
	case repositoryFolders[key]:
		return Repository
	case derivedFolders[key], strings.HasSuffix(key, Fold(".dist-info")):
		return Derived
	case secretFolders[key]:
		return Secret
	case machineFolders[key], strings.HasPrefix(key, Fold(".Trash-")):
		return MachineOwn
	}
	return Kept
}

// Folder returns why the folder at dir, a path below the root with "/" ("" is
// the root), holding entries, is left out with all that is in it, or Kept.
// read returns the first bytes of a file of that folder, for a marker that
// says what it is by its content.
func (r Rules) Folder(dir string, entries []Entry, read func(name string) ([]byte, error)) Reason {
	has := make(map[string]Entry, len(entries))
	for _, e := range entries {
		has[Fold(e.Name)] = e
	}
	return r.folder(dir, func(name string) (Entry, bool) {
		e, ok := has[Fold(name)]
		return e, ok
	}, read)
}

// folder is Folder for a folder whose entries lookup finds by name, as their
// fold: a writer judges a folder of thousands of names it keeps listed
// without going through them all (write.go).
func (r Rules) folder(dir string, lookup func(name string) (Entry, bool), read func(name string) ([]byte, error)) Reason {
	// The root's own name is ".", which no rule names.
	if why := folderName(path.Base(dir)); why != Kept {
		return why
	}
	file := func(name string) (Entry, bool) {
		e, ok := lookup(name)
		return e, ok && !e.Dir
	}
	folder := func(name string) bool {
		e, ok := lookup(name)
		return ok && e.Dir
	}
	content := func(name string) []byte {
		e, ok := file(name)
		if !ok || read == nil {
			return nil
		}
		data, err := read(e.Name)
		if err != nil {
			return nil
		}
		return data
	}
	for key := range repositoryFolders {
		if _, ok := lookup(key); ok {
			return Repository // a .git folder, or a file pointing to one
		}
	}
	if _, ok := file("HEAD"); ok && folder("objects") && folder("refs") {
		return Repository // a bare repository
	}
	// A remote: its format mark beside its logs. Found by the independent
	// review of step 8's design: a root holding the folder a server keeps
	// would publish the remote's objects as files.
	if folder("logs") && bytes.HasPrefix(content("format"), []byte(`{"format":`)) {
		return Remote
	}
	// Another root, copied in: its files are another machine's, or this
	// one's from before, and its marker would stop every cycle of the
	// machines it is written to. The root's own marker (dir "") is its own.
	if _, ok := file(RootMarker); ok && dir != "" {
		return CopiedRoot
	}
	switch {
	case func() bool { _, ok := file("pyvenv.cfg"); return ok }(), folder("conda-meta"):
		return Derived // a virtual environment, whatever its name
	case bytes.HasPrefix(content("CACHEDIR.TAG"), cacheDirTag):
		return Derived
	case onlyStar(content(".gitignore")):
		return Derived // tools mark their own scratch folders so
	}
	// Browsers' profiles hold saved passwords, cookies and sessions.
	if _, ok := file("Local State"); ok {
		return Secret // a Chromium (Chrome, Edge) user data folder
	}
	for _, name := range []string{"Login Data", "Cookies", "Web Data"} {
		if _, ok := file(name); ok {
			return Secret // a Chromium profile
		}
	}
	if _, ok := file("prefs.js"); ok {
		for _, name := range []string{"key4.db", "logins.json", "cookies.sqlite"} {
			if _, ok := file(name); ok {
				return Secret // a Firefox profile
			}
		}
	}
	if dir != "" && r.match(dir, true) {
		return Ignored
	}
	return Kept
}

// onlyStar tells whether a .gitignore says only "*": a tool's own folder.
func onlyStar(data []byte) bool {
	rules := 0
	for _, line := range strings.Split(strings.ReplaceAll(string(data), "\r", "\n"), "\n") {
		line = strings.TrimSpace(line)
		switch {
		case line == "" || strings.HasPrefix(line, "#"):
		case line == "*":
			rules++
		default:
			return false
		}
	}
	return rules > 0
}

// Path returns why p, a path below the root with "/" naming a file, is left
// out, judging every folder above it by its name and by the ignore file, as
// a machine must for a path another machine's record names: what is in it
// on this machine is judged by Folder where it is.
func (r Rules) Path(p string) Reason {
	names := strings.Split(p, "/")
	for i := 1; i < len(names); i++ {
		if why := folderName(names[i-1]); why != Kept {
			return why
		}
		if r.match(strings.Join(names[:i], "/"), true) {
			return Ignored
		}
	}
	return r.File(p)
}

// File returns why the file at file, a path below the root with "/", is left
// out by its name, or Kept. A file kept by its name may still be a secret by
// its content: see Sniff.
func (r Rules) File(file string) Reason {
	name := path.Base(file)
	// The root's ignore file, by its fold: found by the independent review
	// of step 9's design, one made as .RukiIgnore on Windows was another
	// name to a machine that tells case apart.
	if IsIgnoreFile(file) {
		return Kept
	}
	// A file named as a repository's folder makes the folder that holds it
	// a repository: a .git file, written by another machine's record, would
	// point git at a folder of its choosing (found by the independent review
	// of step 16a, W1). Never written, never sent.
	if repositoryFolders[Fold(name)] {
		return Repository
	}
	original := name
	for _, n := range []string{name, unbackup(name)} {
		switch {
		case secret(n, r.documents):
			return Secret
		case Fold(n) == Fold(".mcp.json"), Fold(n) == Fold(RootMarker):
			return MachineOwn
		}
	}
	switch {
	case litter(original):
		return Litter
	case r.match(file, false):
		return Ignored
	}
	return Kept
}

// litterNames are whole names systems leave beside files.
var litterNames = names("Thumbs.db", "ehthumbs.db", "ehthumbs_vista.db", "desktop.ini", ".DS_Store")

// litterSuffixes end the names of files left while something is at work:
// temporary files, half downloads, editors' swap files.
var litterSuffixes = []string{".TMP", ".CRDOWNLOAD", ".PART", ".PARTIAL", ".SWP", ".SWO", ".SWN", "~",
	"___JB_TMP___", "___JB_OLD___"}

func litter(name string) bool {
	key := Fold(name)
	switch {
	case litterNames[key]:
		return true
	case strings.HasPrefix(name, "~$"): // Office's owner file of an open document
		return true
	case strings.HasPrefix(name, ".~lock.") && strings.HasSuffix(name, "#"): // LibreOffice's lock
		return true
	case strings.HasPrefix(name, "#") && strings.HasSuffix(name, "#"), strings.HasPrefix(name, ".#"): // Emacs's
		return true
	case strings.HasPrefix(name, "._"): // macOS's AppleDouble of another file's metadata
		return true
	case strings.HasPrefix(name, ".tmp-"): // this program's own files being written
		return true
	case strings.Contains(key, ".SYNC-CONFLICT-"): // Syncthing's copies
		return true
	case sqliteJournal.MatchString(name): // a database's journal, of a database open here
		return true
	}
	for _, suffix := range litterSuffixes {
		if strings.HasSuffix(key, suffix) {
			return true
		}
	}
	return false
}

// sqliteJournal ends the names of the files SQLite keeps beside a database
// open on this machine: alone, or copied without it, they damage it.
var sqliteJournal = regexp.MustCompile(`(?i)\.(db|db3|sqlite|sqlite3)-(wal|shm|journal)$`)

// backupSuffix ends the names of copies editors and tools keep of a file;
// a copy of a secret is a secret.
var backupSuffix = regexp.MustCompile(`(?i)(\.(bak|orig|old|backup|swp|swo|swn)|~|___jb_(tmp|old)___)$`)

// hashSuffix is the hash some tools put before .bak: x.md.883ccc07.bak.
var hashSuffix = regexp.MustCompile(`(?i)\.[0-9a-f]{6,40}$`)

// unbackup returns the name of the file a backup or an editor's copy is a
// copy of, or name itself.
func unbackup(name string) string {
	for {
		was := name
		if strings.HasPrefix(name, "#") && strings.HasSuffix(name, "#") && len(name) > 2 {
			name = name[1 : len(name)-1]
		}
		name = strings.TrimPrefix(name, ".#")
		if loc := backupSuffix.FindStringIndex(name); len(loc) == 2 && loc[0] > 0 {
			name = hashSuffix.ReplaceAllString(name[:loc[0]], "")
		}
		if name == was {
			return name
		}
	}
}

// secretNames are whole names of files that hold credentials.
var secretNames = names(".git-credentials", ".netrc", "_netrc", ".pgpass", "pgpass.conf", ".pgpass.conf",
	".npmrc", ".pypirc", ".htpasswd", "rclone.conf", ".boto", ".s3cfg", ".databrickscfg", ".my.cnf",
	".mylogin.cnf", "kubeconfig", "terraform.rc", ".terraformrc", ".vault-token", ".vault_pass", ".envrc",
	".dev.vars", "local.settings.json", "http-client.private.env.json", ".yarnrc.yml", "odbc.ini",
	"application_default_credentials.json", "serviceaccountkey.json", "storagestate.json", "cwallet.sso",
	"key4.db", "logins.json", "cookies.sqlite", "login data", "web data")

// secretExts are extensions of keys, of stores of them, and of state that
// holds them.
var secretExts = names(".pem", ".key", ".pfx", ".p12", ".p8", ".kdbx", ".kdb", ".keyx", ".psafe3", ".1pux",
	".ppk", ".pvk", ".snk", ".jks", ".jceks", ".bks", ".keystore", ".keytab", ".gpg", ".asc", ".der", ".sso",
	".ovpn", ".env", ".tfstate", ".tfvars", ".dsn", ".kubeconfig", ".session")

// secretWords, as a word of the name of a file of data or settings, say
// what it holds; as all the words of a name's stem, they say it of a file of
// any kind (credenciales.md, passwords.xlsx). "claves" (usuarios y claves)
// is one, "clave" not, as it also means "key" in "palabras clave".
var secretWords = names("credential", "credentials", "creds", "secret", "secrets", "token", "tokens", "password",
	"passwords", "passwd", "apikey", "apikeys", "adminsdk", "credencial", "credenciales", "secreto", "secretos", //nolint:misspell // secretos is Spanish
	"contraseña", "contraseñas", "contrasena", "contrasenas", "claves")

// stemWords say it only as all the words of a stem, or beside a word that
// says what key: key.json is the name Google gives a service account's key;
// key-metrics.json is not one.
var stemWords = names("key", "keys", "cookies", "auth", "vault", "wallet", "logins")

// keyKinds, before "key" or "keys", say a key's kind.
var keyKinds = names("api", "access", "private", "secret", "sa", "gcp", "service", "ssh", "signing", "master", "auth")

// envExamples are .env files made to be shared: they hold no secret.
var envExamples = names(".env.example", ".env.sample", ".env.template", ".env.dist")

// dataExts are files of data or settings, where credentials are kept. A
// file of code or a document named for credentials is mostly about them:
// on the laptop's C:\src (2026-12-02) the words alone took 185 files, nearly
// all of them code and notes (password_reset_token.py, a note on design
// tokens), against a score of real ones.
var dataExts = names(".json", ".yaml", ".yml", ".toml", ".ini", ".cfg", ".conf", ".config", ".txt",
	".xml", ".properties", ".csv", ".tsv", ".xlsx", ".xls", ".pickle", ".pkl", ".db", ".sqlite")

// secret tells whether a file is one by its name. With documents, as below a
// root of them (Rules.Documents), Markdown is none for the words of its name:
// there secrets.md is about them.
func secret(name string, documents bool) bool {
	key := Fold(name)
	ext := Fold(path.Ext(name))
	switch {
	case secretNames[key], secretExts[ext]:
		return true
	case key == Fold(".env"), strings.HasPrefix(key, Fold(".env.")), strings.HasPrefix(key, Fold(".env-")),
		strings.HasPrefix(key, Fold(".env_")):
		return !envExamples[key]
	}
	for _, prefix := range []string{"id_rsa", "id_dsa", "id_ecdsa", "id_ed25519"} {
		if strings.HasPrefix(key, Fold(prefix)) && ext != Fold(".pub") {
			return true
		}
	}
	// The words of all but the last extension: wally.credenciales.json.
	words := wordsOf(strings.TrimSuffix(name, path.Ext(name)))
	all, weak := len(words) > 0, false
	for i, w := range words {
		switch {
		case secretWords[w] && dataExts[ext]:
			return true
		case (w == "KEY" || w == "KEYS") && i > 0 && keyKinds[words[i-1]] && dataExts[ext]:
			return true
		case w == "ACCOUNT" && i > 0 && words[i-1] == "SERVICE" && dataExts[ext]:
			return true
		}
		all = all && (secretWords[w] || stemWords[w])
		weak = weak || stemWords[w]
	}
	// A name of secret words alone names what the file holds when it holds
	// data or text; a module of code or an icon named so (auth.py,
	// credentials.py, key.png: 80 of them on the laptop's C:\src,
	// 2026-12-02) is about it, and Sniff reads what it holds.
	switch {
	case !all:
		return false
	case dataExts[ext] || ext == "":
		return true
	}
	return !weak && docExts[ext] && (!documents || ext != Fold(".md"))
}

// docExts are documents a person writes, where a list of passwords is kept as
// often as in a sheet.
var docExts = names(".md", ".docx", ".doc", ".rtf", ".odt", ".pdf", ".pages")

// wordsOf splits a name into its words, folded: at any character that is not
// a letter or a digit, and where a lower case letter meets an upper case one
// (clientSecret); digits ending a word are dropped (token2, secrets2024).
func wordsOf(s string) []string {
	var words []string
	var cur []rune
	flush := func() {
		w := strings.TrimRightFunc(string(cur), unicode.IsDigit)
		if w != "" {
			words = append(words, Fold(w))
		}
		cur = cur[:0]
	}
	var prev rune
	for _, r := range norm.NFC.String(s) {
		switch {
		case !unicode.IsLetter(r) && !unicode.IsDigit(r):
			flush()
		case unicode.IsUpper(r) && unicode.IsLower(prev):
			flush()
			cur = append(cur, r)
		default:
			cur = append(cur, r)
		}
		prev = r
	}
	flush()
	return words
}

// sniffs are how files holding credentials begin, or what they hold near
// their start, as their makers write them: precise enough that a file
// holding one is a secret whatever its name.
var sniffs = []*regexp.Regexp{
	regexp.MustCompile(`-----BEGIN ((RSA|DSA|EC|OPENSSH|ENCRYPTED|PGP) )?PRIVATE KEY( BLOCK)?-----`),
	regexp.MustCompile(`PuTTY-User-Key-File-[0-9]+:`),
	regexp.MustCompile(`"type"\s*:\s*"service_account"`),
	regexp.MustCompile(`(?i)aws_secret_access_key\s*[=:]`),
	regexp.MustCompile(`\b(ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{36}\b|\bgithub_pat_[A-Za-z0-9_]{60,}`),
	regexp.MustCompile(`\bxox[abposr]-[0-9]+-[0-9A-Za-z-]+`),
	regexp.MustCompile(`\bsk-(proj|ant-api[0-9]*)-[A-Za-z0-9_-]{20,}`),
	regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}\b`),
	regexp.MustCompile(`\b(sk|rk)_live_[0-9A-Za-z]{20,}`),
	regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`),
	regexp.MustCompile(`"refresh_token"\s*:\s*"[^"]{20,}"`),
	regexp.MustCompile(`"client_secret"\s*:\s*"[^"]{8,}"`),
}

// kdbxMagic starts a KeePass database, whatever it is named.
var kdbxMagic = []byte{0x03, 0xd9, 0xa2, 0x9a}

// Sniff tells whether head, the first bytes of a file, shows the file holds
// a credential: a private key, a service account's key, a cloud provider's
// or a code host's token, a KeePass database. A file kept by its name and
// read to be published is sniffed first: one of these is never published.
func Sniff(head []byte) bool {
	if bytes.HasPrefix(head, kdbxMagic) {
		return true
	}
	for _, re := range sniffs {
		if re.Match(head) {
			return true
		}
	}
	return false
}

// exampleKey is the key that AWS gives in its own documentation, which texts on
// how to keep keys quote: no account has it.
var exampleKey = regexp.MustCompile(`\bAKIA[0-9A-Z]{9}EXAMPLE\b`)

// sniff is Sniff by these rules: in a root of documents an example of a key
// that its maker publishes as one is none.
func (r Rules) sniff(head []byte) bool {
	if r.documents {
		head = exampleKey.ReplaceAllLiteral(head, nil)
	}
	return Sniff(head)
}

func names(list ...string) map[string]bool {
	m := make(map[string]bool, len(list))
	for _, n := range list {
		m[Fold(n)] = true
	}
	return m
}

// Rules are the rules of an ignore file. The zero value has none.
type Rules struct {
	patterns []pattern
	// documents is set by Documents.
	documents bool
}

// Documents returns r for a root whose text is about programs, as a skill's
// (design 46): Markdown there is not taken for a secret by the words of its
// name. What it holds is looked at as ever, and any other file is judged as
// ever: a document whose text is packed, as a PDF's, shows nothing to Sniff.
func (r Rules) Documents() Rules {
	r.documents = true
	return r
}

// Union returns rules that leave out what either leaves out: a machine that
// knows several versions of the ignore file holds by all of them (design,
// step 9), so a rule not yet everywhere uploads nothing.
func (r Rules) Union(o Rules) Rules {
	return Rules{patterns: append(slices.Clip(r.patterns), o.patterns...), documents: r.documents || o.documents}
}

type pattern struct {
	segments []string // glob keys; "**" is any number of names
	anchored bool     // matched from the root, not at any depth
	dirOnly  bool
}

// maxRules bounds the rules of an ignore file, which arrives from other
// machines: every name of a scan is matched against each.
const maxRules = 1000

// ErrRule reports a line of an ignore file this program does not take.
var ErrRule = errors.New("workspace: a rule of " + IgnoreFile + " is not taken")

// ParseRules reads an ignore file: one rule a line, as in .gitignore but
// for case, which never matters, and "!" and "\", which are not taken.
// Blank lines and lines starting with # say nothing. A rule ending in / is
// for folders only; a rule holding / elsewhere is a path from the root, else
// a name at any depth; * and ? stand for characters within a name, [...] for
// one of them ([!...] or [^...] for one not of them), ** alone between
// slashes for any number of names, and a final /** for all that a folder
// holds. A file in UTF-16, as Windows PowerShell writes it, is read as such.
// Lines that cannot be taken are returned as errors, the others kept.
func ParseRules(data []byte) (Rules, []error) {
	var r Rules
	var errs []error
	text, err := decode(data)
	if err != nil {
		return r, []error{err}
	}
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	for n, line := range strings.Split(text, "\n") {
		line = strings.TrimRight(line, " \t")
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		bad := func(why string) {
			errs = append(errs, fmt.Errorf("%w: line %d, %q: %s", ErrRule, n+1, line, why))
		}
		switch {
		case !utf8.ValidString(line):
			bad("not UTF-8")
			continue
		case strings.HasPrefix(line, "!"):
			bad("rules that keep what others leave out are not taken")
			continue
		case strings.Contains(line, `\`):
			bad("escapes are not taken")
			continue
		case len(r.patterns) == maxRules:
			bad(fmt.Sprintf("more than %d rules", maxRules))
			continue
		}
		p := pattern{}
		rule := line
		if strings.HasSuffix(rule, "/") {
			p.dirOnly = true
			rule = strings.TrimSuffix(rule, "/")
		}
		if strings.Contains(rule, "/") {
			p.anchored = true
			rule = strings.TrimPrefix(rule, "/")
		}
		if rule == "" {
			bad("not a rule")
			continue
		}
		ok := true
		for _, s := range strings.Split(rule, "/") {
			s = globKey(strings.ReplaceAll(s, "[!", "[^"))
			if _, err := path.Match(s, ""); err != nil || s == "" {
				ok = false
				break
			}
			p.segments = append(p.segments, s)
		}
		if !ok {
			bad("not a rule")
			continue
		}
		r.patterns = append(r.patterns, p)
	}
	return r, errs
}

// decode returns an ignore file's text: UTF-8, with or without a byte order
// mark, or UTF-16 with one.
func decode(data []byte) (string, error) {
	switch {
	case bytes.HasPrefix(data, []byte{0xef, 0xbb, 0xbf}):
		return string(data[3:]), nil
	case bytes.HasPrefix(data, []byte{0xff, 0xfe}), bytes.HasPrefix(data, []byte{0xfe, 0xff}):
		if len(data)%2 != 0 {
			return "", fmt.Errorf("%w: it is UTF-16 cut in the middle of a character", ErrRule)
		}
		units := make([]uint16, (len(data)-2)/2)
		for i := range units {
			lo, hi := data[2+2*i], data[3+2*i]
			if data[0] == 0xfe {
				lo, hi = hi, lo
			}
			units[i] = uint16(lo) | uint16(hi)<<8
		}
		return string(utf16.Decode(units)), nil
	}
	return string(data), nil
}

// globKey is what a name, or a rule's part for one name, is to matching: its
// fold, recomposed, so that ? and [...] stand for an accented letter whole.
func globKey(s string) string {
	return norm.NFC.String(Fold(s))
}

// match tells whether a rule leaves out p, a path below the root; dir says
// whether p is a folder.
func (r Rules) match(p string, dir bool) bool {
	if len(r.patterns) == 0 {
		return false
	}
	names := strings.Split(p, "/")
	for i, n := range names {
		names[i] = globKey(n)
	}
	for _, pat := range r.patterns {
		if pat.dirOnly && !dir {
			continue
		}
		if !pat.anchored {
			// A rule with no / is a name at any depth: it is the last name.
			if ok, _ := path.Match(pat.segments[0], names[len(names)-1]); ok {
				return true
			}
			continue
		}
		if matchSegments(pat.segments, names) {
			return true
		}
	}
	return false
}

// matchSegments matches a rule's names against a path's, ** standing for any
// number of names, a final ** for one or more (a folder's contents, not the
// folder). It remembers what it tried, so a rule of many ** costs the product
// of the two lengths at most, never more: a run of ** needs no folding.
func matchSegments(pat, names []string) bool {
	tried := make([]int8, (len(pat)+1)*(len(names)+1)) // 0 not tried, 1 no, 2 yes
	var at func(i, j int) bool
	at = func(i, j int) bool {
		k := i*(len(names)+1) + j
		if tried[k] != 0 {
			return tried[k] == 2
		}
		var ok bool
		switch {
		case i == len(pat):
			ok = j == len(names)
		case pat[i] == "**" && i == len(pat)-1:
			ok = j < len(names)
		case pat[i] == "**":
			for m := j; m <= len(names) && !ok; m++ {
				ok = at(i+1, m)
			}
		case j < len(names):
			if hit, _ := path.Match(pat[i], names[j]); hit {
				ok = at(i+1, j+1)
			}
		}
		tried[k] = 1
		if ok {
			tried[k] = 2
		}
		return ok
	}
	return at(0, 0)
}
