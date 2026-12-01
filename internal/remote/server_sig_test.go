package remote

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// suiteHTTPRequest builds the request a .req file of AWS's suite describes,
// as a server receives it: the target as sent, every header, the host as
// the request's Host.
func suiteHTTPRequest(t *testing.T, raw string) (*http.Request, []byte) {
	t.Helper()
	lines := strings.Split(raw, "\n")
	method, target, _ := strings.Cut(lines[0], " ")
	target = target[:strings.LastIndex(target, " ")]
	u, err := url.ParseRequestURI(target)
	if err != nil {
		t.Fatalf("target %q: %v", target, err)
	}
	r := &http.Request{Method: method, URL: u, Header: http.Header{}}
	var last string
	i := 1
	for ; i < len(lines) && lines[i] != ""; i++ {
		if line := lines[i]; line[0] == ' ' || line[0] == '\t' {
			// A line that continues the header before it.
			values := r.Header.Values(last)
			values[len(values)-1] += " " + strings.TrimSpace(line)
			continue
		}
		name, value, ok := strings.Cut(lines[i], ":")
		if !ok {
			t.Fatalf("header line %q", lines[i])
		}
		if strings.EqualFold(name, "host") {
			r.Host = value
			continue
		}
		r.Header.Add(name, value)
		last = name
	}
	var body []byte
	if i < len(lines) {
		body = []byte(strings.Join(lines[i+1:], "\n"))
	}
	return r, body
}

// The server's verifier, on its own, takes every case of AWS's suite that
// applies to S3 with the signature AWS lists, and refuses it with one
// character of the signature changed, or a signed header changed.
func TestServerVerifierMatchesAWSTestSuite(t *testing.T) {
	t.Parallel()
	root := filepath.Join("testdata", "aws4_testsuite")
	ran := 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if _, skip := suiteSkips[d.Name()]; skip {
				return filepath.SkipDir
			}
			return nil
		}
		if filepath.Ext(path) != ".req" {
			return nil
		}
		stem := strings.TrimSuffix(path, ".req")
		t.Run(filepath.Base(stem), func(t *testing.T) {
			r, body := suiteHTTPRequest(t, read(t, path))
			s, ok := parseAuthorization(read(t, stem+".authz"))
			if !ok {
				t.Fatalf("the suite's Authorization does not parse")
			}
			at, err := time.Parse(amzDateLayout, r.Header.Get("X-Amz-Date"))
			if err != nil {
				t.Fatal(err)
			}
			sum := sha256.Sum256(body)
			payload := hex.EncodeToString(sum[:])
			good, err := verifySignature(r, suiteSecret, suiteRegion, suiteSvc, at, s.signed, payload, s.signature)
			if err != nil || !good {
				t.Fatalf("the suite's own signature refused: %v", err)
			}
			flipped := []byte(s.signature)
			if flipped[10] == '0' {
				flipped[10] = '1'
			} else {
				flipped[10] = '0'
			}
			if good, _ := verifySignature(r, suiteSecret, suiteRegion, suiteSvc, at, s.signed, payload, string(flipped)); good {
				t.Errorf("a signature with one character changed was taken")
			}
			if good, _ := verifySignature(r, suiteSecret+"x", suiteRegion, suiteSvc, at, s.signed, payload, s.signature); good {
				t.Errorf("the signature was taken with another secret")
			}
			r.Header.Set("X-Amz-Date", at.Add(time.Second).Format(amzDateLayout))
			if good, _ := verifySignature(r, suiteSecret, suiteRegion, suiteSvc, at, s.signed, payload, s.signature); good {
				t.Errorf("the signature was taken with a signed header changed")
			}
		})
		ran++
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if ran != 24 {
		t.Errorf("ran %d cases of the suite, want 24", ran)
	}
}

const (
	testHost   = "pc.example.ts.net:8443"
	testKeyID  = "RUKITESTKEY"
	testSecret = "test secret, never a real one"
)

// signedTestRequest makes a request as the client makes it, signed at at
// with id and secret; extra headers are signed too.
func signedTestRequest(method, target, host string, at time.Time, id, secret string, body []byte, extra ...header) *http.Request {
	sum := sha256.Sum256(body)
	return signTestRequest(method, target, host, at, id, secret, hex.EncodeToString(sum[:]), true, extra...)
}

// signTestRequest signs a request with payload given as the body's hash,
// signing the host or not.
func signTestRequest(method, target, host string, at time.Time, id, secret, payload string, signHost bool, extra ...header) *http.Request {
	u, _ := url.ParseRequestURI(target)
	r := &http.Request{Method: method, URL: u, Host: host, Header: http.Header{}}
	var params []param
	if u.RawQuery != "" {
		for _, part := range strings.Split(u.RawQuery, "&") {
			n, v, _ := strings.Cut(part, "=")
			dn, _ := url.PathUnescape(n)
			dv, _ := url.PathUnescape(v)
			params = append(params, param{dn, dv})
		}
	}
	signed := append([]header{{"x-amz-content-sha256", payload}, {"x-amz-date", at.Format(amzDateLayout)}}, extra...)
	for _, h := range signed {
		r.Header.Set(h.name, h.value)
	}
	if signHost {
		signed = append(signed, header{"host", host})
	}
	r.Header.Set("Authorization", authorization(id, secret, "auto", "s3", at, method, u.Path, params, signed, payload))
	r.Header.Set("Accept-Encoding", "identity")
	r.Header.Set("User-Agent", "Go-http-client/1.1")
	r.Header.Set("X-Forwarded-For", "100.64.0.2")
	return r
}

