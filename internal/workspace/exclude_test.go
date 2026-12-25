package workspace

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
)

func dirs(names ...string) []Entry {
	var out []Entry
	for _, n := range names {
		out = append(out, Entry{Name: n, Dir: true})
	}
	return out
}

func files(names ...string) []Entry {
	var out []Entry
	for _, n := range names {
		out = append(out, Entry{Name: n})
	}
	return out
}

func reads(content map[string]string) func(string) ([]byte, error) {
	return func(name string) ([]byte, error) {
		if c, ok := content[name]; ok {
			return []byte(c), nil
		}
		return nil, os.ErrNotExist
	}
}

const tag = "Signature: 8a477f597d28d172789f06886806bc55"

func TestFoldersLeftOutByNameOrMarker(t *testing.T) {
	t.Parallel()
	var r Rules
	for _, c := range []struct {
		dir     string
		entries []Entry
		read    func(string) ([]byte, error)
		want    Reason
	}{
		{"acme/app", append(dirs(".git"), files("main.py")...), nil, Repository},
		{"acme/worktree", files(".git", "main.py"), nil, Repository}, // a worktree's .git is a file
		{"acme/app", dirs(".GIT"), nil, Repository},
		{"acme/app/.git", files("config"), nil, Repository}, // by its own name, for a path from another machine
		{"acme/app/.git/hooks", nil, nil, Kept},             // Path judges the folders above
		{"acme/old", dirs(".svn"), nil, Repository},
		{"acme/old/.hg", nil, nil, Repository},
		{"acme/new", dirs(".jj"), nil, Repository},
		{"acme/mirror.git", append(files("HEAD", "config"), dirs("objects", "refs")...), nil, Repository},
		{"acme/notes", append(dirs("HEAD", "objects", "refs"), files("x.md")...), nil, Kept}, // a folder HEAD is no bare repository
		{"acme/notes", append(files("HEAD"), dirs("objects")...), nil, Kept},
		{"acme/notes", append(files("HEAD"), dirs("refs")...), nil, Kept},
		{"acme/notes", append(files("HEAD", "objects"), dirs("refs")...), nil, Kept},
		{"acme/old-venv", append(files("pyvenv.cfg"), dirs("Lib", "Scripts")...), nil, Derived},
		{"acme/notes", dirs("pyvenv.cfg"), nil, Kept},
		{"acme/conda-env", dirs("conda-meta", "Lib"), nil, Derived},
		{"acme/notes", files("conda-meta"), nil, Kept},
		{"acme/cache", files("CACHEDIR.TAG", "x"), reads(map[string]string{"CACHEDIR.TAG": tag + "\n# made by a tool"}), Derived},
		{"acme/cache", files("cachedir.tag"), reads(map[string]string{"cachedir.tag": tag}), Derived},
		{"acme/notes", files("CACHEDIR.TAG"), reads(map[string]string{"CACHEDIR.TAG": "just a note about caches"}), Kept},
		{"acme/notes", files("CACHEDIR.TAG"), reads(nil), Kept},
		{"acme/notes", files("CACHEDIR.TAG"), nil, Kept},
		{"acme/notes", dirs("CACHEDIR.TAG"), reads(map[string]string{"CACHEDIR.TAG": tag}), Kept},
		{"acme/.databricks-ish", files(".gitignore", "state.json"), reads(map[string]string{".gitignore": "# made by a tool\r\n*\r\n"}), Derived},
		{"acme/notes", files(".gitignore"), reads(map[string]string{".gitignore": "*\n!keep.md\n"}), Kept},
		{"acme/notes", files(".gitignore"), reads(map[string]string{".gitignore": "*.log\n"}), Kept},
		{"acme/notes", files(".gitignore"), reads(map[string]string{".gitignore": "# nothing\n\n"}), Kept},
		{"acme/notes", dirs(".gitignore"), reads(map[string]string{".gitignore": "*"}), Kept},
		{"acme/capture-profile", append(files("Local State"), dirs("Default")...), nil, Secret}, // a Chromium user data folder
		{"acme/capture-profile/Default", files("Login Data", "Preferences"), nil, Secret},
		{"acme/profile", files("Cookies"), nil, Secret},
		{"acme/profile", files("Web Data"), nil, Secret},
		{"acme/ff", files("prefs.js", "key4.db"), nil, Secret},
		{"acme/ff", files("prefs.js", "logins.json"), nil, Secret},
		{"acme/ff", files("prefs.js", "cookies.sqlite"), nil, Secret},
		{"acme/js", files("prefs.js", "app.js"), nil, Kept},
		{"acme/db", files("key4.db", "notes.md"), nil, Kept}, // no profile without prefs.js: the file alone is held back
		{"acme/web/node_modules", files("x.js"), nil, Derived},
		{"acme/web/NODE_MODULES", nil, nil, Derived},
		{"acme/__pycache__", nil, nil, Derived},
		{"acme/.venv", nil, nil, Derived},
		{"acme/.terraform", nil, nil, Derived},
		{"acme/.cache", nil, nil, Derived},
		{"acme/lib/requests-2.31.0.dist-info", nil, nil, Derived},
		{"acme/IFC/secrets", files("oauth.json"), nil, Secret},
		{"acme/Credenciales", nil, nil, Secret},
		{"acme/secreto", nil, nil, Secret},
		{"acme/.credentials", nil, nil, Secret},
		{"acme/.ssh", nil, nil, Secret},
		{"acme/.docker", nil, nil, Secret},
		{"acme/playwright/.auth", nil, nil, Secret},
		{"acme/.wwebjs_auth", nil, nil, Secret},
		{"acme/.claude", files("settings.local.json"), nil, MachineOwn},
		{"acme/.history", nil, nil, MachineOwn},
		{"acme/.idea", nil, nil, MachineOwn},
		{"acme/.vs", nil, nil, MachineOwn},
		{"acme/build", files("report.pdf"), nil, Kept}, // a name also given to work
		{"acme/temp", files("x"), nil, Kept},
		{"acme/env", files("x"), nil, Kept},
		{"acme/cache", files("x"), nil, Kept},
		{"", dirs(".git"), nil, Repository},   // a root that is a repository is git's
		{"", dirs("node_modules"), nil, Kept}, // the root is not judged by a name it has not
	} {
		if got := r.Folder(c.dir, c.entries, c.read); got != c.want {
			t.Errorf("Folder(%q, %v) = %v, want %v", c.dir, c.entries, got, c.want)
		}
	}
}

