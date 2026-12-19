package mcpkey

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"

	"github.com/Danielrp551/ruki-station/internal/hometoken"
)

// Place is the one place a key may go to, in a form that is the same on every
// machine: an address's origin, or a whole command with the home as a token.
//
// It is a format: it is sealed with the key on one machine, and held on
// another, by a program of another age, against what Claude Code gives there.
// Its bytes are pinned by a test. Another form needs another prefix.
type Place string

const (
	originPrefix  = "v1 origin "
	commandPrefix = "v1 command "
)

// ErrReference reports a place with a ${VAR} in it: Claude Code gives it
// expanded, so what is in the file would never be alike.
var ErrReference = errors.New("mcpkey: a place with a ${...} in it is bound to no key")

func (p Place) remote() bool { return strings.HasPrefix(string(p), originPrefix) }
func (p Place) valid() bool {
	return p.remote() && p != originPrefix || strings.HasPrefix(string(p), commandPrefix) && p != commandPrefix
}

// String says p for a person: the address, or the command.
func (p Place) String() string {
	if rest, ok := strings.CutPrefix(string(p), originPrefix); ok {
		return rest
	}
	var words []string
	if rest, ok := strings.CutPrefix(string(p), commandPrefix); ok && json.Unmarshal([]byte(rest), &words) == nil {
		return strings.Join(words, " ")
	}
	return "an unknown place"
}

// ports are those an address has when it says none.
var ports = map[string]string{"http": "80", "https": "443", "ws": "80", "wss": "443"}

// Origin is the place of the server at address: its scheme, host and port. The
// path may change with no word asked, as it is the same server that answers.
func Origin(address string) (Place, error) {
	if strings.Contains(address, "${") {
		return "", ErrReference
	}
	u, err := url.Parse(strings.TrimSpace(address))
	if err != nil || u.Hostname() == "" {
		return "", errors.New("mcpkey: the server's address does not read") // the error of Parse has the address in it
	}
	scheme := strings.ToLower(u.Scheme)
	port := u.Port()
	if port == "" {
		port = ports[scheme]
	}
	if _, known := ports[scheme]; !known || port == "" {
		return "", fmt.Errorf("mcpkey: a server at a %q address is given no key", scheme)
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	return Place(originPrefix + scheme + "://" + net.JoinHostPort(host, port)), nil
}

// Command is the place of a server that is the program, started with args on a
// machine whose home folder is home. All of it counts: bound to its first word
// alone, a key for one package would go to any that npx can start.
func Command(program string, args []string, home string) (Place, error) {
	words := make([]string, 0, 1+len(args))
	for _, w := range append([]string{program}, args...) {
		if strings.Contains(w, "${") {
			return "", ErrReference
		}
		if hometoken.Holds(w) {
			return "", errors.New("mcpkey: the command has in it what stands for the home")
		}
		w, _ = hometoken.Tokenize(w, home)
		words = append(words, w)
	}
	if program == "" {
		return "", errors.New("mcpkey: a command with no program")
	}
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(words); err != nil {
		return "", fmt.Errorf("mcpkey: %w", err)
	}
	return Place(commandPrefix + strings.TrimSuffix(b.String(), "\n")), nil
}
