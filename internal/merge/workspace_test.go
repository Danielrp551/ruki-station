package merge

import (
	"encoding/json"
	"errors"
	"maps"
	"testing"
)

// Text to merge is UTF-8 with no NUL in its first 8000 bytes, its inputs
// all with a byte order mark or none.
func TestMergeable(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		in       [][]byte
		shared   bool
		mergeAll bool
	}{
		"plain":            {[][]byte{[]byte("a\n"), []byte("b\n")}, false, true},
		"all with a BOM":   {[][]byte{WithBOM([]byte("a\n")), WithBOM([]byte("b\n"))}, true, true},
		"one with a BOM":   {[][]byte{WithBOM([]byte("a\n")), []byte("b\n")}, false, false},
		"not UTF-8":        {[][]byte{[]byte("a\xff\n"), []byte("b\n")}, false, false},
		"a NUL early":      {[][]byte{[]byte("a\x00\n"), []byte("b\n")}, false, false},
		"a NUL past 8000":  {[][]byte{append(make([]byte, 0), append(bytesOf('x', 8000), 0)...)}, false, true},
		"an empty version": {[][]byte{{}, []byte("b\n")}, false, true},
	} {
		shared, ok := Mergeable(c.in...)
		if ok != c.mergeAll || ok && shared != c.shared {
			t.Errorf("%s: Mergeable = %v, %v", name, shared, ok)
		}
	}
}

func bytesOf(b byte, n int) []byte {
	out := make([]byte, n)
	for i := range out {
		out[i] = b
	}
	return out
}

// JSON is taken strictly: one value, nothing after it, no object naming a
// member twice at any depth (the research's silent failure of a line merge).
func TestJSONStrict(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]error{
		`{"a":1,"b":[1,{"a":2}]}`:         nil,
		`[{"x":1},{"x":2}]`:               nil,
		`"text"`:                          nil,
		`{"a":1,"a":2}`:                   ErrDuplicateName,
		`{"o":{"k":"v","k":"w"}}`:         ErrDuplicateName,
		`[1,{"n":{"m":[{"z":1,"z":1}]}}]`: ErrDuplicateName,
		`{"a":{"x":1},"b":{"x":1}}`:       nil,
		`["a","a",{"a":1},"a"]`:           nil,
	} {
		err := JSONStrict([]byte(in))
		if want == nil && err != nil || want != nil && !errors.Is(err, want) {
			t.Errorf("JSONStrict(%s) = %v, want %v", in, err, want)
		}
	}
	for _, in := range []string{`{"a":1}{"b":2}`, `{"a":1`, ``, `{"a":1,}`, "\xef\xbb\xbf{}"} {
		if JSONStrict([]byte(in)) == nil {
			t.Errorf("JSONStrict(%q) took it", in)
		}
	}
}

// A CSV's records are counted as files in the wild hold them: a BOM before
// a quoted header and a bare quote parse; a semicolon or a tab separates
// where the file says so.
func TestCSVShape(t *testing.T) {
	t.Parallel()
	if d := Delimiter("csv", []byte("a;b;c\n1;2;3\n")); d != ';' {
		t.Errorf("Delimiter of a ; file = %q", d)
	}
	if d := Delimiter("TSV", []byte("a,b\n")); d != '\t' {
		t.Errorf("Delimiter of a tsv = %q", d)
	}
	if d := Delimiter("csv", []byte("a,b;c\n")); d != ',' {
		t.Errorf("Delimiter of a , file = %q", d)
	}
	counts, err := CSVShape([]byte("\"id\",\"name\"\n1,\"5\" screen\"\n2,\"a,b\"\n"), ',')
	if err != nil || !maps.Equal(counts, map[int]bool{2: true}) {
		t.Errorf("CSVShape = %v, %v", counts, err)
	}
	counts, err = CSVShape([]byte("a;b;c\n1;2\n"), ';')
	if err != nil || !maps.Equal(counts, map[int]bool{3: true, 2: true}) {
		t.Errorf("CSVShape of uneven records = %v, %v", counts, err)
	}
}

