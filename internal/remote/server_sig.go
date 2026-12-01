package remote

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// The server's side of AWS Signature Version 4 (sigv4.go is the client's):
// a request is taken only when its signature, recomputed here from what was
// received, is the one it carries, made with a key this server knows,
// within minutes of this server's clock. The canonical forms are the
// client's own, held to AWS's test suite; the server's verifier is held to
// the same suite on its own (server_sig_test.go), not to the client.

// s3Error is an answer of the S3 protocol: an HTTP status and a code.
type s3Error struct {
	status int
	code   string
}

func (e *s3Error) Error() string { return e.code }

var (
	errAccessDenied        = &s3Error{http.StatusForbidden, "AccessDenied"}
	errUnknownKey          = &s3Error{http.StatusForbidden, "InvalidAccessKeyId"}
	errBadSignature        = &s3Error{http.StatusForbidden, "SignatureDoesNotMatch"}
	errSkewed              = &s3Error{http.StatusForbidden, "RequestTimeTooSkewed"}
	errMalformedAuth       = &s3Error{http.StatusBadRequest, "AuthorizationHeaderMalformed"}
	errInvalidArgument     = &s3Error{http.StatusBadRequest, "InvalidArgument"}
	errPayloadHashMismatch = &s3Error{http.StatusBadRequest, "XAmzContentSHA256Mismatch"}
)

// maxSkew is how far a request's date may be from this server's clock, as
// S3 and R2 allow.
const maxSkew = 15 * time.Minute

// verifier checks requests' signatures.
type verifier struct {
	// region and service are the credential scope's; "auto" and "s3" for
	// this server, as for R2.
	region, service string
	// host is the Host every request must name, as the client signs it:
	// with the port unless it is the scheme's default.
	host string
	// secret returns the secret of the access key id, if this server knows
	// it.
	secret func(id string) (string, bool)
	now    func() time.Time
}

// signedRequest is what a request's Authorization header says.
type signedRequest struct {
	id, day, region, service string
	signed                   []string
	signature                string
}

// parseAuthorization reads "AWS4-HMAC-SHA256 Credential=<id>/<day>/<region>/
// <service>/aws4_request, SignedHeaders=<a;b>, Signature=<hex>", the form
// the client writes, and nothing looser.
func parseAuthorization(v string) (signedRequest, bool) {
	var s signedRequest
	rest, ok := strings.CutPrefix(v, sigv4Algorithm+" ")
	if !ok {
		return s, false
	}
	parts := strings.Split(rest, ", ")
	if len(parts) != 3 {
		return s, false
	}
	cred, ok1 := strings.CutPrefix(parts[0], "Credential=")
	signed, ok2 := strings.CutPrefix(parts[1], "SignedHeaders=")
	sig, ok3 := strings.CutPrefix(parts[2], "Signature=")
	scope := strings.Split(cred, "/")
	if !ok1 || !ok2 || !ok3 || len(scope) != 5 || scope[4] != "aws4_request" || scope[0] == "" {
		return s, false
	}
	if len(sig) != 64 || strings.ToLower(sig) != sig {
		return s, false
	}
	if _, err := hex.DecodeString(sig); err != nil {
		return s, false
	}
	s = signedRequest{id: scope[0], day: scope[1], region: scope[2], service: scope[3], signed: strings.Split(signed, ";"), signature: sig}
	// The list is sorted, in lower case, each name once, none empty.
	for i, n := range s.signed {
		if n == "" || strings.ToLower(n) != n || (i > 0 && s.signed[i-1] >= n) {
			return s, false
		}
	}
	return s, true
}

