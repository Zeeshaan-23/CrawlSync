package fetcher

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestFetcher_HTMLSuccess(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, "<html><body>Hello CrawlSync</body></html>")
	}))
	defer ts.Close()

	// Must set AllowLocal: true because httptest.Server binds to 127.0.0.1 (local address)
	f := New(Config{
		Timeout:    2 * time.Second,
		AllowLocal: true,
	})

	res := f.Fetch(context.Background(), ts.URL)
	if res.Error != nil {
		t.Fatalf("unexpected fetch error: %v", res.Error)
	}

	if res.StatusCode != http.StatusOK {
		t.Errorf("status code = %d, want %d", res.StatusCode, http.StatusOK)
	}

	if res.ContentType != "text/html; charset=utf-8" {
		t.Errorf("content type = %q, want %q", res.ContentType, "text/html; charset=utf-8")
	}

	if !strings.Contains(string(res.Body), "Hello CrawlSync") {
		t.Errorf("expected body to contain 'Hello CrawlSync', got %s", string(res.Body))
	}
}

func TestFetcher_NonHTMLRejected(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"error": "not html"}`)
	}))
	defer ts.Close()

	f := New(Config{
		Timeout:    2 * time.Second,
		AllowLocal: true,
	})

	res := f.Fetch(context.Background(), ts.URL)
	if res.Error == nil {
		t.Fatal("expected error for non-HTML Content-Type, got nil")
	}

	if !strings.Contains(res.Error.Error(), "rejected non-HTML Content-Type") {
		t.Errorf("unexpected error message: %v", res.Error)
	}

	if res.ContentType != "application/json" {
		t.Errorf("content type = %q, want %q", res.ContentType, "application/json")
	}
}

func TestFetcher_SizeCapEnforced(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		// Send 2048 bytes
		_, _ = w.Write([]byte(strings.Repeat("A", 2048)))
	}))
	defer ts.Close()

	// Cap at 1000 bytes
	f := New(Config{
		Timeout:     2 * time.Second,
		MaxBodySize: 1000,
		AllowLocal:  true,
	})

	res := f.Fetch(context.Background(), ts.URL)
	if res.Error == nil {
		t.Fatal("expected error due to exceeding MaxBodySize, got nil")
	}

	if !strings.Contains(res.Error.Error(), "response exceeded maximum allowed size") {
		t.Errorf("unexpected error message: %v", res.Error)
	}
}

func TestFetcher_SSRFProtection(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = fmt.Fprint(w, "<html>Should not be reached</html>")
	}))
	defer ts.Close()

	// When AllowLocal is false (default), local IP access is blocked
	f := New(Config{
		Timeout:    2 * time.Second,
		AllowLocal: false,
	})

	res := f.Fetch(context.Background(), ts.URL)
	if res.Error == nil {
		t.Fatal("expected SSRF block error on localhost, got nil")
	}

	if !strings.Contains(res.Error.Error(), "blocked") {
		t.Logf("fetch correctly blocked localhost with error: %v", res.Error)
	}
}

func TestFetcher_StatusClassification(t *testing.T) {
	tests := []struct {
		name          string
		statusCode    int
		contentType   string
		body          string
		wantErr       bool
		wantRetryable bool
		wantErrSubstr string
		wantBody      bool
	}{
		{
			name:          "200 OK HTML",
			statusCode:    http.StatusOK,
			contentType:   "text/html; charset=utf-8",
			body:          "<html><body>OK</body></html>",
			wantErr:       false,
			wantRetryable: false,
			wantBody:      true,
		},
		{
			name:          "404 Not Found HTML",
			statusCode:    http.StatusNotFound,
			contentType:   "text/html; charset=utf-8",
			body:          "<html><body>Not Found</body></html>",
			wantErr:       true,
			wantRetryable: false,
			wantErrSubstr: "HTTP status 404",
			wantBody:      false,
		},
		{
			name:          "429 Too Many Requests HTML",
			statusCode:    http.StatusTooManyRequests,
			contentType:   "text/html",
			body:          "<html><body>Rate Limited</body></html>",
			wantErr:       true,
			wantRetryable: true,
			wantErrSubstr: "retryable HTTP status 429",
			wantBody:      false,
		},
		{
			name:          "500 Internal Server Error HTML",
			statusCode:    http.StatusInternalServerError,
			contentType:   "text/html",
			body:          "<html><body>Server Error</body></html>",
			wantErr:       true,
			wantRetryable: true,
			wantErrSubstr: "retryable HTTP status 500",
			wantBody:      false,
		},
		{
			name:          "503 Service Unavailable HTML",
			statusCode:    http.StatusServiceUnavailable,
			contentType:   "text/html",
			body:          "<html><body>Unavailable</body></html>",
			wantErr:       true,
			wantRetryable: true,
			wantErrSubstr: "retryable HTTP status 503",
			wantBody:      false,
		},
		{
			name:          "404 Not Found text/plain checks status before content-type",
			statusCode:    http.StatusNotFound,
			contentType:   "text/plain",
			body:          "Not Found",
			wantErr:       true,
			wantRetryable: false,
			wantErrSubstr: "HTTP status 404",
			wantBody:      false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", tc.contentType)
				w.WriteHeader(tc.statusCode)
				_, _ = fmt.Fprint(w, tc.body)
			}))
			defer ts.Close()

			f := New(Config{
				Timeout:    2 * time.Second,
				AllowLocal: true,
			})

			res := f.Fetch(context.Background(), ts.URL)
			if res.StatusCode != tc.statusCode {
				t.Errorf("StatusCode = %d, want %d", res.StatusCode, tc.statusCode)
			}
			if (res.Error != nil) != tc.wantErr {
				t.Fatalf("Error = %v, wantErr = %v", res.Error, tc.wantErr)
			}
			if tc.wantErr && tc.wantErrSubstr != "" && !strings.Contains(res.Error.Error(), tc.wantErrSubstr) {
				t.Errorf("Error = %q, want substring %q", res.Error.Error(), tc.wantErrSubstr)
			}
			if res.Retryable != tc.wantRetryable {
				t.Errorf("Retryable = %v, want %v", res.Retryable, tc.wantRetryable)
			}
			if tc.wantBody && len(res.Body) == 0 {
				t.Errorf("expected non-empty Body, got empty")
			}
			if !tc.wantBody && res.Body != nil {
				t.Errorf("expected nil Body, got %d bytes", len(res.Body))
			}
		})
	}
}

func TestFetcher_ProxyDisabledWhenDisallowLocal(t *testing.T) {
	var proxyHits atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		w.Header().Set("Content-Type", "text/html")
		_, _ = fmt.Fprint(w, "<html><body>Via Proxy</body></html>")
	}))
	defer proxy.Close()

	t.Setenv("HTTP_PROXY", proxy.URL)
	t.Setenv("HTTPS_PROXY", proxy.URL)

	f := New(Config{
		Timeout:    2 * time.Second,
		AllowLocal: false,
	})

	transport, ok := f.client.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("expected *http.Transport, got %T", f.client.Transport)
	}
	if transport.Proxy != nil {
		t.Fatal("expected Transport.Proxy to be nil when AllowLocal is false")
	}

	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = fmt.Fprint(w, "<html><body>Target</body></html>")
	}))
	defer target.Close()

	res := f.Fetch(context.Background(), target.URL)
	if res.Error == nil {
		t.Fatal("expected SSRF block error when AllowLocal is false, got nil")
	}
	if proxyHits.Load() != 0 {
		t.Fatalf("expected proxy not to be contacted, got %d hits", proxyHits.Load())
	}
}

func TestFetcher_RedirectSSRFBlocked(t *testing.T) {
	f := New(Config{
		Timeout:    2 * time.Second,
		AllowLocal: false,
	})

	tests := []struct {
		name      string
		targetURL string
	}{
		{name: "localhost", targetURL: "http://localhost/admin"},
		{name: "dot local", targetURL: "http://printer.local/status"},
		{name: "IPv4 loopback", targetURL: "http://127.0.0.1/secret"},
		{name: "IPv6 loopback", targetURL: "http://[::1]/secret"},
		{name: "link-local metadata", targetURL: "http://169.254.169.254/latest/meta-data/"},
		{name: "unsupported scheme", targetURL: "ftp://example.com/file"},
		{name: "unresolvable hostname fails closed", targetURL: "http://nonexistent.invalid.test/"},
	}

	viaReq, _ := http.NewRequest(http.MethodGet, "https://example.com/", nil)
	via := []*http.Request{viaReq}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, tc.targetURL, nil)
			if err != nil {
				t.Fatalf("failed creating request: %v", err)
			}
			if err := f.client.CheckRedirect(req, via); err == nil {
				t.Fatalf("expected CheckRedirect to block %s, got nil", tc.targetURL)
			}
		})
	}
}

func TestFetcher_RedirectSameDomain(t *testing.T) {
	t.Run("SameDomainOnly with SeedHost allows www equivalent and blocks cross-domain", func(t *testing.T) {
		f := New(Config{
			Timeout:        2 * time.Second,
			AllowLocal:     true,
			SameDomainOnly: true,
			SeedHost:       "example.com",
		})

		viaReq, _ := http.NewRequest(http.MethodGet, "https://example.com/", nil)
		via := []*http.Request{viaReq}

		sameReq, _ := http.NewRequest(http.MethodGet, "https://www.example.com/home", nil)
		if err := f.client.CheckRedirect(sameReq, via); err != nil {
			t.Errorf("expected www.example.com redirect to be allowed, got: %v", err)
		}

		crossReq, _ := http.NewRequest(http.MethodGet, "https://evil.com/phish", nil)
		if err := f.client.CheckRedirect(crossReq, via); err == nil {
			t.Error("expected cross-domain redirect to evil.com to be blocked, got nil")
		}
	})

	t.Run("SameDomainOnly infers SeedHost from via[0] when SeedHost empty", func(t *testing.T) {
		f := New(Config{
			Timeout:        2 * time.Second,
			AllowLocal:     true,
			SameDomainOnly: true,
		})

		viaReq, _ := http.NewRequest(http.MethodGet, "https://example.com/start", nil)
		via := []*http.Request{viaReq}

		sameReq, _ := http.NewRequest(http.MethodGet, "https://www.example.com/next", nil)
		if err := f.client.CheckRedirect(sameReq, via); err != nil {
			t.Errorf("expected www.example.com redirect to be allowed, got: %v", err)
		}

		crossReq, _ := http.NewRequest(http.MethodGet, "https://other.org/page", nil)
		if err := f.client.CheckRedirect(crossReq, via); err == nil {
			t.Error("expected cross-domain redirect to other.org to be blocked, got nil")
		}
	})

	t.Run("SameDomainOnly false allows cross-domain redirect when AllowLocal true", func(t *testing.T) {
		target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			_, _ = fmt.Fprint(w, "<html><body>Redirected OK</body></html>")
		}))
		defer target.Close()

		redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, target.URL, http.StatusFound)
		}))
		defer redirector.Close()

		f := New(Config{
			Timeout:        2 * time.Second,
			AllowLocal:     true,
			SameDomainOnly: false,
			SeedHost:       "example.com",
		})

		res := f.Fetch(context.Background(), redirector.URL)
		if res.Error != nil {
			t.Fatalf("expected cross-domain redirect to succeed when SameDomainOnly=false, got: %v", res.Error)
		}
		if res.StatusCode != http.StatusOK {
			t.Errorf("StatusCode = %d, want 200", res.StatusCode)
		}
	})
}

func TestParseRetryAfter(t *testing.T) {
	fixedNow := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		name     string
		header   string
		wantDur  time.Duration
		wantBool bool
	}{
		{name: "empty", header: "", wantDur: 0, wantBool: false},
		{name: "whitespace only", header: "   \t  ", wantDur: 0, wantBool: false},
		{name: "zero seconds", header: "0", wantDur: 0, wantBool: true},
		{name: "positive delta seconds", header: "5", wantDur: 5 * time.Second, wantBool: true},
		{name: "whitespace around delta seconds", header: "  12  ", wantDur: 12 * time.Second, wantBool: true},
		{name: "negative seconds rejected", header: "-3", wantDur: 0, wantBool: false},
		{name: "int64 duration overflow clamped", header: "99999999999999", wantDur: time.Duration(math.MaxInt64), wantBool: true},
		{name: "int64 parse range overflow clamped", header: "99999999999999999999999", wantDur: time.Duration(math.MaxInt64), wantBool: true},
		{name: "int64 parse range underflow rejected", header: "-99999999999999999999999", wantDur: 0, wantBool: false},
		{name: "malformed value", header: "not-a-date", wantDur: 0, wantBool: false},
		{name: "future IMF-fixdate", header: fixedNow.Add(12 * time.Second).UTC().Format(http.TimeFormat), wantDur: 12 * time.Second, wantBool: true},
		{name: "future RFC850 date", header: fixedNow.Add(25 * time.Second).UTC().Format(time.RFC850), wantDur: 25 * time.Second, wantBool: true},
		{name: "past HTTP-date clamps to zero", header: fixedNow.Add(-5 * time.Second).UTC().Format(http.TimeFormat), wantDur: 0, wantBool: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotDur, gotOK := parseRetryAfter(tc.header, fixedNow)
			if gotDur != tc.wantDur || gotOK != tc.wantBool {
				t.Fatalf("parseRetryAfter(%q) = (%v, %v), want (%v, %v)", tc.header, gotDur, gotOK, tc.wantDur, tc.wantBool)
			}

			// Idempotency: identical header + timestamp must always return identical output.
			gotDur2, gotOK2 := parseRetryAfter(tc.header, fixedNow)
			if gotDur2 != gotDur || gotOK2 != gotOK {
				t.Fatalf("non-idempotent parseRetryAfter(%q): first=(%v,%v), second=(%v,%v)", tc.header, gotDur, gotOK, gotDur2, gotOK2)
			}
		})
	}
}

func TestFetcher_RetryAfterHeaders(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		switch r.URL.Path {
		case "/429-delta":
			w.Header().Set("Retry-After", "3")
			w.WriteHeader(http.StatusTooManyRequests)
		case "/503-zero":
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusServiceUnavailable)
		case "/429-http-date":
			w.Header().Set("Retry-After", time.Now().Add(65*time.Second).UTC().Format(http.TimeFormat))
			w.WriteHeader(http.StatusTooManyRequests)
		case "/503-no-header":
			w.WriteHeader(http.StatusServiceUnavailable)
		case "/404-with-header":
			w.Header().Set("Retry-After", "10")
			w.WriteHeader(http.StatusNotFound)
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer ts.Close()

	f := New(Config{
		Timeout:    2 * time.Second,
		AllowLocal: true,
	})

	t.Run("429 delta seconds", func(t *testing.T) {
		res := f.Fetch(context.Background(), ts.URL+"/429-delta")
		if res.StatusCode != http.StatusTooManyRequests {
			t.Fatalf("StatusCode = %d, want 429", res.StatusCode)
		}
		if res.Error == nil || !res.Retryable || !res.HasRetryAfter || res.RetryAfter != 3*time.Second {
			t.Fatalf("got Error=%v Retryable=%v HasRetryAfter=%v RetryAfter=%v; want err, true, true, 3s",
				res.Error, res.Retryable, res.HasRetryAfter, res.RetryAfter)
		}
	})

	t.Run("503 Retry-After 0 sets HasRetryAfter true", func(t *testing.T) {
		res := f.Fetch(context.Background(), ts.URL+"/503-zero")
		if res.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("StatusCode = %d, want 503", res.StatusCode)
		}
		if res.Error == nil || !res.Retryable || !res.HasRetryAfter || res.RetryAfter != 0 {
			t.Fatalf("got Error=%v Retryable=%v HasRetryAfter=%v RetryAfter=%v; want err, true, true, 0",
				res.Error, res.Retryable, res.HasRetryAfter, res.RetryAfter)
		}
	})

	t.Run("429 HTTP-date +65s exceeds 60s accounting for 1s truncation", func(t *testing.T) {
		res := f.Fetch(context.Background(), ts.URL+"/429-http-date")
		if res.StatusCode != http.StatusTooManyRequests {
			t.Fatalf("StatusCode = %d, want 429", res.StatusCode)
		}
		if res.Error == nil || !res.Retryable || !res.HasRetryAfter || res.RetryAfter <= 60*time.Second {
			t.Fatalf("got Error=%v Retryable=%v HasRetryAfter=%v RetryAfter=%v; want err, true, true, >60s",
				res.Error, res.Retryable, res.HasRetryAfter, res.RetryAfter)
		}
	})

	t.Run("503 without Retry-After leaves HasRetryAfter false", func(t *testing.T) {
		res := f.Fetch(context.Background(), ts.URL+"/503-no-header")
		if res.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("StatusCode = %d, want 503", res.StatusCode)
		}
		if res.Error == nil || !res.Retryable || res.HasRetryAfter || res.RetryAfter != 0 {
			t.Fatalf("got Error=%v Retryable=%v HasRetryAfter=%v RetryAfter=%v; want err, true, false, 0",
				res.Error, res.Retryable, res.HasRetryAfter, res.RetryAfter)
		}
	})

	t.Run("404 does not parse Retry-After or mark Retryable", func(t *testing.T) {
		res := f.Fetch(context.Background(), ts.URL+"/404-with-header")
		if res.StatusCode != http.StatusNotFound {
			t.Fatalf("StatusCode = %d, want 404", res.StatusCode)
		}
		if res.Error == nil || res.Retryable || res.HasRetryAfter || res.RetryAfter != 0 {
			t.Fatalf("got Error=%v Retryable=%v HasRetryAfter=%v RetryAfter=%v; want err, false, false, 0",
				res.Error, res.Retryable, res.HasRetryAfter, res.RetryAfter)
		}
	})
}

func TestFetcher_TransientNetworkAndTimeoutClassification(t *testing.T) {
	t.Run("per-request http.Client.Timeout is retryable without wrapping context.DeadlineExceeded", func(t *testing.T) {
		done := make(chan struct{})
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-done:
			case <-time.After(2 * time.Second):
			}
		}))
		defer ts.Close()
		defer close(done)

		f := New(Config{
			Timeout:    60 * time.Millisecond,
			AllowLocal: true,
		})

		res := f.Fetch(context.Background(), ts.URL)
		if res.Error == nil {
			t.Fatal("expected timeout error, got nil")
		}
		if !res.Retryable {
			t.Errorf("expected Retryable = true on per-request Client.Timeout, got false (err=%v)", res.Error)
		}
		if errors.Is(res.Error, context.DeadlineExceeded) {
			t.Errorf("expected Client.Timeout error not to wrap context.DeadlineExceeded, got %v", res.Error)
		}
	})

	t.Run("mid-body http.Client.Timeout is retryable without wrapping context.DeadlineExceeded", func(t *testing.T) {
		done := make(chan struct{})
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(http.StatusOK)
			_, _ = fmt.Fprint(w, "<html><body>partial")
			if fl, ok := w.(http.Flusher); ok {
				fl.Flush()
			}
			select {
			case <-r.Context().Done():
			case <-done:
			case <-time.After(2 * time.Second):
			}
		}))
		defer ts.Close()
		defer close(done)

		f := New(Config{
			Timeout:    60 * time.Millisecond,
			AllowLocal: true,
		})

		res := f.Fetch(context.Background(), ts.URL)
		if res.Error == nil {
			t.Fatal("expected mid-body timeout error, got nil")
		}
		if !res.Retryable {
			t.Errorf("expected Retryable = true on mid-body Client.Timeout, got false (err=%v)", res.Error)
		}
		if errors.Is(res.Error, context.DeadlineExceeded) {
			t.Errorf("expected mid-body Client.Timeout error not to wrap context.DeadlineExceeded, got %v", res.Error)
		}
	})

	t.Run("mid-body connection close / unexpected EOF is retryable", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hj, ok := w.(http.Hijacker)
			if !ok {
				t.Errorf("ResponseWriter does not implement http.Hijacker")
				return
			}
			conn, buf, err := hj.Hijack()
			if err != nil {
				t.Errorf("Hijack failed: %v", err)
				return
			}
			defer conn.Close()

			_, _ = buf.WriteString("HTTP/1.1 200 OK\r\nContent-Type: text/html\r\nContent-Length: 1024\r\n\r\n<html>partial")
			_ = buf.Flush()
		}))
		defer ts.Close()

		f := New(Config{
			Timeout:    2 * time.Second,
			AllowLocal: true,
		})

		res := f.Fetch(context.Background(), ts.URL)
		if res.Error == nil {
			t.Fatal("expected EOF error on abrupt mid-body connection close, got nil")
		}
		if !errors.Is(res.Error, io.ErrUnexpectedEOF) && !errors.Is(res.Error, io.EOF) {
			t.Errorf("expected io.ErrUnexpectedEOF or io.EOF, got %v", res.Error)
		}
		if !res.Retryable {
			t.Errorf("expected Retryable = true on mid-body EOF, got false (err=%v)", res.Error)
		}
	})

	t.Run("parent context.Canceled returns non-retryable context.Canceled", func(t *testing.T) {
		started := make(chan struct{})
		done := make(chan struct{})
		var once sync.Once
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			once.Do(func() { close(started) })
			select {
			case <-r.Context().Done():
			case <-done:
			case <-time.After(2 * time.Second):
			}
		}))
		defer ts.Close()
		defer close(done)

		f := New(Config{
			Timeout:    2 * time.Second,
			AllowLocal: true,
		})

		ctx, cancel := context.WithCancel(context.Background())
		resCh := make(chan FetchResult, 1)
		go func() {
			resCh <- f.Fetch(ctx, ts.URL)
		}()

		<-started
		cancel()

		res := <-resCh
		if res.Error == nil {
			t.Fatal("expected context.Canceled error, got nil")
		}
		if res.Retryable {
			t.Errorf("expected Retryable = false when parent ctx canceled, got true (err=%v)", res.Error)
		}
		if !errors.Is(res.Error, context.Canceled) {
			t.Errorf("expected errors.Is(res.Error, context.Canceled), got %v", res.Error)
		}
	})

	t.Run("errSSRFBlocked is never retryable", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			_, _ = fmt.Fprint(w, "<html><body>Blocked</body></html>")
		}))
		defer ts.Close()

		f := New(Config{
			Timeout:    2 * time.Second,
			AllowLocal: false,
		})

		res := f.Fetch(context.Background(), ts.URL)
		if res.Error == nil {
			t.Fatal("expected SSRF block error, got nil")
		}
		if res.Retryable {
			t.Errorf("expected Retryable = false on errSSRFBlocked, got true (err=%v)", res.Error)
		}
		if !errors.Is(res.Error, errSSRFBlocked) {
			t.Errorf("expected errors.Is(res.Error, errSSRFBlocked), got %v", res.Error)
		}
	})

	t.Run("errCrossDomainRedirect is never retryable", func(t *testing.T) {
		redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "https://evil.example/phish", http.StatusFound)
		}))
		defer redirector.Close()

		f := New(Config{
			Timeout:        2 * time.Second,
			AllowLocal:     true,
			SameDomainOnly: true,
		})

		res := f.Fetch(context.Background(), redirector.URL)
		if res.Error == nil {
			t.Fatal("expected cross-domain redirect error, got nil")
		}
		if res.Retryable {
			t.Errorf("expected Retryable = false on errCrossDomainRedirect, got true (err=%v)", res.Error)
		}
		if !errors.Is(res.Error, errCrossDomainRedirect) {
			t.Errorf("expected errors.Is(res.Error, errCrossDomainRedirect), got %v", res.Error)
		}
	})

	t.Run("errTooManyRedirects over 10 hops is never retryable", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hop, _ := strconv.Atoi(r.URL.Query().Get("hop"))
			http.Redirect(w, r, fmt.Sprintf("/loop?hop=%d", hop+1), http.StatusFound)
		}))
		defer ts.Close()

		f := New(Config{
			Timeout:    2 * time.Second,
			AllowLocal: true,
		})

		res := f.Fetch(context.Background(), ts.URL+"/loop?hop=0")
		if res.Error == nil {
			t.Fatal("expected too many redirects error, got nil")
		}
		if res.Retryable {
			t.Errorf("expected Retryable = false on errTooManyRedirects, got true (err=%v)", res.Error)
		}
		if !errors.Is(res.Error, errTooManyRedirects) {
			t.Errorf("expected errors.Is(res.Error, errTooManyRedirects), got %v", res.Error)
		}
	})

	t.Run("invalid URLs and schemes are never retryable", func(t *testing.T) {
		f := New(Config{
			Timeout:    2 * time.Second,
			AllowLocal: true,
		})

		for _, badURL := range []string{"http://[::1", "ftp://example.com/file", "http:///missing-host"} {
			res := f.Fetch(context.Background(), badURL)
			if res.Error == nil {
				t.Fatalf("expected error for %q, got nil", badURL)
			}
			if res.Retryable {
				t.Errorf("expected Retryable = false for %q, got true (err=%v)", badURL, res.Error)
			}
		}
	})
}

