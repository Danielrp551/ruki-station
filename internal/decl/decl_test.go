package decl

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const layer = "profiles/default/settings.json"

// same tells whether two declarations hold the same: compared as values,
// as the reference writes its own bytes, numbers as written (found by the
// independent review of step 14c2: through float64, 1E5 and 1e5 were one).
func same(t *testing.T, got []byte, want any) bool {
	t.Helper()
	w, ok := want.(json.RawMessage)
	if !ok {
		data, err := json.Marshal(want)
		if err != nil {
			t.Fatal(err)
		}
		w = data
	}
	g, err := plain.canonical("", got)
	if err != nil {
		t.Fatalf("%s does not read: %v", got, err)
	}
	c, err := plain.canonical("", w)
	if err != nil {
		t.Fatalf("%s does not read: %v", w, err)
	}
	return g == c
}

// The Go merge makes what the reference written apart makes
// (testdata/reference.py), case by case, and either side first: the cases
// of step 14c, and those whose files hold the empty lists step 14e keeps.
func TestTheMergeIsTheReferences(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"cases.jsonl", "empties.jsonl"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			theMergeIsTheReferences(t, name)
		})
	}
}

func theMergeIsTheReferences(t *testing.T, name string) {
	f, err := os.Open(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<20)
	n := 0
	for sc.Scan() {
		var c struct {
			Path string          `json:"path"`
			Base json.RawMessage `json:"base"`
			A    json.RawMessage `json:"a"`
			B    json.RawMessage `json:"b"`
			Want json.RawMessage `json:"want"`
		}
		if err := json.Unmarshal(sc.Bytes(), &c); err != nil {
			t.Fatal(err)
		}
		base := []byte(c.Base)
		if string(c.Base) == "null" {
			base = nil
		}
		for _, sides := range [][2][]byte{{c.A, c.B}, {c.B, c.A}} {
			got, err := Merge(c.Path, base, sides[0], sides[1])
			if err != nil {
				t.Fatalf("case %d: %v", n, err)
			}
			if compact(t, got) != compact(t, c.Want) {
				t.Errorf("case %d (%s):\nbase %s\na %s\nb %s\ngot %s", n, c.Path, c.Base, sides[0], sides[1], got)
			}
			if !IsNormal(c.Path, got) {
				t.Errorf("case %d: the merge is not in normal form:\n%s", n, got)
			}
		}
		n++
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	if n < 300 {
		t.Errorf("%d cases read", n)
	}
}

// The review's cases: resolutions to a conflict's own values and a third
// meet as one conflict at the next generation, whatever the order; a third
// side meets a conflict, never a value that looks unchanged.
func TestResolutionsMeetAsOneConflict(t *testing.T) {
	t.Parallel()
	base := []byte(`{"$ruki":{"conflicts":{"/model":{"generation":1,"values":[{"value":"y"},{"value":"z"}]}}}}`)
	side := func(v string) []byte {
		return []byte(`{"$ruki":{"generations":{"/model":2}},"model":"` + v + `"}`)
	}
	y, z, w := side("y"), side("z"), side("w")
	first, err := Merge(layer, base, y, z)
	if err != nil {
		t.Fatal(err)
	}
	one, err := Merge(layer, base, first, w)
	if err != nil {
		t.Fatal(err)
	}
	second, err := Merge(layer, base, y, w)
	if err != nil {
		t.Fatal(err)
	}
	other, err := Merge(layer, base, second, z)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(one, other) {
		t.Fatalf("two orders:\n%s\n%s", one, other)
	}
	c, err := Conflicts(layer, one)
	if err != nil || len(c) != 1 || c[0].Generation != 2 || len(c[0].Values) != 3 {
		t.Errorf("conflicts %+v, %v", c, err)
	}
	// A hand edit against a resolution is a conflict, not lost.
	laptop, err := Resolve(layer, base, "/model", digestOf(t, base, `"y"`))
	if err != nil {
		t.Fatal(err)
	}
	pc := []byte(`{"$ruki":{"generations":{"/model":2}},"model":"w"}`)
	got, err := Merge(layer, base, laptop, pc)
	if err != nil {
		t.Fatal(err)
	}
	if c, _ := Conflicts(layer, got); len(c) != 1 || len(c[0].Values) != 2 {
		t.Errorf("a resolution and a hand edit: %s", got)
	}
}

func digestOf(t *testing.T, data []byte, value string) string {
	t.Helper()
	c, err := Conflicts(layer, data)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range c {
		for _, v := range x.Values {
			if v.JSON == value {
				return v.Digest
			}
		}
	}
	t.Fatalf("no value %s in %s", value, data)
	return ""
}

// A conflict is settled by a value's digest, or to no value, at the next
// generation; the other side, still in conflict as the base was, takes it.
func TestAConflictIsResolvedByDigest(t *testing.T) {
	t.Parallel()
	base := []byte(`{"$ruki":{"conflicts":{"/env/A":{"generation":0,"values":[{"absent":true},{"value":1}]}}}}`)
	resolved, err := Resolve(layer, base, "/env/A", digestOf(t, base, "1"))
	if err != nil {
		t.Fatal(err)
	}
	if want := "{\n  \"$ruki\": {\n    \"generations\": {\n      \"/env/A\": 1\n    }\n  },\n  \"env\": {\n    \"A\": 1\n  }\n}\n"; string(resolved) != want {
		t.Errorf("resolved:\n%s", resolved)
	}
	merged, err := Merge(layer, base, resolved, base)
	if err != nil || !bytes.Equal(merged, resolved) {
		t.Errorf("the other side took %s, %v", merged, err)
	}
	if got, err := Resolve(layer, base, "/env/A", "absent"); err != nil || strings.Contains(string(got), `"env"`) {
		t.Errorf("resolved to no value: %s, %v", got, err)
	}
	if c, _ := Conflicts(layer, base); len(c) != 1 || len(c[0].Values[0].Digest) != 8 || len(c[0].Values[1].Digest) != 8 {
		t.Errorf("a person types 8 hex of a digest: %+v", c)
	}
	for _, take := range []string{"zzzz", "a"} {
		if _, err := Resolve(layer, base, "/env/A", take); err == nil {
			t.Errorf("%q took a value", take)
		}
	}
	if _, err := Resolve(layer, base, "/env/B", "absent"); err == nil {
		t.Error("a unit not in conflict was resolved")
	}
}

// Sets merge by element and never conflict; a removal of an inherited
// element merges as a set; the result is sorted.
func TestSetsMergeByElement(t *testing.T) {
	t.Parallel()
	base := []byte(`{"permissions":{"allow":["a","b","c"],"defaultMode":"x"}}`)
	a := []byte(`{"permissions":{"allow":["a","c","d"],"defaultMode":"x"}}`)
	b := []byte(`{"$ruki":{"removed":["/permissions/allow/e"]},"permissions":{"allow":["b","c","a","f"],"defaultMode":"x"}}`)
	got, err := Merge(layer, base, a, b)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"$ruki":{"removed":["/permissions/allow/e"]},"permissions":{"allow":["a","c","d","f"],"defaultMode":"x"}}`
	if !same(t, got, json.RawMessage(want)) {
		t.Errorf("got %s", got)
	}
}

// Normal form: keys sorted, sets sorted without duplicates, no set, map or
// event with nothing in it, and no empty array or object at all in a file
// that is no settings layer; a file not in it is not normal.
func TestNormalForm(t *testing.T) {
	t.Parallel()
	in := []byte(`{"permissions":{"allow":["b","a","a"],"deny":[]},"env":{},"hooks":{"Stop":[]},"language":"es"}`)
	n, err := Normal(layer, in)
	if err != nil {
		t.Fatal(err)
	}
	if want := "{\n  \"language\": \"es\",\n  \"permissions\": {\n    \"allow\": [\n      \"a\",\n      \"b\"\n    ]\n  }\n}\n"; string(n) != want {
		t.Errorf("normal:\n%s", n)
	}
	if IsNormal(layer, in) || !IsNormal(layer, n) {
		t.Error("normal form told wrong")
	}
	if n, err := Normal(layer, []byte(`{}`)); err != nil || string(n) != "{}\n" {
		t.Errorf("an empty declaration: %q %v", n, err)
	}
	if n, err := Normal("profiles/work/mcp.json", []byte(`{"a":{"args":[],"env":{}},"b":{"args":["x",[]],"c":null}}`)); err != nil ||
		string(n) != "{\n  \"b\": {\n    \"args\": [\n      \"x\"\n    ],\n    \"c\": null\n  }\n}\n" {
		t.Errorf("a file that is no layer: %s %v", n, err)
	}
}

// A file that is not a declaration of its path's shapes is refused.
func TestShapesAreChecked(t *testing.T) {
	t.Parallel()
	for name, data := range map[string]string{
		"not JSON":              `{`,
		"not an object":         `[1]`,
		"two values":            `{} {}`,
		"permissions not one":   `{"permissions":[1]}`,
		"a set of numbers":      `{"permissions":{"allow":[1]}}`,
		"a map that is not":     `{"env":"x"}`,
		"a member and conflict": `{"model":"x","$ruki":{"conflicts":{"/model":{"generation":0,"values":[{"value":1},{"value":2}]}}}}`,
		"a one-value conflict":  `{"$ruki":{"conflicts":{"/model":{"generation":0,"values":[{"value":1}]}}}}`,
		"generation zero":       `{"$ruki":{"generations":{"/model":0}}}`,
		"an unknown member":     `{"$ruki":{"other":1}}`,
		"a pointer of no unit":  `{"$ruki":{"generations":{"/permissions":1}}}`,
		"an entry of two":       `{"$ruki":{"conflicts":{"/model":{"generation":0,"values":[{"value":1,"absent":true},{"value":2}]}}}}`,
		"null":                  `null`,
		"a set in conflict":     `{"$ruki":{"conflicts":{"/permissions/allow":{"generation":0,"values":[{"value":1},{"value":2}]}}}}`,
		"a map in conflict":     `{"$ruki":{"conflicts":{"/env":{"generation":0,"values":[{"value":1},{"value":2}]}}}}`,
	} {
		if _, err := Normal(layer, []byte(data)); !errors.Is(err, ErrShape) {
			t.Errorf("%s: %v", name, err)
		}
		if _, err := Merge(layer, []byte(`{}`), []byte(data), []byte(`{}`)); !errors.Is(err, ErrShape) {
			t.Errorf("%s merged: %v", name, err)
		}
	}
}

func TestKindOf(t *testing.T) {
	t.Parallel()
	for p, want := range map[string]kind{
		"shared/settings.json": settingsLayer, "profiles/work/settings.json": settingsLayer, "profiles/work/local.json": settingsLayer,
		"machines/0a1b/work/settings.json": settingsLayer, "machines/0a1b/work/local.json": settingsLayer,
		"profiles/work/profile.json": profileFile, "profiles/work/mcp.json": plain, "skills/locked.json": plain,
		"machines/0a1b/profiles.json": plain, "settings.json": plain, "profiles/settings.json": plain,
		"machines/0a1b/apply.json": applyFile, "profiles/work/apply.json": plain, "machines/0a1b/work/apply.json": plain,
		"skills/updates.json": updatesFile, "skills/versions.json": plain, "profiles/skills/updates.json": plain,
	} {
		if got := kindOf(p); got != want {
			t.Errorf("%s: %d, want %d", p, got, want)
		}
	}
}

// The declarations are the layout's files, and only them: a file carried
// under files/ is none (found by the independent review of step 14c3).
func TestDeclaration(t *testing.T) {
	t.Parallel()
	for _, p := range []string{"shared/settings.json", "profiles/work/settings.json", "profiles/work/local.json",
		"profiles/work/profile.json", "profiles/work/mcp.json", "profiles/work/launch-env.json",
		"machines/0a1b/work/settings.json", "machines/0a1b/work/local.json", "machines/0a1b/profiles.json",
		"machines/0a1b/apply.json", "skills/locked.json", "skills/clones.json", "skills/versions.json", "skills/updates.json"} {
		if !Declaration(p) {
			t.Errorf("%s is a declaration", p)
		}
	}
	for _, p := range []string{"profiles/work/files/keybindings.json", "profiles/work/files/themes/dark.json",
		"global/files/settings.json", "settings.json", "profiles/settings.json", "profiles/work/other.json",
		"machines/0a1b/work/mcp.json", "machines/0a1b/work/apply.json", "profiles/work/apply.json", "skills/other.json", "profiles/work/settings.json/x", "./shared/settings.json",
		"shared//settings.json", "profiles/work/../work/settings.json", "Shared/settings.json"} {
		if Declaration(p) {
			t.Errorf("%s is no declaration", p)
		}
	}
}

// generator makes declarations and edits for the fold test, apart from
// the reference's.
type generator struct{ r *rand.Rand }

var (
	genUnits  = []string{"/model", "/language", "/env/A", "/env/B", "/enabledPlugins/p@m", "/permissions/defaultMode"}
	genValues = []string{"", `"opus"`, `"sonnet"`, "1", "true", `{"a":1}`}
	genRules  = []string{"Bash(ls)", "Bash(git status)", "Read(//c/x/**)", "Edit(src/**)"}
)

func (g generator) doc() []byte {
	f := newFile(settingsLayer)
	for _, p := range genUnits {
		switch x := g.r.IntN(10); {
		case x < 2:
			a, b := g.r.IntN(len(genValues)), g.r.IntN(len(genValues))
			if a != b {
				f.units[p] = unit{conflict: true, values: sortedEntries(genValues[a], genValues[b]), gen: int64(g.r.IntN(3))}
			}
		case x < 8:
			if v := genValues[g.r.IntN(len(genValues))]; v != absent {
				f.units[p] = unit{value: v, gen: int64(g.r.IntN(3))}
			}
		}
	}
	f.sets["/permissions/allow"] = map[string]bool{}
	for _, r := range genRules {
		if g.r.IntN(2) == 0 {
			f.sets["/permissions/allow"][r] = true
		}
	}
	data, err := f.encode()
	if err != nil {
		panic(err)
	}
	return data
}

func sortedEntries(vs ...string) []string {
	var out []string
	for _, v := range vs {
		out = append(out, entryOf(v))
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// edit is one machine's edit: a unit changed (same generation), a conflict
// resolved (the next one), a rule added or dropped.
func (g generator) edit(data []byte) []byte {
	f, err := parse(layer, data, false)
	if err != nil {
		panic(err)
	}
	p := genUnits[g.r.IntN(len(genUnits))]
	u := f.units[p]
	switch {
	case u.conflict:
		f.units[p] = unit{value: genValues[g.r.IntN(len(genValues))], gen: u.gen + 1}
	case g.r.IntN(3) > 0:
		f.units[p] = unit{value: genValues[g.r.IntN(len(genValues))], gen: u.gen}
	default:
		if f.sets["/permissions/allow"] == nil {
			f.sets["/permissions/allow"] = map[string]bool{}
		}
		r := genRules[g.r.IntN(len(genRules))]
		f.sets["/permissions/allow"][r] = !f.sets["/permissions/allow"][r]
		if !f.sets["/permissions/allow"][r] {
			delete(f.sets["/permissions/allow"], r)
		}
	}
	out, err := f.encode()
	if err != nil {
		panic(err)
	}
	return out
}

// folds returns every fold of sides over base, in every order and grouping.
func folds(t *testing.T, base []byte, sides [][]byte) map[string]bool {
	t.Helper()
	out := map[string]bool{}
	var tree func([][]byte) [][]byte
	tree = func(s [][]byte) [][]byte {
		if len(s) == 1 {
			return s
		}
		var all [][]byte
		for i := 1; i < len(s); i++ {
			for _, l := range tree(s[:i]) {
				for _, r := range tree(s[i:]) {
					m, err := Merge(layer, base, l, r)
					if err != nil {
						t.Fatal(err)
					}
					all = append(all, m)
				}
			}
		}
		return all
	}
	var perm func([][]byte, int)
	perm = func(s [][]byte, k int) {
		if k == len(s) {
			for _, m := range tree(s) {
				out[string(m)] = true
			}
			return
		}
		for i := k; i < len(s); i++ {
			s[k], s[i] = s[i], s[k]
			perm(s, k+1)
			s[k], s[i] = s[i], s[k]
		}
	}
	perm(slices.Clone(sides), 0)
	return out
}

// Any number of sides, folded in any order and grouping, give one file
// (design 28, R1).
func TestAFoldIsTheSameInAnyOrderAndGrouping(t *testing.T) {
	t.Parallel()
	g := generator{rand.New(rand.NewPCG(14, 3))}
	for trial := range 400 {
		base := g.doc()
		var sides [][]byte
		for range 2 + g.r.IntN(3) {
			s := base
			for range 1 + g.r.IntN(2) {
				s = g.edit(s)
			}
			sides = append(sides, s)
		}
		if got := folds(t, base, sides); len(got) != 1 {
			t.Fatalf("trial %d: %d results from %d sides over\n%s", trial, len(got), len(sides), base)
		}
	}
}

// The merges' bytes are pinned, as the workspace's are: a merge is a new
// content named from its bytes, so a later step that wrote one byte otherwise
// would make every machine's merge a version of its own (design 28, 14c2).
// testdata/merges.txt was made once (RUKI_WRITE_TESTDATA set, the file
// missing): a SHA-256 of each case's merge, a line each.
func TestMergesAreWrittenAsBefore(t *testing.T) {
	t.Parallel()
	f, err := os.Open(filepath.Join("testdata", "cases.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<20)
	var got strings.Builder
	for sc.Scan() {
		var c struct {
			Path string          `json:"path"`
			Base json.RawMessage `json:"base"`
			A    json.RawMessage `json:"a"`
			B    json.RawMessage `json:"b"`
		}
		if err := json.Unmarshal(sc.Bytes(), &c); err != nil {
			t.Fatal(err)
		}
		base := []byte(c.Base)
		if string(c.Base) == "null" {
			base = nil
		}
		m, err := Merge(c.Path, base, c.A, c.B)
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(m)
		got.WriteString(hex.EncodeToString(sum[:]) + "\n")
	}
	path := filepath.Join("testdata", "merges.txt")
	want, err := os.ReadFile(path)
	if os.IsNotExist(err) && os.Getenv("RUKI_WRITE_TESTDATA") != "" {
		if err := os.WriteFile(path, []byte(got.String()), 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	if got.String() != string(want) {
		t.Error("a merge is not written as before")
	}
}

// A key holding '/' or '~' is a pointer's token escaped as RFC 6901 says,
// and comes back as it was.
func TestKeysAreEscapedInPointers(t *testing.T) {
	t.Parallel()
	odd := "a~b/c"
	base := []byte(`{"env":{"` + odd + `":"1"}}`)
	a := []byte(`{"env":{"` + odd + `":"2"}}`)
	b := []byte(`{"env":{"` + odd + `":"3"}}`)
	got, err := Merge(layer, base, a, b)
	if err != nil {
		t.Fatal(err)
	}
	c, err := Conflicts(layer, got)
	if err != nil || len(c) != 1 || c[0].Pointer != "/env/a~0b~1c" {
		t.Fatalf("conflicts %+v, %v", c, err)
	}
	back, err := Resolve(layer, got, c[0].Pointer, c[0].Values[0].Digest)
	if err != nil || !strings.Contains(string(back), `"`+odd+`": "2"`) {
		t.Errorf("resolved: %s, %v", back, err)
	}
}

// Two sides at different generations (a side that resolved again after a
// merge with a third machine): the merge takes the higher generation,
// whichever side comes first, and one value left is agreed at it.
func TestTheHigherGenerationIsTaken(t *testing.T) {
	t.Parallel()
	base := []byte(`{"$ruki":{"conflicts":{"/model":{"generation":1,"values":[{"value":"y"},{"value":"z"}]}}}}`)
	at := func(v string, g int) []byte {
		return []byte(`{"$ruki":{"generations":{"/model":` + strconv.Itoa(g) + `}},"model":"` + v + `"}`)
	}
	for name, c := range map[string]struct {
		a, b []byte
		gen  int64
		n    int
	}{
		"two values":     {at("y", 2), at("w", 3), 3, 2},
		"one value left": {at("y", 2), at("y", 3), 3, 0},
	} {
		ab, err := Merge(layer, base, c.a, c.b)
		if err != nil {
			t.Fatal(err)
		}
		ba, err := Merge(layer, base, c.b, c.a)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(ab, ba) {
			t.Errorf("%s: the order mattered:\n%s\n%s", name, ab, ba)
		}
		if g, _ := Generation(layer, ab, "/model"); g != c.gen {
			t.Errorf("%s: generation %d, want %d", name, g, c.gen)
		}
		if conflicts, _ := Conflicts(layer, ab); len(conflicts) == 0 && c.n > 0 || len(conflicts) > 0 && len(conflicts[0].Values) != c.n {
			t.Errorf("%s: %s", name, ab)
		}
		if !IsNormal(layer, ab) {
			t.Errorf("%s: not normal: %s", name, ab)
		}
	}
}

// A person types at least 4 hex of a digest; '&', '<' and '>' are written
// as they are; a pointer below a unit names none.
func TestSmallerRules(t *testing.T) {
	t.Parallel()
	base := []byte(`{"$ruki":{"conflicts":{"/model":{"generation":0,"values":[{"value":"a"},{"value":"b"}]}}}}`)
	d := digestOf(t, base, `"a"`)
	if _, err := Resolve(layer, base, "/model", d[:3]); err == nil {
		t.Error("3 hex took a value")
	}
	if _, err := Resolve(layer, base, "/model", d[:4]); err != nil {
		t.Errorf("4 hex: %v", err)
	}
	n, err := Normal(layer, []byte(`{"x":"a&b<c>"}`))
	if err != nil || !strings.Contains(string(n), `"a&b<c>"`) {
		t.Errorf("escaped: %s, %v", n, err)
	}
	if _, err := Normal(layer, []byte(`{"$ruki":{"generations":{"/language/x":1}}}`)); !errors.Is(err, ErrShape) {
		t.Errorf("a pointer below a unit: %v", err)
	}
}

// A person's edit of a conflicted unit is a resolution, at the next
// generation, however the person wrote it: the member beside the conflict,
// the member instead of it, or the conflict taken away. Found by the
// independent review of step 14c2: written by hand, the unit stayed at its
// generation, and the fold lost the edits or split.
func TestAPersonsEditIsAResolution(t *testing.T) {
	t.Parallel()
	base := []byte(`{"$ruki":{"conflicts":{"/model":{"generation":0,"values":[{"value":"y"},{"value":"z"}]}}}}`)
	beside := []byte(`{"$ruki":{"conflicts":{"/model":{"generation":0,"values":[{"value":"y"},{"value":"z"}]}}},"model":"y"}`)
	var sides [][]byte
	for _, hand := range [][]byte{[]byte(`{}`), []byte(`{"model":"y"}`), []byte(`{"model":"z"}`), beside, append([]byte("\xef\xbb\xbf"), `{"model":"w"}`...)} {
		got, err := Edited(layer, base, hand)
		if err != nil {
			t.Fatalf("%s: %v", hand, err)
		}
		if g, _ := Generation(layer, got, "/model"); g != 1 || !IsNormal(layer, got) {
			t.Errorf("%s edited to %s", hand, got)
		}
		sides = append(sides, got)
	}
	// The reviewer's case: three of them, in any order, are one conflict.
	if got := folds(t, base, sides[:3]); len(got) != 1 {
		t.Errorf("three hand edits fold to %d files", len(got))
	}
	// A generation taken away by hand is the synchronized one; a value
	// edited by hand keeps it.
	synced := []byte(`{"$ruki":{"generations":{"/model":3}},"model":"y"}`)
	got, err := Edited(layer, synced, []byte(`{"model":"z"}`))
	if err != nil {
		t.Fatal(err)
	}
	if g, _ := Generation(layer, got, "/model"); g != 3 {
		t.Errorf("an agreed unit's generation by hand: %s", got)
	}
	// Unchanged, nothing moves.
	if got, err := Edited(layer, base, base); err != nil || !bytes.Equal(got, mustNormal(t, base)) {
		t.Errorf("an unchanged conflict: %s, %v", got, err)
	}
	for name, hand := range map[string]string{
		"values edited":   `{"$ruki":{"conflicts":{"/model":{"generation":0,"values":[{"value":"y"},{"value":"q"}]}}}}`,
		"a conflict made": `{"$ruki":{"conflicts":{"/language":{"generation":0,"values":[{"value":"a"},{"value":"b"}]}}}}`,
	} {
		if _, err := Edited(layer, base, []byte(hand)); !errors.Is(err, ErrShape) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func mustNormal(t *testing.T, data []byte) []byte {
	t.Helper()
	n, err := Normal(layer, data)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// Set writes a value: an edit at its generation when the unit is agreed, a
// resolution at the next when it is in conflict, no value when nil.
func TestSetIsAnEditOrAResolution(t *testing.T) {
	t.Parallel()
	agreed := []byte(`{"$ruki":{"generations":{"/model":2}},"model":"y"}`)
	got, err := Set(layer, agreed, "/model", json.RawMessage(`"w"`))
	if err != nil {
		t.Fatal(err)
	}
	if g, _ := Generation(layer, got, "/model"); g != 2 || !strings.Contains(string(got), `"w"`) {
		t.Errorf("an agreed unit set: %s", got)
	}
	conflict := []byte(`{"$ruki":{"conflicts":{"/env/A":{"generation":4,"values":[{"value":"1"},{"value":"2"}]}}}}`)
	got, err = Set(layer, conflict, "/env/A", json.RawMessage(`"3"`))
	if err != nil {
		t.Fatal(err)
	}
	if g, _ := Generation(layer, got, "/env/A"); g != 5 || !strings.Contains(string(got), `"A": "3"`) {
		t.Errorf("a conflict set: %s", got)
	}
	got, err = Set(layer, []byte(`{"language":"es"}`), "/language", nil)
	if err != nil || string(got) != "{}\n" {
		t.Errorf("set to no value: %q, %v", got, err)
	}
	if _, err := Set(layer, []byte(`{}`), "/permissions/allow", json.RawMessage(`"x"`)); err == nil {
		t.Error("a set was set as a unit")
	}
	if _, err := Merge(layer, nil, nil, []byte(`{}`)); err == nil {
		t.Error("a merge with a side absent")
	}
}

// What the independent review of step 14c2 found taken as a declaration,
// and is not one; and what it found refused, and is one.
func TestStrictShapes(t *testing.T) {
	t.Parallel()
	for name, data := range map[string]string{
		"an entry spelled otherwise":  `{"$ruki":{"conflicts":{"/model":{"generation":0,"values":[{"Value":1},{"value":1}]}}}}`,
		"an entry absent false":       `{"$ruki":{"conflicts":{"/model":{"generation":0,"values":[{"absent":false,"value":1},{"value":2}]}}}}`,
		"an entry in capitals":        `{"$ruki":{"conflicts":{"/model":{"generation":0,"values":[{"ABSENT":true},{"value":2}]}}}}`,
		"an entry absent false alone": `{"$ruki":{"conflicts":{"/model":{"generation":0,"values":[{"absent":false},{"value":2}]}}}}`,
		"a pointer escaped wrong":     `{"$ruki":{"conflicts":{"/env/a~2b":{"generation":0,"values":[{"value":1},{"value":2}]}}}}`,
		"a pointer ending in ~":       `{"$ruki":{"generations":{"/env/a~":1}}}`,
		"a removal not a pointer":     `{"$ruki":{"removed":["env/a"]}}`,
		"a removal escaped wrong":     `{"$ruki":{"removed":["/env/a~2"]}}`,
		"a member twice":              `{"model":"a","model":"b"}`,
		"a member twice inside":       `{"env":{"A":"1","A":"2"}}`,
		"a reserved member spelled":   `{"$ruki":{"Removed":["/x"]}}`,
		"a null set":                  `{"permissions":{"allow":null}}`,
		"a conflict's generation":     `{"$ruki":{"conflicts":{"/model":{"generation":0,"values":[{"value":1},{"value":2}]}},"generations":{"/model":2}}}`,
		"a negative generation":       `{"$ruki":{"conflicts":{"/model":{"generation":-1,"values":[{"value":1},{"value":2}]}}}}`,
		"an event's with no hooks":    `{"$ruki":{"conflicts":{"/hooks/Stop":{"generation":0,"values":[{"value":[]},{"value":2}]}}}}`,
		"an empty member, a value":    `{"model":{},"$ruki":{"conflicts":{"/model":{"generation":0,"values":[{"value":1},{"value":2}]}}}}`,
	} {
		if _, err := Normal(layer, []byte(data)); !errors.Is(err, ErrShape) {
			t.Errorf("%s: %v", name, err)
		}
	}
	const other = "profiles/work/mcp.json"
	if _, err := Normal(other, []byte(`{"$ruki":{"conflicts":{"/x":{"generation":0,"values":[{"value":{}},{"value":2}]}}}}`)); !errors.Is(err, ErrShape) {
		t.Errorf("an entry with no value: %v", err)
	}
	if _, err := Normal(other, []byte(`{"x":{},"$ruki":{"conflicts":{"/x":{"generation":0,"values":[{"value":1},{"value":2}]}}}}`)); err != nil {
		t.Errorf("an empty member beside its conflict: %v", err)
	}
	for name, data := range map[string]string{
		"an event with none beside its conflict": `{"hooks":{"Stop":[]},"$ruki":{"conflicts":{"/hooks/Stop":{"generation":0,"values":[{"value":1},{"value":2}]}}}}`,
		"a null value":                           `{"model":null}`,
		"a byte order mark":                      "\xef\xbb\xbf{\"model\":\"a\"}",
		"hooks lists":                            `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"x"}]}]}}`,
		"a key holding / and ~":                  `{"env":{"a/b~c":"1"}}`,
	} {
		if _, err := Normal(layer, []byte(data)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	if n, _ := Normal(layer, []byte(`{"model":null}`)); !strings.Contains(string(n), `"model": null`) {
		t.Errorf("a null value was dropped: %s", n)
	}
}

// Two values whose digests begin alike are not taken by that beginning,
// and a digest is taken in either case.
func TestAnAmbiguousDigestTakesNone(t *testing.T) {
	t.Parallel()
	byPrefix := map[string]string{}
	var a, b string
	for i := 0; a == ""; i++ {
		v := strconv.Itoa(i)
		sum := sha256.Sum256([]byte(entryOf(v)))
		prefix := hex.EncodeToString(sum[:2])
		if other, ok := byPrefix[prefix]; ok {
			a, b = other, v
		}
		byPrefix[prefix] = v
	}
	data := []byte(`{"$ruki":{"conflicts":{"/model":{"generation":0,"values":[{"value":` + a + `},{"value":` + b + `}]}}}}`)
	sum := sha256.Sum256([]byte(entryOf(a)))
	prefix := hex.EncodeToString(sum[:2])
	if _, err := Resolve(layer, data, "/model", prefix); err == nil || errors.Is(err, ErrNoSuchValue) {
		t.Errorf("%s names two values: %v", prefix, err)
	}
	if _, err := Resolve(layer, data, "/model", strings.ToUpper(hex.EncodeToString(sum[:4]))); err != nil {
		t.Errorf("a digest in capitals: %v", err)
	}
}

// A generation at its end is never wrapped round to zero.
func TestAGenerationAtItsEndIsRefused(t *testing.T) {
	t.Parallel()
	data := []byte(`{"$ruki":{"conflicts":{"/model":{"generation":9223372036854775807,"values":[{"value":1},{"value":2}]}}}}`)
	if _, err := Resolve(layer, data, "/model", digestOf(t, data, "1")); err == nil || errors.Is(err, ErrNoSuchValue) {
		t.Error("resolved past the last generation")
	}
	if _, err := Edited(layer, data, []byte(`{"model":1}`)); err == nil {
		t.Error("edited past the last generation")
	}
}

// In skills/updates.json the trusted authors merge one by one, and the machine
// that brings is a unit (design 50).
func TestTheUpdatesSetting(t *testing.T) {
	t.Parallel()
	const p = "skills/updates.json"
	base := []byte(`{"machine":"a","trusted":["x/one"]}`)
	ours := []byte(`{"machine":"a","trusted":["x/one","x/two"]}`)
	theirs := []byte(`{"machine":"b","trusted":["x/one","y/three"]}`)
	got, err := Merge(p, base, ours, theirs)
	if err != nil {
		t.Fatal(err)
	}
	var merged struct {
		Machine string
		Trusted []string
	}
	if err := json.Unmarshal(got, &merged); err != nil || merged.Machine != "b" || strings.Join(merged.Trusted, " ") != "x/one x/two y/three" {
		t.Errorf("%s, %v", got, err)
	}
}