func TestFilesLeftOutByName(t *testing.T) {
	t.Parallel()
	var r Rules
	for _, c := range []struct {
		file string
		want Reason
	}{
		{"acme/report.md", Kept},
		{"acme/.git", Repository}, // a file named as a repository's folder (16a, W1)
		{"acme/.GIT", Repository},
		{".hg", Repository},
		{"acme/.jj", Repository},
		{"acme/.gitignore", Kept},
		{"acme/git", Kept},
		{"acme/Thumbs.db", Litter},
		{"acme/thumbs.DB", Litter},
		{"acme/ehthumbs.db", Litter},
		{"acme/ehthumbs_vista.db", Litter},
		{"acme/desktop.ini", Litter},
		{"acme/.DS_Store", Litter},
		{"acme/~$budget.xlsx", Litter},
		{"acme/.~lock.budget.xlsx#", Litter},
		{"acme/.~lock.budget.xlsx", Kept},
		{"acme/#notes.md#", Litter},
		{"acme/.#notes.md", Litter},
		{"acme/#hashtag-ideas.md", Kept},
		{"acme/._photo.jpg", Litter},
		{"acme/.tmp-123", Litter},
		{"acme/~WRL0001.tmp", Litter},
		{"acme/x.TMP", Litter},
		{"acme/video.mp4.crdownload", Litter},
		{"acme/big.zip.part", Litter},
		{"acme/big.zip.partial", Litter},
		{"acme/.notes.md.swp", Litter},
		{"acme/.notes.md.swo", Litter},
		{"acme/.notes.md.swn", Litter},
		{"acme/notes.md~", Litter},
		{"acme/notes.md___jb_tmp___", Litter},
		{"acme/notes.md___jb_old___", Litter},
		{"acme/x.sync-conflict-20261129-101010-ABCDEFG.md", Litter},
		{"acme/app.db-wal", Litter},
		{"acme/app.sqlite-shm", Litter},
		{"acme/app.sqlite3-journal", Litter},
		{"acme/my-journal", Kept}, // no database before it
		{"acme/.env", Secret},
		{"acme/.env.local", Secret},
		{"acme/.ENV.Production", Secret},
		{"acme/.env-local", Secret},
		{"acme/.env_prod", Secret},
		{"acme/.env.example", Kept},
		{"acme/.env.sample", Kept},
		{"acme/.env.template", Kept},
		{"acme/.env.dist", Kept},
		{"acme/.envrc", Secret},
		{"acme/.dev.vars", Secret},
		{"acme/upstash_secret.env", Secret},
		{"acme/prod.ENV", Secret},
		{"acme/.git-credentials", Secret},
		{"acme/.netrc", Secret},
		{"acme/_netrc", Secret},
		{"acme/.pgpass", Secret},
		{"acme/pgpass.conf", Secret},
		{"acme/.npmrc", Secret},
		{"acme/.pypirc", Secret},
		{"acme/.htpasswd", Secret},
		{"acme/rclone.conf", Secret},
		{"acme/.boto", Secret},
		{"acme/.s3cfg", Secret},
		{"acme/.databrickscfg", Secret},
		{"acme/.my.cnf", Secret},
		{"acme/kubeconfig", Secret},
		{"acme/prod.kubeconfig", Secret},
		{"acme/terraform.tfstate", Secret},
		{"acme/terraform.tfstate.backup", Secret},
		{"acme/prod.tfvars", Secret},
		{"acme/.vault-token", Secret},
		{"acme/local.settings.json", Secret},
		{"acme/http-client.private.env.json", Secret},
		{"acme/.yarnrc.yml", Secret},
		{"acme/odbc.ini", Secret},
		{"acme/warehouse.dsn", Secret},
		{"acme/application_default_credentials.json", Secret},
		{"acme/serviceAccountKey.json", Secret},
		{"acme/storageState.json", Secret},
		{"acme/proj-firebase-adminsdk-x1y2.json", Secret},
		{"acme/wallet/cwallet.sso", Secret},
		{"acme/server.pem", Secret},
		{"acme/server.KEY", Secret},
		{"acme/AuthKey_ABC123.p8", Secret},
		{"acme/cert.pfx", Secret},
		{"acme/cert.p12", Secret},
		{"acme/cert.der", Secret},
		{"acme/vault.kdbx", Secret},
		{"acme/vault.keyx", Secret},
		{"acme/putty.ppk", Secret},
		{"acme/store.jks", Secret},
		{"acme/app.keystore", Secret},
		{"acme/svc.keytab", Secret},
		{"acme/backup.gpg", Secret},
		{"acme/home.ovpn", Secret},
		{"acme/bot.session", Secret},
		{"acme/id_rsa", Secret},
		{"acme/id_dsa", Secret},
		{"acme/id_ecdsa", Secret},
		{"acme/id_ed25519", Secret},
		{"acme/id_ed25519.pub", Kept}, // a public key is no secret
		{"acme/api/storage_credentials.json", Secret},
		{"acme/api/tokens_pat.json", Secret},
		{"acme/api/secret_scopes.json", Secret},
		{"acme/Secret-Scopes.YAML", Secret},
		{"acme/db-password-prod.json", Secret},
		{"acme/passwd.txt", Secret},
		{"acme/my-api-key.txt", Secret},
		{"acme/api-keys.json", Secret},
		{"acme/API Keys.txt", Secret},
		{"acme/api_key.ini", Secret},
		{"acme/apikeys.cfg", Secret},
		{"acme/token.toml", Secret},
		{"acme/credential.xml", Secret},
		{"acme/passwords.csv", Secret},
		{"acme/clientSecret.json", Secret}, // words meet where the case changes
		{"acme/accessToken.txt", Secret},
		{"acme/dbPassword.txt", Secret},
		{"acme/accessKeys.csv", Secret},
		{"acme/token2.json", Secret}, // digits ending a word
		{"acme/secrets2024.yaml", Secret},
		{"acme/credentials(1).json", Secret},
		{"acme/secrets[prod].yaml", Secret},
		{"acme/private_key.json", Secret},
		{"acme/sa-key.json", Secret},
		{"acme/gcp-key.json", Secret},
		{"acme/service-account.json", Secret},
		{"acme/creds.json", Secret},
		{"acme/key.json", Secret}, // the name Google gives a service account's key
		{"acme/auth.json", Secret},
		{"acme/cookies.txt", Secret},
		{"acme/token.pickle", Secret},
		{"acme/x.credenciales.json", Secret},
		{"acme/credencial.txt", Secret},
		{"acme/secreto.yml", Secret},
		{"acme/secretos.txt", Secret},
		{"acme/Contraseñas.TXT", Secret},
		{"acme/contrasena.txt", Secret},
		{"acme/claves.txt", Secret},
		{"acme/usuarios y claves.xlsx", Secret},
		{"acme/IFC/credenciales.md", Secret}, // a stem of secret words alone, of any kind
		{"acme/passwords.xlsx", Secret},
		{"acme/Contraseñas.docx", Secret},
		{"acme/credentials", Secret},
		{"acme/secrets", Secret},
		{"acme/token", Secret},
		{"acme/upstash_secret.env.883ccc07.bak", Secret}, // a copy of a secret is one
		{"acme/db-password-prod.json.bak", Secret},
		{"acme/server.key.bak", Secret},
		{"acme/private.pem~", Secret},
		{"acme/secrets.yaml~", Secret},
		{"acme/#secrets.yaml#", Secret},
		{"acme/.#secrets.yaml", Secret},
		{"acme/.#id_rsa", Secret},
		{"acme/secrets.yaml.bak~", Secret}, // a copy of a copy
		{"acme/secrets.yaml.swo", Secret},
		{"acme/credentials.json___jb_tmp___", Secret},
		{"acme/.history/.env_20231010123456", Secret},
		{"acme/INFRA.md.883ccc07.bak", Kept},
		{"acme/api/password_reset_token.py", Kept}, // code about credentials holds none
		{"acme/api/credential_repository.py", Kept},
		{"acme/check_secrets.py", Kept},
		{"acme/docs/token-databricks-plan.md", Kept},
		{"acme/design-tokens.md", Kept},
		{"acme/capture-token-ok.jpeg", Kept},
		{"acme/tokenizer.json", Kept}, // a word is a whole word
		{"acme/key-metrics.json", Kept},
		{"acme/keyboard.json", Kept},
		{"acme/indicadores-clave.csv", Kept},
		{"acme/palabras clave.txt", Kept},
		{"acme/monkey.txt", Kept},
		{"acme/my-api.json", Kept},
		{"acme/API.json", Kept},
		{"acme/service-desk.json", Kept},
		{"acme/app/auth.py", Kept}, // a module named for what it does holds no secret: Sniff reads it
		{"acme/app/api_key.py", Kept},
		{"acme/2026", Kept}, // no extension, and no word
		{"acme/app/credentials.py", Kept},
		{"acme/app/secrets.py", Kept},
		{"acme/web/cookies.ts", Kept},
		{"acme/icons/key.png", Kept},
		{"acme/icons/key.svg", Kept},
		{"acme/docs/auth.md", Kept}, // "auth" alone names a secret in data only
		{"acme/docs/secretos.pdf", Secret},
		{"acme/auth", Secret},
		{"acme/.mcp.json", MachineOwn},
		{"acme/.MCP.json", MachineOwn},
		{"acme/mcp.json", Kept},
	} {
		if got := r.File(c.file); got != c.want {
			t.Errorf("File(%q) = %v, want %v", c.file, got, c.want)
		}
	}
}

