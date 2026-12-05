package workspace

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/windows"
)

func junction(t *testing.T, link, target string) {
	t.Helper()
	if out, err := exec.CommandContext(t.Context(), "cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Skipf("no junction made: %v %s", err, out)
	}
}

func TestWriteNeverFollowsAJunction(t *testing.T) {
	t.Parallel()
	root, outside := t.TempDir(), t.TempDir()
	put(t, outside, "x.md", "outside\n")
	junction(t, filepath.Join(root, "sub"), outside)
	w := writer(t, root)
	for _, p := range []Put{
		{Path: "sub/x.md", Data: data("in"), Expect: sum("outside\n")},
		{Path: "sub/new.md", Data: data("in")},
		{Path: "sub", Data: data("in")},
	} {
		if _, err := w.Write(p); !errors.Is(err, ErrRefused) {
			t.Errorf("Write(%s) = %v, want ErrRefused", p.Path, err)
		}
	}
	if err := w.Remove("sub/x.md", sum("outside\n")); !errors.Is(err, ErrRefused) {
		t.Errorf("Remove through a junction = %v, want ErrRefused", err)
	}
	if want := []string{"x.md"}; !slices.Equal(tree(t, outside), want) || content(t, outside, "x.md") != "outside\n" {
		t.Errorf("outside: %v, %q", tree(t, outside), content(t, outside, "x.md"))
	}
}

// A folder swapped for a junction while the content is written: the check
// just before the replacement refuses it, and nothing lands outside. A
// folder above it cannot be renamed meanwhile: Windows refuses while the
// handle of the folder written is open.
func TestWriteNoticesAFolderSwappedForAJunction(t *testing.T) {
	t.Parallel()
	root, outside := t.TempDir(), t.TempDir()
	put(t, root, "sub/deep/x.md", "inside\n")
	put(t, outside, "deep/x.md", "inside\n")
	probe := filepath.Join(t.TempDir(), "probe")
	junction(t, probe, outside)
	w := writer(t, root)
	swap := func() {
		if err := os.Rename(filepath.Join(root, "sub"), filepath.Join(root, "above")); err == nil {
			t.Error("a folder above the one written was renamed while it was written")
		}
		if err := os.Rename(filepath.Join(root, "sub", "deep"), filepath.Join(root, "moved")); err != nil {
			t.Fatal(err)
		}
		junction(t, filepath.Join(root, "sub", "deep"), filepath.Join(outside, "deep"))
	}
	w.checking = swap
	_, err := w.Write(Put{Path: "sub/deep/x.md", Data: data("new\n"), Expect: sum("inside\n")})
	if !errors.Is(err, ErrRefused) {
		t.Errorf("Write = %v, want ErrRefused", err)
	}
	if want := []string{"deep/", "deep/x.md"}; !slices.Equal(tree(t, outside), want) || content(t, outside, "deep/x.md") != "inside\n" {
		t.Errorf("outside: %v, %q", tree(t, outside), content(t, outside, "deep/x.md"))
	}
}

// A folder the writer listed as one, and that became a junction since, is
// refused by asking the disk, not the listing.
func TestWriteAsksTheDiskNotItsListingOfAJunction(t *testing.T) {
	t.Parallel()
	root, outside := t.TempDir(), t.TempDir()
	w := writer(t, root)
	if _, err := w.Write(Put{Path: "sub/a.md", Data: data("a\n")}); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(root, "sub"), filepath.Join(root, "moved")); err != nil {
		t.Fatal(err)
	}
	junction(t, filepath.Join(root, "sub"), outside)
	if _, err := w.Write(Put{Path: "sub/b.md", Data: data("b\n")}); !errors.Is(err, ErrRefused) {
		t.Errorf("Write = %v, want ErrRefused", err)
	}
	if got := tree(t, outside); len(got) != 0 {
		t.Errorf("outside: %v", got)
	}
}

// Names another program gives meanwhile, in another case, are learnt: the
// writer uses them rather than make a second name, which Windows refuses.
func TestWriteLearnsNamesMadeMeanwhile(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	w := writer(t, root)
	if _, err := w.Write(Put{Path: "a.md", Data: data("a\n")}); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "Made"), 0o700); err != nil {
		t.Fatal(err)
	}
	if got, err := w.Write(Put{Path: "made/c.md", Data: data("c\n")}); err != nil || got.Path != "Made/c.md" {
		t.Errorf("Write into a folder made meanwhile = %q, %v", got.Path, err)
	}
	made := func() { put(t, root, "B.md", "made here\n") }
	if _, err := w.Write(Put{Path: "b.md", Data: &changing{data("new\n"), made}}); !errors.Is(err, ErrChanged) {
		t.Errorf("Write of a file made meanwhile = %v, want ErrChanged", err)
	}
	if got, err := w.Write(Put{Path: "b.md", Data: data("new\n"), Expect: sum("made here\n")}); err != nil || got.Path != "B.md" {
		t.Errorf("Write over it = %q, %v", got.Path, err)
	}
}

