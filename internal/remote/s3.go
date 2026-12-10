package remote

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// S3Config says where a bucket is and which access key reaches it. It holds
// no secret, so it can be printed and stored; the secret is given to OpenS3
// on its own.
type S3Config struct {
	// Endpoint is the service's address, for Cloudflare R2
	// https://<ACCOUNT_ID>.r2.cloudflarestorage.com. Only https is accepted,
	// but for a service on this machine.
	Endpoint string `json:"endpoint"`
	// Bucket is the bucket's name.
	Bucket string `json:"bucket"`
	// Prefix, when set, is put before every name, so that one bucket can
	// hold more than one remote: segments of the name grammar ending in "/".
	Prefix string `json:"prefix,omitempty"`
	// Region is the bucket's region; "auto", what R2 uses, when empty.
	Region string `json:"region,omitempty"`
	// KeyID is the id of the access key the requests are signed with.
	KeyID string `json:"key_id"`
}

func (c S3Config) String() string {
	return fmt.Sprintf("s3://%s/%s at %s", c.Bucket, c.Prefix, c.Endpoint)
}

// S3 is a remote kept in a bucket of a service that speaks the S3 protocol,
// Cloudflare R2 first, reached over HTTPS with signed requests (sigv4.go).
//
// Put stores an object only under a name nobody has taken: the request
// carries If-None-Match: *, which the service checks as it commits, so of
// two writers racing for one name exactly one wins and the other is answered
// 412. A bucket lock, which keeps objects from being replaced or deleted,
// answers 409 ObjectLockedByBucketPolicy before that check: it means the
// same, the name is taken.
//
// A request whose answer is lost may still have been carried out. A put is
// then sent again, and the name the first try took reads as taken: callers
// store through Store, which counts the same bytes as stored, or read the
// object back, as every caller in this program does.
//
// No attempt waits on a connection that has stopped moving: when no byte
// goes either way for stall, the attempt is cut and tried again. Found by
// the independent review: without it a stalled answer held a cycle, and the
// state lock with it, for good.
type S3 struct {
	base           *url.URL
	bucket, prefix string
	region         string
	// key is behind a pointer so that printing an S3 value, even one held
	// where String cannot be called, shows an address and not the secret.
	key      *accessKey
	client   *http.Client
	now      func() time.Time
	sleep    func(context.Context, time.Duration) error
	stall    time.Duration
	maxPages int
	// throttled counts the answers that said to slow down (429, 503): a
	// reader fetching many at once lowers how many (step 13, 13a).
	// It is behind a pointer, as an S3 value is copied to be printed.
	throttled *atomic.Uint64
	// atOnce is how many requests the remote said it serves at once
	// (AtOnceHeader), 0 while it said nothing: a served remote says so.
	atOnce *atomic.Int64
}

// AtOnceHeader is the header in which a remote says how many requests it
// serves at once: the served remote's, past which it answers 503.
const AtOnceHeader = "X-Ruki-At-Once"

// AtOnce returns how many requests the remote said it serves at once, 0
// while it said nothing.
func (s *S3) AtOnce() int {
	if s.atOnce == nil {
		return 0
	}
	return int(s.atOnce.Load())
}

// Throttled returns how many answers so far said to slow down.
func (s *S3) Throttled() uint64 {
	if s.throttled == nil {
		return 0
	}
	return s.throttled.Load()
}

type accessKey struct{ id, secret string }

func (s *S3) String() string {
	return fmt.Sprintf("s3://%s/%s at %s", s.bucket, s.prefix, s.base)
}

// GoString keeps %#v from printing the secret.
func (s *S3) GoString() string { return s.String() }