// Found by the independent review: a path another machine's record names
// is judged by every folder above it, by name and by the ignore file.
func TestPathJudgesEveryFolderAbove(t *testing.T) {
	t.Parallel()
	r, _ := ParseRules([]byte("clients/\n"))
	for _, c := range []struct {
		p    string
		want Reason
	}{
		{"acme/app/.git/hooks/post-checkout", Repository},
		{"acme/app/.git/config", Repository},
		{"acme/.aws/credentials", Secret},
		{"acme/.kube/config", Secret},
		{"acme/secrets/prod.yaml", Secret},
		{"acme/web/node_modules/x/index.js", Derived},
		{"acme/.claude/settings.json", MachineOwn},
		{"acme/Clients/lista.csv", Ignored},
		{"acme/notes/.env", Secret},
		{"acme/notes/x.md", Kept},
		{".rukiignore", Kept},
	} {
		if got := r.Path(c.p); got != c.want {
			t.Errorf("Path(%q) = %v, want %v", c.p, got, c.want)
		}
	}
}

func TestSniffFindsCredentialsByContent(t *testing.T) {
	t.Parallel()
	for _, head := range []string{
		"-----BEGIN PRIVATE KEY-----\nMIIE",
		"-----BEGIN RSA PRIVATE KEY-----",
		"-----BEGIN OPENSSH PRIVATE KEY-----",
		"-----BEGIN EC PRIVATE KEY-----",
		"-----BEGIN ENCRYPTED PRIVATE KEY-----",
		"-----BEGIN PGP PRIVATE KEY BLOCK-----",
		"PuTTY-User-Key-File-3: ssh-ed25519",
		`{"type": "service_account", "project_id": "x"}`,
		"{\n  \"type\":\"service_account\"",
		"[default]\naws_access_key_id = x\naws_secret_access_key = y",
		"token: ghp_" + strings.Repeat("a", 36),
		"github_pat_" + strings.Repeat("A1_", 22),
		"xoxb-1234-5678-abcdef",
		"OPENAI_API_KEY=sk-proj-" + strings.Repeat("x", 30),
		"ANTHROPIC_API_KEY=sk-ant-api03-" + strings.Repeat("x", 30),
		"key=AIza" + strings.Repeat("b", 35),
		"sk_live_" + strings.Repeat("c", 24),
		"id AKIA" + strings.Repeat("Z", 16),
		`{"refresh_token": "1//0abcdefghijklmnopqrstuvwxyz"}`,
		`{"client_secret": "GOCSPX-abc123xyz"}`,
		"\x03\xd9\xa2\x9a\x67\xfb\x4b\xb5", // a KeePass database
	} {
		if !Sniff([]byte(head)) {
			t.Errorf("Sniff(%q) = false, want a credential", head)
		}
	}
	for _, head := range []string{
		"# Notes on how we keep the private key out of the repo",
		"-----BEGIN PUBLIC KEY-----",
		"-----BEGIN CERTIFICATE-----",
		`{"type": "authorized_user_docs"}`,
		"aws_access_key_id is the public half",
		"the token ghp_short is cut",
		`{"refresh_token": ""}`,
		"",
	} {
		if Sniff([]byte(head)) {
			t.Errorf("Sniff(%q) = true, want nothing", head)
		}
	}
}