// zoneAt returns the zone stream of the file at path, "" for none.
func zoneAt(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path + ":" + zoneStreamName)
	if errors.Is(err, os.ErrNotExist) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// A file keeps the Mark of the Web it came with, and only that one.
func TestWritePutsTheZoneBack(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	w := writer(t, root)
	full := filepath.Join(root, "setup.exe")
	if _, err := w.Write(Put{Path: "setup.exe", Data: data("MZ"), Zone: 3}); err != nil {
		t.Fatal(err)
	}
	if got := zoneAt(t, full); got != "[ZoneTransfer]\r\nZoneId=3\r\n" {
		t.Errorf("zone stream %q", got)
	}
	if _, err := w.Write(Put{Path: "setup.exe", Data: data("MZ2"), Expect: sum("MZ")}); err != nil {
		t.Fatal(err)
	}
	if got := zoneAt(t, full); got != "" {
		t.Errorf("a version with no zone kept the old one: %q", got)
	}
	if _, err := w.Write(Put{Path: "setup.exe", Data: data("MZ3"), Expect: sum("MZ2"), Zone: 4}); err != nil {
		t.Fatal(err)
	}
	if got := zoneAt(t, full); got != "[ZoneTransfer]\r\nZoneId=4\r\n" {
		t.Errorf("zone stream %q", got)
	}
	if want := []string{"setup.exe"}; !slices.Equal(tree(t, root), want) {
		t.Errorf("tree %v, want %v", tree(t, root), want)
	}
}

// A scan reads the zone of what it reads, through the handle it read with.
func TestScanReadsTheZone(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	for name, stream := range map[string]string{
		"internet.exe": "[ZoneTransfer]\r\nZoneId=3\r\nHostUrl=https://example.com/internet.exe\r\n",
		"trusted.pdf":  "[ZoneTransfer]\r\nZoneId=2\r\n",
		"odd.docx":     "nothing Windows wrote",
	} {
		full := put(t, root, name, "x")
		if err := os.WriteFile(full+":"+zoneStreamName, []byte(stream), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	put(t, root, "plain.md", "x")
	s, err := Scanner{Root: root, MaxSize: 1 << 20}.Scan(ctx, Scan{})
	if err != nil {
		t.Fatal(err)
	}
	zones := map[string]int{}
	for _, f := range s.Files {
		zones[f.Path] = f.Zone
	}
	want := map[string]int{"internet.exe": 3, "trusted.pdf": 2, "odd.docx": 3, "plain.md": 0}
	for p, z := range want {
		if zones[p] != z {
			t.Errorf("%s: zone %d, want %d", p, zones[p], z)
		}
	}
	if len(zones) != len(want) {
		t.Errorf("files %v", zones)
	}
}

// open opens path as another program would, with access and sharing, and
// returns how to close it.
func open(t *testing.T, path string, access, share uint32) func() {
	t.Helper()
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(p, access, share, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	return func() { _ = windows.CloseHandle(h) }
}

// Found by the review: a program with the file open for writing, sharing its
// deletion as Node does, lost what it wrote after the replacement. It is
// busy; and so is a file a program reads without sharing its deletion.
func TestWriteLeavesAFileInUse(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name          string
		access, share uint32
	}{
		{"written, sharing all", windows.GENERIC_READ | windows.GENERIC_WRITE, windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE},
		{"read, not sharing deletion", windows.GENERIC_READ, windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE},
		// Found by the second review: not even looked at, a plain error.
		{"held, sharing nothing", windows.GENERIC_READ, 0},
		{"written, sharing only writing", windows.GENERIC_WRITE, windows.FILE_SHARE_WRITE},
	} {
		root := t.TempDir()
		full := put(t, root, "state.json", "{}\n")
		release := open(t, full, tc.access, tc.share)
		w := writer(t, root)
		if _, err := w.Write(Put{Path: "state.json", Data: data("{\"remote\":1}\n"), Expect: sum("{}\n")}); !errors.Is(err, ErrBusy) {
			t.Errorf("%s: Write = %v, want ErrBusy", tc.name, err)
		}
		if err := w.Remove("state.json", sum("{}\n")); !errors.Is(err, ErrBusy) {
			t.Errorf("%s: Remove = %v, want ErrBusy", tc.name, err)
		}
		release()
		if want := []string{"state.json"}; !slices.Equal(tree(t, root), want) || content(t, root, "state.json") != "{}\n" {
			t.Errorf("%s: tree %v, content %q", tc.name, tree(t, root), content(t, root, "state.json"))
		}
	}
}

// Found by the review: a marker another program held let a write into a
// folder whose scan said it was unknown.
func TestWriteIntoAFolderWhoseMarkerCannotBeRead(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	marker := put(t, root, "cache/.gitignore", "*\n")
	hold(t, marker)
	w := writer(t, root)
	if _, err := w.Write(Put{Path: "cache/new.md", Data: data("x")}); err == nil || !strings.Contains(err.Error(), "cannot be told") {
		t.Errorf("Write = %v", err)
	}
	if content(t, root, "cache/new.md") != "" {
		t.Error("it was written")
	}
}

// dacl returns the access list of the file at path, as SDDL.
func dacl(t *testing.T, path string) string {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	return sd.String()
}

// setDACL gives the file at path the access list sddl says.
func setDACL(t *testing.T, path, sddl string, how windows.SECURITY_INFORMATION) {
	t.Helper()
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		t.Fatal(err)
	}
	list, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|how, nil, nil, list, nil); err != nil {
		t.Fatal(err)
	}
}