func testVerifier(now time.Time) verifier {
	return verifier{region: "auto", service: "s3", host: testHost, now: func() time.Time { return now },
		secret: func(id string) (string, bool) { return testSecret, id == testKeyID }}
}

// The server takes a request signed as the client signs, and refuses every
// way one can be wrong, with the code S3 answers it with.
func TestServerChecksRequests(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	v := testVerifier(now)
	body := []byte("sealed bytes")
	good := func() *http.Request {
		return signedTestRequest(http.MethodPut, "/ruki/blobs/ab/cd", testHost, now, testKeyID, testSecret, body, header{"If-None-Match", "*"})
	}
	if id, hash, err := v.check(good()); err != nil || id != testKeyID || checkBody(body, hash) != nil {
		t.Fatalf("a request signed as the client signs = %q, %v", id, err)
	}
	list := func(at time.Time) *http.Request {
		return signedTestRequest(http.MethodGet, "/ruki?continuation-token=a%2Fb%2B&delimiter=%2F&encoding-type=url&list-type=2&prefix=logs%2F", testHost, at, testKeyID, testSecret, nil)
	}
	if _, _, err := v.check(list(now)); err != nil {
		t.Fatalf("a listing signed as the client signs = %v", err)
	}
	for _, c := range []struct {
		name string
		r    func() *http.Request
		want *s3Error
	}{
		{"an unknown key", func() *http.Request {
			return signedTestRequest(http.MethodGet, "/ruki/a", testHost, now, "OTHERKEY", testSecret, nil)
		}, errUnknownKey},
		{"another secret", func() *http.Request {
			return signedTestRequest(http.MethodGet, "/ruki/a", testHost, now, testKeyID, testSecret+"x", nil)
		}, errBadSignature},
		{"another host", func() *http.Request {
			return signedTestRequest(http.MethodGet, "/ruki/a", "pc.example.ts.net", now, testKeyID, testSecret, nil)
		}, errAccessDenied},
		{"16 minutes late", func() *http.Request { return list(now.Add(-16 * time.Minute)) }, errSkewed},
		{"16 minutes early", func() *http.Request { return list(now.Add(16 * time.Minute)) }, errSkewed},
		{"no signature", func() *http.Request { r := good(); r.Header.Del("Authorization"); return r }, errAccessDenied},
		{"two signatures", func() *http.Request {
			r := good()
			r.Header.Add("Authorization", r.Header.Get("Authorization"))
			return r
		}, errAccessDenied},
		{"another algorithm", func() *http.Request {
			r := good()
			r.Header.Set("Authorization", strings.Replace(r.Header.Get("Authorization"), sigv4Algorithm, "AWS4-HMAC-SHA512", 1))
			return r
		}, errMalformedAuth},
		{"a signature in upper case", func() *http.Request {
			r := good()
			a := r.Header.Get("Authorization")
			i := strings.Index(a, "Signature=") + len("Signature=")
			r.Header.Set("Authorization", a[:i]+strings.ToUpper(a[i:]))
			return r
		}, errMalformedAuth},
		{"another region", func() *http.Request {
			r := good()
			r.Header.Set("Authorization", strings.Replace(r.Header.Get("Authorization"), "/auto/", "/us-east-1/", 1))
			return r
		}, errMalformedAuth},
		{"another day in the scope", func() *http.Request {
			r := good()
			r.Header.Set("Authorization", strings.Replace(r.Header.Get("Authorization"), "/20261201/", "/20261130/", 1))
			return r
		}, errMalformedAuth},
		{"a body sent unsigned", func() *http.Request {
			r := good()
			r.Header.Set("X-Amz-Content-Sha256", "UNSIGNED-PAYLOAD")
			return r
		}, errInvalidArgument},
		{"a body sent in signed chunks", func() *http.Request {
			r := good()
			r.Header.Set("X-Amz-Content-Sha256", "STREAMING-AWS4-HMAC-SHA256-PAYLOAD")
			return r
		}, errInvalidArgument},
		{"the body's hash changed", func() *http.Request {
			r := good()
			sum := sha256.Sum256([]byte("other bytes"))
			r.Header.Set("X-Amz-Content-Sha256", hex.EncodeToString(sum[:]))
			return r
		}, errBadSignature},
		{"the path changed", func() *http.Request { r := good(); r.URL.Path = "/ruki/blobs/ab/ce"; return r }, errBadSignature},
		{"the method changed", func() *http.Request { r := good(); r.Method = http.MethodGet; return r }, errBadSignature},
		{"the query changed", func() *http.Request {
			r := list(now)
			r.URL.RawQuery = strings.Replace(r.URL.RawQuery, "prefix=logs%2F", "prefix=blobs%2F", 1)
			return r
		}, errBadSignature},
		{"a query that cannot be decoded", func() *http.Request {
			r := list(now)
			r.URL.RawQuery += "&x=%zz"
			return r
		}, errInvalidArgument},
		{"If-None-Match not signed", func() *http.Request {
			r := signedTestRequest(http.MethodPut, "/ruki/a", testHost, now, testKeyID, testSecret, body)
			r.Header.Set("If-None-Match", "*")
			return r
		}, errAccessDenied},
		{"a Range not signed", func() *http.Request {
			r := signedTestRequest(http.MethodGet, "/ruki/a", testHost, now, testKeyID, testSecret, nil)
			r.Header.Set("Range", "bytes=0-9")
			return r
		}, errAccessDenied},
		{"an x-amz- header not signed", func() *http.Request {
			r := good()
			r.Header.Set("X-Amz-Meta-Note", "x")
			return r
		}, errAccessDenied},
		{"the date not signed", func() *http.Request {
			r := good()
			a := r.Header.Get("Authorization")
			r.Header.Set("Authorization", strings.Replace(a, ";x-amz-date", "", 1))
			return r
		}, errAccessDenied},
		{"the host not signed", func() *http.Request {
			sum := sha256.Sum256(nil)
			return signTestRequest(http.MethodGet, "/ruki/a", testHost, now, testKeyID, testSecret, hex.EncodeToString(sum[:]), false)
		}, errAccessDenied},
		{"the body's hash in upper case, signed so", func() *http.Request {
			sum := sha256.Sum256(body)
			return signTestRequest(http.MethodPut, "/ruki/a", testHost, now, testKeyID, testSecret, strings.ToUpper(hex.EncodeToString(sum[:])), true, header{"If-None-Match", "*"})
		}, errInvalidArgument},
		{"the body's hash cut short, signed so", func() *http.Request {
			sum := sha256.Sum256(body)
			return signTestRequest(http.MethodPut, "/ruki/a", testHost, now, testKeyID, testSecret, hex.EncodeToString(sum[:31]), true, header{"If-None-Match", "*"})
		}, errInvalidArgument},
		{"a query in another order, signed so", func() *http.Request {
			return signedTestRequest(http.MethodGet, "/ruki?prefix=logs%2F&list-type=2", testHost, now, testKeyID, testSecret, nil)
		}, errInvalidArgument},
		{"a query with a plus, signed so", func() *http.Request {
			return signedTestRequest(http.MethodGet, "/ruki?list-type=2&prefix=a+b", testHost, now, testKeyID, testSecret, nil)
		}, errInvalidArgument},
		{"a path escaped, signed so", func() *http.Request {
			return signedTestRequest(http.MethodGet, "/ruki/a%2Db", testHost, now, testKeyID, testSecret, nil)
		}, errInvalidArgument},
		{"a signed header that was not sent", func() *http.Request {
			r := signedTestRequest(http.MethodGet, "/ruki/a", testHost, now, testKeyID, testSecret, nil, header{"range", "bytes=0-9"})
			r.Header.Del("Range")
			return r
		}, errInvalidArgument},
	} {
		if _, _, err := v.check(c.r()); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %s", c.name, err, c.want.code)
		}
	}
	// Within the window, either way.
	for _, d := range []time.Duration{-14 * time.Minute, 14 * time.Minute} {
		if _, _, err := v.check(list(now.Add(d))); err != nil {
			t.Errorf("a request %v from the server's clock: %v", d, err)
		}
	}
	if err := checkBody([]byte("sealed bytez"), hex.EncodeToString(func() []byte { s := sha256.Sum256(body); return s[:] }())); !errors.Is(err, errPayloadHashMismatch) {
		t.Errorf("a body that is not the one signed = %v", err)
	}
}

