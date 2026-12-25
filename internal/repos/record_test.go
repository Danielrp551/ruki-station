package repos

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func goodRecord() Record {
	return Record{Machine: machineA, At: 1766570400, Repos: []Repo{
		{Path: "work/example/api", URL: "https://github.com/example-org/api", By: ByOwner, Git: 1 << 20, Tree: 2 << 20,
			NoPush: true, Name: "Some One", Email: "some.one@example.org", Commits: 12, Stashes: 1, Changed: true},
		{Path: "work/notes", Remote: RemoteNone, By: ByOwner},
		{Path: "work/a/b", URL: "https://github.com/example-org/b", By: ByRuki},
	}, Gone: []Gone{{Path: "old/tool", URL: "https://github.com/example-org/tool", At: 1766500000}}}
}

// A record is written sorted, and read back as it was.
func TestRecordRoundTrip(t *testing.T) {
	r := goodRecord()
	data, err := r.Encode()
	if err != nil {
		t.Fatal(err)
	}
	back, err := DecodeRecord(machineA, data)
	if err != nil {
		t.Fatal(err)
	}
	again, err := back.Encode()
	if err != nil || !bytes.Equal(again, data) {
		t.Fatalf("read back, the record is not the same:\n%s\n%s", data, again)
	}
	if back.Repos[0].Path != "work/a/b" {
		t.Errorf("the record is not sorted by path: %+v", back.Repos)
	}
	later := r
	later.At += 3600
	if !r.Same(later) {
		t.Error("two records that differ by their time alone are not the same")
	}
	changed := goodRecord()
	changed.Repos[0].Commits++
	if r.Same(changed) {
		t.Error("two records that differ by what is not pushed are the same")
	}
}

