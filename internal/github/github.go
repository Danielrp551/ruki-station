// Package github asks GitHub what a public repository holds, as the skills'
// updates need it (design 50): a commit, a tree, a file at a commit. It asks
// with no credentials, as a program that runs by itself has no place for a
// person's token; it follows no redirect, so a repository that moved is said
// as moved and not followed; and it keeps a reserve of the requests that
// GitHub allows an address in an hour, for the person and their other tools.
package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
	// timeout bounds each request.
	timeout = 60 * time.Second
)

var (
	repoName = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,100}/[A-Za-z0-9_.-]{1,100}$`)
	commitID = regexp.MustCompile(`^[0-9a-f]{40}$`)
	refName  = regexp.MustCompile(`^[A-Za-z0-9_./-]{1,200}$`)
)

// Client asks GitHub. Its zero value is not ready: use New.
type Client struct {
	// API and Raw are where it asks: api.github.com and
	// raw.githubusercontent.com, or a test's server.
	API, Raw string
	http     *http.Client
	mu       sync.Mutex
	left     int // -1 for not known yet
}

// New is a client of GitHub itself.
func New() *Client {
	return &Client{API: "https://api.github.com", Raw: "https://raw.githubusercontent.com", left: -1,
		http: &http.Client{Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

// Left is how many requests GitHub said remain this hour, -1 for not known.
func (c *Client) Left() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.left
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
	body, err := c.get(ctx, c.API, repo, "/commits/"+ref, "application/vnd.github.sha", 128)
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
	body, err := c.get(ctx, c.API, repo, "/git/trees/"+at+"?recursive=1", "application/vnd.github+json", maxTree)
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
	return c.get(ctx, c.Raw, repo, "/"+commit+"/"+escapePath(path), "", MaxFile)
}

// escapePath escapes each part of a path below a repository.
func escapePath(p string) string {
	parts := strings.Split(p, "/")
	for i, s := range parts {
		parts[i] = url.PathEscape(s)
	}
	return strings.Join(parts, "/")
}

// get asks base for what rest names of repo, and reads at most most bytes.
// What the API answers says how many requests are left.
func (c *Client) get(ctx context.Context, base, repo, rest, accept string, most int64) ([]byte, error) {
	if !repoName.MatchString(repo) || strings.Contains(repo, "..") {
		return nil, fmt.Errorf("%w: %q is no repository", ErrAnswer, repo)
	}
	api := base == c.API
	if api {
		if left := c.Left(); left >= 0 && left <= Reserve {
			return nil, ErrLimited
		}
	}
	prefix := "/repos/"
	if !api {
		prefix = "/"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+prefix+repo+rest, nil)
	if err != nil {
		return nil, fmt.Errorf("github: %w", err)
	}
	req.Header.Set("User-Agent", "ruki-station")
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	if api {
		req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("github: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if api {
		if left, err := strconv.Atoi(resp.Header.Get("X-RateLimit-Remaining")); err == nil {
			c.mu.Lock()
			c.left = left
			c.mu.Unlock()
		}
	}
	switch {
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		return nil, fmt.Errorf("%w: %s", ErrMoved, repo)
	case resp.StatusCode == http.StatusNotFound, resp.StatusCode == http.StatusConflict, resp.StatusCode == http.StatusUnprocessableEntity:
		return nil, fmt.Errorf("%w: %s%s", ErrGone, repo, rest)
	case resp.StatusCode == http.StatusTooManyRequests, resp.StatusCode == http.StatusForbidden && resp.Header.Get("X-RateLimit-Remaining") == "0":
		return nil, ErrLimited
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("%w: %s answered %d", ErrAnswer, repo, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, most+1))
	if err != nil {
		return nil, fmt.Errorf("github: %w", err)
	}
	if int64(len(body)) > most {
		return nil, fmt.Errorf("%w: more than %d bytes", ErrAnswer, most)
	}
	return body, nil
}
