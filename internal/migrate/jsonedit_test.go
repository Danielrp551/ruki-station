package migrate

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"reflect"
	"strings"
	"testing"
)

// Cutting an entry must leave valid JSON, keep every other byte, and work
// wherever the entry is and however the file is laid out.
func TestRemoveProjectCutsOneEntryAndKeepsEveryOtherByte(t *testing.T) {
	t.Parallel()
	const pretty = "{\n  \"numStartups\": 3,\n  \"projects\": {\n" +
		"    \"C:/a\": {\n      \"allowedTools\": []\n    },\n" +
		"    \"C:/b\": {\n      \"x\": \"q\\\"uote}\"\n    },\n" +
		"    \"C:/c\": {}\n  },\n  \"machineID\": \"keep\"\n}\n"
	cases := []struct {
		name, in, key, want string
	}{
		{"first", pretty, "C:/a",
			"{\n  \"numStartups\": 3,\n  \"projects\": {\n    \"C:/b\": {\n      \"x\": \"q\\\"uote}\"\n    },\n    \"C:/c\": {}\n  },\n  \"machineID\": \"keep\"\n}\n"},
		{"middle", pretty, "C:/b",
			"{\n  \"numStartups\": 3,\n  \"projects\": {\n    \"C:/a\": {\n      \"allowedTools\": []\n    },\n    \"C:/c\": {}\n  },\n  \"machineID\": \"keep\"\n}\n"},
		{"last", pretty, "C:/c",
			"{\n  \"numStartups\": 3,\n  \"projects\": {\n    \"C:/a\": {\n      \"allowedTools\": []\n    },\n    \"C:/b\": {\n      \"x\": \"q\\\"uote}\"\n    }\n  },\n  \"machineID\": \"keep\"\n}\n"},
		{"only, compact", `{"projects":{"C:/a":{"t":true}},"m":1}`, "C:/a", `{"projects":{},"m":1}`},
		{"escaped key", `{"projects":{"C:\\a":1,"C:\\b":2}}`, `C:\a`, `{"projects":{"C:\\b":2}}`},
	}
	for _, tc := range cases {
		got, ok := removeProject([]byte(tc.in), tc.key)
		if !ok || string(got) != tc.want {
			t.Errorf("%s: removeProject = %v\n%s\nwant\n%s", tc.name, ok, got, tc.want)
		}
		if !json.Valid(got) {
			t.Errorf("%s: result is not valid JSON", tc.name)
		}
	}
	// Keys are compared exactly: the other spelling of a folder is another key.
	in := []byte(`{"projects":{"C:/X/REPOS":1,"C:/X/repos":2}}`)
	if got, ok := removeProject(in, "C:/x/REPOS"); ok || !bytes.Equal(got, in) {
		t.Errorf("removed an entry whose key differs: %s", got)
	}
	for _, bad := range []string{`[]`, `{"projects":[]}`, `{"projects":{"a":}}`, `not json`} {
		if got, ok := removeProject([]byte(bad), "a"); ok || string(got) != bad {
			t.Errorf("removeProject(%q) changed it: %q", bad, got)
		}
	}
}

// For any object, compact or indented, cutting any key leaves valid JSON that
// decodes to the original without that key.
func TestRemoveProjectOnGeneratedObjects(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewPCG(1, 2))
	values := []any{nil, true, 1.5, "s\"}{,", []any{1.0, "x", map[string]any{"k": []any{}}}, map[string]any{"a": map[string]any{"b": "c"}}}
	for round := range 300 {
		projects := map[string]any{}
		for i := range 1 + rng.IntN(6) {
			projects[fmt.Sprintf("C:/p%d/\u00f1\\%d", i, rng.IntN(1000))] = values[rng.IntN(len(values))]
		}
		doc := map[string]any{"before": values[rng.IntN(len(values))], "projects": projects, "zafter": 1}
		var data []byte
		if round%2 == 0 {
			data, _ = json.Marshal(doc)
		} else {
			data, _ = json.MarshalIndent(doc, "", strings.Repeat(" ", 1+rng.IntN(4)))
		}
		for key := range projects {
			got, ok := removeProject(data, key)
			if !ok || !json.Valid(got) {
				t.Fatalf("round %d, key %q: ok=%v valid=%v\n%s", round, key, ok, json.Valid(got), got)
			}
			var after map[string]any
			if err := json.Unmarshal(got, &after); err != nil {
				t.Fatal(err)
			}
			want := map[string]any{}
			for k, v := range projects {
				if k != key {
					want[k] = v
				}
			}
			if !reflect.DeepEqual(after["projects"], want) || !reflect.DeepEqual(after["before"], doc["before"]) || after["zafter"] != 1.0 {
				t.Fatalf("round %d, key %q: decoded to %v, want projects %v", round, key, after, want)
			}
		}
	}
}

func TestRemoveProjectLeavesBadInputAlone(t *testing.T) {
	t.Parallel()
	for _, bad := range []string{`{"projects":{"a":1,}}`, `{"projects":{"a" 1}}`, `{"projects":{"a":"unterminated}}`} {
		if got, ok := removeProject([]byte(bad), "a"); ok || string(got) != bad {
			t.Errorf("removeProject(%q) changed it: %q", bad, got)
		}
	}
}
