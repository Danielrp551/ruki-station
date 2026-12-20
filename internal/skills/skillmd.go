package skills

import (
	"bytes"
	"path"
	"regexp"
	"slices"
	"strings"
)

// features are what of a skill's SKILL.md lets Claude Code run programs with no
// question (code.claude.com/docs/en/skills, read on 2026-12-14): hooks in its
// frontmatter, which run on their events; commands it injects, which run as it
// loads, before Claude reads it; and the tools that it allows, which Claude then
// uses with no prompt. As written, so that two versions are compared.
type features struct {
	Hooks   string
	Allowed string
	Inject  []string
	// Odd tells that its frontmatter has a line at its top that is no plain
	// key (quoted, indented, or YAML's other forms): what it says cannot be told
	// here, so it is taken for one that runs (52, 6).
	Odd   bool
	Front string
}

var (
	frontOpener = regexp.MustCompile(`^---[ \t]*\n`)
	frontCloser = regexp.MustCompile(`(?m)^---[ \t]*$`)
	frontKey    = regexp.MustCompile(`^([A-Za-z0-9_-]+)[ \t]*:`)
	inline      = regexp.MustCompile("!`([^`\r\n]+)`")
	shell       = regexp.MustCompile(`(?i)\b(bash|powershell|pwsh|sh|cmd)\b`)
)

// featuresOf reads data, a SKILL.md.
func featuresOf(data []byte) features {
	var f features
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	body := text
	if m := frontOpener.FindStringIndex(text); m != nil {
		rest := text[m[1]:]
		if c := frontCloser.FindStringIndex(rest); c != nil {
			front := rest[:c[0]]
			body = rest[c[1]:]
			keys := frontKeys(front)
			f.Hooks, f.Allowed, f.Front, f.Odd = keys["hooks"], keys["allowed-tools"], front, oddFront(front)
		}
	}
	for _, m := range inline.FindAllStringSubmatch(body, -1) {
		f.Inject = append(f.Inject, strings.TrimSpace(m[1]))
	}
	lines := strings.Split(body, "\n")
	for i := 0; i < len(lines); i++ {
		if !strings.HasPrefix(strings.TrimSpace(lines[i]), "```!") {
			continue
		}
		var block []string
		for i++; i < len(lines) && !strings.HasPrefix(strings.TrimSpace(lines[i]), "```"); i++ {
			block = append(block, lines[i])
		}
		f.Inject = append(f.Inject, strings.Join(block, "\n"))
	}
	slices.Sort(f.Inject)
	return f
}

// frontKeys are the frontmatter's top-level members, each with what is written
// for it: the rest of its line and the lines below it, indented.
func frontKeys(front string) map[string]string {
	out := map[string]string{}
	key := ""
	for _, line := range strings.Split(front, "\n") {
		if m := frontKey.FindStringSubmatch(line); m != nil {
			key = strings.ToLower(m[1])
			out[key] = strings.TrimSpace(line[len(m[0]):])
			continue
		}
		if key != "" && (strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") || strings.TrimSpace(line) == "") {
			out[key] = strings.TrimSpace(out[key] + "\n" + line)
		}
	}
	return out
}

// oddFront tells whether a frontmatter has a line at its top that is no plain
// key: one that begins with a quote, YAML's other forms, or an indented first.
func oddFront(front string) bool {
	first := true
	for _, line := range strings.Split(front, "\n") {
		if strings.TrimSpace(line) == "" || strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		indented := strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")
		if first && indented {
			return true
		}
		first = false
		if !indented && !frontKey.MatchString(line) {
			return true
		}
	}
	return false
}

// runs tells whether a skill with these may run programs with no question.
func (f features) runs() bool { return f.Hooks != "" || len(f.Inject) > 0 || f.shell() || f.Odd }

// RunsPrograms tells whether a file with a frontmatter, as a command or an agent,
// may run programs with no question, as a skill may, or names one of keys there,
// in lower case.
func RunsPrograms(data []byte, keys ...string) bool {
	f := featuresOf(data)
	if f.runs() {
		return true
	}
	has := frontKeys(f.Front)
	return slices.ContainsFunc(keys, func(key string) bool { _, ok := has[key]; return ok })
}

// shell tells whether its allowed tools let Claude run any command of a shell.
func (f features) shell() bool { return shell.MatchString(f.Allowed) }

// runnableExt are the extensions of a file that a person or a program would
// run as it is.
var runnableExt = map[string]bool{".sh": true, ".bash": true, ".zsh": true, ".fish": true, ".ksh": true, ".ps1": true, ".psm1": true, ".bat": true,
	".cmd": true, ".exe": true, ".com": true, ".scr": true, ".msi": true, ".wsf": true, ".hta": true, ".vbs": true, ".jar": true,
	".py": true, ".pyw": true, ".js": true, ".mjs": true, ".cjs": true, ".jsx": true, ".ts": true, ".mts": true, ".cts": true, ".tsx": true,
	".rb": true, ".pl": true, ".php": true, ".lua": true, ".r": true, ".go": true}

// runnableName are files that a tool runs by their name.
var runnableName = map[string]bool{"makefile": true, "package.json": true, "justfile": true, "taskfile.yml": true, "dockerfile": true}

// runnable tells whether a file at p, with the git mode mode ("" for not known),
// could be run.
func runnable(p, mode string) bool {
	return mode == "100755" || runnableExt[strings.ToLower(path.Ext(p))] || runnableName[strings.ToLower(path.Base(p))]
}

// Change is a file of a skill's new version against its old: its new content,
// "" for gone, and its mode in the author's tree.
type Change struct {
	Path string
	Data []byte
	Gone bool
	Mode string
}

// HeldBy says why an update of a skill is not brought with no word of the
// owner's, whoever its author is (design 50, D14g-7): it adds or changes what
// would run programs with no question. old reads the old version's files, nil
// for one that it had not; changes are what the new one changes.
func HeldBy(old func(path string) []byte, changes []Change) []string {
	var out []string
	add := func(why string) {
		if !slices.Contains(out, why) {
			out = append(out, why)
		}
	}
	for _, c := range changes {
		if c.Gone {
			continue
		}
		key := strings.ToLower(c.Path)
		switch {
		case strings.EqualFold(path.Base(key), Main): // a skill's, or one within it
			was, now := featuresOf(old(c.Path)), featuresOf(c.Data)
			if now.Odd && now.Front != was.Front {
				add("its frontmatter is new or changed, and of a form that is not read here")
			}
			if now.Hooks != "" && now.Hooks != was.Hooks {
				add("its hooks, which run by themselves, are new or changed")
			}
			if len(now.Inject) > 0 && !slices.Equal(now.Inject, was.Inject) {
				add("the commands that it runs as it loads are new or changed")
			}
			if now.shell() && now.Allowed != was.Allowed {
				add("the commands that Claude may run for it with no question are new or changed")
			}
		case key == pluginFile || strings.HasPrefix(key, "hooks/") || strings.HasPrefix(key, "monitors/") || key == ".lsp.json":
			add("it is a plugin of Claude Code's whose programs are new or changed")
		case runnable(c.Path, c.Mode) && !bytes.Equal(old(c.Path), c.Data):
			add("a script in it is new or changed")
		}
	}
	return out
}