// Every field of a record from another machine is hostile (84, S4): a
// record with one that does not hold is not read at all.
func TestRecordHostileFields(t *testing.T) {
	for name, spoil := range map[string]func(r *Record){
		"a path that climbs":          func(r *Record) { r.Repos[0].Path = "../outside" },
		"an absolute path":            func(r *Record) { r.Repos[0].Path = "/etc/x" },
		"a drive":                     func(r *Record) { r.Repos[0].Path = "C:/x" },
		"a backslash":                 func(r *Record) { r.Repos[0].Path = `work\x` },
		"an empty name":               func(r *Record) { r.Repos[0].Path = "work//x" },
		"a reserved name":             func(r *Record) { r.Repos[0].Path = "work/con" },
		"a reserved name with an ext": func(r *Record) { r.Repos[0].Path = "work/NUL.txt" },
		"a short name":                func(r *Record) { r.Repos[0].Path = "work/PROGRA~1" },
		"a trailing dot":              func(r *Record) { r.Repos[0].Path = "work/x." },
		"an invisible character":      func(r *Record) { r.Repos[0].Path = "work/.gi\u200ct" },
		"a control character":         func(r *Record) { r.Repos[0].Path = "work/x\ny" },
		"a path too long":             func(r *Record) { r.Repos[0].Path = strings.Repeat("a/", 120) + "b" },
		"a path twice by case":        func(r *Record) { r.Repos[1].Path = "WORK/EXAMPLE/API" },
		"another host":                func(r *Record) { r.Repos[0].URL = "https://gitlab.com/example-org/api" },
		"a host that only begins so":  func(r *Record) { r.Repos[0].URL = "https://github.com.example.net/example-org/api" },
		"http":                        func(r *Record) { r.Repos[0].URL = "http://github.com/example-org/api" },
		"ssh":                         func(r *Record) { r.Repos[0].URL = "ssh://git@github.com/example-org/api" },
		"scp":                         func(r *Record) { r.Repos[0].URL = "git@github.com:example-org/api" },
		"file":                        func(r *Record) { r.Repos[0].URL = "file:///c/src/api" },
		"a user":                      func(r *Record) { r.Repos[0].URL = "https://someone@github.com/example-org/api" },
		"a token":                     func(r *Record) { r.Repos[0].URL = "https://x-access-token:abc@github.com/example-org/api" },
		"a .git":                      func(r *Record) { r.Repos[0].URL = "https://github.com/example-org/api.git" },
		"a query":                     func(r *Record) { r.Repos[0].URL = "https://github.com/example-org/api?x=1" },
		"a deeper path":               func(r *Record) { r.Repos[0].URL = "https://github.com/example-org/api/tree/main" },
		"an owner that begins badly":  func(r *Record) { r.Repos[0].URL = "https://github.com/-example/api" },
		"an owner with --":            func(r *Record) { r.Repos[0].URL = "https://github.com/example--org/api" },
		"a name ..":                   func(r *Record) { r.Repos[0].URL = "https://github.com/example-org/.." },
		"a name of spaces":            func(r *Record) { r.Repos[0].URL = "https://github.com/example-org/a b" },
		"an option for a URL":         func(r *Record) { r.Repos[0].URL = "--upload-pack=x" },
		"a URL and no remote":         func(r *Record) { r.Repos[0].Remote = RemoteNone },
		"no URL and no reason":        func(r *Record) { r.Repos[1].Remote = "" },
		"a maker unknown":             func(r *Record) { r.Repos[0].By = "someone" },
		"a size below nothing":        func(r *Record) { r.Repos[0].Git = -1 },
		"a size past bounds":          func(r *Record) { r.Repos[0].Tree = 1 << 50 },
		"a count below nothing":       func(r *Record) { r.Repos[0].Commits = -3 },
		"a name with a new line":      func(r *Record) { r.Repos[0].Name = "x\n[core]" },
		"an e-mail too long":          func(r *Record) { r.Repos[0].Email = strings.Repeat("e", 300) },
		"a name with spaces around":   func(r *Record) { r.Repos[0].Name = " x" },
		"a machine not an id":         func(r *Record) { r.Machine = "laptop" },
		"no time":                     func(r *Record) { r.At = 0 },
		"a gone path that climbs":     func(r *Record) { r.Gone[0].Path = "../x" },
		"a gone URL of another host":  func(r *Record) { r.Gone[0].URL = "https://example.net/a/b" },
		"gone with no time":           func(r *Record) { r.Gone[0].At = 0 },
	} {
		t.Run(name, func(t *testing.T) {
			r := goodRecord()
			spoil(&r)
			data := encodeAnyway(t, r)
			if _, err := DecodeRecord(r.Machine, data); !errors.Is(err, ErrRecord) {
				t.Errorf("a record with %s was read: %v", name, err)
			}
		})
	}
}

// encodeAnyway writes a record as a hostile machine would, unchecked.
func encodeAnyway(t *testing.T, r Record) []byte {
	t.Helper()
	r.Format = RecordFormat
	return []byte(mustJSON(t, r))
}

// A record that is not one of this format, or not of the machine whose place
// it is in, or holds more, is not read.
func TestRecordShape(t *testing.T) {
	data, err := goodRecord().Encode()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeRecord(machineB, data); !errors.Is(err, ErrRecord) {
		t.Errorf("a record in another machine's place was read: %v", err)
	}
	newer := bytes.Replace(data, []byte(`"format": 1`), []byte(`"format": 2`), 1)
	if _, err := DecodeRecord(machineA, newer); !errors.Is(err, ErrNewer) {
		t.Errorf("a newer record was read: %v", err)
	}
	more := bytes.Replace(data, []byte(`"machine":`), []byte(`"extra": 1, "machine":`), 1)
	if _, err := DecodeRecord(machineA, more); !errors.Is(err, ErrRecord) {
		t.Errorf("a record with a field this program does not know was read: %v", err)
	}
	two := append(append([]byte{}, data...), data...)
	if _, err := DecodeRecord(machineA, two); !errors.Is(err, ErrRecord) {
		t.Errorf("two records in one were read: %v", err)
	}
	huge := append([]byte(`{"format":1,"pad":"`), bytes.Repeat([]byte("x"), maxRecord)...)
	if _, err := DecodeRecord(machineA, huge); !errors.Is(err, ErrRecord) {
		t.Errorf("a record past its size was read: %v", err)
	}
	many := goodRecord()
	for i := range maxRepos + 1 {
		many.Repos = append(many.Repos, Repo{Path: "many/r" + strings.Repeat("x", i%7) + string(rune('a'+i%26)) + itoa(i), Remote: RemoteNone, By: ByOwner})
	}
	if _, err := DecodeRecord(machineA, encodeAnyway(t, many)); !errors.Is(err, ErrRecord) {
		t.Errorf("a record of more repositories than its bound was read: %v", err)
	}
}