func TestIgnoreRules(t *testing.T) {
	t.Parallel()
	r, errs := ParseRules([]byte("\xef\xbb\xbftemp/\r\n# made by the owner\r\n#notes\r\n\r\n*.log\r\n/acme/old\r\nacme/**/cache\r\n  \r\nreports/*.csv\r\n[abc]x.md\r\n[!d]y.md\r\nGuía.md\ninforme-?.md\n[áa]rbol.md\nkeep/**\nx/**/**/**/deep\n"))
	if len(errs) != 0 {
		t.Fatalf("errors: %v", errs)
	}
	for _, c := range []struct {
		p    string
		dir  bool
		want bool
	}{
		{"acme/evidence/temp", true, true}, // the first rule, after a byte order mark
		{"acme/#notes", false, false},      // a comment is no rule
		{"TEMP", true, true},
		{"acme/temp", false, false}, // temp/ is for folders only
		{"acme/temporal", true, false},
		{"acme/run.log", false, true},
		{"acme/deep/down/RUN.LOG", false, true},
		{"acme/logs", true, false},
		{"acme/old", true, true},
		{"ACME/OLD", false, true},
		{"x/acme/old", true, false}, // anchored at the root
		{"acme/old/sub", true, false},
		{"acme/cache", true, true}, // ** stands for no name too
		{"acme/a/b/cache", true, true},
		{"other/a/cache", true, false},
		{"reports/q3.csv", false, true},
		{"reports/2026/q3.csv", false, false}, // * stays within a name
		{"x/reports/q3.csv", false, false},
		{"ax.md", false, true},
		{"dx.md", false, false},
		{"ay.md", false, true}, // [!d] is one character not d, as in git
		{"dy.md", false, false},
		{"!y.md", false, true},
		{"guia.md", false, false},
		{"GUÍA.MD", false, true},
		{"Guı́a.md", false, true},     // a dotless i folds as I, as Fold takes it
		{"Guía.md", false, true},     // the accent apart, as macOS may write it
		{"informe-é.md", false, true}, // ? is a letter, accent and all
		{"informe-é.md", false, true},
		{"árbol.md", false, true},
		{"keep", true, false}, // keep/** is what keep holds, not keep
		{"keep", false, false},
		{"keep/x.md", false, true},
		{"keep/a/b", true, true},
		{"x/deep", true, true}, // a run of ** is one
		{"x/a/b/deep", true, true},
	} {
		if got := r.match(c.p, c.dir); got != c.want {
			t.Errorf("match(%q, dir %v) = %v, want %v", c.p, c.dir, got, c.want)
		}
	}
	if got := r.Folder("acme/evidence/temp", files("x"), nil); got != Ignored {
		t.Errorf("Folder of an ignored folder = %v", got)
	}
	if got := r.File("acme/run.log"); got != Ignored {
		t.Errorf("File of an ignored file = %v", got)
	}
	// A rule that would take every name takes neither the root nor the ignore
	// file itself, whose rules would then stop reaching the other machines.
	all, _ := ParseRules([]byte("*\n.*\n"))
	if got := all.Folder("", files("x"), nil); got != Kept {
		t.Errorf("the root under a rule of * = %v, want kept", got)
	}
	if got := all.File(IgnoreFile); got != Kept {
		t.Errorf("the ignore file under a rule of * and .* = %v, want kept", got)
	}
	// By its fold: a .RukiIgnore made on Windows is the ignore file.
	if got := all.File(".RukiIgnore"); got != Kept {
		t.Errorf("the ignore file named in another case under a rule of * and .* = %v, want kept", got)
	}
	if got := all.File("acme/" + IgnoreFile); got != Ignored {
		t.Errorf("an ignore file below the root = %v, want ignored: only the root's is the rules", got)
	}
	if got := all.Folder("acme", files("x"), nil); got != Ignored {
		t.Errorf("a folder under a rule of * = %v, want ignored", got)
	}
}

