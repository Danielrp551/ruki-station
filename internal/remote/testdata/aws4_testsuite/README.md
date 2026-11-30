# AWS Signature Version 4 test suite

Copied unchanged from botocore, `tests/unit/auth/aws4_testsuite` at commit
`8ccc694fe16b6af56c26be49c388058a9a8c6448`
(<https://github.com/boto/botocore/tree/8ccc694fe16b6af56c26be49c388058a9a8c6448/tests/unit/auth/aws4_testsuite>),
under the Apache License 2.0 in `LICENSE`, with its `NOTICE`.

Each case has the request (`.req`), its canonical request (`.creq`), the
string to sign (`.sts`), the Authorization header (`.authz`) and the signed
request (`.sreq`), made with the key id `AKIDEXAMPLE`, region `us-east-1` and
service `service`. `sigv4_test.go` checks the signer against the 24 cases of
the 34 that apply to S3. It skips, with the reason, the 8 in `normalize-path`
(S3 never normalizes a path), `post-sts-header-after` and
`get-vanilla-with-session-token` (session tokens, which this client never
uses).
