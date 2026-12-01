package remote_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Danielrp551/ruki-station/internal/remote"
	"github.com/Danielrp551/ruki-station/internal/remote/remotetest"
)

const (
	serverBucket = "ruki"
	serverKeyID  = "RUKIAAAABBBBCCCCDDDD"
	serverSecret = "abcd-efgh-ijkl-mnop-qrst-uvwx"
)

// serverBackend makes, for each test, a server over a folder of its own and
// two machines' remotes on it, under prefix; through a proxy set up as
// Tailscale Serve is, HTTPS and HTTP/2 in front, when proxied.
func serverBackend(pageSize int, prefix string, proxied bool) remotetest.Backend {
	return func(t *testing.T) remotetest.Handles {
		root := t.TempDir()
		f, err := remote.OpenFolder(root)
		if err != nil {
			t.Fatal(err)
		}
		var h http.Handler
		backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { h.ServeHTTP(w, r) }))
		t.Cleanup(backend.Close)
		front := backend
		if proxied {
			front = serveLikeTailscale(t, backend.URL, "")
		}
		host := strings.TrimPrefix(strings.TrimPrefix(front.URL, "https://"), "http://")
		h, err = remote.NewServer(f, remote.ServerConfig{
			Bucket: serverBucket, Host: host, MaxObject: 64 << 20, PageSize: pageSize,
			Secret: func(id string) (string, bool) { return serverSecret, id == serverKeyID },
			Logf:   func(format string, args ...any) { t.Errorf("the server failed: "+format, args...) },
		})
		if err != nil {
			t.Fatal(err)
		}
		open := func() remote.Remote {
			s, err := remote.OpenS3(remote.S3Config{Endpoint: front.URL, Bucket: serverBucket, Prefix: prefix, KeyID: serverKeyID}, serverSecret, front.Client())
			if err != nil {
				t.Fatal(err)
			}
			return s
		}
		return remotetest.Handles{A: open(), B: open(), Plant: func(key string, data []byte) {
			path := filepath.Join(root, filepath.FromSlash(prefix+key))
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, data, 0o600); err != nil {
				t.Fatal(err)
			}
		}}
	}
}

// serveLikeTailscale puts in front of backend a proxy as Tailscale Serve
// is: TLS and HTTP/2, the Host kept (Out.Host = In.Host), X-Forwarded-*
// set, identity headers added; mount, when set, is a path the proxy puts
// before every path, as a Serve mount at a path would differ from what was
// signed.
func serveLikeTailscale(t *testing.T, backend, mount string) *httptest.Server {
	t.Helper()
	target, err := url.Parse(backend)
	if err != nil {
		t.Fatal(err)
	}
	proxy := &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
		r.SetURL(target)
		r.Out.Host = r.In.Host
		r.SetXForwarded()
		r.Out.URL.Path = mount + r.Out.URL.Path
		r.Out.Header.Set("Tailscale-User-Login", "someone@example.com")
		r.Out.Header.Set("Tailscale-User-Name", "Someone")
	}}
	front := httptest.NewUnstartedServer(proxy)
	front.EnableHTTP2 = true
	front.StartTLS()
	t.Cleanup(front.Close)
	return front
}

// A server keeps every promise a remote makes: on its own, in small pages
// under a prefix, and behind a proxy set up as Tailscale Serve is.
func TestServerKeepsEveryPromise(t *testing.T) {
	t.Parallel()
	for name, backend := range map[string]remotetest.Backend{
		"server":              serverBackend(1000, "", false),
		"small pages, prefix": serverBackend(7, "g1/", false),
		"behind a proxy":      serverBackend(1000, "", true),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			remotetest.Run(t, backend)
		})
	}
}

// A proxy that changes the path, as a Serve mount at a path would, makes
// every request's signature wrong: refused, never taken another way.
func TestAProxyThatChangesThePathIsRefused(t *testing.T) {
	t.Parallel()
	f, err := remote.OpenFolder(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var h http.Handler
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { h.ServeHTTP(w, r) }))
	t.Cleanup(backend.Close)
	front := serveLikeTailscale(t, backend.URL, "/"+serverBucket)
	h, err = remote.NewServer(f, remote.ServerConfig{Bucket: serverBucket, Host: strings.TrimPrefix(front.URL, "https://"), MaxObject: 1 << 20,
		Secret: func(id string) (string, bool) { return serverSecret, id == serverKeyID }})
	if err != nil {
		t.Fatal(err)
	}
	s, err := remote.OpenS3(remote.S3Config{Endpoint: front.URL, Bucket: serverBucket, KeyID: serverKeyID}, serverSecret, front.Client())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Put(context.Background(), "a", []byte("x")); err == nil || !strings.Contains(err.Error(), "SignatureDoesNotMatch") {
		t.Errorf("a put through a proxy that changes the path = %v, want SignatureDoesNotMatch", err)
	}
	if names, _ := f.List(context.Background(), ""); len(names) != 0 {
		t.Errorf("something was stored: %v", names)
	}
}
