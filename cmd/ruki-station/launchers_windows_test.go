package main

import (
	"context"
	"encoding/base64"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf16"
)

// powershell runs script in Windows PowerShell, given whole as UTF-16, so
// that no character of it is read twice on the way; env is added to its
// environment.
func powershell(t *testing.T, script string, env ...string) string {
	t.Helper()
	u := utf16.Encode([]rune(script))
	b := make([]byte, 2*len(u))
	for i, c := range u {
		b[2*i], b[2*i+1] = byte(c), byte(c>>8)
	}
	c := exec.CommandContext(context.Background(), "powershell.exe", "-NoProfile", "-NonInteractive", "-EncodedCommand", base64.StdEncoding.EncodeToString(b))
	c.Env = append(os.Environ(), env...)
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("powershell: %v\n%s", err, out)
	}
	return strings.TrimSpace(string(out))
}

// The printed PATH command parses in PowerShell whatever quotes the folder's
// path holds, and its filter takes out every entry that is the folder,
// however it is written, before putting the folder first (found by the
// independent review of the second commit). Nothing touches the registry:
// the filter runs on a value given in its place.
func TestThePathCommandRunsInPowerShell(t *testing.T) {
	local := `C:\Users\D’Angelo O'Brien‘s\AppData\Local`
	dir := filepath.Join(local, "Programs", "ruki-launchers")
	var lines []string
	for _, l := range strings.Split(pathCommand(dir), "\n") {
		if strings.HasPrefix(l, "  ") {
			lines = append(lines, strings.TrimSpace(l))
		}
	}
	if len(lines) != 4 {
		t.Fatalf("the command: %q", lines)
	}
	got := powershell(t, "$s = @'\n"+strings.Join(lines, "\n")+"\n'@\n"+
		"$e = $null; $null = [System.Management.Automation.Language.Parser]::ParseInput($s, [ref]$null, [ref]$e); 'errors=' + $e.Count")
	if got != "errors=0" {
		t.Errorf("the command does not parse: %s", got)
	}
	value := `C:\Scripts;%LOCALAPPDATA%\Programs\ruki-launchers;"` + dir + `";` + strings.ToUpper(dir) + `\;C:\x;;`
	got = powershell(t, "$d = "+psQuote(dir)+"\n$p = @("+psQuote(value)+" -split ';' | "+pathFilter+")\n((@($d) + $p) -join ';')",
		"LOCALAPPDATA="+local)
	if want := dir + `;C:\Scripts;C:\x`; got != want {
		t.Errorf("the PATH would be\n%s\nnot\n%s", got, want)
	}
	if got := powershell(t, "$d = 'C:\\l'\n$p = @('' -split ';' | "+pathFilter+")\n((@($d) + $p) -join ';')"); got != `C:\l` {
		t.Errorf("an empty user PATH becomes %q", got)
	}
}

// The PATH new terminals get is the registry's, the machine's first, its
// variables expanded; this shell's is its own.
func TestTheSearchesAreTheRegistrysAndThisShells(t *testing.T) {
	s := searchesOS()
	if len(s) != 2 || !s[0].User || s[0].Fixed <= 0 || s[0].Fixed > len(s[0].Dirs) || s[1].User {
		t.Fatalf("searches %+v", s)
	}
	for _, d := range s[0].Dirs[:s[0].Fixed] {
		if strings.Contains(d, "%") {
			t.Errorf("a machine PATH folder not expanded: %s", d)
		}
	}
	if !slices.Equal(s[1].Dirs, filepath.SplitList(os.Getenv("PATH"))) {
		t.Error("this shell's PATH is not its own")
	}
}