// Windows PowerShell 5.1 writes UTF-16 with ">": found by the independent
// review, such a file was taken for rules matching nothing.
func TestIgnoreFileInUTF16(t *testing.T) {
	t.Parallel()
	for _, bigEndian := range []bool{false, true} {
		units := utf16.Encode([]rune("clients/\r\n*.log\r\n"))
		data := []byte{0xff, 0xfe}
		if bigEndian {
			data = []byte{0xfe, 0xff}
		}
		for _, u := range units {
			if bigEndian {
				data = append(data, byte(u>>8), byte(u))
			} else {
				data = append(data, byte(u), byte(u>>8))
			}
		}
		r, errs := ParseRules(data)
		if len(errs) != 0 || !r.match("acme/clients", true) || !r.match("x.log", false) {
			t.Errorf("big endian %v: errors %v, rules %+v", bigEndian, errs, r.patterns)
		}
		if _, errs := ParseRules(data[:len(data)-1]); len(errs) != 1 || !errors.Is(errs[0], ErrRule) {
			t.Errorf("big endian %v, cut in a character: %v", bigEndian, errs)
		}
	}
	r, errs := ParseRules([]byte("a.md\rb.md\r")) // lone CR, as old Macs wrote
	if len(errs) != 0 || !r.match("a.md", false) || !r.match("b.md", false) {
		t.Errorf("lone CR: %v, %+v", errs, r.patterns)
	}
}

