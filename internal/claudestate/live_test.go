package claudestate

import "testing"

// A registration is a session only when the program behind it can be Claude
// Code. The programs are the ones seen on real machines.
func TestOnlyClaudeCodeOrWhatMayRunItIsASession(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		program string
		want    bool
	}{
		{`C:\Users\me\.local\bin\claude.exe`, true},
		{`C:\Users\me\.local\bin\CLAUDE.EXE`, true},
		{"/usr/local/bin/claude", true},
		{"/home/me/.local/share/claude/versions/claude-2.1.332", true},
		{`C:\Program Files\nodejs\node.exe`, true},
		{"/opt/homebrew/bin/bun", true},
		{"/usr/bin/deno", true},
		{"", true}, // unreadable: counted, to stay on the safe side
		{`C:\Users\me\go\bin\peertool.exe`, false},
		{`C:\Users\me\AppData\Local\Temp\go-build1\migrate.test.exe`, false},
		{"/usr/bin/bash", false},
		{`C:\tools\claudette.exe`, false},
	} {
		if got := MayBeClaudeCode(tc.program); got != tc.want {
			t.Errorf("MayBeClaudeCode(%q) = %v, want %v", tc.program, got, tc.want)
		}
	}
}