// check checks r's signature, and returns the key id it was signed with
// and the SHA-256 of the body it promises, which the caller checks once it
// has read the body (see checkBody). Nothing of the body is read here.
func (v verifier) check(r *http.Request) (id, payloadHash string, err error) {
	auth := r.Header.Values("Authorization")
	if len(auth) != 1 {
		return "", "", errAccessDenied
	}
	s, ok := parseAuthorization(auth[0])
	if !ok {
		return "", "", errMalformedAuth
	}
	if s.region != v.region || s.service != v.service {
		return "", "", errMalformedAuth
	}
	secret, known := v.secret(s.id)
	if !known {
		return "", "", errUnknownKey
	}
	if r.Host != v.host {
		return "", "", errAccessDenied
	}
	// The path and the query only in the one form the client sends: the
	// path with nothing escaped, as the name grammar needs nothing escaped,
	// and the query encoded and sorted as SigV4 signs it. Another form of
	// the same request is refused, never read one way here and another way
	// where it was signed.
	if r.URL.RawPath != "" || strings.ContainsRune(r.URL.EscapedPath(), '%') {
		return "", "", errInvalidArgument
	}
	if params, err := decodeQuery(r.URL.RawQuery); err != nil || canonicalQuery(params) != r.URL.RawQuery {
		return "", "", errInvalidArgument
	}
	dates := r.Header.Values("X-Amz-Date")
	if len(dates) != 1 {
		return "", "", errAccessDenied
	}
	at, err := time.Parse(amzDateLayout, dates[0])
	if err != nil || at.Format(amzDayLayout) != s.day {
		return "", "", errMalformedAuth
	}
	if d := v.now().Sub(at); d > maxSkew || d < -maxSkew {
		return "", "", errSkewed
	}
	// The body's hash is signed and checked against the body: a payload
	// left unsigned, or sent in signed chunks, is not taken.
	hashes := r.Header.Values("X-Amz-Content-Sha256")
	if len(hashes) != 1 || len(hashes[0]) != 64 || strings.ToLower(hashes[0]) != hashes[0] {
		return "", "", errInvalidArgument
	}
	if _, err := hex.DecodeString(hashes[0]); err != nil {
		return "", "", errInvalidArgument
	}
	// What must be signed: the host, the date, the body's hash, and every
	// header that changes what a request does, when it is sent.
	for _, must := range []string{"host", "x-amz-date", "x-amz-content-sha256"} {
		if !slices.Contains(s.signed, must) {
			return "", "", errAccessDenied
		}
	}
	for name := range r.Header {
		lower := strings.ToLower(name)
		if (strings.HasPrefix(lower, "x-amz-") || lower == "if-none-match" || lower == "if-match" || lower == "range") && !slices.Contains(s.signed, lower) {
			return "", "", errAccessDenied
		}
	}
	good, err := verifySignature(r, secret, s.region, s.service, at, s.signed, hashes[0], s.signature)
	if err != nil {
		return "", "", errInvalidArgument
	}
	if !good {
		return "", "", errBadSignature
	}
	return s.id, hashes[0], nil
}

// decodeQuery reads a raw query's parameters, each part percent-decoded, a
// "+" left a "+" as SigV4 reads it.
func decodeQuery(raw string) ([]param, error) {
	var params []param
	if raw == "" {
		return nil, nil
	}
	for _, part := range strings.Split(raw, "&") {
		name, value, _ := strings.Cut(part, "=")
		n, err1 := url.PathUnescape(name)
		v, err2 := url.PathUnescape(value)
		if err1 != nil || err2 != nil {
			return nil, errors.New("remote: a query that cannot be decoded")
		}
		params = append(params, param{n, v})
	}
	return params, nil
}

// checkBody checks a body, read whole, against the SHA-256 its request's
// signature promised (see check).
func checkBody(body []byte, payloadHash string) error {
	sum := sha256.Sum256(body)
	if hex.EncodeToString(sum[:]) != payloadHash {
		return errPayloadHashMismatch
	}
	return nil
}

// verifySignature tells whether r, made at, carries sig: the signature,
// with secret for region and service, of its method, its path, its query,
// the headers named in signed (the host as r.Host) and payloadHash as the
// SHA-256 of its body. The path and the query are taken as received,
// decoded and encoded again as SigV4 encodes them, so a request whose
// encoding differs from that is not taken.
func verifySignature(r *http.Request, secret, region, service string, at time.Time, signed []string, payloadHash, sig string) (bool, error) {
	params, err := decodeQuery(r.URL.RawQuery)
	if err != nil {
		return false, err
	}
	var headers []header
	for _, name := range signed {
		if name == "host" {
			headers = append(headers, header{name, r.Host})
			continue
		}
		values := r.Header.Values(name)
		if len(values) == 0 {
			return false, errors.New("remote: a signed header that was not sent")
		}
		for _, v := range values {
			headers = append(headers, header{name, v})
		}
	}
	request, list := canonicalRequest(r.Method, r.URL.Path, params, headers, payloadHash)
	if list != strings.Join(signed, ";") {
		return false, nil
	}
	want := signature(secret, at, region, service, stringToSign(at, scope(at, region, service), request))
	return hmac.Equal([]byte(want), []byte(sig)), nil
}
