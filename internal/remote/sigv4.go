package remote

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"
	"time"
)

// AWS Signature Version 4, as S3 and the services that speak its protocol
// (Cloudflare R2) check it:
// docs.aws.amazon.com/IAM/latest/UserGuide/reference_sigv-create-signed-request.html.
// For S3 a path is encoded once and never normalized. Held to AWS's own test
// suite (testdata/aws4_testsuite) and, behind an environment variable, to a
// real bucket.

const (
	sigv4Algorithm = "AWS4-HMAC-SHA256"
	amzDateLayout  = "20060102T150405Z"
	amzDayLayout   = "20060102"
)

// param is one query parameter, neither part encoded.
type param struct{ name, value string }

// header is one header as sent, its name in any case.
type header struct{ name, value string }

// sigv4Encode percent-encodes s as SigV4 requires: every byte but the
// unreserved A-Z a-z 0-9 - . _ ~, in upper-case hex, and "/" too unless
// keepSlash is set.
func sigv4Encode(s string, keepSlash bool) string {
	const digits = "0123456789ABCDEF"
	var b strings.Builder
	for i := range len(s) {
		c := s[i]
		switch {
		case 'A' <= c && c <= 'Z', 'a' <= c && c <= 'z', '0' <= c && c <= '9',
			c == '-', c == '.', c == '_', c == '~', c == '/' && keepSlash:
			b.WriteByte(c)
		default:
			b.WriteByte('%')
			b.WriteByte(digits[c>>4])
			b.WriteByte(digits[c&15])
		}
	}
	return b.String()
}

// canonicalQuery returns the parameters encoded and sorted by name, then by
// value, joined by "&". It is also the query sent, so that what is signed is
// exactly what the service reads.
func canonicalQuery(params []param) string {
	pairs := make([]string, 0, len(params))
	for _, p := range params {
		pairs = append(pairs, sigv4Encode(p.name, false)+"="+sigv4Encode(p.value, false))
	}
	slices.SortFunc(pairs, func(a, b string) int {
		an, av, _ := strings.Cut(a, "=")
		bn, bv, _ := strings.Cut(b, "=")
		if c := strings.Compare(an, bn); c != 0 {
			return c
		}
		return strings.Compare(av, bv)
	})
	return strings.Join(pairs, "&")
}

// canonicalHeaders returns the canonical header block and the signed header
// list: names in lower case and sorted, values trimmed with each run of
// spaces made one, the values of a repeated name joined by "," in the order
// sent.
func canonicalHeaders(headers []header) (block, signed string) {
	values := map[string][]string{}
	var names []string
	for _, h := range headers {
		n := strings.ToLower(h.name)
		if _, seen := values[n]; !seen {
			names = append(names, n)
		}
		values[n] = append(values[n], strings.Join(strings.Fields(h.value), " "))
	}
	slices.Sort(names)
	var b strings.Builder
	for _, n := range names {
		b.WriteString(n + ":" + strings.Join(values[n], ",") + "\n")
	}
	return b.String(), strings.Join(names, ";")
}

// canonicalRequest returns the canonical request and its signed header list.
// path is the request's path, not yet encoded.
func canonicalRequest(method, path string, params []param, headers []header, payloadHash string) (request, signed string) {
	block, signed := canonicalHeaders(headers)
	return strings.Join([]string{method, sigv4Encode(path, true), canonicalQuery(params), block, signed, payloadHash}, "\n"), signed
}

// scope is the credential scope of a signature made at, in region, for
// service.
func scope(at time.Time, region, service string) string {
	return at.UTC().Format(amzDayLayout) + "/" + region + "/" + service + "/aws4_request"
}

// stringToSign returns what is signed for a canonical request made at.
func stringToSign(at time.Time, scope, request string) string {
	sum := sha256.Sum256([]byte(request))
	return sigv4Algorithm + "\n" + at.UTC().Format(amzDateLayout) + "\n" + scope + "\n" + hex.EncodeToString(sum[:])
}

func hmacSHA256(key []byte, data string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(data)) // never fails
	return m.Sum(nil)
}

// signature signs toSign with a key derived from secret for the day of at,
// region and service.
func signature(secret string, at time.Time, region, service, toSign string) string {
	k := hmacSHA256([]byte("AWS4"+secret), at.UTC().Format(amzDayLayout))
	k = hmacSHA256(k, region)
	k = hmacSHA256(k, service)
	k = hmacSHA256(k, "aws4_request")
	return hex.EncodeToString(hmacSHA256(k, toSign))
}

// authorization returns the Authorization header of a request: its method,
// unencoded path, parameters and headers (host and x-amz-date among them),
// and the SHA-256 of its body, made at, signed with the key id and secret.
func authorization(id, secret, region, service string, at time.Time, method, path string, params []param, headers []header, payloadHash string) string {
	request, signed := canonicalRequest(method, path, params, headers, payloadHash)
	sc := scope(at, region, service)
	sig := signature(secret, at, region, service, stringToSign(at, sc, request))
	return sigv4Algorithm + " Credential=" + id + "/" + sc + ", SignedHeaders=" + signed + ", Signature=" + sig
}
