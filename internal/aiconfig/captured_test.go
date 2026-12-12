package aiconfig

import (
	"slices"
	"strings"
	"testing"
)

// What is captured with nobody reading it is judged further than adoption
// judges: a credential written in one letter case, a token in a URL, standard
// base64. What only resembles one (a commit, a digest, an id, a path) is none.
func TestCaptureLeansFurtherToSecrecy(t *testing.T) {
	t.Parallel()
	hex := strings.Repeat("3f9a2b7c", 4)
	id := "3f9a2b7c-1d4e-4f6a-8b0c-" + "9d2e5f7a1b3c"
	seed := "JBSWY3DP" + "EHPK3PXP"
	b64 := "wJalrXUtn" + "FEMIK7MDENG/bPxRf" + "iCYz9TqLm2Ks"
	for text, want := range map[string]string{
		"Bash(MY_SETTING=" + hex + " run)":        "a value written as a key, given to MY_SETTING",
		"tool --cred " + hex + hex:                "a value written as a key, given to cred",
		"curl -H 'X-Thing: " + id + "' https://x": "a value written as a key, given to X-Thing",
		"https://x/y?k=" + strings.ToUpper(hex):   "a value written as a key, given to k",
		"setx THING " + hex:                       "a value written as a key, given to THING",
		"oathtool --totp -b seed=" + seed:         "a value written as a key, given to seed",
		"git clone https://" + hex + "@git.x/o/r": "a token in a URL",
		"x " + b64:                                                      "a long random string",
		"Bash(DB_PASS=hunter run)":                                      "a value given to DB_PASS", // adoption's rules hold here too
		"tool " + "shpat_" + hex:                                        "a key known by its prefix",
		"docker login -u me -p hunter2abc reg.x":                        "a password given to a command",
		"curl -u " + hex + ": https://api.x/v1":                         "a password given to a command",
		"htpasswd -b users.txt me hunter2":                              "a password given to a command",
		"openssl enc -k x -pass pass:hunter2":                           "a password given to a command",
		"echo " + hex + " | docker login --username x --password-stdin": "a password given to a command",
		"Bash(aws configure set aws_secret_access_key:*)":               "what the group's scan takes for one",
	} {
		if got := ElementSecrets(text); !slices.Contains(got, want) {
			t.Errorf("%q: %v, want %q", text, got, want)
		}
		if want == "a value written as a key, given to THING" && looksSecret(text) {
			t.Errorf("%q: adoption's own rules take it", text)
		}
	}
	for _, text := range []string{
		"Bash(git show " + hex + hex[:8] + ")", "git rebase --onto " + hex + hex[:8] + " main", "git diff --base=" + hex + hex[:8],
		"install.ps1 -Commit " + hex + hex[:8] + " -Expected " + hex + hex, "SOURCE_SHA256=" + hex + hex, "claude --resume " + id,
		"x --session-id " + id, "AZURE_TENANT_ID=" + id, "{" + strings.ToUpper(id) + "}", "BUILD_NAME=" + hex, "CACHE_PATH=" + hex, "X=" + strings.Repeat("0", 32), "X=" + strings.Repeat("ab", 16),
		"LEVEL=WINDOWSSERVER", "NAME=ABCDEFGHIJKLMNOPQRS", "https://someone@host.example/r.git", "https://a-long-user-name@host/r",
		"https://${GITHUB_TOKEN_VALUE}@github.com/o/r", "ssh://git@github.com/o/r",
		"Read(//c/Users/Person551/AppData/Local/Temp/tool/895e5347724b2f9f/c20b5f102a224183/**)",
		"cp /c/Program1/Common7/Tools2/vsdevcmd9/ext3/Bin64 x", "Edit(/src/Project2/internal/Sub3/File4/**)",
		"https://github.com/o/r/blob/" + hex + hex[:8] + "/internal/A1b/C2d.go", "mcp__server__do_a_thing",
		// Found by the independent review: commits and ids given to common
		// nouns, and Claude Code's own variables with a secret's word.
		"docker pull ghcr.io/o/app:" + hex + hex[:8], "az account set --subscription " + id, "az login --tenant " + id, "gcloud run --project " + id,
		"gh pr create --head " + hex + hex[:8], "git log --format=%H oid=" + hex + hex[:8], "docker logs -f " + hex + hex, "claude -r " + id,
		"CLAUDE_CODE_API_KEY_HELPER_TTL_MS=3600000", "CLAUDE_CODE_SKIP_BEDROCK_AUTH=1", "SSH_AUTH_SOCK=/tmp/agent.sock", "pass:${PW}", "docker login -p $TOKEN x",
		"aws s3api get-object --bucket b --key folder1/file2.txt out", "deploy --thing " + hex + hex[:8], "run thing=" + id,
	} {
		if got := ElementSecrets(text); len(got) > 0 {
			t.Errorf("%q taken for a secret: %v", text, got)
		}
	}
}