func TestRulesThatCannotBeTaken(t *testing.T) {
	t.Parallel()
	r, errs := ParseRules([]byte("!keep.md\nok.md\nback\\slash\n[unclosed\n/\nfine/**\nbad\xffutf8\n"))
	if len(errs) != 5 {
		t.Fatalf("errors: %v, want 5", errs)
	}
	for i, line := range []string{"line 1", "line 3", "line 4", "line 5", "line 7"} {
		if !errors.Is(errs[i], ErrRule) || !strings.Contains(errs[i].Error(), line) {
			t.Errorf("error %d = %v, want ErrRule saying %s", i, errs[i], line)
		}
	}
	if !r.match("ok.md", false) || !r.match("fine/x/y", false) || r.match("keep.md", false) {
		t.Error("the rules that could be taken were not kept, or one that could not was")
	}
	many := strings.Repeat("x.md\n", maxRules+3)
	r, errs = ParseRules([]byte(many))
	if len(r.patterns) != maxRules || len(errs) != 3 {
		t.Errorf("%d rules taken and %d refused, want %d and 3", len(r.patterns), len(errs), maxRules)
	}
}

// Found by the independent review: a rule of many ** took hours for each
// name. The ignore file arrives from other machines; each scan matches every
// name against every rule.
func TestManyStarsAreCheap(t *testing.T) {
	t.Parallel()
	rule := strings.Repeat("**/a/", 30) + "zzz\n" + strings.Repeat("**/", 50) + "zzz\n"
	r, errs := ParseRules([]byte(rule))
	if len(errs) != 0 {
		t.Fatal(errs)
	}
	deep := strings.TrimSuffix(strings.Repeat("a/", 100), "/")
	// Without memory a rule of ten ** over 40 names took over 20 s, and these
	// would take ages; with it, milliseconds, and well under the bound even
	// under the race detector, which runs code some ten times slower.
	done := make(chan bool, 1)
	go func() { done <- r.match(deep, true) || r.match(deep, false) }()
	select {
	case took := <-done:
		if took {
			t.Error("a rule ending in zzz took a path ending in a")
		}
	case <-time.After(15 * time.Second):
		t.Fatal("matching a deep path against rules of many ** did not end in 15 s")
	}
}

