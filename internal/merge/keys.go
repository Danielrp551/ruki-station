package merge

import (
	"strconv"
	"strings"
)

// KeyFormat is a key and value file's format, as its readers take keys:
// what makes a key, and which keys are one.
type KeyFormat int

const (
	// KeysINI is an ini file read by case (configparser keeps a section's
	// case, folds a key's: see KeysINIFolded): sections by name, a key
	// before the first '=' or ':'. A section named twice is one section,
	// its keys one set: found by the independent review of step 10a,
	// [proxy] host=a at the top and [proxy] host=b at the end merged clean
	// and one host was lost.
	KeysINI KeyFormat = iota
	// KeysINIFolded is an ini file whose readers fold the case of keys and
	// sections (Python's configparser folds keys, Windows' profile files
	// both).
	KeysINIFolded
	// KeysConf is a .conf file: ini's rules where it is ini, but a line
	// whose would-be key holds white space is a directive with arguments
	// (nginx's proxy_pass http://..., Apache's), no key: found by the same
	// review, two proxy_pass lines read as one key and the file never
	// merged.
	KeysConf
	// KeysProperties is a Java properties file: a key ends at the first
	// white space, '=' or ':' not escaped by a backslash, and a line ending
	// in an odd number of backslashes goes on in the next (found by the same
	// review: "timeout 30" and "timeout=60" are one key to Java).
	KeysProperties
	// KeysEnv is a dotenv file: "export NAME=value" and "NAME=value" name
	// one key (found by the same review).
	KeysEnv
	// KeysTOML is a TOML file: a key is its table's path and its own dotted
	// path, quotes taken off ("timeout", timeout, tool.timeout at the root
	// and timeout under [tool] are one key); [[array]] opens a new table
	// each time; lines inside a multi-line string or array say nothing
	// (found by the same review: each merged clean into a file tomllib
	// refuses).
	KeysTOML
)

// DuplicateKey returns a key a key and value file names twice, as format
// takes keys; blank lines and comments (#, ;, ! where the format has them)
// say nothing.
func DuplicateKey(data []byte, format KeyFormat) (string, bool) {
	lines := strings.Split(string(data), "\n")
	switch format {
	case KeysProperties:
		return duplicateProperty(lines)
	case KeysTOML:
		return duplicateTOML(lines)
	}
	seen := map[string]bool{}
	section := ""
	fold := format == KeysINIFolded
	for _, line := range lines {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		switch {
		case line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";"):
			continue
		case format != KeysEnv && strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]"):
			section = strings.TrimSpace(line[1 : len(line)-1])
			if fold {
				section = strings.ToLower(section)
			}
			continue
		}
		if format == KeysEnv {
			line = strings.TrimSpace(strings.TrimPrefix(line, "export "))
		}
		i := strings.IndexAny(line, "=:")
		if format == KeysEnv {
			i = strings.IndexByte(line, '=')
		}
		if i <= 0 {
			continue
		}
		k := strings.TrimSpace(line[:i])
		if format == KeysConf && strings.ContainsAny(k, " \t") {
			continue // a directive with arguments
		}
		if fold {
			k = strings.ToLower(k)
		}
		key := section + "\x00" + k
		if seen[key] {
			return k, true
		}
		seen[key] = true
	}
	return "", false
}

// duplicateProperty is DuplicateKey of a Java properties file.
func duplicateProperty(lines []string) (string, bool) {
	seen := map[string]bool{}
	continued := false
	for _, raw := range lines {
		line := strings.TrimLeft(strings.TrimSuffix(raw, "\r"), " \t\f")
		wasContinued := continued
		continued = oddBackslashes(line)
		if wasContinued || line == "" || line[0] == '#' || line[0] == '!' {
			continue
		}
		var k strings.Builder
		for i := 0; i < len(line); i++ {
			c := line[i]
			if c == '\\' && i+1 < len(line) {
				i++
				k.WriteByte(line[i])
				continue
			}
			if c == '=' || c == ':' || c == ' ' || c == '\t' || c == '\f' {
				break
			}
			k.WriteByte(c)
		}
		key := k.String()
		if seen[key] {
			return key, true
		}
		seen[key] = true
	}
	return "", false
}

