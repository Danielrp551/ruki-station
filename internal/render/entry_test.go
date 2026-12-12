package render

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

// Ruki's entry is put in a file of any shape, and taken out again, with every
// other byte as it was.
func TestPutEntry(t *testing.T) {
	t.Parallel()
	const entry = `{"type":"command","command":"C:\\\\P\\\\ruki.exe","args":["notices"],"timeout":10}`
	ours := func(h string) bool { return strings.Contains(h, "ruki.exe") }
	const mine = `{ "type": "command",   "command": "mine.exe" }`
	for name, file := range map[string]string{
		"no hooks":        "{\n  \"language\": \"es\",\n  \"n\": 1.0\n}\n",
		"on one line":     `{"language":"es","x":[1, 2]}`,
		"nothing in it":   "{}\n",
		"other events":    "{\n  \"hooks\": {\n    \"Stop\": [ {\"hooks\": [" + mine + "]} ]\n  },\n  \"z\": 1\n}",
		"its own group":   "{\r\n\t\"hooks\": {\r\n\t\t\"SessionStart\": [\r\n\t\t\t{\"matcher\": \"startup\", \"hooks\": [" + mine + ", " + mine + "]}\r\n\t\t]\r\n\t}\r\n}\r\n",
		"a mark of order": "\xef\xbb\xbf{ \"hooks\": {\"SessionStart\": [{\"hooks\": [" + mine + "]}], \"Stop\": []} }",
		"a bare group":    `{"hooks":{"SessionStart":[{"matcher":"x"},{"hooks":[]},{"hooks":[` + mine + `]}]}}`,
	} {
		with, err := PutEntry([]byte(file), "SessionStart", entry, ours)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if strings.Count(string(with), "ruki.exe") != 1 || strings.Count(string(with), mine) != strings.Count(file, mine) || strings.Contains(file, "\r\n") != strings.Contains(string(with), "\r\n") {
			t.Errorf("%s, with it:\n%s", name, with)
		}
		if again, err := PutEntry(with, "SessionStart", entry, ours); err != nil || !bytes.Equal(again, with) {
			t.Errorf("%s, put again: %v\n%s", name, err, again)
		}
		if out, err := PutEntry(with, "SessionStart", "", ours); err != nil || string(out) != file {
			t.Errorf("%s, taken out: %v\n%q\nwas\n%q", name, err, out, file)
		}
		if out, err := PutEntry([]byte(file), "SessionStart", "", ours); err != nil || string(out) != file {
			t.Errorf("%s, with none to take: %v\n%s", name, err, out)
		}
	}
	// One that is not as it should be, or there twice, is put right; one in a
	// group with others leaves them.
	const old = `{"type":"command","command":"C:\\\\Old\\\\ruki.exe","args":["notices"]}`
	out, err := PutEntry([]byte(`{"hooks":{"SessionStart":[{"hooks":[`+old+`,`+mine+`]},{"hooks":[`+entry+`]},{"hooks":[`+entry+`]}]},"a":1}`), "SessionStart", entry, ours)
	if err != nil || strings.Count(string(out), "ruki.exe") != 1 || strings.Contains(string(out), "Old") || !strings.Contains(string(out), mine) {
		t.Errorf("put right: %v\n%s", err, out)
	}
	// A new file has it alone; what is no settings file is left.
	if out, err = PutEntry(nil, "SessionStart", entry, ours); err != nil || !strings.Contains(string(out), "ruki.exe") {
		t.Errorf("a new file: %v\n%s", err, out)
	}
	for _, bad := range []string{"{", "", "[]", `{"hooks":[]}`, `{"hooks":{"SessionStart":{}}}`} {
		if _, err := PutEntry([]byte(bad), "SessionStart", entry, ours); !errors.Is(err, errPatch) {
			t.Errorf("%s: %v", bad, err)
		}
	}
}