func TestNoRulesLeaveNothingOut(t *testing.T) {
	t.Parallel()
	var r Rules
	if r.match("anything/at/all", true) || r.match("x", false) {
		t.Error("the zero Rules left something out")
	}
}

func TestWordsOf(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"clientSecret":        "CLIENT SECRET",
		"storage_credentials": "STORAGE CREDENTIALS",
		"token2":              "TOKEN",
		"secrets[prod]":       "SECRETS PROD",
		"API Keys":            "API KEYS",
		"HTMLParser":          "HTMLPARSER",
		"Contraseñas":         "CONTRASEÑAS",
		"2026":                "",
	} {
		if got := strings.Join(wordsOf(in), " "); got != want {
			t.Errorf("wordsOf(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestReasonsSayWhy(t *testing.T) {
	t.Parallel()
	seen := map[string]bool{}
	for _, r := range []Reason{Kept, Repository, Derived, Litter, Secret, MachineOwn, Ignored, Reason(99)} {
		s := r.String()
		if s == "" || seen[s] {
			t.Errorf("Reason %d says %q, empty or said by another", int(r), s)
		}
		seen[s] = true
	}
}

func FuzzRules(f *testing.F) {
	for _, seed := range []string{"*.log\nx/**/y", "**/**/**/a", "[!a]b", "a/**", "\xff\xfe*\x00", "!x"} {
		f.Add(seed, "a/b/c.log")
	}
	f.Fuzz(func(t *testing.T, rules, p string) {
		r, _ := ParseRules([]byte(rules))
		if CheckPath(p) != nil {
			return
		}
		_ = r.match(p, true)
		_ = r.match(p, false)
		_ = r.Path(p)
		_ = r.File(p)
	})
}
