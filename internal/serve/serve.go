package serve

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Danielrp551/ruki-station/internal/atomicfile"
	"github.com/Danielrp551/ruki-station/internal/diskspace"
	"github.com/Danielrp551/ruki-station/internal/remote"
)

// Config is what a server needs.
type Config struct {
	// Dir is the folder the remote is kept in: an absolute path, existing.
	Dir string
	// Keys are the access keys the server takes.
	Keys *Keys
	// Listen is the address the server listens on: an IP address of this
	// machine's loopback and a port. Nothing else is taken: the other
	// machines reach the server only through a proxy on this machine,
	// Tailscale Serve, which brings them from the tailnet.
	Listen string
	// Host is the name and port the other machines reach the server by, as
	// Tailscale Serve gives it: <machine>.<tailnet>.ts.net:<port>.
	Host string
	// Bucket is the name the other machines give the remote's bucket.
	Bucket string
	// MaxObject is the most bytes an object may hold.
	MaxObject int64
	// MinFree is how many bytes the folder's disk keeps free: a put that
	// would leave less is refused.
	MinFree uint64
	// Log is told of the server's start and stop and of its own faults.
	Log io.Writer
}

// maxInFlight is how many requests the server serves at once; more wait
// for no slot, they are answered 503 and the client tries again later.
const maxInFlight = 16

// staleTemp is how old a temporary file a put left behind, cut off by a
// crash, must be before the server removes it at start.
const staleTemp = time.Hour

// Server is a remote served to the other machines.
type Server struct {
	c       Config
	handler http.Handler
	logger  *log.Logger
}

// New checks c and returns its server, not yet serving.
func New(c Config) (*Server, error) {
	host, _, err := net.SplitHostPort(c.Listen)
	if err != nil {
		return nil, fmt.Errorf("serve: the address to listen on, %q: %w", c.Listen, err)
	}
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		return nil, fmt.Errorf("serve: %s is not an IP address of this machine's loopback: the server listens there only, and Tailscale Serve brings the other machines to it", c.Listen)
	}
	if c.Keys == nil {
		return nil, errors.New("serve: no access keys")
	}
	folder, err := remote.OpenFolder(c.Dir)
	if err != nil {
		return nil, err
	}
	if c.Log == nil {
		c.Log = io.Discard
	}
	logger := log.New(c.Log, "", log.LstdFlags)
	s := &Server{c: c, logger: logger}
	h, err := remote.NewServer(folder, remote.ServerConfig{
		Bucket: c.Bucket, Host: c.Host, MaxObject: c.MaxObject,
		Secret: c.Keys.Secret,
		Room:   s.room,
		Logf:   logger.Printf,
	})
	if err != nil {
		return nil, err
	}
	s.handler = limit(h, maxInFlight)
	return s, nil
}

// room refuses a put of size bytes that would leave the disk with less
// than MinFree bytes free. A disk whose free space cannot be read is not
// refused, and said in the log.
func (s *Server) room(size int64) error {
	free, err := diskspace.Free(s.c.Dir)
	if err != nil {
		s.logger.Printf("the free space of %s could not be read: %v", s.c.Dir, err)
		return nil
	}
	if size < 0 || free < uint64(size) || free-uint64(size) < s.c.MinFree {
		return fmt.Errorf("%d bytes are free on the server's disk, and it keeps %d free", free, s.c.MinFree)
	}
	return nil
}

// limiter serves at most cap(slots) requests at once, answering the others
// 503 SlowDown, which the client tries again after a while.
type limiter struct {
	h     http.Handler
	slots chan struct{}
}

func limit(h http.Handler, n int) *limiter {
	return &limiter{h: h, slots: make(chan struct{}, n)}
}

func (l *limiter) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Every answer says how many requests the server serves at once, so a
	// client that fetches many keeps under it (step 13, 13a).
	w.Header().Set(remote.AtOnceHeader, strconv.Itoa(cap(l.slots)))
	select {
	case l.slots <- struct{}{}:
		defer func() { <-l.slots }()
		l.h.ServeHTTP(w, r)
	default:
		w.Header().Set("Content-Type", "application/xml")
		w.Header().Set("Retry-After", "1")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?>`+"\n<Error><Code>SlowDown</Code><Message>too many requests at once</Message></Error>")
	}
}

// Serve serves on ln until ctx is done, then stops taking requests and
// lets those under way finish for a few seconds. Stale temporary files are
// removed first.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	removed, err := removeStaleTemp(s.c.Dir, time.Now().Add(-staleTemp))
	if err != nil {
		s.logger.Printf("temporary files left by puts cut off could not all be removed: %v", err)
	}
	if removed > 0 {
		s.logger.Printf("removed %d temporary files left by puts cut off", removed)
	}
	srv := &http.Server{
		Handler:           s.handler,
		ReadHeaderTimeout: 10 * time.Second,
		// A whole object over a slow phone line: 64 MiB at 150 KiB/s.
		ReadTimeout:    10 * time.Minute,
		WriteTimeout:   10 * time.Minute,
		IdleTimeout:    2 * time.Minute,
		MaxHeaderBytes: 32 << 10,
		ErrorLog:       s.logger,
	}
	s.logger.Printf("serving %s on %s, for %s", s.c.Dir, ln.Addr(), s.c.Host)
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
	}
	stop, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err = srv.Shutdown(stop)
	if served := <-done; served != nil && !errors.Is(served, http.ErrServerClosed) {
		s.logger.Printf("the server stopped with %v", served)
	}
	s.logger.Printf("stopped")
	return err
}

// Run serves c until ctx is done.
func Run(ctx context.Context, c Config) error {
	s, err := New(c)
	if err != nil {
		return err
	}
	ln, err := new(net.ListenConfig).Listen(ctx, "tcp", c.Listen)
	if err != nil {
		return fmt.Errorf("serve: %w", err)
	}
	return s.Serve(ctx, ln)
}

// removeStaleTemp removes, below dir, the temporary files puts write before
// they give an object its name (atomicfile.TempPrefix), when older than
// before: a put cut off by a crash leaves one behind. It goes into no link,
// and removes nothing else. It works within dir as an os.Root, so that a
// folder replaced by a link while it walks leads nowhere outside.
func removeStaleTemp(dir string, before time.Time) (int, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return 0, err
	}
	defer func() { _ = root.Close() }()
	removed := 0
	var errs []error
	err = fs.WalkDir(root.FS(), ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			errs = append(errs, err)
			return nil
		}
		if !d.Type().IsRegular() || !strings.HasPrefix(d.Name(), atomicfile.TempPrefix) {
			return nil
		}
		info, err := d.Info()
		if err != nil || !info.ModTime().Before(before) {
			return nil //nolint:nilerr // a file gone or still fresh is left alone
		}
		if err := root.Remove(path); err != nil {
			errs = append(errs, err)
			return nil
		}
		removed++
		return nil
	})
	return removed, errors.Join(append(errs, err)...)
}
