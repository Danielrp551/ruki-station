// Package github asks GitHub what a public repository holds, as the skills'
// updates need it (design 50): a commit, a tree, a file at a commit. It asks
// with no credentials, as a program that runs by itself has no place for a
// person's token; it follows no redirect, so a repository that moved is said
// as moved and not followed; and it keeps a reserve of the requests that
// GitHub allows an address in an hour, for the person and their other tools.
package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	// ErrMoved reports a repository that answers with a redirect: renamed or
	// given to another owner.
	ErrMoved = errors.New("github: the repository moved")
	// ErrGone reports a repository, a commit or a path that is not there.
	ErrGone = errors.New("github: not there")
	// ErrLimited reports that the requests left for this hour are within the
	// reserve, or that GitHub refused for the rate.
	ErrLimited = errors.New("github: the requests of this hour are kept for other uses")
	// ErrUnreachable reports that GitHub did not answer.
	ErrUnreachable = errors.New("github: did not answer")
	// ErrAnswer reports an answer that is not what was asked for.
	ErrAnswer = errors.New("github: an answer that does not read")
)

// Reserve is how many of the hour's requests are left to others.
const Reserve = 20

const (
	// maxTree is the most that is read of a tree's answer: GitHub cuts a
	// recursive one at 7 MB.
	maxTree = 16 << 20
	// MaxFile is the most that is read of a file: no skill's file is larger
	// than a zip of one may be.
	MaxFile = 64 << 20
	// timeout bounds each wait for more of an answer, and not the whole of it: a
	// large file takes what it takes, where its caller has the time.
	timeout = 60 * time.Second
	// longestSilence bounds the wait for an answer to begin: less than the scheduled
	// cycle's time for all of them, so that one is known for silent within it.
	longestSilence = 20 * time.Second
	// longest is the longest that a limit goes on: GitHub's is of an hour.
	longest = time.Hour
)