func itoa(i int) string {
	const digits = "0123456789"
	if i < 10 {
		return digits[i : i+1]
	}
	return itoa(i/10) + digits[i%10:i%10+1]
}

// The URL a record keeps is the fetch URL as https://github.com/<owner>/<repo>,
// with nothing of a user, a password or a token, whatever the repository's
// configuration holds; anything else is no remote this program clones.
func TestURLAsKept(t *testing.T) {
	for raw, want := range map[string]string{
		"https://github.com/example-org/api":                   "https://github.com/example-org/api",
		"https://github.com/example-org/api.git":               "https://github.com/example-org/api",
		"https://GitHub.com/Example-Org/Api.GIT":               "https://github.com/Example-Org/Api",
		"https://github.com/example-org/api/":                  "https://github.com/example-org/api",
		"https://someone@github.com/example-org/api.git":       "https://github.com/example-org/api",
		"https://x-access-token:ghp_abc@github.com/o/api.git":  "https://github.com/o/api",
		"https://user:password@github.com/example-org/api.git": "https://github.com/example-org/api",
		"https://github.com/example-org/.github":               "https://github.com/example-org/.github",
		"git@github.com:example-org/api.git":                   "",
		"ssh://git@github.com/example-org/api.git":             "",
		"http://github.com/example-org/api":                    "",
		"https://github.com:443/example-org/api":               "",
		"https://gitlab.com/example-org/api":                   "",
		"https://github.com/example-org/api?x=1":               "",
		"https://github.com/example-org":                       "",
		"https://github.com/example-org/api/extra":             "",
		"C:/src/api": "",
		"../api":     "",
		"":           "",
	} {
		got := ""
		if r, ok := FromConfig(raw); ok {
			got = r.URL()
		}
		if got != want {
			t.Errorf("%q is kept as %q, not %q", raw, got, want)
		}
		if got != "" {
			if _, err := ParseURL(got); err != nil {
				t.Errorf("%q, as kept, does not read: %v", got, err)
			}
		}
	}
	r := Remote{Owner: "example-org", Name: "api"}
	if got := r.CloneURL("", "some-account"); got != "https://some-account@github.com/example-org/api.git" {
		t.Errorf("the clone URL is %q", got)
	}
}

// A pushurl that turns pushing off is a bare word; one that pushes elsewhere
// is not that.
func TestPushOff(t *testing.T) {
	for url, off := range map[string]bool{
		"no_push": true, "DISABLED": true, "the-rename-never-goes-to-the-old-repository": true,
		"": false, "https://github.com/example-org/fork": false, "git@github.com:example-org/fork": false,
		"../other": false, `C:\src\fork`: false,
	} {
		if got := pushOff(url); got != off {
			t.Errorf("pushOff(%q) is %v", url, got)
		}
	}
}

func TestLogins(t *testing.T) {
	for name, ok := range map[string]bool{
		"example-org": true, "a": true, "A1-b2": true, strings.Repeat("a", 39): true,
		"": false, "-a": false, "a-": false, "a--b": false, "a_b": false, "a.b": false, strings.Repeat("a", 40): false,
		"a b": false, "a@b": false,
	} {
		if IsLogin(name) != ok {
			t.Errorf("IsLogin(%q) is %v", name, !ok)
		}
	}
}
