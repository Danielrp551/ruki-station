package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// Files another program holds do not hold a session: what is read by then is
// said, with what is not, and nothing said once is spent.
func TestTheHookDoesNotWaitForHeldFiles(t *testing.T) {
	for name, globs := range map[string][]string{
		"what was said":     {"config/notices-said.json"},
		"only to be read":   {"config/notices-said.json"},
		"the log":           {"config/notices.log"},
		"who this is":       {"identity.json"},
		"each declaration":  {"config/root/profiles/*/*.json", "config/root/machines/*/*.json"},
		"what was applied":  {"config/applied/*/state.json"},
		"how the last went": {"config/state/*"},
	} {
		t.Run(name, func(t *testing.T) {
			p := newProfileAt(t)
			test := filepath.Dir(p.file)
			const startup = `{"source":"startup"}`
			p.declare(`{"language":"es"}`)
			p.does()
			p.write(filepath.Join(p.ruki, "config", "notices.log"), "x\n")
			p.hook(test, startup)
			p.declare(`{"language":"es","permissions":{"allow":["Bash(a)"]}}`)
			var share uint32
			if name == "only to be read" {
				share = windows.FILE_SHARE_READ
			}
			var held []windows.Handle
			free := func() {
				for _, h := range held {
					_ = windows.CloseHandle(h)
				}
				held = nil
			}
			defer free()
			for _, g := range globs {
				files, err := filepath.Glob(filepath.Join(p.ruki, filepath.FromSlash(g)))
				if err != nil || len(files) == 0 {
					t.Fatalf("none of %s: %v", g, err)
				}
				for _, f := range files {
					if info, err := os.Stat(f); err != nil || info.IsDir() {
						continue
					}
					path, err := windows.UTF16PtrFromString(f)
					if err != nil {
						t.Fatal(err)
					}
					h, err := windows.CreateFile(path, windows.GENERIC_READ, share, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
					if err != nil {
						t.Fatalf("%s: %v", f, err)
					}
					held = append(held, h)
				}
			}
			// A held file is tried again for two seconds, one after another.
			most := noticesTime + hookWait + saidTime + 2*time.Second
			if share != 0 {
				most = hookWait + saidTime + 1300*time.Millisecond // all of it reads: what waits is the write
			}
			at := time.Now()
			said, _ := p.hook(test, startup)
			if took := time.Since(at); took > most {
				t.Errorf("it took %s", took)
			}
			free()
			// Said now, or at the next start: never neither.
			next, _ := p.hook(test, startup)
			const grew = "grew since this was last said: 1 allow rules"
			if !strings.Contains(said, grew) && !strings.Contains(next, grew) {
				t.Errorf("what widened is never said:\n%s\n%s", said, next)
			}
		})
	}
}
