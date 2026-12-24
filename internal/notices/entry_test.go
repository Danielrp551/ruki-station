package notices

import (
	"strings"
	"testing"
)

// The entry is made for an installed program alone, and is known as one.
func TestEntry(t *testing.T) {
	t.Parallel()
	e, err := Entry(`C:\Users\Person\AppData\Local\Programs\ruki-station\ruki-station.exe`, `C:\Users\Person\.ruki-station`)
	if err != nil || !Ours(e) || !strings.Contains(e, `"args":["notices","--hook","--home","C:\\Users\\Person\\.ruki-station"]`) || !strings.Contains(e, `"timeout":10`) {
		t.Errorf("%s, %v", e, err)
	}
	if e, err := Entry(`C:\src\ruki-station.exe`, `C:\x`); err == nil {
		t.Errorf("a program installed nowhere: %s", e)
	}
}

// The entry is known by its program and what it is asked, however the path is
// written, and nothing else is.
func TestOurs(t *testing.T) {
	t.Parallel()
	for handler, want := range map[string]bool{
		`{"args":["notices","--hook","--home","C:\\Users\\Person\\.ruki-station"],"command":"C:\\Users\\Person\\AppData\\Local\\Programs\\ruki-station\\ruki-station.exe","timeout":10,"type":"command"}`: true,
		`{"args":["notices","--hook"],"command":"Z:\\RUKI-HOME\\AppData\\Local\\Programs\\Ruki-Station-Workspace\\RUKI-STATION.EXE","type":"command"}`:                                                    true,
		`{"args":["notices","--hook"],"command":"D:/Programs/ruki-station/ruki-station.exe","type":"command"}`:                                                                                            true,
		`{"args":["notices","--install"],"command":"D:/Programs/ruki-station/ruki-station.exe","type":"command"}`:                                                                                         false,
		`{"args":["notices"],"command":"D:/Programs/ruki-station/ruki-station.exe","type":"command"}`:                                                                                                     false,
		`{"args":["--hook","notices"],"command":"D:/Programs/ruki-station/ruki-station.exe","type":"command"}`:                                                                                            false,
		`{"args":["notices","--hook"],"command":"C:/src/ruki-station/ruki-station.exe","type":"command"}`:                                                                                                 false,
		`{"args":["notices","--hook"],"command":"D:/Programs/ruki-station/ruki-station.exe.bat","type":"command"}`:                                                                                        false,
		`{"args":["notices","--hook"],"command":"ruki-station.exe","type":"command"}`:                                                                                                                     false,
		`{"command":"D:/Programs/ruki-station/ruki-station.exe notices --hook","type":"command"}`:                                                                                                         false,
		`{"args":["notices","--hook"],"command":"D:/Programs/ruki-station/ruki-station.exe","type":"http"}`:                                                                                               false,
		`{"args":"notices --hook","command":"D:/Programs/ruki-station/ruki-station.exe","type":"command"}`:                                                                                                false,
		`[]`: false,
		``:   false,
	} {
		if got := Ours(handler); got != want {
			t.Errorf("%s: %v", handler, got)
		}
	}
}

// The conversations' entry is the notices' with --talk last, known as one.
func TestTalkEntry(t *testing.T) {
	t.Parallel()
	e, err := TalkEntry(`C:\Users\Person\AppData\Local\Programs\ruki-station\ruki-station.exe`, `C:\Users\Person\.ruki-station`)
	if err != nil || !Ours(e) || !strings.Contains(e, `"args":["notices","--hook","--home","C:\\Users\\Person\\.ruki-station","--talk"]`) {
		t.Errorf("%s, %v", e, err)
	}
	if e, err := TalkEntry(`C:\src\ruki-station.exe`, `C:\x`); err == nil {
		t.Errorf("a program installed nowhere: %s", e)
	}
	// The conversations' handlers are told from the notices' one, which is
	// Ours too but has no --talk (found by the mutations of 15c).
	if !OursTalking(e) {
		t.Errorf("the conversations' entry is not known as theirs: %s", e)
	}
	n, err := Entry(`C:\Users\Person\AppData\Local\Programs\ruki-station\ruki-station.exe`, `C:\Users\Person\.ruki-station`)
	if err != nil || !Ours(n) || OursTalking(n) {
		t.Errorf("the notices' entry taken for the conversations': %s, %v", n, err)
	}
}