// A setting is judged by its name and by every string in it, the names in a
// map too.
func TestUnitSecrets(t *testing.T) {
	t.Parallel()
	hex := strings.Repeat("3f9a2b7c", 4)
	for name, tc := range map[string]struct {
		parts []string
		value string
		want  string
	}{
		"a variable named a secret":        {[]string{"env", "MY_TOKEN"}, `"x"`, "a value given to MY_TOKEN"},
		"a number in one":                  {[]string{"env", "DB_PASS"}, `1234`, "a value given to DB_PASS"},
		"a variable written as a key":      {[]string{"env", "THING"}, `"` + hex + `"`, "a value given to THING"},
		"a setting written as a key":       {[]string{"thing"}, `"` + hex + `"`, "a value given to thing"},
		"a member named a secret":          {[]string{"thing"}, `{"a":{"apiKey":"Ab3dEf9hIj"}}`, "a value given to apiKey"},
		"a member written as a key":        {[]string{"thing"}, `{"a":["` + hex + `"]}`, "a value given to a"},
		"a name that is a secret":          {[]string{"thing"}, `{"` + fake("hf_", 11) + `":1}`, "a key known by its prefix"},
		"a string inside lists":            {[]string{"thing"}, `[[{"x":"run --password hunter"}]]`, "a value given to --password"},
		"one that does not read":           {[]string{"thing"}, `{`, "it does not read"},
		"one in a list with no command":    {[]string{"allowedMcpServers"}, `[{"serverCommand":["npx","--password","hunter"]}]`, "a value given to --password"},
		"one with spaces":                  {[]string{"thing"}, `{"password":"correct horse battery"}`, "a value given to password"},
		"a header, with its scheme":        {[]string{"thing"}, `{"headers":{"Authorization":"Bearer abc123def456"}}`, "a value given to Authorization"},
		"docker's, in exec form":           {[]string{"hooks", "Stop"}, `[{"hooks":[{"command":"docker","args":["login","-u","me","-p","hunter2abc"]}]}]`, "a password given to a command"},
		"one inside a list of words":       {[]string{"hooks", "Stop"}, `[{"hooks":[{"command":"a.exe","args":["--password","hunter"]}]}]`, "a value given to --password"},
		"a header's, a plain word":         {[]string{"thing"}, `{"headers":{"X-Api-Key":"correcthorse"}}`, "a value given to X-Api-Key"},
		"a password, a short word":         {[]string{"thing"}, `{"password":"hunt"}`, "a value given to password"},
		"a password that is a number":      {[]string{"thing"}, `{"password":12345678}`, "a value given to password"},
		"a variable's name that is one":    {[]string{"env", fake("ghp_", 11)}, `"1"`, "a key known by its prefix"},
		"what the group's scan holds":      {[]string{"client_secret"}, `"placeholder"`, "what the group's scan takes for one"},
		"a credential in a variable's way": {[]string{"env", "URL"}, `"postgres://u:Pw0rd9@h/db"`, "a password in a postgres URL"},
	} {
		if got := UnitSecrets(tc.parts, tc.value); !slices.Contains(got, tc.want) {
			t.Errorf("%s: %v, want %q", name, got, tc.want)
		}
	}
	for name, tc := range map[string]struct {
		parts []string
		value string
	}{
		"a switch with a secret's word": {[]string{"env", "CLAUDE_CODE_SKIP_BEDROCK_AUTH"}, `"1"`},
		"a time with one":               {[]string{"env", "CLAUDE_CODE_API_KEY_HELPER_TTL_MS"}, `"3600000"`},
		"a command that logs in":        {[]string{"awsAuthRefresh"}, `"aws sso login --profile dev1"`},
		"a command in exec form":        {[]string{"hooks", "Stop"}, `[{"hooks":[{"command":"a.exe","args":["--out","b.txt","--level","3"]}]}]`},
		"a variable":                    {[]string{"env", "EDITOR"}, `"code"`},
		"a variable of an id":           {[]string{"env", "TENANT_ID"}, `"3f9a2b7c-1d4e-4f6a-8b0c-9d2e5f7a1b3c"`},
		"a secret's setting":            {[]string{"env", "API_KEY_FILE"}, `"/run/key"`},
		"what a rule does with a key":   {[]string{"sandbox"}, `{"credentials":{"envVars":{"GITHUB_TOKEN":"deny"}}}`},
		"a switch":                      {[]string{"voiceEnabled"}, `true`},
		"an entry of another map":       {[]string{"modelSettings", "MY_TOKEN"}, `{"effortLevel":"low"}`},
	} {
		if got := UnitSecrets(tc.parts, tc.value); len(got) > 0 {
			t.Errorf("%s taken for a secret: %v", name, got)
		}
	}
	// Nor is a name said that is one: it reads as a value given to it, or as
	// a parameter given one.
	if found := ElementSecrets("https://x/y?token" + hex + "=" + fake("ghp_", 11)); !slices.Contains(found, "a key known by its prefix") || strings.Contains(strings.Join(found, " "), hex[:8]) {
		t.Errorf("a parameter's name: %v", found)
	}
	for _, s := range append(ElementSecrets("curl -u "+hex+":"+hex+" https://x"), UnitSecrets([]string{"thing"}, `{"`+hex+`":"`+hex+`"}`)...) {
		if strings.Contains(s, hex[:8]) {
			t.Errorf("a name written as a key was said: %s", s)
		}
	}
	// What it says names rules and names, never a value.
	for _, s := range UnitSecrets([]string{"env", "THING"}, `"`+hex+`"`) {
		if strings.Contains(s, hex[:8]) {
			t.Errorf("a value was said: %s", s)
		}
	}
}

