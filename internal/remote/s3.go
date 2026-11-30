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
	"time"
)

// S3Config says where a bucket is and how to reach it. Its String and
// GoString leave the secret out, so it is never printed by mistake.
type S3Config struct {
	// Endpoint is the service's address, for Cloudflare R2
	// https://<ACCOUNT_ID>.r2.cloudflarestorage.com. Only https is accepted,
	// but for a service on this machine.
	Endpoint string
	// Bucket is the bucket's name.
	Bucket string
	// Prefix, when set, is put before every name, so that one bucket can
	// hold more than one remote: segments of the name grammar ending in "/".
	Prefix string
	// Region is the bucket's region; "auto", what R2 uses, when empty.
	Region string
	// KeyID and Secret are the access key the requests are signed with.
	KeyID, Secret string
}

func (c S3Config) String() string {
	return fmt.Sprintf("s3 bucket %s%s at %s", c.Bucket, "/"+c.Prefix, c.Endpoint)
}

// GoString keeps %#v from printing the secret.
func (c S3Config) GoString() string { return c.String() }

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
type S3 struct {
	base               *url.URL
	bucket, prefix     string
	region, id, secret string
	client             *http.Client
	now                func() time.Time
	sleep              func(context.Context, time.Duration) error
	maxPages           int
}

func (s *S3) String() string {
	return fmt.Sprintf("s3 bucket %s/%s at %s", s.bucket, s.prefix, s.base)
}

// GoString keeps %#v from printing the secret.
func (s *S3) GoString() string { return s.String() }

