package fetcher

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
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

