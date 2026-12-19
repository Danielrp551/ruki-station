package aiconfig

import (
	"path/filepath"
	"strings"
	"testing"
)

// Keys with the look of real ones are put together when the test runs, so no
// file of the repository holds one.
func fake(prefix string, n int) string { return prefix + strings.Repeat("aB3", n) }

// A name is a secret's by its words, not by a letter run inside a longer
// word: TOKENS is a count, AUTHOR a person, AUTH_TYPE a choice.
func TestSecretNamesByTheirWords(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"MY_API_TOKEN", "x-api-key", "X-Api-Key", "exaApiKey", "APIKey", "ANTHROPIC_AUTH_TOKEN", "DB_PASS",
		"PGPASSWORD", "Authorization", "GH_PAT", "AWS_SECRET_ACCESS_KEY", "ZOTERO_API_KEY", "key", "api-key", "SESSION_TOKEN",
		// The second review's: Claude Code's own credential variable, a
		// header, a webhook's URL, other words for a password.
		"OTEL_EXPORTER_OTLP_HEADERS", "MCP_AUTH_HEADER", "SLACK_WEBHOOK_URL", "SENTRY_DSN", "MYSQL_PWD", "DB_PW", "GPG_PASSPHRASE"} {
		if !secretKey(name) {
			t.Errorf("%s is no secret's name", name)
		}
	}
	for _, name := range []string{"MAX_THINKING_TOKENS", "CLAUDE_CODE_MAX_OUTPUT_TOKENS", "MAX_MCP_OUTPUT_TOKENS", "GIT_AUTHOR_NAME",
		"AUTH_TYPE", "API_KEY_FILE", "AWS_ACCESS_KEY_ID", "EDITOR", "KEYBINDINGS", "token-limit", "LEVEL", "max-tokens", "monkey", ""} {
		if secretKey(name) {
			t.Errorf("%s is taken for a secret's name", name)
		}
	}
	// Words split at case changes: apiKeyValue's KEY is only a word apart.
	for name, want := range map[string]string{"exaApiKey": "EXA API KEY", "APIKey": "API KEY", "api2Key": "API2 KEY",
		"x-api-key": "X API KEY", "apiKeyValue": "API KEY VALUE", "MAX_TOKENS": "MAX TOKENS"} {
		if got := strings.Join(nameWords(name), " "); got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
	if !secretKey("apiKeyValue") {
		t.Error("apiKeyValue is no secret's name")
	}
}

// within compares paths without letter case: macOS ignores it, and its
// EvalSymlinks keeps the case a path was given in.
func TestWithin(t *testing.T) {
	t.Parallel()
	sep := string(filepath.Separator)
	for path, want := range map[string]bool{
		"a" + sep + ".claude":             true,
		"A" + sep + ".CLAUDE":             true,
		"A" + sep + ".CLAUDE" + sep + "x": true,
		"a" + sep + ".claudette":          false,
		"a":                               false,
	} {
		if got := within(path, "a"+sep+".claude"); got != want {
			t.Errorf("%s: %v", path, got)
		}
	}
}

