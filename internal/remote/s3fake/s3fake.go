// Package s3fake is a bucket that behaves as Cloudflare R2's documentation
// says R2 does (developers.cloudflare.com/r2/api/s3/), for tests: create-only
// puts answered 412 when the name is taken, a bucket lock answered 409
// before that, ranged gets, 416 for a range of an empty object, paged
// listings grouped by a delimiter, and 404 told apart for a key and a
// bucket. It checks each request's signature from what it received, as a
// service does, so a client that signs one thing and sends another is caught.
package s3fake

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// The bucket every fake holds, and the access key it accepts.
const (
	Bucket = "ruki-test"
	KeyID  = "AKIDFAKE"
	Secret = "fake/secret+for=tests-never-shown"
)

// Server is a fake bucket served over HTTP on this machine.
type Server struct {
	// URL is the endpoint to give a client.
	URL string
	// Locked is a bucket lock: no object is replaced, and a create-only put
	// of a taken name is answered 409 ObjectLockedByBucketPolicy.
	Locked bool
	// PageSize is the most entries a page of a listing holds; 1000 at first.
	PageSize int
	// IgnoreRange answers a ranged get with the whole object, as a service
	// that does not implement ranges would.
	IgnoreRange bool
	// UnknownTotal answers a ranged get with "*" for the object's size,
	// which HTTP allows (RFC 9110, 14.4).
	UnknownTotal bool
	// Fault, when set, sees each request before it is served, with its
	// body; it returns true when it answered the request itself.
	Fault func(w http.ResponseWriter, r *http.Request, body []byte) bool

	t        *testing.T
	mu       sync.Mutex
	objects  map[string][]byte
	requests atomic.Int64
	ranges   []string
}

// New starts a fake bucket that stops when t ends.
func New(t *testing.T) *Server {
	t.Helper()
	s := &Server{t: t, objects: map[string][]byte{}, PageSize: 1000}
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	s.URL = srv.URL
	return s
}

// Plant stores data under key with no check, as someone writing to the
// bucket behind a client's back would.
func (s *Server) Plant(key string, data []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.objects[key] = bytes.Clone(data)
}

// Requests counts the requests the fake has received.
func (s *Server) Requests() int64 { return s.requests.Load() }

// Ranges returns the Range header of every get received, in order.
func (s *Server) Ranges() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.ranges)
}

// WriteError answers with an S3 error.
func WriteError(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(status)
	fmt.Fprintf(w, "<?xml version=\"1.0\" encoding=\"UTF-8\"?><Error><Code>%s</Code><Message>%s from the fake</Message></Error>", code, code)
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.requests.Add(1)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		WriteError(w, http.StatusBadRequest, "IncompleteBody")
		return
	}
	if code := checkSignature(r, body); code != "" {
		WriteError(w, http.StatusForbidden, code)
		return
	}
	if s.Fault != nil && s.Fault(w, r, body) {
		return
	}
	s.Serve(w, r, body)
}

// Serve serves a request whose body was read already, past any Fault.
func (s *Server) Serve(w http.ResponseWriter, r *http.Request, body []byte) {
	bucket, key, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if bucket != Bucket {
		WriteError(w, http.StatusNotFound, "NoSuchBucket")
		return
	}
	switch {
	case r.Method == http.MethodPut && key != "":
		s.put(w, r, key, body)
	case r.Method == http.MethodGet && key != "":
		s.get(w, r, key)
	case r.Method == http.MethodGet && r.URL.Query().Get("list-type") == "2":
		s.list(w, r)
	default:
		WriteError(w, http.StatusNotImplemented, "NotImplemented")
	}
}

