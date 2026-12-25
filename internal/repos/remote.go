package repos

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

// ErrURL reports a remote's URL that this program does not clone from: only
// https://github.com/<owner>/<repo>, with plain names (D16-9).
var ErrURL = errors.New("repos: not a repository on github.com over https")

// Host is the only host a repository is cloned from (D16-9).
const Host = "github.com"

// login is a GitHub account's or organization's name: letters, digits and
// single hyphens, not at either end, at most 39 characters.
var login = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,37}[A-Za-z0-9])?$`)

// repoName is a GitHub repository's name.
var repoName = regexp.MustCompile(`^[A-Za-z0-9._-]{1,100}$`)

// Remote is a repository on GitHub, by its owner and its name.
type Remote struct{ Owner, Name string }

// URL is the remote as a record keeps it.
func (r Remote) URL() string { return "https://" + Host + "/" + r.Owner + "/" + r.Name }

// Key is what tells two remotes apart: GitHub takes names in any case.
func (r Remote) Key() string { return strings.ToLower(r.Owner + "/" + r.Name) }

// OwnerKey is the owner by the same rule.
func (r Remote) OwnerKey() string { return strings.ToLower(r.Owner) }

// CloneURL is the URL a clone is made from: the account's name as its user,
// so that the credential helper picks that account's credential with no
// account switched (D16-2), and no password, ever. base is the scheme and
// host, "" for GitHub's: a test's way to a server of its own, which no
// record can name.
func (r Remote) CloneURL(base, account string) string {
	if base == "" {
		base = "https://" + Host
	}
	scheme, host, _ := strings.Cut(base, "://")
	return scheme + "://" + account + "@" + host + "/" + r.Owner + "/" + r.Name + ".git"
}

// IsLogin tells whether name is an account's or an owner's name as GitHub
// gives them.
func IsLogin(name string) bool { return login.MatchString(name) && !strings.Contains(name, "--") }

func plainName(name string) bool {
	return repoName.MatchString(name) && name != "." && name != ".." && !strings.HasSuffix(strings.ToLower(name), ".git")
}

// ParseURL reads a remote as a record names it: exactly
// https://github.com/<owner>/<repo>, nothing before, after or between. The
// record comes from another machine, so nothing else is taken (S4).
func ParseURL(u string) (Remote, error) {
	rest, ok := strings.CutPrefix(u, "https://"+Host+"/")
	if !ok {
		return Remote{}, fmt.Errorf("%w: %q", ErrURL, u)
	}
	owner, name, ok := strings.Cut(rest, "/")
	if !ok || !IsLogin(owner) || !plainName(name) {
		return Remote{}, fmt.Errorf("%w: %q does not name an owner and a repository plainly", ErrURL, u)
	}
	return Remote{Owner: owner, Name: name}, nil
}

// FromConfig reads a remote's URL as a repository of this machine has it in
// its configuration: https, on github.com in any case, a user before it
// dropped whatever it holds (it is never kept), a final .git or / dropped.
// Anything else (ssh, another host, a path, a port, a query) is no remote
// this program clones.
func FromConfig(raw string) (Remote, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || !strings.EqualFold(u.Host, Host) || u.Opaque != "" ||
		u.RawQuery != "" || u.Fragment != "" || u.ForceQuery {
		return Remote{}, false
	}
	p := strings.TrimSuffix(strings.TrimPrefix(u.Path, "/"), "/")
	if len(p) > 4 && strings.EqualFold(p[len(p)-4:], ".git") {
		p = p[:len(p)-4]
	}
	owner, name, ok := strings.Cut(p, "/")
	if !ok || !IsLogin(owner) || !plainName(name) {
		return Remote{}, false
	}
	return Remote{Owner: owner, Name: name}, true
}

// fromConfigVia is FromConfig for a machine whose clones are made from
// base, a test's server in GitHub's place: a URL of that server is read as
// GitHub's. With no base it is FromConfig.
func fromConfigVia(raw, base string) (Remote, bool) {
	if base != "" {
		_, host, _ := strings.Cut(base, "://")
		if u, err := url.Parse(strings.TrimSpace(raw)); err == nil && u.Scheme == "https" && u.Host == host {
			u.Host, u.User = Host, nil
			raw = u.String()
		}
	}
	return FromConfig(raw)
}

// pushOff tells whether a pushurl is one that makes pushing fail, as a person
// writes to keep a repository from being pushed to: a bare word, no scheme,
// no host, no path (82: the old name's, "the rename never goes to the old
// repository").
func pushOff(pushurl string) bool {
	p := strings.TrimSpace(pushurl)
	return p == NoPush || p != "" && !strings.ContainsAny(p, `:/\@`)
}

// NoPush is the pushurl a clone is given when its repository had pushing
// turned off (D16-8): a URL on a name that never resolves (.invalid, RFC
// 2606), so a push fails before it reaches any host, and never a word, which
// git takes for a folder (found by the independent review of 16a, A3: a
// repository that tracks a folder no-push/ shaped as a bare repository had
// its hook run by git push).
const NoPush = "https://pushing-is-off.invalid/"