var bucketName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,61}[a-z0-9]$`)

// OpenS3 returns the remote kept in the bucket c names. A nil client is one
// made for it: it follows no redirect, so a signed request never goes
// anywhere but where it was meant to.
func OpenS3(c S3Config, client *http.Client) (*S3, error) {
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
	case c.KeyID == "" || c.Secret == "":
		return nil, errors.New("remote: the bucket's access key id and secret are both needed")
	}
	if c.Prefix != "" {
		if err := CheckName(strings.TrimSuffix(c.Prefix, "/")); err != nil || !strings.HasSuffix(c.Prefix, "/") {
			return nil, fmt.Errorf("remote: the prefix %q must be segments of the name grammar ending in \"/\"", c.Prefix)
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
		base:   &url.URL{Scheme: base.Scheme, Host: base.Host},
		bucket: c.Bucket, prefix: c.Prefix,
		region: region, id: c.KeyID, secret: c.Secret,
		client:   client,
		now:      time.Now,
		sleep:    sleepContext,
		maxPages: maxPages,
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
	t.MaxIdleConnsPerHost = 8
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
		[]header{{"range", "bytes=0-" + strconv.FormatInt(limit, 10)}}, nil,
		func(r *http.Response) error {
			var err error
			data, err = readObject(r, name, limit)
			return err
		})
	return data, err
}

// readObject reads the answer to a ranged get of at most limit+1 bytes.
func readObject(r *http.Response, name string, limit int64) ([]byte, error) {
	switch r.StatusCode {
	case http.StatusPartialContent:
		total, ok := rangeTotal(r.Header.Get("Content-Range"))
		if ok && total > limit {
			return nil, fmt.Errorf("%w: %s holds %d bytes, more than %d", ErrTooLarge, name, total, limit)
		}
		return readBody(r, name, limit)
	case http.StatusOK:
		// A service that ignores the range sends the whole object.
		if r.ContentLength > limit {
			return nil, fmt.Errorf("%w: %s holds %d bytes, more than %d", ErrTooLarge, name, r.ContentLength, limit)
		}
		return readBody(r, name, limit)
	case http.StatusRequestedRangeNotSatisfiable:
		// No byte at 0: the object is there and empty.
		if total, ok := rangeTotal(r.Header.Get("Content-Range")); ok && total == 0 {
			return []byte{}, nil
		}
	}
	return nil, answerError("get", name, r)
}

// readBody reads all of a body, which must hold no more than limit bytes
// and as many as it said it would.
func readBody(r *http.Response, name string, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	switch {
	case err != nil:
		return nil, retry(fmt.Errorf("remote: reading %s: %w", name, err))
	case int64(len(data)) > limit:
		return nil, fmt.Errorf("%w: %s holds more than %d bytes", ErrTooLarge, name, limit)
	case r.ContentLength >= 0 && int64(len(data)) != r.ContentLength:
		return nil, retry(fmt.Errorf("remote: reading %s: %d bytes of the %d sent", name, len(data), r.ContentLength))
	}
	return data, nil
}

// rangeTotal reads the total size from a Content-Range such as
// "bytes 0-99/1000" or "bytes */0".
func rangeTotal(v string) (int64, bool) {
	_, total, ok := strings.Cut(v, "/")
	if !ok || !strings.HasPrefix(v, "bytes ") {
		return 0, false
	}
	n, err := strconv.ParseInt(total, 10, 64)
	return n, err == nil && n >= 0
}

// Put stores data under name if no object has the name yet.
func (s *S3) Put(ctx context.Context, name string, data []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := CheckName(name); err != nil {
		return err
	}
	return s.do(ctx, "put", http.MethodPut, s.prefix+name, nil,
		[]header{{"if-none-match", "*"}}, data,
		func(r *http.Response) error {
			switch r.StatusCode {
			case http.StatusOK:
				return nil
			case http.StatusPreconditionFailed:
				return fmt.Errorf("remote: storing %s: %w", name, fs.ErrExist)
			}
			err := answerError("put", name, r)
			var a *answer
			if errors.As(err, &a) && a.status == http.StatusConflict && a.code == "ObjectLockedByBucketPolicy" {
				return fmt.Errorf("remote: storing %s: it is taken and locked: %w", name, fs.ErrExist)
			}
			return err
		})
}

// listPage is the part of a ListObjectsV2 answer this reads.
type listPage struct {
	IsTruncated           bool
	NextContinuationToken string
	Contents              []struct{ Key string }
	CommonPrefixes        []struct{ Prefix string }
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
			name, ok := strings.CutPrefix(c.Key, s.prefix)
			if ok && CheckName(name) == nil {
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
			seg, ok := strings.CutPrefix(c.Prefix, prefix)
			seg, slash := strings.CutSuffix(seg, "/")
			if ok && slash && segmentProblem(seg) == "" {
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
		params := []param{{"list-type", "2"}, {"prefix", prefix}}
		if delimiter != "" {
			params = append(params, param{"delimiter", delimiter})
		}
		if token != "" {
			params = append(params, param{"continuation-token", token})
		}
		var page listPage
		err := s.do(ctx, "list", http.MethodGet, "", params, nil, nil, func(r *http.Response) error {
			if r.StatusCode != http.StatusOK {
				return answerError("list", prefix, r)
			}
			if err := xml.NewDecoder(io.LimitReader(r.Body, 16<<20)).Decode(&page); err != nil {
				return retry(fmt.Errorf("remote: reading a listing of %q: %w", prefix, err))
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
// returned; the waits between them grow from backoff, at random up to
// twice as long, so machines that failed together do not retry together.
const (
	attempts = 4
	backoff  = 250 * time.Millisecond
)

// retryable marks a failure a request may succeed after: the network, an
// answer cut short, the service busy or failing.
type retryable struct{ err error }

func (r retryable) Error() string { return r.err.Error() }
func (r retryable) Unwrap() error { return r.err }

func retry(err error) error { return retryable{err} }

// do sends a signed request, up to attempts times while it fails in a way
// a later try may not, and hands the answer to handle, which reads it.
func (s *S3) do(ctx context.Context, op, method, key string, params []param, extra []header, body []byte, handle func(*http.Response) error) error {
	var last error
	for try := range attempts {
		if try > 0 {
			wait := backoff << (try - 1)
			if err := s.sleep(ctx, wait+rand.N(wait)); err != nil { //nolint:gosec // G404: a retry's jitter needs no secrecy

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
	return fmt.Errorf("remote: %s %s: gave up after %d tries: %w", op, key, attempts, last)
}

// once sends the request one time.
func (s *S3) once(ctx context.Context, method, key string, params []param, extra []header, body []byte, handle func(*http.Response) error) error {
	path := "/" + s.bucket
	if key != "" {
		path += "/" + key
	}
	u := *s.base
	u.Path = path
	u.RawQuery = canonicalQuery(params)
	req, err := http.NewRequestWithContext(ctx, method, u.String(), bytes.NewReader(body))
	if err != nil {
		return err
	}
	sum := sha256.Sum256(body)
	payload := hex.EncodeToString(sum[:])
	at := s.now().UTC()
	signed := append([]header{
		{"host", u.Host},
		{"x-amz-content-sha256", payload},
		{"x-amz-date", at.Format(amzDateLayout)},
	}, extra...)
	for _, h := range signed[1:] {
		req.Header.Set(h.name, h.value)
	}
	req.Header.Set("Authorization", authorization(s.id, s.secret, s.region, "s3", at, method, path, params, signed, payload))
	// No compression, so that a ranged body is the object's own bytes.
	req.Header.Set("Accept-Encoding", "identity")
	r, err := s.client.Do(req)
	if err != nil {
		return retry(err)
	}
	defer func() { _ = r.Body.Close() }()
	switch r.StatusCode {
	case http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable,
		http.StatusGatewayTimeout, http.StatusTooManyRequests:
		return retry(answerError(method, key, r))
	}
	err = handle(r)
	var a *answer
	if errors.As(err, &a) && a.code == "ConditionalRequestConflict" {
		return retry(err)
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
	return msg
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
