package launchers

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/launch"
)

// Installed says each launcher in the folder: its program, whether that is
// the installed launcher program, and what its .launch says; nothing else
// in the folder is said here.
func TestInstalledSaysEachLauncher(t *testing.T) {
	if got, _, err := Installed(filepath.Join(t.TempDir(), "absent"), launcherA); err != nil || got != nil {
		t.Fatalf("no folder: %v %v", got, err)
	}
	w := newWorld(t)
	apply(t, preview(t, twoProfiles(), w.options()))
	dir := w.dir
	write(t, filepath.Join(dir, "claude-work.exe"), read(t, launcherB))
	write(t, filepath.Join(dir, "lone.launch"), string(must(launch.Encode(launch.File{Format: 1, Tool: "claude", Program: w.program}))))
	write(t, filepath.Join(dir, "broken.launch"), "{")
	write(t, filepath.Join(dir, "half.exe"), read(t, launcherA))
	write(t, filepath.Join(dir, "tool.exe"), "MZ mine")
	write(t, filepath.Join(dir, "claude.exe.old-20261211T000000.000000000Z"), read(t, launcherA))
	write(t, filepath.Join(dir, LockName), "")
	if err := os.Mkdir(filepath.Join(dir, "sub.launch"), 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "mine.exe"), "MZ mine, beside a .launch")
	write(t, filepath.Join(dir, "mine.launch"), string(must(launch.Encode(launch.File{Format: 1, Tool: "claude", Program: w.program}))))
	got, compared, err := Installed(dir, w.source)
	if err != nil || !compared {
		t.Fatal(compared, err)
	}
	byName := map[string]Found{}
	for _, f := range got {
		byName[f.Name] = f
	}
	if len(got) != 6 {
		t.Fatalf("found %+v", got)
	}
	if f := byName["claude"]; f.Exe != filepath.Join(dir, "claude.exe") || !f.Current || f.Err != "" || f.File.ConfigDir != "" || f.File.Program != w.program {
		t.Errorf("claude: %+v", f)
	}
	if f := byName["claude-work"]; f.Current || f.File.ConfigDir != filepath.Join(w.home, ".claude-work") {
		t.Errorf("claude-work, of another release: %+v", f)
	}
	if f := byName["lone"]; f.Exe != "" || f.Launch != filepath.Join(dir, "lone.launch") || f.Err != "" {
		t.Errorf("a .launch alone: %+v", f)
	}
	if f := byName["broken"]; f.Err == "" {
		t.Errorf("a .launch that does not read: %+v", f)
	}
	if f := byName["half"]; f.Launch != "" || !f.Current {
		t.Errorf("a program alone: %+v", f)
	}
	if f := byName["mine"]; f.Exe != "" || f.Foreign != filepath.Join(dir, "mine.exe") {
		t.Errorf("another program beside a .launch: %+v", f)
	}
	if byName["claude"].Foreign != "" {
		t.Error("a launcher said foreign")
	}
	// Without the installed program, none is current.
	for _, source := range []string{filepath.Join(t.TempDir(), "absent.exe"), filepath.Join(dir, "tool.exe")} {
		got, compared, err = Installed(dir, source)
		if err != nil || compared || len(got) != 6 || got[1].Current {
			t.Errorf("no installed program at %s: %+v %v %v", source, got, compared, err)
		}
	}
}
