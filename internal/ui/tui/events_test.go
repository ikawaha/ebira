package tui

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	gennotes "github.com/ikawaha/ebira/gen/notes"
)

// TestReadEventsStale checks that a stream that goes quiet without closing is
// given up, and that pings keep a stream open.
func TestReadEventsStale(t *testing.T) {
	pings := make(chan bool, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		send := func(typ string) {
			_, _ = w.Write([]byte("event: " + typ + "\ndata: {\"type\":\"" + typ + "\"}\n\n"))
			http.NewResponseController(w).Flush()
		}
		send("ready")
		if <-pings {
			for range 4 {
				time.Sleep(30 * time.Millisecond)
				send("ping")
			}
			return // closes the stream
		}
		<-r.Context().Done() // quiet, and open
	}))
	defer srv.Close()
	api, err := NewClient(srv.URL)
	if err != nil {
		t.Fatal(err)
	}

	var got []string
	record := func(ev *gennotes.NoteEvent) { got = append(got, ev.Type) }

	pings <- false
	start := time.Now()
	err = readEvents(context.Background(), api.Notes, 100*time.Millisecond, record)
	if !errors.Is(err, errStale) {
		t.Errorf("quiet stream: readEvents = %v, want errStale", err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("quiet stream given up after %v", d)
	}

	got = nil
	pings <- true
	err = readEvents(context.Background(), api.Notes, 100*time.Millisecond, record)
	if errors.Is(err, errStale) {
		t.Errorf("stream with pings: readEvents = %v, want the end of the stream", err)
	}
	if len(got) != 5 {
		t.Errorf("events = %v, want ready and 4 pings", got)
	}
}
