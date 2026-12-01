package remote

import (
	"errors"
	"os"
	"strings"
	"testing"
)

func TestNameGrammar(t *testing.T) {
	t.Parallel()
	for _, name := range []string{
		"format",
		"logs/0f3a9c/000001",
		"keys/1/0f3a9c.age",
		"members/1.json",
		"blobs/ab/abcdef0123",
		"a_b-c.d",
		"9",
		"con1", "console", "nul0x", "com10", "lpt", "auxiliary.json",
		strings.Repeat("x", 255),
		strings.Repeat(strings.Repeat("x", 200)+"/", 5) + strings.Repeat("y", 19), // 1024 bytes
	} {
		if err := CheckName(name); err != nil {
			t.Errorf("CheckName(%q) = %v, want nil", name, err)
		}
	}
	for _, name := range []string{
		"",
		"/format",
		"format/",
		"logs//000001",
		"../format",
		"logs/../format",
		"./format",
		".hidden",
		"logs/.tmp-1",
		"Format",
		"logs/ABC",
		"a b",
		"x (1)",
		`logs\000001`,
		"c:format",
		"format.",
		"logs/a./b",
		"con", "nul", "aux", "prn", "com1", "lpt9", "com0",
		"nul.json", "con.tar.gz", "keys/lpt1.age",
		"-x", "_x",
		"é",
		strings.Repeat("x", 256),
		strings.Repeat(strings.Repeat("x", 200)+"/", 5) + strings.Repeat("y", 20), // 1025 bytes
	} {
		if err := CheckName(name); !errors.Is(err, ErrName) {
			t.Errorf("CheckName(%q) = %v, want ErrName", name, err)
		}
	}
}

// A refused name touches nothing on disk.
func TestBadNamesTouchNothing(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	f := openFolder(t, root)
	for _, name := range []string{"../escape", "Upper/x", "a/./b", "con/x"} {
		if err := f.Put(ctx, name, []byte("x")); !errors.Is(err, ErrName) {
			t.Errorf("Put(%q) = %v, want ErrName", name, err)
		}
		if _, err := f.Get(ctx, name, testLimit); !errors.Is(err, ErrName) {
			t.Errorf("Get(%q) = %v, want ErrName", name, err)
		}
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 0 {
		t.Errorf("refused names left %v (%v)", entries, err)
	}
}
