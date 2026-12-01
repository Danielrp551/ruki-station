package remote

import (
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// ServerConfig is what a server needs besides its folder.
type ServerConfig struct {
	// Bucket is the one bucket the server holds, as clients name it.
	Bucket string
	// Host is the Host every request must name, as clients sign it: the name
	// they reach the server by, with the port unless it is the scheme's
	// default.
	Host string
	// Secret returns the secret of an access key id, when the server takes
	// that key. It is asked on every request, so a key taken away is refused
	// from the next one on.
	Secret func(id string) (string, bool)
	// MaxObject is the most bytes an object may hold.
	MaxObject int64
	// Room, when set, is asked before an object of size bytes is stored, and
	// refuses it when the disk has not room enough for it.
	Room func(size int64) error
	// PageSize is the most entries a page of a listing holds; 1000, as S3's,
	// when 0.
	PageSize int
	// Now is the server's clock, which a request's date must be near;
	// time.Now when nil.
	Now func() time.Time
	// Logf, when set, is told of every answer the server could not give for
	// a fault of its own.
	Logf func(format string, args ...any)
}

// server answers, over a folder, the requests of the S3 protocol the client
// (s3.go) makes, as R2 answers them: a create-only put, a get of the start
// of an object, a listing by prefix and delimiter in pages.
type server struct {
	f *Folder
	c ServerConfig
	v verifier
}

// NewServer returns the handler of a remote kept in f, answering signed
// requests in the S3 protocol (see ServerConfig). It is meant to listen on
// this machine's loopback, reached through a proxy that brings the other
// machines' requests to it, as Tailscale Serve does; it refuses any request
// such a proxy marks as coming from the open internet.
func NewServer(f *Folder, c ServerConfig) (http.Handler, error) {
	switch {
	case !bucketName.MatchString(c.Bucket):
		return nil, fmt.Errorf("remote: %q is not a bucket name", c.Bucket)
	case c.Host == "":
		return nil, errors.New("remote: a server needs the Host its clients reach it by")
	case c.Secret == nil:
		return nil, errors.New("remote: a server needs its access keys")
	case c.MaxObject <= 0 || c.MaxObject == math.MaxInt64:
		return nil, errors.New("remote: a server needs the most bytes an object may hold")
	}
	if c.PageSize <= 0 {
		c.PageSize = 1000
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	return &server{f: f, c: c, v: verifier{region: "auto", service: "s3", host: c.Host, secret: c.Secret, now: c.Now}}, nil
}

// Answers the protocol gives, besides the verifier's.
var (
	errFromInternet     = &s3Error{http.StatusForbidden, "AccessDenied"}
	errNoBucket         = &s3Error{http.StatusNotFound, "NoSuchBucket"}
	errNoKey            = &s3Error{http.StatusNotFound, "NoSuchKey"}
	errNotAllowed       = &s3Error{http.StatusMethodNotAllowed, "MethodNotAllowed"}
	errTaken            = &s3Error{http.StatusPreconditionFailed, "PreconditionFailed"}
	errTooLargeObject   = &s3Error{http.StatusRequestEntityTooLarge, "EntityTooLarge"}
	errIncompleteBody   = &s3Error{http.StatusBadRequest, "IncompleteBody"}
	errInvalidRange     = &s3Error{http.StatusBadRequest, "InvalidRange"}
	errMissingCondition = &s3Error{http.StatusBadRequest, "InvalidArgument"}
	errNotPlainServed   = &s3Error{http.StatusConflict, "NotAPlainFolder"}
	errNoRoom           = &s3Error{http.StatusConflict, "NotEnoughRoom"}
	errTooLargeToServe  = &s3Error{http.StatusConflict, "TooLargeToServe"}
	errInternal         = &s3Error{http.StatusInternalServerError, "InternalError"}
)

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Tailscale Funnel marks what it brings from the open internet; only the
	// tailnet, through Serve, is to reach this server.
	if len(r.Header.Values("Tailscale-Funnel-Request")) > 0 {
		writeError(w, errFromInternet, "")
		return
	}
	_, payloadHash, err := s.v.check(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	bucket, key, slash := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if !strings.HasPrefix(r.URL.Path, "/") || bucket != s.c.Bucket {
		writeError(w, errNoBucket, "")
		return
	}
	// The server's folder gone, as a disk unplugged, is said as a bucket
	// not there, which the client never takes for objects gone. Found by the
	// independent review: every object read as missing.
	if err := s.f.there(); err != nil {
		if s.c.Logf != nil {
			s.c.Logf("the folder is not there: %v", err)
		}
		writeError(w, errNoBucket, "the server's folder is not there")
		return
	}
	// An object's requests carry no query: one that does is refused, not
	// read without it.
	if slash && r.URL.RawQuery != "" {
		writeError(w, errInvalidArgument, "a request of an object carries no query")
		return
	}
	if r.ContentLength > s.c.MaxObject {
		writeError(w, errTooLargeObject, fmt.Sprintf("an object holds %d bytes at most", s.c.MaxObject))
		return
	}
	body, err := readRequestBody(r.Body, r.ContentLength, s.c.MaxObject)
	switch {
	case errors.Is(err, errTooLargeObject):
		writeError(w, errTooLargeObject, fmt.Sprintf("an object holds %d bytes at most", s.c.MaxObject))
		return
	case err != nil:
		writeError(w, errIncompleteBody, "")
		return
	}
	if err := checkBody(body, payloadHash); err != nil {
		s.fail(w, r, err)
		return
	}
	switch {
	case r.Method == http.MethodPut && slash && key != "":
		s.put(w, r, key, body)
	case r.Method == http.MethodGet && slash && key != "":
		s.get(w, r, key)
	case r.Method == http.MethodGet && !slash:
		s.list(w, r)
	default:
		writeError(w, errNotAllowed, "")
	}
}

// readRequestBody reads a request's body of length bytes, -1 when not
// said, of no more than most: into room made once when the length is said,
// at most most bytes as checked before, so that a body costs its own size,
// not up to twice it as a growing buffer does (found by the independent
// review).
func readRequestBody(r io.Reader, length, most int64) ([]byte, error) {
	if length >= 0 {
		body := make([]byte, length)
		if _, err := io.ReadFull(r, body); err != nil {
			return nil, err
		}
		return body, nil
	}
	body, err := io.ReadAll(io.LimitReader(r, most+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > most {
		return nil, errTooLargeObject
	}
	return body, nil
}

func (s *server) put(w http.ResponseWriter, r *http.Request, key string, body []byte) {
	// Every put is create-only here; one that does not say so is refused,
	// not taken to mean what it would mean to a service that replaces.
	if v := r.Header.Values("If-None-Match"); len(v) != 1 || v[0] != "*" {
		writeError(w, errMissingCondition, "a put must carry If-None-Match: *")
		return
	}
	if err := CheckName(key); err != nil {
		s.fail(w, r, err)
		return
	}
	if s.c.Room != nil {
		if err := s.c.Room(int64(len(body))); err != nil {
			writeError(w, errNoRoom, err.Error())
			return
		}
	}
	if err := s.f.Put(r.Context(), key, body); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// get answers a read of the start of an object, the one kind the client
// makes: Range: bytes=0-N, answered with the bytes up to N and the whole
// object's size, or 416 for an empty object, as R2 answers it.
func (s *server) get(w http.ResponseWriter, r *http.Request, key string) {
	ranges := r.Header.Values("Range")
	if len(ranges) != 1 {
		writeError(w, errInvalidRange, "a get must ask for bytes=0-N")
		return
	}
	last, ok := strings.CutPrefix(ranges[0], "bytes=0-")
	end, err := strconv.ParseInt(last, 10, 64)
	if !ok || err != nil || end < 0 || strconv.FormatInt(end, 10) != last {
		writeError(w, errInvalidRange, "a get must ask for bytes=0-N")
		return
	}
	data, size, err := s.f.head(r.Context(), key, min(end, s.c.MaxObject)+1)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// An object larger than this server serves, put in its folder some other
	// way, that the client would take whole: the part it would get is not
	// the whole, which the client tries again for. Found by the independent
	// review. Said instead, once. One larger than the client takes is
	// answered as any other, and the client sees it is too large.
	if size > s.c.MaxObject && size <= end {
		writeError(w, errTooLargeToServe, fmt.Sprintf("the object holds %d bytes, more than the %d this server serves", size, s.c.MaxObject))
		return
	}
	if size == 0 {
		w.Header().Set("Content-Range", "bytes */0")
		writeError(w, &s3Error{http.StatusRequestedRangeNotSatisfiable, "InvalidRange"}, "")
		return
	}
	w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-%d/%d", len(data)-1, size))
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusPartialContent)
	_, _ = w.Write(data) //nolint:gosec // G705: an object's sealed bytes, sent as octets to the S3 client, never rendered
}

// list answers a ListObjectsV2 of a prefix, ending in "/" or empty, with or
// without the delimiter "/", a page at a time, the keys URL-encoded when
// asked, as the client asks.
func (s *server) list(w http.ResponseWriter, r *http.Request) {
	params, _ := decodeQuery(r.URL.RawQuery) // decoded already by the check
	q := map[string]string{}
	for _, p := range params {
		if _, twice := q[p.name]; twice {
			writeError(w, errInvalidArgument, "a parameter given twice: "+p.name)
			return
		}
		q[p.name] = p.value
	}
	for name := range q {
		if !slices.Contains([]string{"list-type", "prefix", "delimiter", "continuation-token", "encoding-type"}, name) {
			writeError(w, errInvalidArgument, "a parameter this server does not take: "+name)
			return
		}
	}
	prefix, delimiter := q["prefix"], q["delimiter"]
	dir := strings.TrimSuffix(prefix, "/")
	switch {
	case q["list-type"] != "2":
		writeError(w, errInvalidArgument, "only list-type=2 is answered")
		return
	case q["encoding-type"] != "" && q["encoding-type"] != "url":
		writeError(w, errInvalidArgument, "only encoding-type=url is answered")
		return
	case delimiter != "" && delimiter != "/":
		writeError(w, errInvalidArgument, "only the delimiter / is answered")
		return
	case prefix != "" && (dir == prefix || CheckName(dir) != nil):
		writeError(w, errInvalidArgument, "a prefix is a name and a /, or nothing")
		return
	}
	after := ""
	if token, ok := q["continuation-token"]; ok {
		b, err := base64.RawURLEncoding.DecodeString(token)
		if err != nil || len(b) == 0 {
			writeError(w, errInvalidArgument, "a continuation token this server did not give")
			return
		}
		after = string(b)
	}
	var entries []string
	if delimiter == "" {
		names, err := s.f.List(r.Context(), dir)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		entries = names
	} else {
		objects, folders, err := s.f.level(r.Context(), dir)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		entries = objects
		for _, f := range folders {
			entries = append(entries, f+"/")
		}
		slices.Sort(entries)
	}
	var contents, prefixes []string
	truncated := false
	for _, e := range entries {
		if e <= after {
			continue
		}
		if len(contents)+len(prefixes) == s.c.PageSize {
			truncated = true
			break
		}
		if strings.HasSuffix(e, "/") {
			prefixes = append(prefixes, e)
		} else {
			contents = append(contents, e)
		}
		after = e
	}
	encoded := q["encoding-type"] == "url"
	escape := func(s string) string {
		var b strings.Builder
		_ = xml.EscapeText(&b, []byte(s))
		return b.String()
	}
	if encoded {
		escape = url.QueryEscape
	}
	var b strings.Builder
	b.WriteString(xml.Header + "<ListBucketResult>")
	if encoded {
		b.WriteString("<EncodingType>url</EncodingType>")
	}
	fmt.Fprintf(&b, "<IsTruncated>%t</IsTruncated><KeyCount>%d</KeyCount>", truncated, len(contents)+len(prefixes))
	if truncated {
		b.WriteString("<NextContinuationToken>" + base64.RawURLEncoding.EncodeToString([]byte(after)) + "</NextContinuationToken>")
	}
	for _, k := range contents {
		b.WriteString("<Contents><Key>" + escape(k) + "</Key></Contents>")
	}
	for _, p := range prefixes {
		b.WriteString("<CommonPrefixes><Prefix>" + escape(p) + "</Prefix></CommonPrefixes>")
	}
	b.WriteString("</ListBucketResult>")
	w.Header().Set("Content-Type", "application/xml")
	_, _ = io.WriteString(w, b.String())
}

// fail answers an error: the protocol's own as it is, the folder's as S3
// would answer what they stand for, anything else as the server's fault,
// which is logged.
func (s *server) fail(w http.ResponseWriter, r *http.Request, err error) {
	var e *s3Error
	switch {
	case errors.As(err, &e):
		writeError(w, e, "")
	case errors.Is(err, fs.ErrExist):
		writeError(w, errTaken, "")
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, errNotObject):
		writeError(w, errNoKey, "")
	case errors.Is(err, errNotPlainFolder):
		writeError(w, errNotPlainServed, "the server's folder holds something other than a plain folder on the way to this name")
	case errors.Is(err, ErrName):
		writeError(w, errInvalidArgument, "not a name in the remote's grammar")
	default:
		if s.c.Logf != nil {
			s.c.Logf("%s %s: %v", r.Method, r.URL.Path, err)
		}
		writeError(w, errInternal, "")
	}
}

// writeError answers e as S3 does: its status, and its code in XML.
func writeError(w http.ResponseWriter, e *s3Error, message string) {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(message))
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(e.status)
	_, _ = io.WriteString(w, xml.Header+"<Error><Code>"+e.code+"</Code><Message>"+b.String()+"</Message></Error>")
}
