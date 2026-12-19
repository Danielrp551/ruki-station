package aiconfig

import (
	"encoding/json"
	"strings"
	"testing"
)

// The default of a reference is a value as any other: Claude Code sends it when
// the variable is not there. One that holds a key is taken out (55, 13), and a
// reference with none, or with another in its place, stays as it is.
func TestTheDefaultOfAReferenceIsAValue(t *testing.T) {
	t.Parallel()
	const key = "Zk4Tq9Lw2Xc7Vb1N"
	for name, c := range map[string]struct {
		entry string
		taken int
	}{
		"a header":              {`{"type":"http","url":"https://h.example/mcp","headers":{"x-api-key":"${K:-` + key + `}"}}`, 1},
		"after its scheme":      {`{"type":"http","url":"https://h.example/mcp","headers":{"Authorization":"Bearer ${K:-` + key + `}"}}`, 1},
		"the second of two":     {`{"type":"http","url":"https://h.example/mcp","headers":{"x-api-key":"${A}${K:-` + key + `}"}}`, 1},
		"a variable":            {`{"command":"p","env":{"API_KEY":"${K:-` + key + `}"}}`, 1},
		"an argument's own":     {`{"command":"p","args":["--api-key=${K:-` + key + `}"]}`, 1},
		"after a flag":          {`{"command":"p","args":["--api-key","${K:-` + key + `}"]}`, 1},
		"a parameter":           {`{"type":"http","url":"https://h.example/mcp?api_key=${K:-` + key + `}"}`, 1},
		"none":                  {`{"type":"http","url":"https://h.example/mcp","headers":{"x-api-key":"${K}"}}`, 0},
		"an empty one":          {`{"type":"http","url":"https://h.example/mcp","headers":{"x-api-key":"${K:-}"}}`, 0},
		"a scheme by default":   {`{"type":"http","url":"https://h.example/mcp","headers":{"Authorization":"${S:-Bearer} ${K}"}}`, 0},
		"of no secret variable": {`{"command":"p","env":{"REGION":"${R:-us-east-1}"}}`, 0},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			pd := &ProfileDecl{}
			out, ok := pd.server(func(f string, _ ...any) { t.Errorf("said: %s", f) }, "s", json.RawMessage(c.entry))
			if !ok || len(pd.Secrets) != c.taken {
				t.Fatalf("%d taken, want %d: %s", len(pd.Secrets), c.taken, out)
			}
			if strings.Contains(string(out), key) {
				t.Errorf("the key is in what is declared: %s", out)
			}
			if c.taken == 0 && !jsonAlike(t, out, c.entry) {
				t.Errorf("changed: %s", out)
			}
		})
	}
}

func jsonAlike(t *testing.T, a json.RawMessage, b string) bool {
	t.Helper()
	x, err := decode(a)
	if err != nil {
		t.Fatal(err)
	}
	y, err := decode(json.RawMessage(b))
	if err != nil {
		t.Fatal(err)
	}
	return string(canonical(x)) == string(canonical(y))
}
