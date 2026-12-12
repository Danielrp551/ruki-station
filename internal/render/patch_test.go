package render

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/aiconfig"
	"github.com/Danielrp551/ruki-station/internal/decl"
)

// home is a person's home on Windows; its folder need not be there.
var home = aiconfig.HomeOf(`C:\Users\Person`)

// The file keeps every byte the edit does not change: the order, the
// numbers and strings as written, the spaces, the line ends.
func TestPatchKeepsWhatItDoesNotChange(t *testing.T) {
	t.Parallel()
	const file = "{\n  \"b\": 1.0,\n  \"a\": \"\\u00e9<&>\\/\",\n  \"permissions\": {\n    \"allow\": [\n      \"x\",\n      \"y\"\n    ],\n    \"defaultMode\": \"plan\"\n  },\n  \"env\": {\n    \"A\": \"1\"\n  }\n}"
	for name, tc := range map[string]struct {
		in   string
		e    Edit
		want string
	}{
		"a setting changed": {file, Edit{Units: map[string]string{"/b": `{"k":[1,{}]}`}},
			strings.Replace(file, "1.0", "{\n    \"k\": [\n      1,\n      {}\n    ]\n  }", 1)},
		"one added last, in order": {file, Edit{Units: map[string]string{"/z": "2", "/c": `"C:"`}},
			strings.TrimSuffix(file, "\n}") + ",\n  \"c\": \"C:\",\n  \"z\": 2\n}"},
		"the first taken away": {file, Edit{Units: map[string]string{"/b": ""}}, strings.Replace(file, "\n  \"b\": 1.0,", "", 1)},
		"the last taken away":  {file, Edit{Units: map[string]string{"/env/A": ""}}, strings.Replace(file, ",\n  \"env\": {\n    \"A\": \"1\"\n  }", "", 1)},
		"one not there":        {file, Edit{Units: map[string]string{"/q": "", "/env/Q": "", "/hooks/Stop": ""}}, file},
		"a map's entry":        {file, Edit{Units: map[string]string{"/env/B": `"2"`}}, strings.Replace(file, "\"A\": \"1\"", "\"A\": \"1\",\n    \"B\": \"2\"", 1)},
		"a map made":           {file, Edit{Units: map[string]string{"/hooks/Stop": "[]"}}, strings.TrimSuffix(file, "\n}") + ",\n  \"hooks\": {\n    \"Stop\": []\n  }\n}"},
		"a rule out and one in": {file, Edit{Lists: map[string]ListEdit{"/permissions/allow": {Remove: []string{"x"}, Add: []string{"w", "y", "a"}}}},
			strings.Replace(file, "\n      \"x\",\n      \"y\"", "\n      \"y\",\n      \"a\",\n      \"w\"", 1)},
		"every rule out": {file, Edit{Lists: map[string]ListEdit{"/permissions/allow": {Remove: []string{"x", "y"}}}},
			strings.Replace(file, "\n    \"allow\": [\n      \"x\",\n      \"y\"\n    ],", "", 1)},
		"every rule out, the list kept": {file, Edit{Lists: map[string]ListEdit{"/permissions/allow": {Remove: []string{"x", "y"}, Keep: true}}},
			strings.Replace(file, "[\n      \"x\",\n      \"y\"\n    ]", "[]", 1)},
		"a list gone": {file, Edit{Lists: map[string]ListEdit{"/permissions/allow": {Remove: []string{"x", "y"}}}},
			strings.Replace(file, "\n    \"allow\": [\n      \"x\",\n      \"y\"\n    ],", "", 1)},
		"a list made": {"{}", Edit{Lists: map[string]ListEdit{"/permissions/deny": {Add: []string{"r"}}}}, "{\n  \"permissions\": {\n    \"deny\": [\n      \"r\"\n    ]\n  }\n}"},
		"a new file":  {"", Edit{Units: map[string]string{"/a": "1"}}, "{\n  \"a\": 1\n}\n"},
		"on one line": {`{"a": 1, "permissions": {"allow": ["x", "y"]}}`, Edit{Units: map[string]string{"/b": "2"}, Lists: map[string]ListEdit{"/permissions/allow": {Remove: []string{"x"}, Add: []string{"z"}}}}, `{"a": 1, "permissions": {"allow": [ "y", "z"]}, "b": 2}`},
		"with tabs and CRLF": {"\xef\xbb\xbf{\r\n\t\"a\": 1\r\n}\r\n", Edit{Units: map[string]string{"/b": `{"c":1}`}},
			"\xef\xbb\xbf{\r\n\t\"a\": 1,\r\n\t\"b\": {\r\n\t\t\"c\": 1\r\n\t}\r\n}\r\n"},
		"the home, in a value, a rule and a name": {`{"permissions":{"allow":["Read(C:\\Users\\Person\\a)"]}}`,
			Edit{Units: map[string]string{"/statusLine": `"Z:\\RUKI-HOME\\line.ps1"`, `/env/Z:\RUKI-HOME\x`: "1"},
				Lists: map[string]ListEdit{"/permissions/allow": {Remove: []string{`Read(Z:\RUKI-HOME\a)`}, Add: []string{`Read(Z:/RUKI-HOME/b)`}}}},
			`{"permissions":{"allow":["Read(C:/Users/Person/b)"]},"env": {` + "\n    " + `"C:\\Users\\Person\\x": 1` + "\n  " + `},"statusLine": "C:\\Users\\Person\\line.ps1"}`},
		"a rule twice": {`{"permissions":{"allow":["x","y","x"]}}`, Edit{Lists: map[string]ListEdit{"/permissions/allow": {Remove: []string{"x"}}}}, `{"permissions":{"allow":["y"]}}`},
	} {
		in := []byte(tc.in)
		if tc.in == "" {
			in = nil
		}
		got, err := Patch(in, tc.e, home)
		if err != nil || string(got) != tc.want {
			t.Errorf("%s: %v\n%s\nwant\n%s", name, err, got, tc.want)
		}
	}
}

