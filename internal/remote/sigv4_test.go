package remote

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The key every case of AWS's suite is signed with, as AWS publishes it in
// its examples; region and service are the suite's.
const (
	suiteKeyID  = "AKIDEXAMPLE"
	suiteSecret = "wJalrXUtnFEMI/K7MDENG+bPxRfiCYEXAMPLEKEY"
	suiteRegion = "us-east-1"
	suiteSvc    = "service"
)

// suiteSkips are the cases that do not apply to S3, and why.
var suiteSkips = map[string]string{
	"normalize-path":        "S3 never normalizes a path (normalize-path.txt)",
	"post-sts-header-after": "S3 signs every x-amz- header; a token added after signing is another service's way",
	// The session token is in the case's canonical request but not in its
	// request: the signer adds it from the credentials.
	"get-vanilla-with-session-token": "the token is a credential the signer adds; this client signs with a key id and a secret only",
}

// Every case of AWS's own test suite that applies to S3 gives the canonical
// request, the string to sign and the Authorization header it lists.
func TestSigV4MatchesAWSTestSuite(t *testing.T) {
	t.Parallel()
	root := filepath.Join("testdata", "aws4_testsuite")
	ran, skipped := 0, 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if reason, skip := suiteSkips[d.Name()]; skip {
				t.Logf("skipped %s: %s", d.Name(), reason)
				skipped++
				return filepath.SkipDir
			}
			return nil
		}
		if filepath.Ext(path) != ".req" {
			return nil
		}
		name := strings.TrimSuffix(filepath.Base(path), ".req")
		t.Run(name, func(t *testing.T) {
			stem := strings.TrimSuffix(path, ".req")
			method, reqPath, params, headers, body := parseSuiteRequest(t, read(t, path))
			at := suiteTime(t, headers)
			sum := sha256.Sum256([]byte(body))
			payload := hex.EncodeToString(sum[:])

			request, _ := canonicalRequest(method, reqPath, params, headers, payload)
			if want := read(t, stem+".creq"); request != want {
				t.Fatalf("canonical request:\n%s\nwant:\n%s", request, want)
			}
			sc := scope(at, suiteRegion, suiteSvc)
			if got, want := stringToSign(at, sc, request), read(t, stem+".sts"); got != want {
				t.Errorf("string to sign:\n%s\nwant:\n%s", got, want)
			}
			got := authorization(suiteKeyID, suiteSecret, suiteRegion, suiteSvc, at, method, reqPath, params, headers, payload)
			if want := read(t, stem+".authz"); got != want {
				t.Errorf("authorization:\n%s\nwant:\n%s", got, want)
			}
		})
		ran++
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// 34 cases in all: 24 apply, 10 do not (8 in normalize-path, one each in
	// post-sts-header-after and get-vanilla-with-session-token).
	if ran != 24 || skipped != len(suiteSkips) {
		t.Errorf("ran %d cases of the suite and skipped %d folders, want 24 and %d", ran, skipped, len(suiteSkips))
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// parseSuiteRequest reads a .req file: the request line, headers (a line
// starting with a space continues the one before), a blank line, the body.
// The path and query are percent-decoded, without "+" meaning a space.
func parseSuiteRequest(t *testing.T, raw string) (method, path string, params []param, headers []header, body string) {
	t.Helper()
	lines := strings.Split(raw, "\n")
	method, target, _ := strings.Cut(lines[0], " ")
	target = target[:strings.LastIndex(target, " ")]
	i := 1
	for ; i < len(lines) && lines[i] != ""; i++ {
		if line := lines[i]; line[0] == ' ' || line[0] == '\t' {
			headers[len(headers)-1].value += " " + strings.TrimSpace(line)
			continue
		}
		name, value, ok := strings.Cut(lines[i], ":")
		if !ok {
			t.Fatalf("header line %q", lines[i])
		}
		headers = append(headers, header{name, value})
	}
	if i < len(lines) {
		body = strings.Join(lines[i+1:], "\n")
	}
	rawPath, rawQuery, _ := strings.Cut(target, "?")
	path = unescape(t, rawPath)
	if rawQuery != "" {
		for _, part := range strings.Split(rawQuery, "&") {
			n, v, _ := strings.Cut(part, "=")
			params = append(params, param{unescape(t, n), unescape(t, v)})
		}
	}
	return method, path, params, headers, body
}

func unescape(t *testing.T, s string) string {
	t.Helper()
	u, err := url.PathUnescape(s)
	if err != nil {
		t.Fatalf("unescape %q: %v", s, err)
	}
	return u
}

func suiteTime(t *testing.T, headers []header) time.Time {
	t.Helper()
	for _, h := range headers {
		if strings.EqualFold(h.name, "x-amz-date") {
			at, err := time.Parse(amzDateLayout, strings.TrimSpace(h.value))
			if err != nil {
				t.Fatal(err)
			}
			return at
		}
	}
	t.Fatal("no X-Amz-Date header")
	return time.Time{}
}

// Headers are listed sorted by name whatever order they come in, as the
// client sends its own (host and x-amz- first, If-None-Match after).
func TestSigV4SortsHeaders(t *testing.T) {
	t.Parallel()
	block, signed := canonicalHeaders([]header{{"host", "h"}, {"X-Amz-Date", "d"}, {"If-None-Match", "*"}, {"range", "bytes=0-9"}})
	if want := "host;if-none-match;range;x-amz-date"; signed != want {
		t.Errorf("signed headers = %q, want %q", signed, want)
	}
	if want := "host:h\nif-none-match:*\nrange:bytes=0-9\nx-amz-date:d\n"; block != want {
		t.Errorf("canonical headers = %q, want %q", block, want)
	}
}

// The encoding SigV4 asks for: unreserved bytes as they are, everything
// else in upper-case hex, "/" kept only in a path.
func TestSigV4Encoding(t *testing.T) {
	t.Parallel()
	for in, want := range map[[2]string]string{
		{"a-b_c.d~e", ""}:          "a-b_c.d~e",
		{"a b+c=d&e", ""}:          "a%20b%2Bc%3Dd%26e",
		{"logs/m1/000001", "path"}: "logs/m1/000001",
		{"logs/m1/000001", ""}:     "logs%2Fm1%2F000001",
		{"ሴ", ""}:                  "%E1%88%B4",
		{"tok/+=", ""}:             "tok%2F%2B%3D",
	} {
		if got := sigv4Encode(in[0], in[1] == "path"); got != want {
			t.Errorf("sigv4Encode(%q, %v) = %q, want %q", in[0], in[1] == "path", got, want)
		}
	}
}
