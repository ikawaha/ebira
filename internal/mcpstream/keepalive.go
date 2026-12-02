// Package mcpstream keeps the MCP subscriptions/listen stream active.
//
// ebira holds the stream open after the acknowledgment and sends nothing more,
// because its tools do not change while it runs: the stream closing is what
// tells a client that the server restarted. goa-ai writes no keepalive on this
// stream (it does on progress streams), and clients end a stream that stays
// silent: Claude Code times it out after about six minutes, opens it again,
// and after five such ends stops listening, so it misses the next restart and
// keeps the old tool schemas. KeepAlive writes SSE comments on the stream,
// which clients ignore as events. Remove it when goa-ai sends its own.
package mcpstream

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Interval is how often KeepAlive writes a comment on a quiet listen stream.
const Interval = 30 * time.Second

// comment is the SSE comment KeepAlive writes. A line starting with a colon is
// no event; clients only see the connection is alive.
const comment = ": keepalive\n\n"

// KeepAlive writes an SSE comment every interval on the event-stream
// responses of MCP subscriptions/listen requests (POST /mcp with the
// Mcp-Method header, which the MCP server checks against the request body).
// Other requests pass through untouched. The comments go through the same
// lock as the handler's writes, so they never split an event, and stop before
// the handler returns.
func KeepAlive(next http.Handler, interval time.Duration) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/mcp" || r.Header.Get("Mcp-Method") != "subscriptions/listen" {
			next.ServeHTTP(w, r)
			return
		}
		kw := &writer{ResponseWriter: w}
		ctx, stop := context.WithCancel(r.Context())
		var wg sync.WaitGroup
		wg.Go(func() { kw.beat(ctx, interval) })
		defer func() {
			stop()
			wg.Wait()
		}()
		next.ServeHTTP(kw, r)
	})
}

// writer serializes the handler's writes and the comments.
type writer struct {
	http.ResponseWriter
	mu     sync.Mutex
	stream bool // the handler started an event stream
	failed bool // a comment could not be written
}

func (w *writer) WriteHeader(status int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	ct := w.ResponseWriter.Header().Get("Content-Type")
	w.stream = status == http.StatusOK && strings.HasPrefix(ct, "text/event-stream")
	w.ResponseWriter.WriteHeader(status)
}

func (w *writer) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.ResponseWriter.Write(p)
}

// FlushError lets http.ResponseController flush under the lock.
func (w *writer) FlushError() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return http.NewResponseController(w.ResponseWriter).Flush()
}

// Unwrap gives http.ResponseController the other controls, such as deadlines.
func (w *writer) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// beat writes a comment every interval once the stream has started, until
// ctx ends or a write fails (the handler then sees the failure on its own).
func (w *writer) beat(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if !w.ping() {
			return
		}
	}
}

// ping writes one comment if the stream has started, and reports whether to
// keep going.
func (w *writer) ping() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.failed {
		return false
	}
	if !w.stream {
		return true
	}
	if _, err := w.ResponseWriter.Write([]byte(comment)); err != nil {
		w.failed = true
		return false
	}
	if err := http.NewResponseController(w.ResponseWriter).Flush(); err != nil {
		w.failed = true
		return false
	}
	return true
}