func TestPatchRefuses(t *testing.T) {
	t.Parallel()
	one := Edit{Units: map[string]string{"/a": "1", "/env/B": "1"}, Lists: map[string]ListEdit{"/permissions/allow": {Add: []string{"x"}}}}
	for name, in := range map[string]string{"no JSON": `{"a":}`, "a comment": "// x\n{}", "a list": `[{}]`, "a string": `"{}"`, "two values": `{} {}`,
		"nothing": "", "a map that is none": `{"env":[]}`, "a list that is none": `{"permissions":{"allow":{}}}`, "a rule that is none": `{"permissions":{"allow":[1]}}`} {
		if out, err := Patch([]byte(in), one, home); err == nil {
			t.Errorf("%s: patched to %s", name, out)
		}
	}
	for name, e := range map[string]Edit{
		"a pointer too deep":      {Units: map[string]string{"/a/b/c": "1"}},
		"a list at the top":       {Lists: map[string]ListEdit{"/allow": {Add: []string{"x"}}}},
		"what is no pointer":      {Units: map[string]string{"a": "1"}},
		"a value that is no JSON": {Units: map[string]string{"/a": "{"}},
	} {
		if out, err := Patch([]byte(`{}`), e, home); err == nil {
			t.Errorf("%s: patched to %s", name, out)
		}
	}
}