func (s *Server) put(w http.ResponseWriter, r *http.Request, key string, body []byte) {
	if r.Header.Get("If-None-Match") != "*" {
		s.t.Errorf("a put of %s without If-None-Match: *, which would replace an object", key)
		WriteError(w, http.StatusBadRequest, "MissingCondition")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, taken := s.objects[key]; taken {
		if s.Locked { // the lock is checked before the condition
			WriteError(w, http.StatusConflict, "ObjectLockedByBucketPolicy")
			return
		}
		WriteError(w, http.StatusPreconditionFailed, "PreconditionFailed")
		return
	}
	s.objects[key] = body
	sum := sha256.Sum256(body)
	w.Header().Set("ETag", `"`+hex.EncodeToString(sum[:16])+`"`)
	w.WriteHeader(http.StatusOK)
}

func (s *Server) get(w http.ResponseWriter, r *http.Request, key string) {
	rng := r.Header.Get("Range")
	s.mu.Lock()
	obj, ok := s.objects[key]
	s.ranges = append(s.ranges, rng)
	s.mu.Unlock()
	if !ok {
		WriteError(w, http.StatusNotFound, "NoSuchKey")
		return
	}
	if rng == "" || s.IgnoreRange {
		w.Header().Set("Content-Length", strconv.Itoa(len(obj)))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(obj)
		return
	}
	end, err := strconv.Atoi(strings.TrimPrefix(rng, "bytes=0-"))
	if err != nil || end < 0 || !strings.HasPrefix(rng, "bytes=0-") {
		WriteError(w, http.StatusBadRequest, "InvalidRange")
		return
	}
	if len(obj) == 0 {
		w.Header().Set("Content-Range", "bytes */0")
		WriteError(w, http.StatusRequestedRangeNotSatisfiable, "InvalidRange")
		return
	}
	end = min(end, len(obj)-1)
	total := strconv.Itoa(len(obj))
	if s.UnknownTotal {
		total = "*"
	}
	w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-%d/%s", end, total))
	w.Header().Set("Content-Length", strconv.Itoa(end+1))
	w.WriteHeader(http.StatusPartialContent)
	_, _ = w.Write(obj[:end+1])
}

type listResult struct {
	XMLName               xml.Name `xml:"ListBucketResult"`
	IsTruncated           bool
	NextContinuationToken string `xml:",omitempty"`
	KeyCount              int
	Contents              []struct{ Key string }
	CommonPrefixes        []struct{ Prefix string }
}

func (s *Server) list(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	prefix, delimiter := q.Get("prefix"), q.Get("delimiter")
	after := ""
	if tok := q.Get("continuation-token"); tok != "" {
		b, err := base64.StdEncoding.DecodeString(tok)
		if err != nil {
			WriteError(w, http.StatusBadRequest, "InvalidArgument")
			return
		}
		after = string(b)
	}
	s.mu.Lock()
	var keys []string
	for k := range s.objects {
		if strings.HasPrefix(k, prefix) {
			keys = append(keys, k)
		}
	}
	s.mu.Unlock()
	slices.Sort(keys)
	// Entries in order: objects, and with a delimiter the groups they fall in.
	var entries []string
	for _, k := range keys {
		if delimiter != "" {
			if i := strings.Index(k[len(prefix):], delimiter); i >= 0 {
				group := k[:len(prefix)+i+len(delimiter)]
				if len(entries) == 0 || entries[len(entries)-1] != group {
					entries = append(entries, group)
				}
				continue
			}
		}
		entries = append(entries, k)
	}
	var out listResult
	for _, e := range entries {
		if e <= after {
			continue
		}
		if out.KeyCount == s.PageSize {
			out.IsTruncated = true
			break
		}
		if delimiter != "" && strings.HasSuffix(e, delimiter) {
			out.CommonPrefixes = append(out.CommonPrefixes, struct{ Prefix string }{e})
		} else {
			out.Contents = append(out.Contents, struct{ Key string }{e})
		}
		out.KeyCount++
		after = e
	}
	if out.IsTruncated {
		out.NextContinuationToken = base64.StdEncoding.EncodeToString([]byte(after))
	}
	w.Header().Set("Content-Type", "application/xml")
	_ = xml.NewEncoder(w).Encode(out)
}

// checkSignature checks a request as a service does, from what it received:
// the query and headers as they arrived, the body's hash. It returns the
// error code to answer, or "" when the signature is good. It is written
// apart from the client's signer on purpose.
func checkSignature(r *http.Request, body []byte) string {
	rest, ok := strings.CutPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 ")
	if !ok {
		return "AccessDenied"
	}
	fields := map[string]string{}
	for _, part := range strings.Split(rest, ", ") {
		k, v, _ := strings.Cut(part, "=")
		fields[k] = v
	}
	cred := strings.Split(fields["Credential"], "/")
	if len(cred) != 5 || cred[0] != KeyID || cred[3] != "s3" || cred[4] != "aws4_request" {
		return "InvalidAccessKeyId"
	}
	sum := sha256.Sum256(body)
	if r.Header.Get("X-Amz-Content-Sha256") != hex.EncodeToString(sum[:]) {
		return "XAmzContentSHA256Mismatch"
	}
	signed := strings.Split(fields["SignedHeaders"], ";")
	if !slices.IsSorted(signed) || strings.ToLower(fields["SignedHeaders"]) != fields["SignedHeaders"] {
		return "AuthorizationHeaderMalformed" // the list must be sorted, in lower case
	}
	for _, must := range []string{"host", "x-amz-content-sha256", "x-amz-date"} {
		if !slices.Contains(signed, must) {
			return "AccessDenied"
		}
	}
	var pairs []string
	if r.URL.RawQuery != "" {
		for _, kv := range strings.Split(r.URL.RawQuery, "&") {
			k, v, _ := strings.Cut(kv, "=")
			dk, err1 := url.PathUnescape(k)
			dv, err2 := url.PathUnescape(v)
			if err1 != nil || err2 != nil {
				return "InvalidArgument"
			}
			pairs = append(pairs, encode(dk)+"="+encode(dv))
		}
	}
	slices.Sort(pairs)
	var hb strings.Builder
	for _, name := range signed {
		v := r.Host
		if name != "host" {
			v = strings.Join(strings.Fields(strings.Join(r.Header.Values(name), ",")), " ")
		}
		hb.WriteString(name + ":" + v + "\n")
	}
	creq := strings.Join([]string{r.Method, r.URL.EscapedPath(), strings.Join(pairs, "&"), hb.String(), fields["SignedHeaders"], r.Header.Get("X-Amz-Content-Sha256")}, "\n")
	cs := sha256.Sum256([]byte(creq))
	sts := "AWS4-HMAC-SHA256\n" + r.Header.Get("X-Amz-Date") + "\n" + strings.Join(cred[1:], "/") + "\n" + hex.EncodeToString(cs[:])
	key := []byte("AWS4" + Secret)
	for _, part := range cred[1:] {
		key = mac(key, part)
	}
	if !hmac.Equal([]byte(hex.EncodeToString(mac(key, sts))), []byte(fields["Signature"])) {
		return "SignatureDoesNotMatch"
	}
	return ""
}

func mac(key []byte, s string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(s))
	return m.Sum(nil)
}

func encode(s string) string {
	var b strings.Builder
	for i := range len(s) {
		c := s[i]
		if ('A' <= c && c <= 'Z') || ('a' <= c && c <= 'z') || ('0' <= c && c <= '9') || strings.IndexByte("-._~", c) >= 0 {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}
