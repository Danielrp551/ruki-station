package migrate

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// KindAlso is a file the owner named because it refers to the folder and no
// tool the plan knows owns it: a plugin sync manifest, a launcher.
const KindAlso = "also"

// validateAlso checks the files and folders the owner named: each is an
// absolute path that exists, is not inside covered (the folder whose own files
// are scanned anyway), and, when a file, is text the rewrite can handle.
func validateAlso(also []string, covered string) error {
	for _, a := range also {
		if !filepath.IsAbs(a) {
			return fmt.Errorf("migrate: --also needs an absolute path, got %q", a)
		}
		info, err := os.Stat(a)
		if err != nil {
			return fmt.Errorf("migrate: --also %s: %w", a, err)
		}
		if strings.EqualFold(filepath.Clean(a), filepath.Clean(covered)) || within(a, covered) {
			return fmt.Errorf("migrate: --also %s is inside %s, whose files are rewritten anyway", a, covered)
		}
		if !info.IsDir() && !isText(a) {
			return fmt.Errorf("migrate: --also %s is not a text file; rewriting it byte for byte could break it", a)
		}
	}
	return nil
}

// planAlso counts references in the files and folders the owner named. Each
// file is counted once: one the plan already counted keeps its own kind. A
// folder is walked like the moved tree, text files only, without following
// links.
func (p *Plan) planAlso(also []string) {
	planned := map[string]bool{}
	for _, r := range p.Rewrites {
		planned[strings.ToLower(filepath.Clean(r.Path))] = true
	}
	add := func(path string) {
		k := strings.ToLower(filepath.Clean(path))
		if planned[k] {
			return
		}
		planned[k] = true
		p.countFile(path, KindAlso)
	}
	for _, a := range also {
		info, err := os.Stat(a)
		if err != nil {
			continue // validated already; gone since
		}
		if !info.IsDir() {
			add(a)
			continue
		}
		_ = filepath.WalkDir(a, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil //nolint:nilerr // an unreadable entry is skipped
			}
			if d.IsDir() {
				if path != a && (skipDir(d.Name()) || isLink(path)) {
					return filepath.SkipDir
				}
				return nil
			}
			if d.Type().IsRegular() && isText(path) {
				add(path)
			}
			return nil
		})
	}
}
