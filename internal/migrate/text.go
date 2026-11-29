package migrate

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// A rewrite replaces bytes in place, so it is only safe in text: in a binary
// format the same bytes are part of a structure, such as a length-prefixed
// string, and changing their length breaks it. Telling the two apart by
// extension alone missed real references: a scheduled report's .mjs scripts,
// .cjs and .mts capture scripts, .conf and .env files, and Warp's .yaml
// launch configurations were all text the rewrite never looked at. So the
// content decides, with two lists for what the content cannot be trusted to
// say.

// textExtensions are formats this tool knows to be text, and in which Claude
// Code and the projects record paths. They are always read as text, even when
// damaged: a transcript with a line of NUL bytes, left by a power cut, must
// still be rewritten, or its session stops resuming.
var textExtensions = map[string]bool{
	".jsonl": true, ".json": true, ".md": true, ".txt": true, ".toml": true, ".yaml": true, ".yml": true,
	".ps1": true, ".cmd": true, ".bat": true, ".sh": true, ".py": true, ".ts": true, ".js": true,
	".mjs": true, ".sql": true, ".html": true, ".csv": true, ".ipynb": true,
}

// binaryExtensions are container, document, media, database and executable
// formats whose bytes are never edited, whatever their first bytes look like.
// Most of them hold NUL bytes early and would be told apart by content anyway;
// they are listed so that one that does not, such as a PDF whose first objects
// are plain text, is still left alone.
var binaryExtensions = map[string]bool{
	".pdf": true, ".zip": true, ".gz": true, ".tgz": true, ".bz2": true, ".xz": true, ".zst": true,
	".7z": true, ".rar": true, ".tar": true, ".jar": true, ".whl": true, ".xlsx": true, ".xlsm": true,
	".docx": true, ".pptx": true, ".odt": true, ".ods": true, ".png": true, ".jpg": true, ".jpeg": true,
	".gif": true, ".webp": true, ".bmp": true, ".ico": true, ".tif": true, ".tiff": true, ".heic": true,
	".mp3": true, ".mp4": true, ".m4a": true, ".mov": true, ".avi": true, ".mkv": true, ".wav": true,
	".webm": true, ".ogg": true, ".flac": true, ".woff": true, ".woff2": true, ".ttf": true, ".otf": true,
	".exe": true, ".dll": true, ".so": true, ".dylib": true, ".pyc": true, ".pyd": true, ".class": true,
	".db": true, ".sqlite": true, ".sqlite3": true, ".parquet": true, ".pkl": true, ".npy": true,
	".npz": true, ".lnk": true,
}

// sniffBytes is how much of a file is read to decide whether it is text. Git
// decides the same question the same way, from the first 8000 bytes.
const sniffBytes = 8 << 10

// isText reports whether the file at path may be text the rewrite can handle:
// a known text format, or a file of no known binary format whose first bytes
// hold no NUL. UTF-16 files fall on the binary side, which is right: a path
// in them is not spelled with the bytes this tool searches for.
//
// It only reads the start, so a file that passes still has to pass readText,
// which looks at all of it, before anything is counted or rewritten.
func isText(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	if textExtensions[ext] {
		return true
	}
	if binaryExtensions[ext] {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }() // read only
	buf := make([]byte, sniffBytes)
	n, err := io.ReadFull(f, buf)
	if err != nil && n == 0 {
		return errors.Is(err, io.EOF) // an empty file is text with nothing in it
	}
	return bytes.IndexByte(buf[:n], 0) < 0
}

// readText reads a file isText accepted and reports whether it is text after
// all: a file of a known text format always is, and any other must hold no NUL
// byte anywhere, since one past the first bytes still marks a binary format.
func readText(path string) ([]byte, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	if textExtensions[strings.ToLower(filepath.Ext(path))] {
		return b, true
	}
	return b, bytes.IndexByte(b, 0) < 0
}

// skipDir reports whether a folder holds what is derived from the projects
// rather than written for them: version control internals, installed
// dependencies, virtual environments, build output and tool caches. Each is
// rebuilt by its own tool, and some record paths in binary form.
func skipDir(name string) bool {
	switch name {
	case ".git", "node_modules", ".venv", "venv", "__pycache__", ".next", "dist", "build", "target",
		".ruff_cache", ".mypy_cache", ".pytest_cache":
		return true
	}
	return false
}
