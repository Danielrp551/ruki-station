package notices

import "testing"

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
