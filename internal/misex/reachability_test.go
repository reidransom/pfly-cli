package misex

import (
	"context"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestValidateHTTPURL(t *testing.T) {
	valid := []string{
		"http://127.0.0.1:4000",
		"https://localhost:8443/preview",
		"http://[::1]:4000",
		"https://expfly.com",
		"HTTP://example.com/path?a=1",
	}
	for _, raw := range valid {
		if _, err := ValidateHTTPURL(raw); err != nil {
			t.Errorf("expected %q to be valid, got error: %v", raw, err)
		}
	}

	invalid := []string{
		"",
		"   ",
		" http://127.0.0.1:4000",
		"http://127.0.0.1:4000 ",
		"http://127.0.0.1:4000/bad path",
		"ftp://127.0.0.1:4000",
		"file:///tmp/index.html",
		"javascript:alert(1)",
		"http://",
		"http://:4000",
		"http://127.0.0.1:0",
		"http://127.0.0.1:65536",
		"not-a-url",
	}
	for _, raw := range invalid {
		if _, err := ValidateHTTPURL(raw); err == nil {
			t.Errorf("expected %q to be invalid, got nil error", raw)
		}
	}
}

func TestIsURLReachable_HTTPServer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	if !IsURLReachable(context.Background(), srv.URL, 2*time.Second) {
		t.Fatalf("expected running httptest server %s to be reachable", srv.URL)
	}

	srv.Close()

	if IsURLReachable(context.Background(), srv.URL, 500*time.Millisecond) {
		t.Fatalf("expected closed httptest server %s to be unreachable", srv.URL)
	}
}

func TestIsURLReachable_TLSServer(t *testing.T) {
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.StartTLS()

	if !IsURLReachable(context.Background(), srv.URL, 2*time.Second) {
		t.Fatalf("expected running TLS server %s to be reachable", srv.URL)
	}

	srv.Close()

	if IsURLReachable(context.Background(), srv.URL, 500*time.Millisecond) {
		t.Fatalf("expected closed TLS server %s to be unreachable", srv.URL)
	}
}

func TestIsURLReachable_TCPListener(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen tcp: %v", err)
	}
	rawURL := "http://" + ln.Addr().String()

	if !IsURLReachable(context.Background(), rawURL, 2*time.Second) {
		t.Fatalf("expected listening TCP address %s to be reachable", rawURL)
	}

	_ = ln.Close()

	if IsURLReachable(context.Background(), rawURL, 500*time.Millisecond) {
		t.Fatalf("expected closed TCP address %s to be unreachable", rawURL)
	}
}

func TestIsURLReachable_InvalidAndCanceled(t *testing.T) {
	if IsURLReachable(context.Background(), "ftp://127.0.0.1:4000", time.Second) {
		t.Fatal("expected non-http URL to be unreachable")
	}
	if IsURLReachable(context.Background(), "", time.Second) {
		t.Fatal("expected empty URL to be unreachable")
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen tcp: %v", err)
	}
	defer func() { _ = ln.Close() }()

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	if IsURLReachable(canceledCtx, "http://"+ln.Addr().String(), time.Second) {
		t.Fatal("expected canceled context to report unreachable")
	}
}