// An event's hooks lose the handlers that look like they hold a credential,
// alone, and a group that does in what it matches or is left with none.
func TestSplitHooks(t *testing.T) {
	t.Parallel()
	bad := `{"command":"x --password hunter","type":"command"}`
	const good, other = `{"args":[],"command":"a.exe","type":"command"}`, `{"command":"b.exe","type":"command"}`
	type at [2]int
	check := func(name, value string, known func(string) bool, want string, left ...at) {
		t.Helper()
		kept, out, err := SplitHooks(value, known)
		var places []at
		for _, l := range out {
			places = append(places, at{l.Group, l.Handler})
			if len(l.Found) != 1 {
				t.Errorf("%s: left for %v", name, l.Found)
			}
		}
		if err != nil || kept != want || !slices.Equal(places, left) {
			t.Errorf("%s: kept %s, left %v, %v", name, kept, places, err)
		}
	}
	for name, tc := range map[string]struct {
		value, kept string
		left        []at
	}{
		"none":                           {`[{"hooks":[` + good + `],"matcher":"Bash"}]`, `[{"hooks":[` + good + `],"matcher":"Bash"}]`, nil},
		"one handler of a group":         {`[{"hooks":[` + good + `,` + bad + `,` + other + `],"matcher":"Bash"}]`, `[{"hooks":[` + good + `,` + other + `],"matcher":"Bash"}]`, []at{{0, 1}}},
		"a group left with none":         {`[{"hooks":[` + other + `]},{"hooks":[` + bad + `],"matcher":"Edit"}]`, `[{"hooks":[` + other + `]}]`, []at{{1, 0}}},
		"every group":                    {`[{"hooks":[` + bad + `,{"command":"y --password hunter"}]}]`, ``, []at{{0, 0}, {0, 1}}},
		"what a group matches":           {`[{"hooks":[` + good + `],"matcher":"Bash(DB_PASS=hunter x)"},{"hooks":[` + other + `]}]`, `[{"hooks":[` + other + `]}]`, []at{{0, -1}}},
		"a group that is none":           {`["x --password hunter",{"hooks":[` + other + `]}]`, `[{"hooks":[` + other + `]}]`, []at{{0, -1}}},
		"a group with no handlers":       {`[{"hooks":[],"matcher":"a"},{"hooks":[` + bad + `,` + other + `]}]`, `[{"hooks":[],"matcher":"a"},{"hooks":[` + other + `]}]`, []at{{1, 0}}},
		"a value that is no list, good":  {`{"a":1}`, `{"a":1}`, nil},
		"a value that is no list, a bad": {`{"a":"x --password hunter"}`, ``, []at{{-1, -1}}},
	} {
		check(name, tc.value, nil, tc.kept, tc.left...)
	}
	// One declared or applied already stays, and only it.
	check("a known handler", `[{"hooks":[`+bad+`,{"command":"y --password hunter","type":"command"}]}]`, func(h string) bool { return h == bad }, `[{"hooks":[`+bad+`]}]`, at{0, 1})
	// So does a group whose matcher is known, and a value that is no list.
	const matcher = `{"matcher":"Bash(DB_PASS=hunter x)"}`
	check("a known matcher", `[{"hooks":[`+good+`,`+bad+`],"matcher":"Bash(DB_PASS=hunter x)"}]`, func(p string) bool { return p == matcher },
		`[{"hooks":[`+good+`],"matcher":"Bash(DB_PASS=hunter x)"}]`, at{0, 1})
	const odd = `{"a":"x --password hunter"}`
	check("a known value that is no list", odd, func(p string) bool { return p == odd }, odd)
	if _, _, err := SplitHooks(`[`, nil); err == nil {
		t.Error("hooks that do not read were split")
	}
	// Each part says its own ways.
	_, left, err := SplitHooks(`[{"hooks":[`+bad+`,{"command":"DB_PASS=hunter run"}]}]`, nil)
	if err != nil || len(left) != 2 || !slices.Equal(left[0].Found, []string{"a value given to --password"}) || !slices.Equal(left[1].Found, []string{"a value given to DB_PASS"}) {
		t.Errorf("the ways of each: %+v, %v", left, err)
	}
}