// Found by the review: a file replaced lost the access list its owner set,
// taking its folder's, which let other users change it, and its hidden
// mark. A list wholly inherited stays as it was.
func TestWriteKeepsTheProtectionOfWhatItReplaces(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	plain := put(t, root, "plain.md", "x\n")
	owner := put(t, root, "owner.md", "x\n")
	setDACL(t, owner, "D:P(A;;FA;;;OW)(A;;FA;;;SY)", windows.PROTECTED_DACL_SECURITY_INFORMATION)
	granted := put(t, root, "granted.md", "x\n")
	setDACL(t, granted, "D:(A;;FR;;;BU)", windows.UNPROTECTED_DACL_SECURITY_INFORMATION)
	hidden := put(t, root, "hidden.md", "x\n")
	p, err := syscall.UTF16PtrFromString(hidden)
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetFileAttributes(p, windows.FILE_ATTRIBUTE_HIDDEN); err != nil {
		t.Fatal(err)
	}
	before := map[string]string{}
	for _, f := range []string{plain, owner, granted, hidden} {
		before[f] = dacl(t, f)
	}
	w := writer(t, root)
	for _, name := range []string{"plain.md", "owner.md", "granted.md", "hidden.md"} {
		// Its protection put back, the file keeps the time it was given,
		// and is returned with its hash: the next scan trusts it.
		got, err := w.Write(Put{Path: name, Data: data("y\n"), Expect: sum("x\n"), Time: when.UnixNano()})
		if err != nil {
			t.Fatalf("Write(%s) = %v", name, err)
		}
		if got.ModTime != when.UnixNano() || got.Hash != sum("y\n") {
			t.Errorf("Write(%s) = %+v: its time or hash not kept", name, got)
		}
	}
	for f, list := range before {
		if got := dacl(t, f); got != list {
			t.Errorf("%s: access list %s, was %s", filepath.Base(f), got, list)
		}
	}
	if attrs, err := windows.GetFileAttributes(p); err != nil || attrs&windows.FILE_ATTRIBUTE_HIDDEN == 0 {
		t.Errorf("hidden.md: attributes %#x, %v", attrs, err)
	}
	if content(t, root, "owner.md") != "y\n" || content(t, root, "hidden.md") != "y\n" {
		t.Error("not written")
	}
}

// Found by the review: a folder moved while the content was written kept
// the temp, a full copy no scan sees. The work goes through one handle of
// the folder, so the temp goes wherever the folder went.
func TestWriteLeavesNoTempWhenItsFolderMoves(t *testing.T) {
	t.Parallel()
	for _, swap := range []bool{false, true} {
		root, outside := t.TempDir(), t.TempDir()
		put(t, root, "sub/x.md", "inside\n")
		put(t, outside, "x.md", "inside\n")
		w := writer(t, root)
		w.checking = func() {
			if err := os.Rename(filepath.Join(root, "sub"), filepath.Join(root, "moved")); err != nil {
				t.Fatal(err)
			}
			if swap {
				junction(t, filepath.Join(root, "sub"), outside)
			}
		}
		_, err := w.Write(Put{Path: "sub/x.md", Data: data("new\n"), Expect: sum("inside\n")})
		if want := ErrChanged; swap && !errors.Is(err, ErrRefused) || !swap && !errors.Is(err, want) {
			t.Errorf("swap %v: Write = %v", swap, err)
		}
		for _, p := range append(tree(t, root), tree(t, outside)...) {
			if strings.Contains(p, ".tmp-") {
				t.Errorf("swap %v: a temp is left: %s", swap, p)
			}
		}
		if content(t, root, "moved/x.md") != "inside\n" || content(t, outside, "x.md") != "inside\n" {
			t.Errorf("swap %v: a file was changed", swap)
		}
	}
}