var (
	repoName = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,100}/[A-Za-z0-9_.-]{1,100}$`)
	commitID = regexp.MustCompile(`^[0-9a-f]{40}$`)
	refName  = regexp.MustCompile(`^[A-Za-z0-9_./-]{1,200}$`)
)

// Host is one of the two that a client asks: each has a limit of its own, and
// may be out of reach alone.
type Host int

// The hosts of a client: trees and commits are the API's, files are Raw's.
const (
	API Host = iota
	Raw
)

// Client asks GitHub. Its zero value is not ready: use New. Once a host refuses
// for its limit, or is more times silent than Patience, it is asked nothing more
// until Begin.
type Client struct {
	// Patience is how many silences of a host are borne, where it is reached at
	// all: one thing that it never answers for is not to hide the others.
	Patience int
	// API and Raw are where it asks: api.github.com and
	// raw.githubusercontent.com, or a test's server.
	API, Raw string
	http     *http.Client
	idle     time.Duration
	mu       sync.Mutex
	left     int // the API's, -1 for not known yet
	hosts    [2]hostState
}

type hostState struct {
	asked   int
	silent  int       // the requests that were not answered
	held    error     // what each request fails with, unasked
	refused error     // the limit or the silence that was met
	ends    time.Time // when the limit ends, zero for not said
}

// New is a client of GitHub itself.
func New() *Client {
	tr := &http.Transport{Proxy: http.ProxyFromEnvironment}
	if d, ok := http.DefaultTransport.(*http.Transport); ok {
		tr = d.Clone()
	}
	tr.ResponseHeaderTimeout = longestSilence
	return &Client{API: "https://api.github.com", Raw: "https://raw.githubusercontent.com", left: -1, idle: timeout,
		http: &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

// Begin forgets what was learnt of the hosts, as a new client knows nothing.
func (c *Client) Begin() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.left, c.hosts = -1, [2]hostState{}
}

// Left is how many requests GitHub said remain this hour, -1 for not known.
func (c *Client) Left() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.left
}

// Asked is how many requests were made since Begin, and AskedOf, of one host.
func (c *Client) Asked() int { return c.AskedOf(API) + c.AskedOf(Raw) }

// AskedOf is how many requests of h were made since Begin.
func (c *Client) AskedOf(h Host) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.hosts[h].asked
}

// Hold makes each request of h fail with err, unasked; nil ends it.
func (c *Client) Hold(h Host, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.hosts[h].held = err
}

// Refused is the limit or the silence that a request of h met since Begin, nil
// for none, and how long GitHub says that it goes on, -1 for not said.
func (c *Client) Refused(h Host) (time.Duration, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.hosts[h]
	if h == API && s.refused == nil && c.within() {
		s.refused = ErrLimited // met, though nothing was asked after it
	}
	if s.refused == nil && s.asked > 0 && s.silent == s.asked {
		s.refused = ErrUnreachable // it answered nothing, however patient
	}
	if s.ends.IsZero() || !errors.Is(s.refused, ErrLimited) {
		return -1, s.refused
	}
	return max(time.Until(s.ends), 0), s.refused
}

// within tells whether what is left of the hour is the reserve, or less of it.
func (c *Client) within() bool { return c.left >= 0 && c.left <= Reserve }

// may tells whether h may be asked now, and counts the request if so.
func (c *Client) may(h Host) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := &c.hosts[h]
	if s.held != nil {
		return s.held
	}
	if h == API && s.refused == nil && c.within() {
		s.refused = ErrLimited
	}
	if s.refused == nil {
		s.asked++
	}
	return s.refused
}

// silence notes that h did not answer.
func (c *Client) silence(h Host, err error) error {
	c.mu.Lock()
	s := &c.hosts[h]
	s.silent++
	borne := s.silent <= c.Patience && !NoConnection(err)
	c.mu.Unlock()
	if borne {
		return err
	}
	return c.refuse(h, err)
}

// NoConnection tells whether err says that a host, or the proxy before it, was
// not reached at all: nothing is known then of what was to be asked.
func NoConnection(err error) bool {
	op, ok := errors.AsType[*net.OpError](err)
	return ok && (op.Op == "dial" || op.Op == "proxyconnect")
}

// refuse notes that h is to be asked nothing more.
func (c *Client) refuse(h Host, err error) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.hosts[h].refused = err
	return err
}

// learn notes what the answer of h says of its limit. How long it goes on is
// held against the answer's own date: this machine's clock may be wrong.
func (c *Client) learn(h Host, header http.Header) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if left, err := strconv.Atoi(header.Get("X-RateLimit-Remaining")); err == nil && h == API {
		c.left = left
	}
	now := time.Now()
	theirs, err := http.ParseTime(header.Get("Date"))
	if err != nil {
		theirs = now
	}
	var wait time.Duration
	if s, err := strconv.ParseInt(header.Get("Retry-After"), 10, 32); err == nil {
		wait = time.Duration(s) * time.Second
	} else if at, err := strconv.ParseInt(header.Get("X-RateLimit-Reset"), 10, 64); err == nil {
		wait = time.Unix(at, 0).Sub(theirs)
	} else {
		return
	}
	c.hosts[h].ends = now.Add(min(max(wait, 0), longest))
}

// Entry is a file or folder of a tree.
type Entry struct {
	Path string `json:"path"`
	Mode string `json:"mode"`
	Type string `json:"type"`
	SHA  string `json:"sha"`
	Size int64  `json:"size"`
}

// Tree is a tree of a repository.
type Tree struct {
	SHA       string  `json:"sha"`
	Entries   []Entry `json:"tree"`
	Truncated bool    `json:"truncated"`
}

// Commit returns the commit that ref, or the default branch when ref is "",
// names now in repo.
func (c *Client) Commit(ctx context.Context, repo, ref string) (string, error) {
	if ref == "" {
		ref = "HEAD"
	}
	if !refName.MatchString(ref) || strings.Contains(ref, "..") {
		return "", fmt.Errorf("%w: %q is no ref", ErrAnswer, ref)
	}
	body, err := c.get(ctx, API, repo, "/commits/"+ref, "application/vnd.github.sha", 128)
	if err != nil {
		return "", err
	}
	sha := strings.TrimSpace(string(body))
	if !commitID.MatchString(sha) {
		return "", fmt.Errorf("%w: a commit of %s", ErrAnswer, repo)
	}
	return sha, nil
}

// TreeOf returns the tree of commit in repo, whole, or below path when path is
// not "", as GitHub has it.
func (c *Client) TreeOf(ctx context.Context, repo, commit, path string) (Tree, error) {
	if !commitID.MatchString(commit) {
		return Tree{}, fmt.Errorf("%w: %q is no commit", ErrAnswer, commit)
	}
	at := commit
	if path != "" {
		at += ":" + escapePath(path)
	}
	body, err := c.get(ctx, API, repo, "/git/trees/"+at+"?recursive=1", "application/vnd.github+json", maxTree)
	if err != nil {
		return Tree{}, err
	}
	var t Tree
	if err := json.Unmarshal(body, &t); err != nil || t.SHA == "" {
		return Tree{}, fmt.Errorf("%w: a tree of %s", ErrAnswer, repo)
	}
	return t, nil
}

// File returns the file at path in repo as commit has it, as GitHub serves it:
// an LFS pointer as the pointer.
func (c *Client) File(ctx context.Context, repo, commit, path string) ([]byte, error) {
	if !commitID.MatchString(commit) {
		return nil, fmt.Errorf("%w: %q is no commit", ErrAnswer, commit)
	}
	return c.get(ctx, Raw, repo, "/"+commit+"/"+escapePath(path), "", MaxFile)
}

// coming is an answer that says when more of it came.
type coming struct {
	io.Reader
	more func()
}

func (c coming) Read(p []byte) (int, error) {
	n, err := c.Reader.Read(p)
	if n > 0 {
		c.more()
	}
	return n, err //nolint:wrapcheck // io.Reader's own errors, io.EOF among them
}

// limits tells whether a refusal is for the rate, and not for what was asked:
// that for many requests at once may say so in its words alone.
func limits(resp *http.Response) bool {
	if resp.Header.Get("X-RateLimit-Remaining") == "0" || resp.Header.Get("Retry-After") != "" {
		return true
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<10))
	return bytes.Contains(bytes.ToLower(body), []byte("rate limit"))
}

// escapePath escapes each part of a path below a repository.
func escapePath(p string) string {
	parts := strings.Split(p, "/")
	for i, s := range parts {
		parts[i] = url.PathEscape(s)
	}
	return strings.Join(parts, "/")
}

// get asks h for what rest names of repo, and reads at most most bytes.
func (c *Client) get(ctx context.Context, h Host, repo, rest, accept string, most int64) ([]byte, error) {
	if !repoName.MatchString(repo) || strings.Contains(repo, "..") {
		return nil, fmt.Errorf("%w: %q is no repository", ErrAnswer, repo)
	}
	base, prefix := c.API, "/repos/"
	if h == Raw {
		base, prefix = c.Raw, "/"
	}
	going, stop := context.WithCancel(ctx)
	defer stop()
	idle := time.AfterFunc(c.idle, stop)
	defer idle.Stop()
	req, err := http.NewRequestWithContext(going, http.MethodGet, base+prefix+repo+rest, nil)
	if err != nil {
		return nil, fmt.Errorf("github: %w", err)
	}
	req.Header.Set("User-Agent", "ruki-station")
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	if h == API {
		req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	}
	if err := c.may(h); err != nil {
		return nil, err
	}
	resp, err := c.http.Do(req)
	if err != nil && ctx.Err() != nil {
		return nil, fmt.Errorf("github: %w", err)
	}
	if err != nil {
		return nil, c.silence(h, fmt.Errorf("%w: %w", ErrUnreachable, err))
	}
	defer func() { _ = resp.Body.Close() }()
	c.learn(h, resp.Header)
	switch {
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		return nil, fmt.Errorf("%w: %s", ErrMoved, repo)
	case resp.StatusCode == http.StatusNotFound, resp.StatusCode == http.StatusConflict, resp.StatusCode == http.StatusUnprocessableEntity:
		return nil, fmt.Errorf("%w: %s%s", ErrGone, repo, rest)
	case resp.StatusCode == http.StatusTooManyRequests,
		resp.StatusCode == http.StatusForbidden && limits(resp):
		return nil, c.refuse(h, ErrLimited)
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("%w: %s answered %d", ErrAnswer, repo, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(coming{resp.Body, func() { idle.Reset(c.idle) }}, most+1))
	if err != nil && ctx.Err() != nil {
		return nil, fmt.Errorf("github: %w", err)
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrAnswer, err)
	}
	if int64(len(body)) > most {
		return nil, fmt.Errorf("%w: more than %d bytes", ErrAnswer, most)
	}
	return body, nil
}