// Over random files and edits, the patched file holds what the edit says and
// the rest as it was, byte for byte, member by member.
func TestPatchOverRandomFiles(t *testing.T) {
	t.Parallel()
	r := rand.New(rand.NewPCG(14, 35))
	names := []string{"a", "b", "c/d", "e~f", "é", ""}
	scalars := []string{"1", "1.50", "-0", "1e5", `"x"`, `"\ud83d\ude00 \"q\" \\"`, "null", "true", "[]", "{}", `[1, {"k" : [ ]}]`, `"a,b]}"`}
	rules := []string{"r1", "r2", `r"3`, "r,4]", "Read(//c/x/**)"}
	ws := []string{"", " ", "\n  ", "\r\n\t"}
	for trial := range 3000 {
		w := ws[r.IntN(len(ws))]
		rand := func(list []string) string { return list[r.IntN(len(list))] }
		var members []string
		for _, n := range names {
			if r.IntN(2) == 0 {
				members = append(members, w+quote(n)+w+":"+w+rand(scalars)+w)
			}
		}
		if r.IntN(2) == 0 {
			var sub []string
			for _, n := range names {
				if r.IntN(2) == 0 {
					sub = append(sub, w+quote(n)+":"+rand(scalars))
				}
			}
			members = append(members, w+`"env":{`+strings.Join(sub, ",")+w+"}")
		}
		if r.IntN(2) == 0 {
			var sub []string
			for range r.IntN(4) {
				sub = append(sub, w+quote(rand(rules))+w)
			}
			members = append(members, w+`"permissions": {"other": 1, "allow" :[`+strings.Join(sub, ",")+w+"]}")
		}
		r.Shuffle(len(members), func(i, j int) { members[i], members[j] = members[j], members[i] })
		file := "{" + strings.Join(members, ",") + w + "}" + w
		e := Edit{Units: map[string]string{}, Lists: map[string]ListEdit{}}
		for range r.IntN(3) {
			e.Units[decl.Pointer(rand(names))] = append(slices.Clone(scalars), "")[r.IntN(len(scalars)+1)]
		}
		for range r.IntN(3) {
			e.Units[decl.Pointer("env", rand(names))] = append(slices.Clone(scalars), "")[r.IntN(len(scalars)+1)]
		}
		if r.IntN(2) == 0 {
			e.Lists["/permissions/allow"] = ListEdit{Add: []string{rand(rules)}, Remove: []string{rand(rules)}, Keep: r.IntN(2) == 0}
		}
		got, err := Patch([]byte(file), e, home)
		if err != nil {
			t.Fatalf("trial %d: %v\n%s\n%+v", trial, err, file, e)
		}
		if want := edited(t, file, e); !reflect.DeepEqual(parsed(t, string(got)), want) {
			t.Fatalf("trial %d:\n%s\n%+v\nbecame\n%s\nwant %v", trial, file, e, got, want)
		}
		// Each top member the edit does not name keeps its own bytes.
		touched := map[string]bool{}
		for ptr := range e.Units {
			touched[top(ptr)] = true
		}
		if len(e.Lists) > 0 {
			touched["permissions"] = true
		}
		before, after := spans(t, file), spans(t, string(got))
		for n, text := range before {
			if !touched[n] && after[n] != text {
				t.Fatalf("trial %d: %q was %q and is %q", trial, n, text, after[n])
			}
		}
		if !touched["env"] && !touched["permissions"] && len(e.Units) == 0 && !bytes.Equal(got, []byte(file)) {
			t.Fatalf("trial %d: no edit changed the file:\n%s\n%s", trial, file, got)
		}
	}
}

// parsed is a file's content, numbers as written.
func parsed(t *testing.T, file string) map[string]any {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(file))
	dec.UseNumber()
	var x map[string]any
	if err := dec.Decode(&x); err != nil {
		t.Fatalf("%v: %s", err, file)
	}
	return x
}

// edited is what a file must hold after e, worked out apart from Patch.
func edited(t *testing.T, file string, e Edit) map[string]any {
	t.Helper()
	x := parsed(t, file)
	value := func(v string) any { return parsed(t, `{"v":`+v+`}`)["v"] }
	for _, ptr := range slices.Sorted(maps.Keys(e.Units)) {
		parts, err := decl.Tokens(ptr)
		if err != nil {
			t.Fatal(err)
		}
		v := e.Units[ptr]
		at := x
		if len(parts) == 2 {
			m, ok := x[parts[0]].(map[string]any)
			if !ok {
				if v == "" {
					continue
				}
				m = map[string]any{}
				x[parts[0]] = m
			}
			at = m
		}
		if v == "" {
			delete(at, parts[len(parts)-1])
		} else {
			at[parts[len(parts)-1]] = value(v)
		}
	}
	if m, ok := x["env"].(map[string]any); ok && len(m) == 0 {
		for ptr := range e.Units {
			if strings.HasPrefix(ptr, "/env/") {
				delete(x, "env")
			}
		}
	}
	if l, ok := e.Lists["/permissions/allow"]; ok {
		p, ok := x["permissions"].(map[string]any)
		if !ok {
			p = map[string]any{}
		}
		was, _ := p["allow"].([]any)
		is := []any{}
		for _, r := range was {
			if !slices.Contains(l.Remove, fmt.Sprint(r)) {
				is = append(is, r)
			}
		}
		for _, r := range l.Add {
			if !slices.Contains(is, any(r)) {
				is = append(is, r)
			}
		}
		delete(p, "allow")
		if len(is) > 0 || l.Keep {
			p["allow"] = is
		}
		if len(p) > 0 {
			x["permissions"] = p
		} else {
			delete(x, "permissions")
		}
	}
	return x
}

// spans are a file's top members' bytes, from their names to their values'
// ends.
func spans(t *testing.T, file string) map[string]string {
	t.Helper()
	out := map[string]string{}
	raw := []byte(file)
	for _, p := range scan(raw, bytes.IndexByte(raw, '{')).parts {
		var name string
		if err := json.Unmarshal(raw[p.key:skip(raw, p.key)], &name); err != nil {
			t.Fatal(err)
		}
		out[name] = string(raw[p.key:p.end])
	}
	return out
}