// oddBackslashes tells whether line ends in an odd number of backslashes:
// a properties line that goes on in the next.
func oddBackslashes(line string) bool {
	n := 0
	for i := len(line) - 1; i >= 0 && line[i] == '\\'; i-- {
		n++
	}
	return n%2 == 1
}

// duplicateTOML is DuplicateKey of a TOML file.
func duplicateTOML(lines []string) (string, bool) {
	seen := map[string]bool{}
	table := ""
	arrays := 0    // [[tables]] opened so far, each a scope of its own
	inString := "" // the delimiter of a multi-line string being read
	depth := 0     // the brackets of a multi-line array being read
	for _, raw := range lines {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if inString != "" {
			if strings.Count(line, inString)%2 == 1 {
				inString = ""
			}
			continue
		}
		if depth > 0 {
			depth += bracketDepth(line)
			continue
		}
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if header, array, ok := tomlHeader(line); ok {
			table = header
			if array {
				arrays++
				table += "\x00" + strconv.Itoa(arrays)
			}
			continue
		}
		i := strings.IndexByte(line, '=')
		if i <= 0 {
			continue
		}
		key := tomlKeyPath(line[:i])
		if table != "" {
			key = table + "." + key
		}
		if seen[key] {
			return key, true
		}
		seen[key] = true
		value := strings.TrimSpace(line[i+1:])
		for _, delim := range []string{`"""`, `'''`} {
			if strings.HasPrefix(value, delim) && strings.Count(value, delim)%2 == 1 {
				inString = delim
			}
		}
		if strings.HasPrefix(value, "[") {
			depth = bracketDepth(value)
		}
	}
	return "", false
}

// tomlHeader reads a TOML table header, [a.b] or [[a.b]]: its path, and
// whether it opens an array of tables. A line of a nested array, as
// "[1, 2],", is no header.
func tomlHeader(line string) (string, bool, bool) {
	if i := strings.Index(line, "#"); i >= 0 && !strings.ContainsAny(line[:i], `"'`) {
		line = strings.TrimSpace(line[:i])
	}
	array := strings.HasPrefix(line, "[[") && strings.HasSuffix(line, "]]")
	inner := ""
	switch {
	case array:
		inner = line[2 : len(line)-2]
	case strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]"):
		inner = line[1 : len(line)-1]
	default:
		return "", false, false
	}
	if inner == "" || strings.ContainsAny(inner, ",=[]{}") {
		return "", false, false
	}
	return tomlKeyPath(inner), array, true
}

// tomlKeyPath returns a TOML key's dotted path, each part trimmed and its
// quotes taken off: "a"."b c" and a."b c" are one key.
func tomlKeyPath(key string) string {
	var parts []string
	var part strings.Builder
	quote := byte(0)
	for i := 0; i < len(key); i++ {
		c := key[i]
		switch {
		case quote != 0 && c == quote:
			quote = 0
		case quote != 0:
			part.WriteByte(c)
		case c == '"' || c == '\'':
			quote = c
		case c == '.':
			parts = append(parts, strings.TrimSpace(part.String()))
			part.Reset()
		default:
			part.WriteByte(c)
		}
	}
	parts = append(parts, strings.TrimSpace(part.String()))
	return strings.Join(parts, ".")
}

// bracketDepth returns how many more [ than ] a line holds, outside quotes.
func bracketDepth(line string) int {
	depth := 0
	quote := byte(0)
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case quote != 0 && c == '\\' && quote == '"':
			i++
		case quote != 0 && c == quote:
			quote = 0
		case quote != 0:
		case c == '"' || c == '\'':
			quote = c
		case c == '#':
			return depth
		case c == '[':
			depth++
		case c == ']':
			depth--
		}
	}
	return depth
}
