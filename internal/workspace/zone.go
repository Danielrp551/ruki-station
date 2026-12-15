package workspace

import (
	"os"
	"strconv"
	"strings"
)

// The Mark of the Web: Windows keeps, beside a file that came from another
// zone than this machine (a download, a mail's attachment), a stream named
// Zone.Identifier saying which, and asks before running or opening such a
// file with all its powers. A scan reads the zone of each file it reads; a
// writer puts it back, so a downloaded program or document stays marked on
// every machine. Only the zone travels: the stream may also hold the
// address the file came from, which stays on the machine that has it.
//
// macOS keeps its own mark (com.apple.quarantine): not read or written yet.

// Zones as Windows numbers them. Zone 0, this machine, is no mark: Windows
// trusts such a file as one never marked.
const (
	zoneNone       = 0
	zoneInternet   = 3
	zoneRestricted = 4
)

// parseZone returns the zone a Zone.Identifier stream holding data says;
// one that says none Windows knows is the Internet's: a mark is kept, never
// dropped for not being understood.
func parseZone(data []byte) int {
	text, err := decode(data)
	if err != nil {
		return zoneInternet
	}
	for line := range strings.Lines(text) {
		key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok || !strings.EqualFold(strings.TrimSpace(key), "ZoneId") {
			continue
		}
		return ZoneOf(value)
	}
	return zoneInternet
}

// ZoneOf returns the zone that text, a number, says: the Internet's when it is
// none that Windows knows, as parseZone has it.
func ZoneOf(text string) int {
	n, err := strconv.Atoi(strings.TrimSpace(text))
	if err != nil || n < zoneNone || n > zoneRestricted {
		return zoneInternet
	}
	return n
}

// zoneStream returns what a writer puts in the Zone.Identifier stream of a
// file marked with zone: the zone alone, as Windows writes it.
func zoneStream(zone int) []byte {
	return []byte("[ZoneTransfer]\r\nZoneId=" + strconv.Itoa(zone) + "\r\n")
}

// MarkZone writes zone, a Mark of the Web as File.Zone gives it, into f, a
// file open for writing outside any root: a version restored elsewhere keeps
// the mark it came with (design, step 11, decision 5). No zone writes
// nothing; a file system that keeps no such mark keeps none.
func MarkZone(f *os.File, zone int) error { return mark(f, zone) }
