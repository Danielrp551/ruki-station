package migrate

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// KindAlso is a file the owner named because it refers to the folder and no
// tool the plan knows owns it: a plugin sync manifest, a launcher.
const KindAlso = "also"

// validateAlso checks the files and folders the owner named: each is an
// absolute path that exists, is not inside covered (the folder whose own files
// are scanned anyway) nor in keptOut (this program's folders), and, when a
// file, is text the rewrite can handle.
func validateAlso(also []string, covered string, keptOut []string) error {
	for _, a := range also {
		if !filepath.IsAbs(a) {
			return fmt.Errorf("migrate: --also needs an absolute path, got %q", a)
		}
		if inAny(a, keptOut) {
			return fmt.Errorf("migrate: --also %s is in this program's own folder, which a migration never rewrites", a)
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
// links; a folder that holds the moved one, such as the root of every
// workspace, is walked around it, since the tree's own files are rewritten as
// the tree.
func (p *Plan) planAlso(also []string) {
	planned := p.plannedSet()
	for _, a := range also {
		info, err := os.Stat(a)
		if err != nil {
			continue // validated already; gone since
		}
		if !info.IsDir() {
			if k := strings.ToLower(filepath.Clean(a)); !planned[k] {
				planned[k] = true
				p.countFile(a, KindAlso)
			}
			continue
		}
		p.walkReferences(a, KindAlso, planned)
	}
}