// What the review found carried as values is said a secret, by rule and
// name, never by value; what only resembles one is not.
func TestSecretsByTheirLook(t *testing.T) {
	t.Parallel()
	hex := strings.Repeat("3f9a2b7c", 4)
	random := strings.Repeat("Xq7Lm2Pz9K", 4)
	for text, want := range map[string]string{
		"Bash(python x.py --mongo-uri 'mongodb+srv://admin:Hunter2pass@cluster0.x.mongodb.net/db')": "a password in a mongodb+srv URL",
		`Bash(SECRET_KEY="abcdef123456" python manage.py)`:                                          "a value given to SECRET_KEY",
		"Bash(curl -H 'X-API-Key: literalvalue99' https://x)":                                       "a value given to X-API-Key",
		"Bash(HF_TOKEN=" + fake("hf_", 11) + " python train.py)":                                    "a key known by its prefix",
		"stripe charges list --api-key " + fake("sk_live_", 8):                                      "a key known by its prefix",
		"curl -H 'Authorization: Bearer " + hex + "' https://api.x":                                 "an authorization credential",
		"Authorization=Bearer abcdef0123456789abcdef":                                               "an authorization credential",
		"https://mcp.exa.ai/mcp?exaApiKey=0f1e2d3c-4b5a-6978-8a9b-0c1d2e3f4a5b":                     "a URL parameter exaApiKey",
		"postgres://u:Pw0rd!@db/x":                                                                  "a password in a postgres URL",
		"https://me:" + fake("ghs_", 11) + "@github.com/o/private.git":                              "a key known by its prefix",
		fake("eyJ", 5) + "." + fake("eyJ", 5) + ".sig":                                              "a key known by its prefix",
		"value " + random:            "a long random string",
		"run --token " + fake("", 4): "a value given to --token",
		"Bash(DB_PASS=hunter run)":   "a value given to DB_PASS",
		"x --password=hunter22":      "a value given to --password",
		// A long value is a key even in one letter case.
		"run --token abcdefghijklmnopqrst": "a value given to --token",
		// The second review's: an assignment inside another, any
		// authorization scheme, a URL password that starts with an escape
		// or has no user, tools' password options, values set by name.
		"$env:MY_TOKEN='Ab3dEf9hIj'; run":                                            "a value given to MY_TOKEN",
		"kubectl create secret generic x --from-literal=password=Hunter2x":           "a value given to password",
		"docker build --build-arg=NPM_TOKEN=Ab3dEf9hIjKl .":                          "a value given to NPM_TOKEN",
		"gcloud run deploy --set-env-vars=API_KEY=Ab3dEf9hIjKl":                      "a value given to API_KEY",
		"https://x.example/cb#access_token=Ab3dEf9hIjKl":                             "access_token",
		"curl -H 'Authorization: Token " + hex + "a1b2c3d4' https://api.x":           "an authorization credential",
		"curl -H 'Authorization: SSWS 00Ab3dEf9hIjKl' https://okta.x":                "an authorization credential",
		"postgres://u:%23Pass9@h/db":                                                 "a password in a postgres URL",
		"redis://:Pw0rd9@cache:6379":                                                 "a password in a redis URL",
		"curl -u admin:Pw0rd9 https://x":                                             "a password given to a command",
		"mysql -u root -pPw0rd9 db":                                                  "a password given to a command",
		"sqlcmd -S x -P Pw0rd9":                                                      "a password given to a command",
		"aws configure set aws_secret_access_key Ab3d/Ef9hIjKl+Mn":                   "a value given to aws_secret_access_key",
		"setx API_TOKEN Ab3dEf9hIjKl":                                                "a value given to API_TOKEN",
		`[Environment]::SetEnvironmentVariable("API_TOKEN", "Ab3dEf9hIjKl", "User")`: "a value given to API_TOKEN",
		// Its probes after the fixes: more tools' passwords, a connection
		// string, a webhook, a signature, a password flag's plain word, a
		// quote escaped, a capital name with no underscore.
		"sshpass -p Hunter2pass ssh me@host":                                             "a password given to a command",
		"Driver={ODBC};Server=x;UID=sa;Pwd=Hunter2pass;":                                 "a password given to a command",
		"https://hooks.slack.com/services/" + "T0A1B2C3D/B0A1B2C3D/" + fake("", 8):       "a key known by its prefix",
		"https://acct.blob.core.windows.net/c/f?sv=2022-11-02&sig=Abc%2Bdef%2Fghi123JKL": "a URL parameter sig",
		"x --password hunter --user root":                                                "a value given to --password",
		`Bash(export SECRET_KEY=\"Ab3dEf9hIjKl\")`:                                       "a value given to SECRET_KEY",
		"Bash(PWD=Hunter2x run)":                                                         "a value given to PWD",
		`curl -H "X-Auth: Bearer 9f8e7d6c5b4a39281706"`:                                  "an authorization credential",
	} {
		if found := secretsIn(text); !strings.Contains(strings.Join(found, "|"), want) {
			t.Errorf("%q: %v, want %q", text, found, want)
		}
	}
	for _, text := range []string{
		"mcp__task-master-ai__get_tasks", "Skill(ask-questions-if-underspecified)", "Bash(git checkout -b fix/disk-space-cleanup-script)",
		"Bash(git show 9df0154c08aa7e1b0c64f6f7ad0a07a7f3d4e2b1)", "{4D36E968-E325-11CE-BFC1-08002BE10318}",
		`C:\Users\me\AppData\Local\Temp\TestAdoptProposesDeclarations1234567\001`, "Authorization: Bearer ${TOKEN}",
		"Bash(API_KEY=$(cat key) run)", "claude --max-tokens 4096", "x --token-limit 100000", "https://github.com/o/r.git",
		"Bash(export API_KEY=*)", "git@github.com:o/r.git", "PATH=/usr/bin:/home/me/bin", "Read(//c/Users/me/.ssh/**)",
		"x-api-key: ${RUKI_MCP_X_KEY}", "mcp__claude_ai_Gmail__apply_sensitive_message_label",
		// Found on the laptop by the first rules: a commit message, a test's
		// node, a branch.
		`Bash(git commit -m "auth: refactor the login")`, "Bash(pytest tests/test_auth.py::TestLogin::test_ok)",
		"Bash(git checkout -b fix/auth-hardening)", "password: forgotten flow", "--token placeholder", "SECRET_KEY=/run/key.pem",
		// auth names a provider in free text; a short value is a flag or an
		// id, not a secret.
		"serve --auth=github", "Bash(PRIMARY_KEY=id x)", "Bash(USE_TOKEN=1 run)",
		// The second review's: a flag after a secret's flag, a flag that
		// reads the password from stdin, "basic" as a mode, a test's name,
		// curl's headers, a user and group, a URL with no password.
		"gpg --list-secret-keys --keyid-format=long",
		"aws ecr get-login-password | docker login --username AWS --password-stdin 123456789012.dkr.ecr.us-east-1.amazonaws.com",
		"tool --mode basic --output-dir=results", "go test -run TestAdoptV2HandlesS3AndK8sConfigs ./...",
		`curl --header "Accept: application/json" https://x`, "docker run -u 1000:1000 img", "git push -u origin main",
		"REDIS_URL=redis://cache:6379",
		// Found on the laptop by the third rules: PowerShell's headers with
		// the token in a variable; a commit message's subject.
		`Bash(powershell -c "$h = @{ Authorization = \"Bearer $token\" }; irm x -Headers $h")`,
		`Bash(git commit -m "token: TokenProvider2 refactor")`,
		"npx create-app --template basic --typescript-version=5",
		// An alphabet in a password generator: long runs of one class.
		"Bash(tr -dc ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789abcdefghijklmnopqrstuvwxyz < /dev/urandom)",
	} {
		if found := secretsIn(text); len(found) > 0 {
			t.Errorf("%q taken for a secret: %v", text, found)
		}
	}
}

func TestOnlyReferences(t *testing.T) {
	t.Parallel()
	for v, want := range map[string]bool{"${TOKEN}": true, "Bearer ${TOKEN}": true, "${A:-x}": false, "Bearer ${A:-x}": false,
		"${A:-}": true, "${S:-Bearer} ${T}": true, "${A:-$B}": true, "Bearer abc ${T}": false,
		"plain": false, "": false, "${A}${B}": true} {
		if onlyReferences(v) != want {
			t.Errorf("%q: %v", v, !want)
		}
	}
}
