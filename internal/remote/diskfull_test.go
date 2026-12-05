package remote

import (
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// A put that finds the server's disk full while its body streams in is
// answered as Room answers, 409 NotEnoughRoom, which the client does not send
// again: found by the review of the streaming server, it was a 500, and the
// client sent 80 MiB again four times.
func TestADiskFullIsAnsweredAsRoom(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	h, _, _ := testServer(t, now, func(c *ServerConfig) { c.Logf = nil })
	srv := h.(*server)
	for _, errno := range diskFullErrnos {
		full := fmt.Errorf("remote: storing blobs/m1/x: %w", &fs.PathError{Op: "write", Path: "blobs/m1/.tmp-1", Err: errno})
		w := httptest.NewRecorder()
		srv.fail(w, httptest.NewRequestWithContext(t.Context(), http.MethodPut, "/ruki/blobs/m1/x", nil), full)
		if w.Code != http.StatusConflict {
			t.Errorf("a disk full (%v) = %d %s", errno, w.Code, w.Body.String())
		}
	}
}
