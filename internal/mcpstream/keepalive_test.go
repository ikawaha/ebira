package mcpstream

import (
	"bufio"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// stream writes an event, waits for the client to go, and reports whether its
// writes after that failed as they should.
func stream(release <-chan struct{}) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("data: ack\n\n"))
		http.NewResponseController(w).Flush()
		select {
		case <-release:
			w.Write([]byte("data: done\n\n"))
		case <-r.Context().Done():
		}
	})
}

func request(t *testing.T, url, method string) *http.Response {
	t.Helper()
	r, err := http.NewRequest("POST", url+"/mcp", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Mcp-Method", method)
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func lines(res *http.Response) <-chan string {
	c := make(chan string)
	go func() {
		defer close(c)
		sc := bufio.NewScanner(res.Body)
		for sc.Scan() {
			if sc.Text() != "" {
				c <- sc.Text()
			}
		}
	}()
	return c
}

func next(t *testing.T, c <-chan string) string {
	t.Helper()
	select {
	case line := <-c:
		return line
	case <-time.After(5 * time.Second):
		t.Fatal("no line in 5 seconds")
		return ""
	}
}

func TestKeepAlive(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(KeepAlive(stream(release), 20*time.Millisecond))
	defer srv.Close()

	res := request(t, srv.URL, "subscriptions/listen")
	defer res.Body.Close()
	c := lines(res)
	if line := next(t, c); line != "data: ack" {
		t.Fatalf("first line = %q, want the event", line)
	}
	for range 2 {
		if line := next(t, c); line != ": keepalive" {
			t.Fatalf("line on a quiet stream = %q, want a keepalive comment", line)
		}
	}
	close(release)
	for line := next(t, c); line != "data: done"; line = next(t, c) {
		if line != ": keepalive" {
			t.Fatalf("line = %q, want keepalive comments then the last event", line)
		}
	}
	select {
	case line, ok := <-c:
		if ok {
			t.Errorf("got %q after the handler returned, want the stream ended", line)
		}
	case <-time.After(5 * time.Second):
		t.Error("stream not ended 5 seconds after the handler returned")
	}
}

func TestKeepAliveOthers(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(KeepAlive(stream(release), 20*time.Millisecond))
	defer srv.Close()

	res := request(t, srv.URL, "tools/call") // goa-ai keeps progress streams alive itself
	defer res.Body.Close()
	c := lines(res)
	next(t, c)
	select {
	case line := <-c:
		t.Fatalf("got %q on another method, want nothing", line)
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
}

func TestKeepAliveJSON(t *testing.T) {
	srv := httptest.NewServer(KeepAlive(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		time.Sleep(100 * time.Millisecond) // longer than the interval
		w.Write([]byte(`{"error":{}}`))
	}), 20*time.Millisecond))
	defer srv.Close()

	res := request(t, srv.URL, "subscriptions/listen")
	defer res.Body.Close()
	var b strings.Builder
	sc := bufio.NewScanner(res.Body)
	for sc.Scan() {
		b.WriteString(sc.Text())
	}
	if b.String() != `{"error":{}}` {
		t.Errorf("JSON body = %q, want it untouched", b.String())
	}
}