// The Authorization header is read in the client's form and no looser one.
func TestParseAuthorization(t *testing.T) {
	t.Parallel()
	sig := strings.Repeat("ab", 32)
	good := sigv4Algorithm + " Credential=K/20261201/auto/s3/aws4_request, SignedHeaders=host;x-amz-content-sha256;x-amz-date, Signature=" + sig
	if s, ok := parseAuthorization(good); !ok || s.id != "K" || s.day != "20261201" || s.region != "auto" || s.service != "s3" || len(s.signed) != 3 || s.signature != sig {
		t.Fatalf("the client's form = %+v, %v", s, ok)
	}
	for _, bad := range []string{
		strings.Replace(good, ", ", ",", 2),
		strings.Replace(good, "aws4_request", "aws4", 1),
		strings.Replace(good, "Credential=K/", "Credential=/", 1),
		strings.Replace(good, "host;x-amz-content-sha256", "x-amz-content-sha256;host", 1),
		strings.Replace(good, "host;", "host;host;", 1),
		strings.Replace(good, "host;", "Host;", 1),
		strings.Replace(good, "host;", ";", 1),
		good[:len(good)-2],
		strings.Replace(good, sig, strings.Repeat("zz", 32), 1),
		good + ", Extra=1",
	} {
		if _, ok := parseAuthorization(bad); ok {
			t.Errorf("%q was read", bad)
		}
	}
}