// me returns this user's SID, for an access list.
func me(t *testing.T) string {
	t.Helper()
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	return user.User.Sid.String()
}

// Found by the second review: a file whose access list denies deleting it,
// in a folder that does not let its files be deleted, could not be
// replaced, which was taken for in use, and its list put on the temp first
// left a temp no one could delete, each cycle. It is refused, and the temp
// goes.
func TestWriteOfAFileItsOwnerKeepsFromDeletion(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dir := filepath.Join(root, "kept")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	full := put(t, root, "kept/a.md", "x\n")
	user := me(t)
	// Modify, without deleting what the folder holds.
	setDACL(t, dir, "D:P(A;OICI;0x1301bf;;;"+user+")(A;OICI;FA;;;SY)", windows.PROTECTED_DACL_SECURITY_INFORMATION)
	setDACL(t, full, "D:P(A;;FR;;;"+user+")(A;;FA;;;SY)", windows.PROTECTED_DACL_SECURITY_INFORMATION)
	t.Cleanup(func() {
		setDACL(t, full, "D:P(A;;FA;;;"+user+")", windows.PROTECTED_DACL_SECURITY_INFORMATION)
		setDACL(t, dir, "D:P(A;OICI;FA;;;"+user+")", windows.PROTECTED_DACL_SECURITY_INFORMATION)
	})
	w := writer(t, root)
	if _, err := w.Write(Put{Path: "kept/a.md", Data: data("y\n"), Expect: sum("x\n")}); !errors.Is(err, ErrRefused) {
		t.Errorf("Write = %v, want ErrRefused", err)
	}
	if err := w.Remove("kept/a.md", sum("x\n")); !errors.Is(err, ErrRefused) {
		t.Errorf("Remove = %v, want ErrRefused", err)
	}
	if want := []string{"kept/", "kept/a.md"}; !slices.Equal(tree(t, root), want) || content(t, root, "kept/a.md") != "x\n" {
		t.Errorf("tree %v, content %q", tree(t, root), content(t, root, "kept/a.md"))
	}
}

// Found by the second review: a replacement by the name a listing gave
// undid a rename of its case made since.
func TestWriteKeepsACaseRenameMadeSinceListed(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	w := writer(t, root)
	if _, err := w.Write(Put{Path: "docs/readme.md", Data: data("1\n")}); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(root, "docs", "readme.md"), filepath.Join(root, "docs", "README.md")); err != nil {
		t.Fatal(err)
	}
	if got, err := w.Write(Put{Path: "docs/readme.md", Data: data("2\n"), Expect: sum("1\n")}); err != nil || got.Path != "docs/README.md" {
		t.Errorf("Write = %q, %v", got.Path, err)
	}
	if want := []string{"docs/", "docs/README.md"}; !slices.Equal(tree(t, root), want) {
		t.Errorf("tree %v, want %v", tree(t, root), want)
	}
}

// Found by the second review: a share served by Windows renames with no
// POSIX semantics, so no file this writer held open could be replaced
// there. It is let go for the replacement, after one more look.
func TestWriteOverAShare(t *testing.T) {
	t.Parallel()
	local := t.TempDir()
	unc := `\\localhost\` + local[:1] + "$" + local[2:]
	if _, err := os.Stat(unc); err != nil {
		t.Skipf("no administrative share: %v", err)
	}
	w := writer(t, unc)
	if _, err := w.Write(Put{Path: "a/x.md", Data: data("1\n")}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(Put{Path: "a/x.md", Data: data("2\n"), Expect: sum("1\n")}); err != nil {
		t.Fatalf("a replacement over the share: %v", err)
	}
	if content(t, local, "a/x.md") != "2\n" {
		t.Errorf("content %q", content(t, local, "a/x.md"))
	}
	if err := w.Remove("a/x.md", sum("2\n")); err != nil {
		t.Fatalf("a removal over the share: %v", err)
	}
	if got := tree(t, local); len(got) != 0 {
		t.Errorf("tree %v", got)
	}
}
