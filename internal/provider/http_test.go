package provider

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestConfig(t *testing.T) {
	for _, u := range []string{"http://localhost:8080", "http://127.0.0.1", "https://127.0.0.1:8888", "http://127.0.0.1:123?key=1", "http://[::1]:80/foo", "http://192.0.2.1:3000", "http://a@127.0.0.1:8080", "%"} {
		if localServer(u) {
			t.Fatalf("accepted %s", u)
		}
	}
	if !localServer("http://[::1]:8888") {
		t.Fatal("IPv6 loopback unsupported")
	}
	if _, err := newClient(Config{SEC: "http://[::1]:8888"}); err == nil {
		t.Fatal("mixed fixture accepted")
	}
	for _, cfg := range []Config{{}, {Key: "test"}, {Key: "test", UserAgent: "missing-email"}, {Key: "test", UserAgent: "test\nUser: x@example.com"}, {Key: "test\n", UserAgent: "market test@example.com"}} {
		if _, err := Fetch(t.Context(), cfg, ""); !errors.Is(err, ErrAuth) {
			t.Fatal(err)
		}
	}
	c, err := newClient(Config{Key: "test", UserAgent: "market/1 test@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	var waited time.Duration
	c.wait = func(_ context.Context, d time.Duration) error { waited = d; return nil }
	for _, massive := range []bool{true, false} {
		_ = c.pace(t.Context(), massive, 0)
		_ = c.pace(t.Context(), massive, 0)
		if waited < 150*time.Millisecond || massive && waited < 12*time.Second {
			t.Fatalf("insufficient throttle %v", waited)
		}
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	c.wait = sleep
	if sleep(t.Context(), 0) != nil || !errors.Is(c.pace(canceled, false, time.Minute), context.Canceled) {
		t.Fatal("sleep cancellation")
	}
	if retryDelay(0, "15") != 15*time.Second || retryDelay(1, time.Now().Add(time.Minute).UTC().Format(http.TimeFormat)) < 55*time.Second || retryDelay(2, "") < 4*time.Second {
		t.Fatal("bad retry delay")
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestTransportErrors(t *testing.T) {
	c, _ := newClient(Config{SEC: "http://127.0.0.1:1", Massive: "http://127.0.0.1:2"})
	if _, err := c.json(t.Context(), "%", 100); err == nil {
		t.Fatal("bad URL")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := c.json(ctx, c.SEC, 100); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	attempts := 0
	c.http.Transport = roundTrip(func(*http.Request) (*http.Response, error) { attempts++; return nil, errors.New("sensitive") })
	if _, err := c.json(t.Context(), c.SEC, 100); err == nil || strings.Contains(err.Error(), "sensitive") || attempts != 4 {
		t.Fatal(attempts, err)
	}
}

func TestRetries(t *testing.T) {
	for _, tc := range []struct {
		code     int
		after    string
		attempts int
		auth     bool
	}{
		{429, "2", 2, false}, {503, "", 2, false}, {500, "", 2, false}, {408, "", 2, false},
		{429, "301", 1, false}, {401, "", 1, true}, {403, "", 1, true}, {404, "", 1, false}, {302, "", 1, false},
	} {
		t.Run(fmt.Sprint(tc.code, tc.after), func(t *testing.T) {
			attempts := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				attempts++
				if attempts == 1 {
					w.Header().Set("Retry-After", tc.after)
					w.Header().Set("Location", "/untrusted")
					w.WriteHeader(tc.code)
				} else {
					_, _ = io.WriteString(w, "ok")
				}
			}))
			c, _ := newClient(Config{SEC: "http://127.0.0.1:1", Massive: server.URL})
			b, err := c.json(t.Context(), server.URL+"/data", 100)
			c.http.CloseIdleConnections()
			server.Close()
			if attempts != tc.attempts || errors.Is(err, ErrAuth) != tc.auth || (err == nil) != (tc.attempts == 2) || err == nil && string(b) != "ok" {
				t.Fatal(attempts, string(b), err)
			}
		})
	}
}

func TestDownload(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "zip")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	d := download{file: f}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"v1"`)
		w.Header().Set("Accept-Ranges", "bytes")
		if r.Header.Get("Range") == "" {
			w.Header().Set("Content-Length", "6")
			_, _ = io.WriteString(w, "abc")
			return
		}
		if r.Header.Get("Range") != "bytes=3-" || r.Header.Get("If-Range") != `"v1"` {
			t.Error("unsafe resume")
		}
		w.Header().Set("Content-Range", "bytes 3-5/6")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = io.WriteString(w, "def")
	}))
	defer srv.Close()
	c, _ := newClient(Config{SEC: srv.URL, Massive: "http://127.0.0.1:2"})
	defer c.http.CloseIdleConnections()
	if err := c.get(t.Context(), srv.URL+"/data", &d, 6, time.Second); err != nil {
		t.Fatal(err)
	}
	data := make([]byte, 6)
	if _, err := f.ReadAt(data, 0); err != nil || string(data) != "abcdef" {
		t.Fatal(data, err)
	}
	if err := d.receive(&http.Response{StatusCode: 206}, 10); err == nil {
		t.Fatal("unverified range")
	}
	if err := d.receive(&http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(data))}, 3); err == nil {
		t.Fatal("oversize")
	}
}

type shortWriter struct{}

func (shortWriter) Write([]byte) (int, error) { return 0, nil }

func TestLocalStorageFailureStopsRetries(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "secret-stage-")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		_, _ = io.WriteString(w, "secret-body")
	}))
	defer srv.Close()
	c, err := newClient(Config{SEC: srv.URL, Massive: "http://127.0.0.1:2"})
	if err != nil {
		t.Fatal(err)
	}
	defer c.http.CloseIdleConnections()
	err = c.get(t.Context(), srv.URL+"/data?key=secret", &download{file: f}, maxArchive, time.Second)
	if requests.Load() != 1 || !errors.Is(err, ErrStorage) || !errors.Is(err, os.ErrClosed) || errors.Is(err, io.ErrUnexpectedEOF) || strings.Contains(err.Error(), "secret") {
		t.Fatalf("got %d requests, storage failure %v", requests.Load(), err)
	}
	if _, err := (stageWriter{shortWriter{}}).Write([]byte("data")); !errors.Is(err, ErrStorage) || !errors.Is(err, io.ErrShortWrite) {
		t.Fatal(err)
	}
	if err := visitArchive(t.Context(), f, 100, nil, nil); !errors.Is(err, ErrStorage) || !errors.Is(err, os.ErrClosed) || strings.Contains(err.Error(), "secret") {
		t.Fatal("read failure misclassified", err)
	}
	if err := visitArchive(t.Context(), strings.NewReader("bad"), 3, nil, nil); err == nil || errors.Is(err, ErrStorage) {
		t.Fatal("bad provider content misclassified as local storage", err)
	}
	var cleanup error
	finishStage(f, &cleanup)
	if !errors.Is(cleanup, ErrStorage) || !errors.Is(cleanup, os.ErrClosed) || strings.Contains(cleanup.Error(), "secret") {
		t.Fatal("close failure misclassified", cleanup)
	}
}