// A name with a switch's, a size's or a program's word in it is a setting's
// only when what it is given is one: a credential so named is one still.
func TestSettingsNamedAsSecrets(t *testing.T) {
	t.Parallel()
	hex := strings.Repeat("3f9a2b7c", 4)
	for _, name := range []string{"MS_CLIENT_SECRET", "MAX_API_KEY", "ENABLE_BANKING_API_KEY", "HELPER_TOKEN", "USE_AUTH_TOKEN", "HOURS_API_KEY", "MS_GRAPH_TOKEN"} {
		for _, value := range []string{hex, "hunter2hunter2", "Zx98Q~Kq2Lm7PwR4tY.uB1cD3eF5gH7iJ9kLmN0", "/ab/Cd9Ef3Gh7"} {
			if found := UnitSecrets([]string{"env", name}, `"`+value+`"`); len(found) == 0 {
				t.Errorf("env %s=%s is taken for none", name, value)
			}
			if found := ElementSecrets("Bash(" + name + "=" + value + " run)"); len(found) == 0 && value[0] != '/' {
				t.Errorf("a rule with %s=%s is taken for none", name, value)
			}
		}
	}
	for name, value := range map[string]string{"CLAUDE_CODE_SKIP_BEDROCK_AUTH": "1", "CLAUDE_CODE_SKIP_VERTEX_AUTH": "true", "CLAUDE_CODE_API_KEY_HELPER_TTL_MS": "3600000",
		"SSH_AUTH_SOCK": "/tmp/agent.sock", "AWS_AUTH_HELPER": `C:\\x\\y.cmd`} {
		if found := UnitSecrets([]string{"env", name}, `"`+value+`"`); len(found) > 0 {
			t.Errorf("env %s=%s: %v", name, value, found)
		}
		if found := ElementSecrets("Bash(" + name + "=" + value + " run)"); len(found) > 0 {
			t.Errorf("a rule with %s=%s: %v", name, value, found)
		}
	}
	// A password may be all digits, and one setting beside a credential does
	// not hide it.
	for _, text := range []string{"MAX_DB_PASSWORD=12345678 run", "API_KEY_TTL_MS=1 API_KEY_TTL_MS=" + hex + " run", "x --max-token hunter2hunter2"} {
		if found := ElementSecrets(text); len(found) == 0 {
			t.Errorf("%q is taken for none", text)
		}
	}
}
