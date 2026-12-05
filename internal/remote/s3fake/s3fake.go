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
	// IgnoreEncoding answers a listing asked for URL-encoded keys with the
	// keys as they are, as a service that does not implement it would.
	IgnoreEncoding bool
	// Fault, when set, sees each request before it is served, with its
	// body; it returns true when it answered the request itself.
	Fault func(w http.ResponseWriter, r *http.Request, body []byte) bool

	t        *testing.T
	client   *http.Client
	mu       sync.Mutex
	objects  map[string][]byte
	requests atomic.Int64
	ranges   []string
}

// New starts a fake bucket over plain HTTP that stops when t ends.
func New(t *testing.T) *Server {
	t.Helper()
	s := &Server{t: t, objects: map[string][]byte{}, PageSize: 1000}
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	s.URL = srv.URL
	return s
}

// NewTLS starts a fake bucket over HTTPS, speaking HTTP/1.1 as R2's S3
// endpoint does (it turns HTTP/2 down when offered), or HTTP/2 when http2 is
// set, as another service may; its Client trusts the fake's certificate.
func NewTLS(t *testing.T, http2 bool) *Server {
	t.Helper()
	s := &Server{t: t, objects: map[string][]byte{}, PageSize: 1000}
	srv := httptest.NewUnstartedServer(s)
	srv.EnableHTTP2 = http2
	srv.StartTLS()
	t.Cleanup(srv.Close)
	s.URL, s.client = srv.URL, srv.Client()
	return s
}

// Client is a client that reaches the fake: one that trusts its
// certificate when it speaks HTTPS, nil (any client) when it does not.
func (s *Server) Client() *http.Client { return s.client }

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
	case r.Method == http.MethodHead && key != "":
		s.head(w, key)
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
	w.Header().Set("ETag", etag(body))
	w.WriteHeader(http.StatusOK)
}

// etag stands for the ETag a service gives an object: it changes with the
// bytes.
func etag(body []byte) string {
	sum := sha256.Sum256(body)
	return `"` + hex.EncodeToString(sum[:16]) + `"`
}

// head answers a HEAD as S3 does: the size and the ETag, no body, and a 404
// with no body for an object not there.
func (s *Server) head(w http.ResponseWriter, key string) {
	s.mu.Lock()
	obj, ok := s.objects[key]
	s.mu.Unlock()
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(obj)))
	w.Header().Set("ETag", etag(obj))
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
	w.Header().Set("ETag", etag(obj))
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
	var contents, prefixes []string
	truncated := false
	for _, e := range entries {
		if e <= after {
			continue
		}
		if len(contents)+len(prefixes) == s.PageSize {
			truncated = true
			break
		}
		if delimiter != "" && strings.HasSuffix(e, delimiter) {
			prefixes = append(prefixes, e)
		} else {
			contents = append(contents, e)
		}
		after = e
	}
	// Written by hand, as S3 writes it: a character XML cannot carry is sent
	// as a character reference, which an XML reader refuses, unless the keys
	// were asked for URL-encoded.
	encoded := q.Get("encoding-type") == "url" && !s.IgnoreEncoding
	escape := xmlEscape
	if encoded {
		escape = url.QueryEscape
	}
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?><ListBucketResult>`)
	if encoded {
		b.WriteString("<EncodingType>url</EncodingType>")
	}
	fmt.Fprintf(&b, "<IsTruncated>%t</IsTruncated><KeyCount>%d</KeyCount>", truncated, len(contents)+len(prefixes))
	if truncated {
		b.WriteString("<NextContinuationToken>" + base64.StdEncoding.EncodeToString([]byte(after)) + "</NextContinuationToken>")
	}
	for _, k := range contents {
		b.WriteString("<Contents><Key>" + escape(k) + "</Key></Contents>")
	}
	for _, p := range prefixes {
		b.WriteString("<CommonPrefixes><Prefix>" + escape(p) + "</Prefix></CommonPrefixes>")
	}
	b.WriteString("</ListBucketResult>")
	w.Header().Set("Content-Type", "application/xml")
	_, _ = w.Write([]byte(b.String()))
}

// xmlEscape escapes text as S3 does in a listing: the five XML entities, and
// every control character as a character reference.
func xmlEscape(text string) string {
	var b strings.Builder
	for _, r := range text {
		switch {
		case r == '&':
			b.WriteString("&amp;")
		case r == '<':
			b.WriteString("&lt;")
		case r == '>':
			b.WriteString("&gt;")
		case r == '"':
			b.WriteString("&quot;")
		case r == '\'':
			b.WriteString("&apos;")
		case r < 0x20:
			fmt.Fprintf(&b, "&#x%X;", r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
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
