package skills

import (
	"slices"
	"testing"
)

func TestWhatASkillMDLetsRun(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]features{
		"---\r\nname: x\r\nhooks:\r\n  Stop:\r\n    - hooks:\r\n        - type: command\r\n---\r\nbody": {Hooks: "Stop:\n    - hooks:\n        - type: command"},
		"---\nname: x\nallowed-tools:\n  - Bash(git *)\n  - Read\ndescription: y\n---\n":                {Allowed: "- Bash(git *)\n  - Read"},
		"no frontmatter, but !`whoami` and !`date`":                                                     {Inject: []string{"date", "whoami"}},
		"---\nname: x\n---\n```!\nls\npwd\n```\nand `!not` this":                                        {Inject: []string{"ls\npwd"}},
		"---\nname: hooks\ndescription: about hooks: none here\n---\nbody":                              {},
	} {
		got := featuresOf([]byte(text))
		if got.Hooks != want.Hooks || got.Allowed != want.Allowed || !slices.Equal(got.Inject, want.Inject) {
			t.Errorf("%q: %+v, want %+v", text, got, want)
		}
	}
	for allowed, shell := range map[string]bool{"Bash": true, "Bash(dbt *)": true, "PowerShell": true, "Read, Edit": false, "WebFetch": false} {
		if (features{Allowed: allowed}).shell() != shell {
			t.Errorf("%q", allowed)
		}
	}
}

// An update is held where it adds or changes what runs with no question; and
// not where it changes words alone.
func TestWhatHoldsAnUpdate(t *testing.T) {
	t.Parallel()
	old := map[string]string{
		Main:        "---\nname: x\nhooks:\n  Stop: [a]\nallowed-tools: Bash(dbt *)\n---\nNow: !`date`",
		"run.py":    "print(1)",
		"notes.md":  "a",
		"tool.data": "d",
	}
	read := func(p string) []byte {
		if s, ok := old[p]; ok {
			return []byte(s)
		}
		return nil
	}
	for name, c := range map[string]struct {
		changes []Change
		held    bool
	}{
		"words":                   {[]Change{{Path: "notes.md", Data: []byte("b")}, {Path: Main, Data: []byte(old[Main] + "\nmore words")}}, false},
		"a file goes":             {[]Change{{Path: "run.py", Gone: true}}, false},
		"the same script":         {[]Change{{Path: "run.py", Data: []byte("print(1)")}}, false},
		"a script changed":        {[]Change{{Path: "run.py", Data: []byte("print(2)")}}, true},
		"a script added":          {[]Change{{Path: "new.sh", Data: []byte("x")}}, true},
		"made executable":         {[]Change{{Path: "tool.data", Data: []byte("e"), Mode: "100755"}}, true},
		"its hooks":               {[]Change{{Path: Main, Data: []byte("---\nname: x\nhooks:\n  Stop: [b]\nallowed-tools: Bash(dbt *)\n---\nNow: !`date`")}}, true},
		"an injection":            {[]Change{{Path: Main, Data: []byte(old[Main] + " !`whoami`")}}, true},
		"its tools":               {[]Change{{Path: Main, Data: []byte("---\nname: x\nhooks:\n  Stop: [a]\nallowed-tools: Bash\n---\nNow: !`date`")}}, true},
		"tools that are no shell": {[]Change{{Path: Main, Data: []byte("---\nname: x\nhooks:\n  Stop: [a]\nallowed-tools: Read\n---\nNow: !`date`")}}, false},
		"a plugin's hooks":        {[]Change{{Path: "hooks/hooks.json", Data: []byte("{}")}}, true},
		"a plugin's manifest":     {[]Change{{Path: ".claude-plugin/plugin.json", Data: []byte("{}")}}, true},
		"its package's scripts":   {[]Change{{Path: "tool/package.json", Data: []byte(`{"scripts":{}}`)}}, true},
		"a skill within it":       {[]Change{{Path: "inner/SKILL.md", Data: []byte("---\nname: inner\nhooks:\n  Stop: [a]\n---\n")}}, true},
	} {
		if got := HeldBy(read, c.changes); (len(got) > 0) != c.held {
			t.Errorf("%s: %v", name, got)
		}
	}
}
