package remote

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
)

// Stat asks the service for the object called name with a HEAD, and returns
// its size and ETag. A HEAD's answer has no body, so a bucket that is not
// there reads as an object that is not: a caller that takes a missing object
// for a remote rolled back checks the remote first, as it does after a get.
func (s *S3) Stat(ctx context.Context, name string) (Info, error) {
	if err := ctx.Err(); err != nil {
		return Info{}, err
	}
	if err := CheckName(name); err != nil {
		return Info{}, err
	}
	var info Info
	err := s.do(ctx, "stat", http.MethodHead, s.prefix+name, nil, nil, payload{}, func(r *http.Response) error {
		switch r.StatusCode {
		case http.StatusOK:
			if r.ContentLength < 0 {
				return fmt.Errorf("remote: stat %s: the service said no size", name)
			}
			info = Info{Size: r.ContentLength, Tag: strongTag(r.Header.Get("ETag"))}
			return nil
		case http.StatusMethodNotAllowed, http.StatusNotImplemented:
			// An older server of this program answers only gets and puts.
			return fmt.Errorf("remote: stat %s: %w", name, errors.ErrUnsupported)
		}
		return answerError("stat", name, r)
	})
	if err != nil {
		return Info{}, err
	}
	return info, nil
}

// strongTag returns an ETag to rely on, or "" for none: a weak one may stay
// the same while the bytes change.
func strongTag(etag string) string {
	if etag == "" || strings.HasPrefix(etag, "W/") {
		return ""
	}
	return etag
}

// PutFile stores the size bytes body holds under name if no object has the
// name yet. The request is signed with sum, so the service stores the bytes
// only if they are the ones sum names: a body that changed after it was
// hashed is refused, not stored.
func (s *S3) PutFile(ctx context.Context, name string, body io.ReaderAt, size int64, sum [32]byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := CheckName(name); err != nil {
		return err
	}
	if size < 0 {
		return fmt.Errorf("remote: storing %s: a body of %d bytes", name, size)
	}
	return s.put(ctx, name, payload{r: body, n: size, hash: hex.EncodeToString(sum[:])})
}

// GetTo writes the object called name, of at most limit bytes, to sink, as
// Get reads it: a ranged get of at most limit+1 bytes, whose length must be
// known and match what arrives. The ETag returned is the one of the answer
// that delivered the bytes.
func (s *S3) GetTo(ctx context.Context, name string, limit int64, sink Sink) (Info, error) {
	if err := ctx.Err(); err != nil {
		return Info{}, err
	}
	if err := CheckName(name); err != nil {
		return Info{}, err
	}
	if limit < 0 {
		return Info{}, fmt.Errorf("remote: a limit of %d bytes", limit)
	}
	var info Info
	err := s.do(ctx, "get", http.MethodGet, s.prefix+name, nil,
		[]header{{"range", "bytes=0-" + strconv.FormatInt(limit, 10)}}, payload{},
		func(r *http.Response) error {
			want, err := objectLength(r, name, limit)
			if err != nil {
				return err
			}
			if err := sink.Reset(); err != nil {
				return err
			}
			info = Info{Size: want, Tag: strongTag(r.Header.Get("ETag"))}
			if r.StatusCode == http.StatusRequestedRangeNotSatisfiable {
				return nil
			}
			out := &sinkWriter{w: sink}
			n, err := io.Copy(out, io.LimitReader(contextReader{ctx, r.Body}, past(limit)))
			switch {
			case out.err != nil:
				return out.err
			case err != nil:
				return retry(fmt.Errorf("remote: reading %s: %w", name, err))
			case n > limit:
				return fmt.Errorf("%w: %s holds more than %d bytes", ErrTooLarge, name, limit)
			case n != want:
				return retry(fmt.Errorf("remote: reading %s: %d bytes of the %d sent", name, n, want))
			}
			return nil
		})
	if err != nil {
		return Info{}, err
	}
	return info, nil
}
