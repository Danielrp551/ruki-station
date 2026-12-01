package main

import (
	"bytes"
	"regexp"
	"strings"
	"testing"
)

func serveCLI(t *testing.T, home string, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	t.Setenv("RUKI_STATION_HOME", home)
	var out, errb bytes.Buffer
	code = run(args, &out, &errb)
	return out.String(), errb.String(), code
}

func onTerminal(t *testing.T, yes bool) {
	t.Helper()
	was := keyShownOnTerminal
	t.Cleanup(func() { keyShownOnTerminal = was })
	keyShownOnTerminal = func() bool { return yes }
}

// A key's secret is shown only on a terminal; anywhere else, as through a
// pipe to a program, the key is not even made.
func TestAKeyIsMadeOnlyOnATerminal(t *testing.T) {
	home := t.TempDir()
	onTerminal(t, false)
	out, errOut, code := serveCLI(t, home, "serve", "key", "add", "laptop")
	if code == 0 || out != "" || !strings.Contains(errOut, "only on a terminal") {
		t.Fatalf("key add off a terminal = %d %q %q", code, out, errOut)
	}
	if out, _, code := serveCLI(t, home, "serve", "key", "list"); code != 0 || out != "No keys.\n" {
		t.Errorf("a key was made off a terminal: %q", out)
	}
}

// Made on a terminal, a key's id and secret are shown once; it is listed by
// its machine's name, never with its secret, and removed by its id.
func TestKeysAreMadeListedAndRemoved(t *testing.T) {
	home := t.TempDir()
	onTerminal(t, true)
	out, errOut, code := serveCLI(t, home, "serve", "key", "add", "laptop")
	if code != 0 {
		t.Fatalf("key add = %d %s", code, errOut)
	}
	m := regexp.MustCompile(`Key (RUKI[A-Z2-7]{16}), for laptop\.\n.*\n\n  ([a-z2-7]{4}(?:-[a-z2-7]{4}){5})\n`).FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("key add showed:\n%s", out)
	}
	id, secret := m[1], m[2]
	out, _, code = serveCLI(t, home, "serve", "key", "list")
	if code != 0 || out != id+"  laptop\n" || strings.Contains(out, secret) {
		t.Errorf("key list = %q", out)
	}
	if out, _, code := serveCLI(t, home, "serve", "key", "remove", id); code != 0 || !strings.Contains(out, "removed") {
		t.Errorf("key remove = %d %q", code, out)
	}
	if out, _, _ := serveCLI(t, home, "serve", "key", "list"); out != "No keys.\n" {
		t.Errorf("after remove, key list = %q", out)
	}
	if _, errOut, code := serveCLI(t, home, "serve", "key", "remove", id); code == 0 || !strings.Contains(errOut, "no key") {
		t.Errorf("a key removed twice = %d %q", code, errOut)
	}
	for _, args := range [][]string{{"serve", "key"}, {"serve", "key", "add"}, {"serve", "key", "list", "x"}, {"serve", "key", "drop", id}} {
		if _, _, code := serveCLI(t, home, args...); code != 2 {
			t.Errorf("%v = %d, want a usage error", args, code)
		}
	}
}

// The server is given its folder and the name it is reached by, and listens
// on this machine's loopback only.
func TestServeChecksItsCommandLine(t *testing.T) {
	home := t.TempDir()
	for _, args := range [][]string{{"serve"}, {"serve", "--dir", t.TempDir()}, {"serve", "--host", "pc.example.ts.net:8443"}, {"serve", "--dir", t.TempDir(), "--host", "h:1", "extra"}} {
		if _, _, code := serveCLI(t, home, args...); code != 2 {
			t.Errorf("%v = %d, want a usage error", args, code)
		}
	}
	_, errOut, code := serveCLI(t, home, "serve", "--dir", t.TempDir(), "--host", "pc.example.ts.net:8443", "--listen", "0.0.0.0:47390")
	if code != 1 || !strings.Contains(errOut, "loopback") {
		t.Errorf("serve on every address = %d %q", code, errOut)
	}
}