var bucketName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,61}[a-z0-9]$`)

// stallAfter is how long an attempt may move no byte before it is cut.
const stallAfter = time.Minute

// drainMax is the most of an answer read only to keep its connection: more
// than any error the service sends, less than an object worth leaving.
const drainMax = 64 << 10

// OpenS3 returns the remote kept in the bucket c names, reached with the
// secret of c's access key. A nil client is one made for it: it follows no
// redirect, so a signed request never goes anywhere but where it was meant
// to.
func OpenS3(c S3Config, secret string, client *http.Client) (*S3, error) {
	base, err := url.Parse(c.Endpoint)
	if err != nil {
		return nil, fmt.Errorf("remote: the endpoint %q: %w", c.Endpoint, err)
	}
	switch {
	case base.Host == "" || base.User != nil || (base.Path != "" && base.Path != "/") || base.RawQuery != "" || base.Fragment != "":
		return nil, fmt.Errorf("remote: the endpoint must be a scheme and a host only, got %q", c.Endpoint)
	case base.Scheme != "https" && (base.Scheme != "http" || !isLoopback(base.Hostname())):
		return nil, fmt.Errorf("remote: the endpoint must be https, got %q", c.Endpoint)
	case !bucketName.MatchString(c.Bucket):
		return nil, fmt.Errorf("remote: %q is not a bucket name: 3 to 63 lower-case letters, digits and hyphens", c.Bucket)
	case c.KeyID == "" || secret == "":
		return nil, errors.New("remote: the bucket's access key id and secret are both needed")
	}
	if c.Prefix != "" {
		if err := CheckName(strings.TrimSuffix(c.Prefix, "/")); err != nil || !strings.HasSuffix(c.Prefix, "/") {
			return nil, fmt.Errorf("remote: the prefix %q must be segments of the name grammar ending in \"/\"", c.Prefix)
		}
	}
	// A default port is left out, as the SDKs do: the Host sent, and so the
	// one signed, is then what any service expects.
	host := base.Host
	if p := base.Port(); (base.Scheme == "https" && p == "443") || (base.Scheme == "http" && p == "80") {
		host = base.Hostname()
		if strings.Contains(host, ":") {
			host = "[" + host + "]"
		}
	}
	region := c.Region
	if region == "" {
		region = "auto"
	}
	if client == nil {
		client = newS3Client()
	}
	return &S3{
		base:   &url.URL{Scheme: base.Scheme, Host: host},
		bucket: c.Bucket, prefix: c.Prefix,
		region:    region,
		key:       &accessKey{id: c.KeyID, secret: secret},
		client:    client,
		now:       time.Now,
		sleep:     sleepContext,
		throttled: new(atomic.Uint64),
		atOnce:    new(atomic.Int64),
		stall:     stallAfter,
		maxPages:  maxPages,
	}, nil
}

func isLoopback(host string) bool {
	ip := net.ParseIP(host)
	return host == "localhost" || (ip != nil && ip.IsLoopback())
}

func newS3Client() *http.Client {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.TLSHandshakeTimeout = 15 * time.Second
	t.ResponseHeaderTimeout = time.Minute
	// As many as a workspace cycle fetches at once (step 13, 13a): past
	// the idle ones kept, each request makes a connection again.
	t.MaxIdleConnsPerHost = 32
	return &http.Client{
		Transport:     t,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func sleepContext(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// Get returns the object stored under name, of at most limit bytes. It asks
// for no more than limit+1 bytes, so a larger object is never read whole.
func (s *S3) Get(ctx context.Context, name string, limit int64) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := CheckName(name); err != nil {
		return nil, err
	}
	if limit < 0 {
		return nil, fmt.Errorf("remote: a limit of %d bytes", limit)
	}
	var data []byte
	err := s.do(ctx, "get", http.MethodGet, s.prefix+name, nil,
		[]header{{"range", "bytes=0-" + strconv.FormatInt(limit, 10)}}, payload{},
		func(r *http.Response) error {
			var err error
			data, err = readObject(r, name, limit)
			return err
		})
	return data, err
}

// readObject reads the answer to a ranged get of at most limit+1 bytes. How
// many bytes the answer holds must be known, from its range or its length:
// found by the independent review, a body cut short with neither was taken
// for the whole object.
func readObject(r *http.Response, name string, limit int64) ([]byte, error) {
	want, err := objectLength(r, name, limit)
	switch {
	case err != nil:
		return nil, err
	case r.StatusCode == http.StatusRequestedRangeNotSatisfiable:
		return []byte{}, nil
	}
	return readBody(r, name, limit, want)
}

// objectLength checks the answer to a ranged get of at most limit+1 bytes
// and returns how many bytes of the object its body holds, all of them.
func objectLength(r *http.Response, name string, limit int64) (int64, error) {
	switch r.StatusCode {
	case http.StatusPartialContent:
		end, total, ok := contentRange(r.Header.Get("Content-Range"))
		switch {
		case !ok || end < 0:
			return 0, fmt.Errorf("remote: get %s: a part sent with no range it is of (%q)", name, r.Header.Get("Content-Range"))
		case total > limit:
			return 0, fmt.Errorf("%w: %s holds %d bytes, more than %d", ErrTooLarge, name, total, limit)
		case total >= 0 && end != total-1:
			// All of it was asked for, and it fits: a part that ends before
			// the object does is not it.
			return 0, retry(fmt.Errorf("remote: get %s: bytes 0-%d sent of an object of %d", name, end, total))
		}
		return end + 1, nil
	case http.StatusOK:
		// A service that ignores the range sends the whole object.
		switch {
		case r.ContentLength < 0:
			return 0, fmt.Errorf("remote: get %s: the object was sent with no length, so a part of it could not be told from all of it", name)
		case r.ContentLength > limit:
			return 0, fmt.Errorf("%w: %s holds %d bytes, more than %d", ErrTooLarge, name, r.ContentLength, limit)
		}
		return r.ContentLength, nil
	case http.StatusRequestedRangeNotSatisfiable:
		// Not even byte 0 is there: the object is, and it is empty. A range
		// from 0 is unsatisfiable for an empty object only (RFC 9110, 15.5.17).
		if _, total, ok := contentRange(r.Header.Get("Content-Range")); !ok || total == 0 {
			return 0, nil
		}
	}
	return 0, answerError("get", name, r)
}

// readBody reads all of a body, which must hold no more than limit bytes
// and exactly want.
func readBody(r *http.Response, name string, limit, want int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r.Body, past(limit)))
	switch {
	case err != nil:
		return nil, retry(fmt.Errorf("remote: reading %s: %w", name, err))
	case int64(len(data)) > limit:
		return nil, fmt.Errorf("%w: %s holds more than %d bytes", ErrTooLarge, name, limit)
	case int64(len(data)) != want:
		return nil, retry(fmt.Errorf("remote: reading %s: %d bytes of the %d sent", name, len(data), want))
	}
	return data, nil
}

// contentRange reads a Content-Range: "bytes 0-99/1000" gives the last byte
// sent, 99, and the total, 1000, or -1 for "*", which HTTP allows when the
// size is not known; "bytes */0" gives no part and the total. A range that
// does not start at 0 is not one this asked for.
func contentRange(v string) (end, total int64, ok bool) {
	rest, ok := strings.CutPrefix(v, "bytes ")
	if !ok {
		return 0, 0, false
	}
	span, size, ok := strings.Cut(rest, "/")
	if !ok {
		return 0, 0, false
	}
	total = -1
	if size != "*" {
		n, err := strconv.ParseInt(size, 10, 64)
		if err != nil || n < 0 {
			return 0, 0, false
		}
		total = n
	}
	if span == "*" {
		return -1, total, total >= 0
	}
	first, last, ok := strings.Cut(span, "-")
	if !ok || first != "0" {
		return 0, 0, false
	}
	n, err := strconv.ParseInt(last, 10, 64)
	if err != nil || n < 0 || (total >= 0 && n >= total) {
		return 0, 0, false
	}
	return n, total, true
}

// Put stores data under name if no object has the name yet.
func (s *S3) Put(ctx context.Context, name string, data []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := CheckName(name); err != nil {
		return err
	}
	return s.put(ctx, name, bytesPayload(data))
}

// put stores body under name if no object has the name yet.
func (s *S3) put(ctx context.Context, name string, body payload) error {
	return s.do(ctx, "put", http.MethodPut, s.prefix+name, nil,
		[]header{{"if-none-match", "*"}}, body,
		func(r *http.Response) error {
			switch r.StatusCode {
			case http.StatusOK:
				return nil
			case http.StatusPreconditionFailed:
				return fmt.Errorf("remote: storing %s: %w", name, fs.ErrExist)
			}
			err := answerError("put", name, r)
			var a *answer
			switch {
			case errors.As(err, &a) && a.status == http.StatusConflict && a.code == "ObjectLockedByBucketPolicy":
				return fmt.Errorf("remote: storing %s: it is taken and locked: %w", name, fs.ErrExist)
			case errors.As(err, &a) && a.code == "XAmzContentSHA256Mismatch":
				return fmt.Errorf("%w: %w", ErrSum, err)
			}
			return err
		})
}

// listPage is the part of a ListObjectsV2 answer this reads.
type listPage struct {
	XMLName               xml.Name
	EncodingType          string
	IsTruncated           bool
	NextContinuationToken string
	Contents              []struct{ Key string }
	CommonPrefixes        []struct{ Prefix string }
}

// key returns a key or prefix of the page as the service stored it. Keys are
// asked for URL-encoded, so that a key holding a character XML cannot carry
// does not make the whole listing unreadable (found by the independent
// review); they are decoded only when the page says they were encoded.
func (p listPage) key(k string) (string, bool) {
	if p.EncodingType != "url" {
		return k, true
	}
	d, err := url.QueryUnescape(k)
	return d, err == nil
}

// maxListed bounds the names one List returns, and maxPages the pages one
// List or Dirs reads, so that a service answering without end cannot keep a
// cycle going: 10,000 pages of up to 1,000 names.
const (
	maxListed = 1 << 20
	maxPages  = 10_000
)

// List returns the objects below dir.
func (s *S3) List(ctx context.Context, dir string) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	prefix := s.prefix
	if dir != "" {
		if err := CheckName(dir); err != nil {
			return nil, err
		}
		prefix += dir + "/"
	}
	var names []string
	err := s.pages(ctx, prefix, "", func(p listPage) error {
		for _, c := range p.Contents {
			key, ok := p.key(c.Key)
			name, under := strings.CutPrefix(key, s.prefix)
			if ok && under && CheckName(name) == nil {
				names = append(names, name)
			}
		}
		if len(names) > maxListed {
			return fmt.Errorf("%w: more than %d objects below %q", ErrTooLarge, maxListed, dir)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.Sort(names)
	return names, nil
}

// Dirs returns the folders directly below dir.
func (s *S3) Dirs(ctx context.Context, dir string, limit int) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := CheckName(dir); err != nil {
		return nil, err
	}
	prefix := s.prefix + dir + "/"
	var out []string
	err := s.pages(ctx, prefix, "/", func(p listPage) error {
		for _, c := range p.CommonPrefixes {
			key, ok := p.key(c.Prefix)
			seg, under := strings.CutPrefix(key, prefix)
			seg, slash := strings.CutSuffix(seg, "/")
			if ok && under && slash && segmentProblem(seg) == "" {
				out = append(out, seg)
			}
		}
		if len(out) > limit {
			return fmt.Errorf("%w: %s holds more than %d folders", ErrTooLarge, dir, limit)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.Sort(out)
	return out, nil
}

// pages reads every page of a listing of prefix, grouped by delimiter when
// one is given, handing each to take.
func (s *S3) pages(ctx context.Context, prefix, delimiter string, take func(listPage) error) error {
	token := ""
	for range s.maxPages {
		params := []param{{"list-type", "2"}, {"prefix", prefix}, {"encoding-type", "url"}}
		if delimiter != "" {
			params = append(params, param{"delimiter", delimiter})
		}
		if token != "" {
			params = append(params, param{"continuation-token", token})
		}
		var page listPage
		err := s.do(ctx, "list", http.MethodGet, "", params, nil, payload{}, func(r *http.Response) error {
			if r.StatusCode != http.StatusOK {
				return answerError("list", prefix, r)
			}
			if err := xml.NewDecoder(io.LimitReader(r.Body, 16<<20)).Decode(&page); err != nil {
				return retry(fmt.Errorf("remote: reading a listing of %q: %w", prefix, err))
			}
			// Found by the independent review: any other answer, an error
			// sent with 200 among them, read as an empty listing.
			if page.XMLName.Local != "ListBucketResult" {
				return fmt.Errorf("remote: a listing of %q was answered with <%s>, not a listing", prefix, page.XMLName.Local)
			}
			return nil
		})
		if err != nil {
			return err
		}
		if err := take(page); err != nil {
			return err
		}
		if !page.IsTruncated {
			return nil
		}
		if page.NextContinuationToken == "" || page.NextContinuationToken == token {
			return fmt.Errorf("remote: a listing of %q goes on with no way to read on", prefix)
		}
		token = page.NextContinuationToken
	}
	return fmt.Errorf("%w: a listing of %q has more than %d pages", ErrTooLarge, prefix, s.maxPages)
}

// attempts is how many times a request is sent before its failure is
// returned; the waits between them (retryWait) are drawn at random under a
// cap that doubles from backoff, or from slowBackoff after an answer to
// slow down, a put's never under putSpacing.
const (
	attempts    = 4
	backoff     = 250 * time.Millisecond
	slowBackoff = time.Second
	putSpacing  = time.Second
)

// retryable marks a failure a request may succeed after: the network, an
// answer cut short, the service busy or failing.
type retryable struct{ err error }

func (r retryable) Error() string { return r.err.Error() }
func (r retryable) Unwrap() error { return r.err }

func retry(err error) error { return retryable{err} }

// payload is a request's body: the n bytes r holds from its start, whose
// SHA-256 is hash, in hex. Read again for every try, never held.
type payload struct {
	r    io.ReaderAt
	n    int64
	hash string
}

// emptyHash is the SHA-256 of no bytes, in hex: a request without a body
// signs it.
var emptyHash = func() string {
	sum := sha256.Sum256(nil)
	return hex.EncodeToString(sum[:])
}()

func bytesPayload(b []byte) payload {
	sum := sha256.Sum256(b)
	return payload{r: bytes.NewReader(b), n: int64(len(b)), hash: hex.EncodeToString(sum[:])}
}

// errStalled reports an attempt cut because no byte moved for too long.
var errStalled = errors.New("remote: the connection moved no byte for too long")

// do sends a signed request, up to attempts times while it fails in a way
// a later try may not, and hands the answer to handle, which reads it.
func (s *S3) do(ctx context.Context, op, method, key string, params []param, extra []header, body payload, handle func(*http.Response) error) error {
	var last error
	for try := range attempts {
		if try > 0 {
			if err := s.sleep(ctx, retryWait(method, try, last)); err != nil {
				return err
			}
		}
		err := s.once(ctx, method, key, params, extra, body, handle)
		if err == nil {
			return nil
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		var r retryable
		if !errors.As(err, &r) {
			return err
		}
		last = r.err
	}
	return fmt.Errorf("remote: %s %s: gave up after %d tries: %w: %w", op, key, attempts, ErrUnavailable, last)
}

// retryWait is how long to wait before try, the last having failed with
// last: a step that doubles each try, from backoff, or from slowBackoff
// after a 429 or a 503, and a draw of up to that step again, so machines
// that failed together do not retry together. A put's step is never under
// putSpacing: R2 takes one write a second to a name (step 13, 13b). Full
// jitter, drawn from nothing, was tried and left (found by the independent
// review of step 13b): it cut the tries' expected wait to under a second,
// and what cannot be left for a later cycle (memory's objects, records,
// listings) then ended its cycle on a blip four tries used to ride out.
func retryWait(method string, try int, last error) time.Duration {
	base := backoff
	var a *answer
	if errors.As(last, &a) && (a.status == http.StatusTooManyRequests || a.status == http.StatusServiceUnavailable) {
		base = slowBackoff
	}
	step := base << (try - 1)
	if method == http.MethodPut {
		step = max(step, putSpacing)
	}
	return step + rand.N(step) //nolint:gosec // G404: a retry's jitter needs no secrecy
}

// progress kicks a watchdog on every read, so that an attempt is cut only
// when nothing moves.
type progress struct {
	r    io.Reader
	kick func()
}

func (p progress) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	p.kick()
	return n, err
}

type progressBody struct {
	progress
	io.Closer
}

// once sends the request one time.
func (s *S3) once(ctx context.Context, method, key string, params []param, extra []header, body payload, handle func(*http.Response) error) error {
	path := "/" + s.bucket
	if key != "" {
		path += "/" + key
	}
	u := *s.base
	u.Path = path
	u.RawQuery = canonicalQuery(params)

	attempt, cut := context.WithCancelCause(ctx)
	defer cut(nil)
	watchdog := time.AfterFunc(s.stall, func() { cut(errStalled) })
	defer watchdog.Stop()
	kick := func() { watchdog.Reset(s.stall) }

	req, err := http.NewRequestWithContext(attempt, method, u.String(), nil)
	if err != nil {
		return err
	}
	if body.n > 0 {
		req.Body = io.NopCloser(progress{contextReader{attempt, io.NewSectionReader(body.r, 0, body.n)}, kick})
		req.GetBody = func() (io.ReadCloser, error) {
			return io.NopCloser(progress{contextReader{attempt, io.NewSectionReader(body.r, 0, body.n)}, kick}), nil
		}
		req.ContentLength = body.n
	} else if method == http.MethodPut {
		req.Body = http.NoBody
	}
	// The hash the caller gave is signed, even of no bytes: found by the
	// review of the streaming remote, a put of 0 bytes signed the hash of
	// nothing in place of the one given, and stored them.
	payloadHash := body.hash
	if payloadHash == "" {
		payloadHash = emptyHash
	}
	at := s.now().UTC()
	signed := append([]header{
		{"host", u.Host},
		{"x-amz-content-sha256", payloadHash},
		{"x-amz-date", at.Format(amzDateLayout)},
	}, extra...)
	for _, h := range signed[1:] {
		req.Header.Set(h.name, h.value)
	}
	req.Header.Set("Authorization", authorization(s.key.id, s.key.secret, s.region, "s3", at, method, path, params, signed, payloadHash))
	// No compression, so that a ranged body is the object's own bytes.
	req.Header.Set("Accept-Encoding", "identity")
	r, err := s.client.Do(req)
	if err != nil {
		return retry(stalled(attempt, err))
	}
	defer func() {
		// What an answer leaves unread is read first, up to drainMax, so that
		// its connection carries the next request: over HTTP/1.1, what R2's S3
		// endpoint speaks, a connection is used again only when the answer was
		// read to its end. Past drainMax, a new connection costs less.
		_, _ = io.Copy(io.Discard, io.LimitReader(r.Body, drainMax))
		_ = r.Body.Close()
	}()
	kick()
	r.Body = progressBody{progress{r.Body, kick}, r.Body}
	if n, err := strconv.Atoi(r.Header.Get(AtOnceHeader)); err == nil && n > 0 && s.atOnce != nil {
		s.atOnce.Store(int64(n))
	}
	if (r.StatusCode == http.StatusTooManyRequests || r.StatusCode == http.StatusServiceUnavailable) && s.throttled != nil {
		s.throttled.Add(1)
	}
	if r.StatusCode == http.StatusTooManyRequests || (r.StatusCode >= 500 && r.StatusCode != http.StatusNotImplemented) {
		return retry(answerError(method, key, r))
	}
	err = handle(r)
	var a *answer
	if errors.As(err, &a) && (a.code == "ConditionalRequestConflict" || a.code == "RequestTimeout") {
		return retry(err)
	}
	return stalled(attempt, err)
}

// stalled says so when the watchdog cut the attempt err comes from.
func stalled(attempt context.Context, err error) error {
	if err != nil && errors.Is(context.Cause(attempt), errStalled) {
		return retry(fmt.Errorf("%w: %w", errStalled, err))
	}
	return err
}

// answer is an answer of the service other than the ones expected.
type answer struct {
	op, name      string
	status        int
	code, message string
}

func (a *answer) Error() string {
	msg := fmt.Sprintf("remote: %s %s: the service answered %d", a.op, a.name, a.status)
	if a.code != "" {
		msg += " " + a.code
	}
	if a.message != "" {
		msg += ": " + a.message
	}
	switch a.code {
	case "RequestTimeTooSkewed":
		msg += " (this machine's clock is off)"
	case "NoSuchBucket":
		msg += " (the bucket is not there; nothing below it is taken for gone)"
	}
	if a.KeyRefused() {
		msg += " (" + a.refusal() + ")"
	}
	return msg
}

// refusals says, for each 403 refusing the access key a request was signed
// with, what a person most likely has to mend. A denial is not always the
// key's: the served remote denies a request from the internet, or for
// another host, as R2 denies a key a right it lacks (found by the
// independent review of the 14c5 fixes).
var refusals = map[string]string{
	"SignatureDoesNotMatch": "the secret is most likely not this access key's",
	"InvalidAccessKeyId":    "the service knows no access key of this id",
	"AccessDenied":          "access denied: the key may lack a right this needs, or the endpoint is not the one meant",
}

// refusal says what a person most likely has to mend, for an answer that
// refuses the access key.
func (a *answer) refusal() string {
	if a.status == http.StatusUnauthorized {
		return "the service did not take this access key: its id or its secret is most likely wrong, or the key was deleted"
	}
	return refusals[a.code]
}

// KeyRefused tells whether err ends with the service refusing the access key
// the request was signed with: a secret that is not the key's, a key id it
// does not know, or a key that may not reach the bucket. Found in the first
// real run of the config group (14c5): a secret typed wrong was said as a
// folder that is not a remote.
func KeyRefused(err error) bool {
	var k interface{ KeyRefused() bool }
	return errors.As(err, &k) && k.KeyRefused()
}

// KeyRefused tells whether a refuses the access key: a 401, which R2 answers
// for credentials it does not take (found by the independent review of the
// 14c5 fixes), or a 403 saying so. A 403 for a clock that is off
// (RequestTimeTooSkewed) is not one.
func (a *answer) KeyRefused() bool {
	_, ok := refusals[a.code]
	return a.status == http.StatusUnauthorized || a.status == http.StatusForbidden && ok
}

// SlowedDown tells whether err ends with an answer telling to slow down
// (429, 503): a remote busy, not down. Any error that says so by a
// SlowDown method counts.
func SlowedDown(err error) bool {
	var s interface{ SlowDown() bool }
	return errors.As(err, &s) && s.SlowDown()
}

// SlowDown tells whether a is an answer telling to slow down.
// A 503 is one when it says SlowDown, as the served remote's do: R2's
// ServiceUnavailable in an incident is the remote down, not busy (found by
// the independent review of step 13b).
func (a *answer) SlowDown() bool {
	return a.status == http.StatusTooManyRequests || a.status == http.StatusServiceUnavailable && a.code == "SlowDown"
}

// answerError reads an error answer. A 404 for an object not there matches
// fs.ErrNotExist; one for a bucket not there does not, so a bucket deleted
// or misnamed is never taken for a remote whose objects are gone.
func answerError(op, name string, r *http.Response) error {
	var body struct {
		Code    string
		Message string
	}
	if r.Body != nil {
		_ = xml.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&body) // a body that is not XML leaves both empty
	}
	a := &answer{op: op, name: name, status: r.StatusCode, code: body.Code, message: body.Message}
	if r.StatusCode == http.StatusNotFound && (body.Code == "NoSuchKey" || (body.Code == "" && r.Request != nil && r.Request.Method == http.MethodHead)) {
		return fmt.Errorf("remote: %s: %w", name, fs.ErrNotExist)
	}
	return a
}