// A key named twice is found as each format's readers take keys: one
// section named twice is one section; a properties key ends at white
// space; "export" names no key; TOML's quoted, dotted and tabled spellings
// are one key, its [[arrays]] new tables, its multi-line values no keys; a
// conf directive with arguments is no key.
func TestDuplicateKey(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		format KeyFormat
		in     string
		want   string
	}{
		{KeysINI, "timeout = 30\nretries = 3\ntimeout = 60\n", "timeout"},
		{KeysINI, "[a]\nk=1\n[b]\nk=2\n", ""},
		{KeysINI, "# timeout = 1\ntimeout: 2\n", ""},
		{KeysINI, "# timeout = 1\n# timeout = 2\n; x = 1\n; x = 2\n", ""},
		{KeysTOML, "m = [\n  { x = 1 },\n  { x = 2 },\n]\n", ""},
		{KeysINI, "host=a\r\nport=1\r\nhost=b\r\n", "host"},
		{KeysINI, "Timeout = 1\ntimeout = 2\n", ""},
		{KeysINIFolded, "Timeout = 1\ntimeout = 2\n", "timeout"},
		{KeysINI, "; comment\nkey : value\nkey = other\n", "key"},
		{KeysINI, "[server]\naddress = x\n\n[client]\naddress = y\n", ""},
		{KeysINI, "url = http://a:80\nport = 80\nurl = http://b:80\n", "url"},
		{KeysINI, "[proxy]\nhost=a\n[t]\nx=1\n[proxy]\nhost=b\n", "host"},
		{KeysINIFolded, "[Proxy]\nhost=a\n[proxy]\nHOST=b\n", "host"},
		{KeysConf, "location / {\n  proxy_pass http://a;\n  proxy_pass http://b;\n}\nworker = 1\nworker = 2\n", "worker"},
		{KeysConf, "proxy_pass http://a;\nproxy_pass http://b;\n", ""},
		{KeysProperties, "timeout 30\na=1\ntimeout=60\n", "timeout"},
		{KeysProperties, "timeout:30\ntime\\ out=1\ntime\\ out=2\n", "time out"},
		{KeysProperties, "list = a, \\\n  timeout = b\ntimeout = c\n", ""},
		{KeysProperties, "! a comment\n# timeout = 1\ntimeout = 2\n", ""},
		{KeysEnv, "export TIMEOUT=30\nA=1\nTIMEOUT=60\n", "TIMEOUT"},
		{KeysEnv, "URL=http://a:8080\nURL2=http://b\n", ""},
		{KeysTOML, "[tool]\n\"timeout\" = 30\ntimeout = 60\n", "tool.timeout"},
		{KeysTOML, "tool.timeout = 1\n[tool]\ntimeout = 2\n", "tool.timeout"},
		{KeysTOML, "[[x]]\nname = 1\n[[x]]\nname = 2\n", ""},
		{KeysTOML, "a = 1\nm = [\n  [1, 2],\n  [3, 4],\n]\nb = 1\na = 2\n", "a"},
		{KeysTOML, "a = 1\nm = [\n  [1, 2],\n]\nb = 2\n", ""},
		{KeysTOML, "s = \"\"\"\na = 1\na = 2\n\"\"\"\nb = 1\n", ""},
		{KeysTOML, "[a.b]\nc = 1\n[a]\nb.c = 2\n", "a.b.c"},
		{KeysTOML, "[a] # a table\nx = 1\n[b]\nx = 2\n", ""},
	} {
		got, dup := DuplicateKey([]byte(c.in), c.format)
		if dup != (c.want != "") || got != c.want {
			t.Errorf("DuplicateKey(%q, %v) = %q, %v, want %q", c.in, c.format, got, dup, c.want)
		}
	}
}

// Markers are told by all three of their lines, in order.
func TestHasMarkers(t *testing.T) {
	t.Parallel()
	r, err := Merge([]byte("a\nb\nc\n"), []byte("a\nX\nc\n"), []byte("a\nY\nc\n"), Labels{})
	if err != nil || r.Conflicts != 1 {
		t.Fatal(r, err)
	}
	if !HasMarkers(r.Content) {
		t.Error("a merge's markers not found")
	}
	for _, in := range []string{"a\n=======\nb\n", "<<<<<<< x\nonly the first\n", ">>>>>>> y\n=======\n<<<<<<< z\n", "=======\n>>>>>>> y\n"} {
		if HasMarkers([]byte(in)) {
			t.Errorf("HasMarkers(%q)", in)
		}
	}
}

// The union of two ignore files keeps the first's lines as they are, then
// the second's that it lacks, ending a last line that has no end.
func TestUnion(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ base, a, b, want string }{
		{"", "a/\nb/\n", "b/\nc/\n", "a/\nb/\nc/\n"},
		{"", "a/\r\nb/\r\n", "c/\r\n", "a/\r\nb/\r\nc/\r\n"},
		{"", "a/", "b/\n", "a/\nb/\n"},
		{"", "", "x/\n", "x/\n"},
		{"", "a/\n", "a/\r\n", "a/\n"},
		{"", "a/\r\nb/", "c/\r\n", "a/\r\nb/\r\nc/\r\n"},
		// An exception a side took out stays out; one both keep stays; a
		// plain rule a side took out comes back, holding more.
		{"*.log\n!debug.log\nout/\n", "*.log\nout/\n", "*.log\n!debug.log\nbuild/\n", "*.log\nout/\nbuild/\n"},
		{"*.log\n!keep.log\n", "*.log\n!keep.log\na/\n", "*.log\n!keep.log\nb/\n", "*.log\n!keep.log\na/\nb/\n"},
		{"a/\nb/\n", "a/\n", "a/\nb/\nc/\n", "a/\nb/\nc/\n"},
	} {
		if got := string(Union([]byte(c.base), []byte(c.a), []byte(c.b))); got != c.want {
			t.Errorf("Union(%q, %q, %q) = %q, want %q", c.base, c.a, c.b, got, c.want)
		}
	}
}

// What JSONStrict takes is JSON to the standard library too.
func FuzzJSONStrict(f *testing.F) {
	for _, s := range []string{`{"a":1}`, `{"a":1,"a":2}`, `[1,{"b":[{}]}]`, `{"a":`, `"x"`, `{}{}`} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		if JSONStrict(data) == nil && !json.Valid(data) {
			t.Errorf("JSONStrict took %q, not JSON", data)
		}
	})
}
