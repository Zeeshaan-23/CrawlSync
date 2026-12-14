package fetcher

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}

func TestRobotsCache_Tracer(t *testing.T) {
	t.Run("concurrent checks coalesce and enforce rules query and delay", func(t *testing.T) {
		var robotsGets atomic.Int32
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/robots.txt" {
				t.Errorf("unexpected path requested: %s", r.URL.Path)
				w.WriteHeader(http.StatusNotFound)
				return
			}
			robotsGets.Add(1)
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			_, _ = fmt.Fprint(w, "User-agent: *\nCrawl-delay: 5\nAllow: /allowed\nDisallow: /private/\nDisallow: /search?page=2\n")
		}))
		defer ts.Close()

		f := New(Config{
			Timeout:    2 * time.Second,
			AllowLocal: true,
		})
		rc := NewRobotsCache(RobotsConfig{
			Timeout:    2 * time.Second,
			AllowLocal: true,
			Transport:  f.Transport(),
		})
		defer rc.Close()

		paths := []string{
			"/allowed",
			"/private/page",
			"/search?page=2",
			"/search?page=1",
		}

		results := make([]RobotsDecision, len(paths))
		errs := make([]error, len(paths))
		var wg sync.WaitGroup
		start := make(chan struct{})

		for i, p := range paths {
			wg.Add(1)
			go func(idx int, path string) {
				defer wg.Done()
				<-start
				results[idx], errs[idx] = rc.Check(context.Background(), ts.URL+path)
			}(i, p)
		}
		close(start)
		wg.Wait()

		for i, err := range errs {
			if err != nil {
				t.Fatalf("path %s returned unexpected error: %v", paths[i], err)
			}
		}

		if got := robotsGets.Load(); got != 1 {
			t.Fatalf("expected exactly 1 GET /robots.txt, got %d", got)
		}

		if !results[0].Allowed {
			t.Errorf("expected /allowed to be allowed, got %+v", results[0])
		}
		if results[0].CrawlDelay != 5*time.Second {
			t.Errorf("/allowed CrawlDelay = %v, want 5s", results[0].CrawlDelay)
		}
		if results[1].Allowed {
			t.Errorf("expected /private/page to be disallowed, got %+v", results[1])
		}
		if results[2].Allowed {
			t.Errorf("expected /search?page=2 to be disallowed via RequestURI(), got %+v", results[2])
		}
		if !results[3].Allowed {
			t.Errorf("expected /search?page=1 to be allowed, got %+v", results[3])
		}
	})

	t.Run("crawl delay 60s clamps to MaxCrawlDelay 30s", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/plain")
			_, _ = fmt.Fprint(w, "User-agent: *\nCrawl-delay: 60\nAllow: /\n")
		}))
		defer ts.Close()

		rc := NewRobotsCache(RobotsConfig{
			Timeout:    2 * time.Second,
			AllowLocal: true,
		})
		defer rc.Close()

		dec, err := rc.Check(context.Background(), ts.URL+"/ok")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !dec.Allowed {
			t.Fatalf("expected /ok to be allowed, got %+v", dec)
		}
		if dec.CrawlDelay != MaxCrawlDelay {
			t.Fatalf("CrawlDelay = %v, want %v", dec.CrawlDelay, MaxCrawlDelay)
		}
	})
}

func TestRobotsCache_Singleflight(t *testing.T) {
	t.Run("20 concurrent callers coalesce and one caller cancel does not abort flight", func(t *testing.T) {
		var robotsGets atomic.Int32
		handlerStarted := make(chan struct{})
		releaseHandler := make(chan struct{})

		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if robotsGets.Add(1) == 1 {
				close(handlerStarted)
			}
			<-releaseHandler
			w.Header().Set("Content-Type", "text/plain")
			_, _ = fmt.Fprint(w, "User-agent: *\nDisallow: /blocked\n")
		}))
		defer ts.Close()

		rc := NewRobotsCache(RobotsConfig{
			Timeout:    2 * time.Second,
			AllowLocal: true,
		})
		defer rc.Close()

		const totalCallers = 20
		decisions := make([]RobotsDecision, totalCallers)
		errs := make([]error, totalCallers)

		cancelCtx, cancelFirst := context.WithCancel(context.Background())

		var wg sync.WaitGroup
		for i := 0; i < totalCallers; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				ctx := context.Background()
				if idx == 0 {
					ctx = cancelCtx
				}
				path := fmt.Sprintf("/page-%d", idx)
				if idx == 1 {
					path = "/blocked"
				}
				decisions[idx], errs[idx] = rc.Check(ctx, ts.URL+path)
			}(i)
		}

		<-handlerStarted
		// Give remaining goroutines a brief moment to join the in-flight DoChan call
		time.Sleep(25 * time.Millisecond)
		cancelFirst()
		// Cancel caller 0 while server is still blocked, then release origin response
		time.Sleep(20 * time.Millisecond)
		close(releaseHandler)
		wg.Wait()

		if got := robotsGets.Load(); got != 1 {
			t.Fatalf("expected 1 coalesced GET /robots.txt, got %d", got)
		}
		if !errors.Is(errs[0], context.Canceled) {
			t.Errorf("caller 0 error = %v, want context.Canceled", errs[0])
		}
		for i := 1; i < totalCallers; i++ {
			if errs[i] != nil {
				t.Fatalf("caller %d failed unexpectedly: %v", i, errs[i])
			}
			wantAllowed := i != 1
			if decisions[i].Allowed != wantAllowed {
				t.Errorf("caller %d Allowed = %v, want %v", i, decisions[i].Allowed, wantAllowed)
			}
		}
	})

	t.Run("default port :80 and :443 equivalence coalesces in singleflight", func(t *testing.T) {
		var requests atomic.Int32
		gate := make(chan struct{})
		started := make(chan struct{})

		rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
			n := requests.Add(1)
			if n == 1 {
				close(started)
				<-gate
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader("User-agent: *\nDisallow: /secret\n")),
				Request:    req,
			}, nil
		})

		rc := NewRobotsCache(RobotsConfig{
			Timeout:    2 * time.Second,
			AllowLocal: false,
			Transport:  rt,
		})
		defer rc.Close()

		urls := []string{
			"http://example.com:80/open",
			"HTTP://EXAMPLE.COM/secret",
			"http://user:pass@example.com:80/other",
			"http://example.com/another",
		}
		var wg sync.WaitGroup
		decs := make([]RobotsDecision, len(urls))
		errs := make([]error, len(urls))
		for i, u := range urls {
			wg.Add(1)
			go func(idx int, raw string) {
				defer wg.Done()
				decs[idx], errs[idx] = rc.Check(context.Background(), raw)
			}(i, u)
		}
		<-started
		time.Sleep(20 * time.Millisecond)
		close(gate)
		wg.Wait()

		if got := requests.Load(); got != 1 {
			t.Fatalf("expected 1 GET /robots.txt for :80/no-port equivalence, got %d", got)
		}
		for i, err := range errs {
			if err != nil {
				t.Fatalf("url %s failed: %v", urls[i], err)
			}
		}
		if !decs[0].Allowed || decs[1].Allowed || !decs[2].Allowed || !decs[3].Allowed {
			t.Errorf("unexpected decisions across equivalent URLs: %+v", decs)
		}

		// Verify https :443 equivalence is isolated from http :80
		dHTTPS1, err := rc.Check(context.Background(), "https://example.com:443/open")
		if err != nil || !dHTTPS1.Allowed {
			t.Fatalf("https :443 check failed: dec=%+v err=%v", dHTTPS1, err)
		}
		dHTTPS2, err := rc.Check(context.Background(), "https://example.com/secret")
		if err != nil || dHTTPS2.Allowed || !dHTTPS2.Cached {
			t.Fatalf("https cached check failed: dec=%+v err=%v", dHTTPS2, err)
		}
		if got := requests.Load(); got != 2 {
			t.Fatalf("expected exactly 2 total fetches (1 http, 1 https), got %d", got)
		}
	})

	t.Run("Close immediately cancels in-flight origin fetch", func(t *testing.T) {
		inHandler := make(chan struct{})
		handlerExited := make(chan struct{})

		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			close(inHandler)
			<-r.Context().Done()
			close(handlerExited)
		}))
		defer ts.Close()

		rc := NewRobotsCache(RobotsConfig{
			Timeout:    5 * time.Second,
			AllowLocal: true,
		})

		errCh := make(chan error, 1)
		go func() {
			_, err := rc.Check(context.Background(), ts.URL+"/wait")
			errCh <- err
		}()

		<-inHandler
		rc.Close()

		select {
		case err := <-errCh:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("expected context.Canceled after Close(), got %v", err)
			}
		case <-time.After(1 * time.Second):
			t.Fatal("RobotsCache.Check did not return promptly after Close()")
		}

		select {
		case <-handlerExited:
		case <-time.After(1 * time.Second):
			t.Fatal("server handler context was not canceled promptly by Close()")
		}
	})
}

func TestRobotsCache_TTLExpiration(t *testing.T) {
	t.Run("2xx positive TTL expires strictly at TTL", func(t *testing.T) {
		var gets atomic.Int32
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gets.Add(1)
			w.Header().Set("Content-Type", "text/plain")
			_, _ = fmt.Fprint(w, "User-agent: *\nDisallow: /private\n")
		}))
		defer ts.Close()

		var clockMu sync.Mutex
		now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
		rc := NewRobotsCache(RobotsConfig{
			Timeout:    2 * time.Second,
			AllowLocal: true,
			Now: func() time.Time {
				clockMu.Lock()
				defer clockMu.Unlock()
				return now
			},
		})
		defer rc.Close()

		advance := func(d time.Duration) {
			clockMu.Lock()
			now = now.Add(d)
			clockMu.Unlock()
		}

		dec, err := rc.Check(context.Background(), ts.URL+"/ok")
		if err != nil || !dec.Allowed || dec.Cached {
			t.Fatalf("initial check unexpected: dec=%+v err=%v", dec, err)
		}
		if gets.Load() != 1 {
			t.Fatalf("gets = %d, want 1", gets.Load())
		}

		// TTL - 1ns should remain cached
		advance(DefaultRobotsTTL - time.Nanosecond)
		dec, err = rc.Check(context.Background(), ts.URL+"/ok")
		if err != nil || !dec.Allowed || !dec.Cached {
			t.Fatalf("check at TTL-1ns unexpected: dec=%+v err=%v", dec, err)
		}
		if gets.Load() != 1 {
			t.Fatalf("expected cache hit at TTL-1ns, got %d fetches", gets.Load())
		}

		// Exact TTL boundary (!now.Before(expiresAt)) must trigger re-fetch
		advance(time.Nanosecond)
		dec, err = rc.Check(context.Background(), ts.URL+"/ok")
		if err != nil || !dec.Allowed || dec.Cached {
			t.Fatalf("check at exact TTL unexpected: dec=%+v err=%v", dec, err)
		}
		if gets.Load() != 2 {
			t.Fatalf("expected re-fetch at TTL, got %d fetches", gets.Load())
		}
	})

	t.Run("4xx positive TTL and 5xx/timeout NegativeTTL", func(t *testing.T) {
		var status atomic.Int32
		status.Store(http.StatusNotFound)
		var gets atomic.Int32
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gets.Add(1)
			code := int(status.Load())
			w.WriteHeader(code)
			if code == http.StatusOK {
				_, _ = fmt.Fprint(w, "User-agent: *\nAllow: /\n")
			}
		}))
		defer ts.Close()

		var clockMu sync.Mutex
		now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
		rc := NewRobotsCache(RobotsConfig{
			Timeout:    2 * time.Second,
			AllowLocal: true,
			Now: func() time.Time {
				clockMu.Lock()
				defer clockMu.Unlock()
				return now
			},
		})
		defer rc.Close()

		advance := func(d time.Duration) {
			clockMu.Lock()
			now = now.Add(d)
			clockMu.Unlock()
		}

		// 404 cached for DefaultRobotsTTL (24h)
		dec, err := rc.Check(context.Background(), ts.URL+"/page")
		if err != nil || !dec.Allowed || dec.Cached {
			t.Fatalf("404 initial check unexpected: dec=%+v err=%v", dec, err)
		}
		advance(DefaultRobotsTTL - time.Nanosecond)
		dec, err = rc.Check(context.Background(), ts.URL+"/page")
		if err != nil || !dec.Allowed || !dec.Cached || gets.Load() != 1 {
			t.Fatalf("404 check at TTL-1ns unexpected: dec=%+v err=%v gets=%d", dec, err, gets.Load())
		}

		// Expire 404 and switch server to 503 -> NegativeTTL (5m) fail-closed
		status.Store(http.StatusServiceUnavailable)
		advance(time.Nanosecond)
		dec, err = rc.Check(context.Background(), ts.URL+"/page")
		if err != nil || dec.Allowed || dec.Cached || gets.Load() != 2 {
			t.Fatalf("503 initial check unexpected: dec=%+v err=%v gets=%d", dec, err, gets.Load())
		}

		// Still cached fail-closed at NegativeTTL - 1ns
		advance(DefaultRobotsNegativeTTL - time.Nanosecond)
		dec, err = rc.Check(context.Background(), ts.URL+"/page")
		if err != nil || dec.Allowed || !dec.Cached || gets.Load() != 2 {
			t.Fatalf("503 check at NegativeTTL-1ns unexpected: dec=%+v err=%v gets=%d", dec, err, gets.Load())
		}

		// Recover server to 200 OK and expire NegativeTTL
		status.Store(http.StatusOK)
		advance(time.Nanosecond)
		dec, err = rc.Check(context.Background(), ts.URL+"/page")
		if err != nil || !dec.Allowed || dec.Cached || gets.Load() != 3 {
			t.Fatalf("recovery after NegativeTTL unexpected: dec=%+v err=%v gets=%d", dec, err, gets.Load())
		}
	})

	t.Run("timeout uses NegativeTTL 5m", func(t *testing.T) {
		var shouldHang atomic.Bool
		shouldHang.Store(true)
		var gets atomic.Int32
		release := make(chan struct{})
		defer close(release)

		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gets.Add(1)
			if shouldHang.Load() {
				select {
				case <-release:
				case <-r.Context().Done():
				}
				return
			}
			w.Header().Set("Content-Type", "text/plain")
			_, _ = fmt.Fprint(w, "User-agent: *\nAllow: /\n")
		}))
		defer ts.Close()

		var clockMu sync.Mutex
		now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
		rc := NewRobotsCache(RobotsConfig{
			Timeout:    50 * time.Millisecond,
			AllowLocal: true,
			Now: func() time.Time {
				clockMu.Lock()
				defer clockMu.Unlock()
				return now
			},
		})
		defer rc.Close()

		advance := func(d time.Duration) {
			clockMu.Lock()
			now = now.Add(d)
			clockMu.Unlock()
		}

		dec, err := rc.Check(context.Background(), ts.URL+"/page")
		if err != nil || dec.Allowed || gets.Load() != 1 {
			t.Fatalf("expected timeout fail-closed entry, dec=%+v err=%v gets=%d", dec, err, gets.Load())
		}

		advance(DefaultRobotsNegativeTTL - time.Nanosecond)
		dec, err = rc.Check(context.Background(), ts.URL+"/page")
		if err != nil || dec.Allowed || !dec.Cached || gets.Load() != 1 {
			t.Fatalf("expected cached fail-closed at NegativeTTL-1ns, dec=%+v err=%v gets=%d", dec, err, gets.Load())
		}

		shouldHang.Store(false)
		advance(time.Nanosecond)
		dec, err = rc.Check(context.Background(), ts.URL+"/page")
		if err != nil || !dec.Allowed || dec.Cached || gets.Load() != 2 {
			t.Fatalf("expected recovery after NegativeTTL timeout expiry, dec=%+v err=%v gets=%d", dec, err, gets.Load())
		}
	})
}

func TestRobotsCache_LRUEviction(t *testing.T) {
	newCountingServer := func(counter *atomic.Int32) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			counter.Add(1)
			w.Header().Set("Content-Type", "text/plain")
			_, _ = fmt.Fprint(w, "User-agent: *\nAllow: /\n")
		}))
	}

	var g1, g2, g3 atomic.Int32
	ts1 := newCountingServer(&g1)
	defer ts1.Close()
	ts2 := newCountingServer(&g2)
	defer ts2.Close()
	ts3 := newCountingServer(&g3)
	defer ts3.Close()

	rc := NewRobotsCache(RobotsConfig{
		Timeout:    2 * time.Second,
		AllowLocal: true,
		Capacity:   2,
	})
	defer rc.Close()

	// Insert host1 and host2 (fits capacity 2)
	if _, err := rc.Check(context.Background(), ts1.URL+"/a"); err != nil {
		t.Fatal(err)
	}
	if _, err := rc.Check(context.Background(), ts2.URL+"/a"); err != nil {
		t.Fatal(err)
	}

	// Touch host1 to promote it to MRU; host2 becomes LRU
	dec, err := rc.Check(context.Background(), ts1.URL+"/b")
	if err != nil || !dec.Cached {
		t.Fatalf("expected host1 cache hit, got dec=%+v err=%v", dec, err)
	}

	// Insert host3 -> must evict host2, keeping host1 and host3
	if _, err := rc.Check(context.Background(), ts3.URL+"/a"); err != nil {
		t.Fatal(err)
	}

	// host1 must still be cached
	dec1, err := rc.Check(context.Background(), ts1.URL+"/c")
	if err != nil || !dec1.Cached || g1.Load() != 1 {
		t.Fatalf("expected host1 to remain cached, dec=%+v err=%v gets=%d", dec1, err, g1.Load())
	}

	// host3 must still be cached
	dec3, err := rc.Check(context.Background(), ts3.URL+"/b")
	if err != nil || !dec3.Cached || g3.Load() != 1 {
		t.Fatalf("expected host3 to remain cached, dec=%+v err=%v gets=%d", dec3, err, g3.Load())
	}

	// host2 was evicted and must re-fetch
	dec2, err := rc.Check(context.Background(), ts2.URL+"/b")
	if err != nil || dec2.Cached || g2.Load() != 2 {
		t.Fatalf("expected host2 to be evicted and re-fetched, dec=%+v err=%v gets=%d", dec2, err, g2.Load())
	}
}

func TestRobotsCache_BodyCap500KiB(t *testing.T) {
	t.Run("exact 512000-byte body parses intact", func(t *testing.T) {
		header := "User-agent: *\n"
		tail := "Disallow: /secret-end" // no trailing newline; ends right at byte 512000
		padLen := int(DefaultRobotsMaxBodySize) - len(header) - len(tail)
		commentLine := "#" + strings.Repeat("x", 998) + "\n" // 1000 bytes
		padding := strings.Repeat(commentLine, padLen/len(commentLine))
		if rem := padLen - len(padding); rem > 0 {
			if rem == 1 {
				padding += "\n"
			} else {
				padding += "#" + strings.Repeat("x", rem-2) + "\n"
			}
		}
		body := header + padding + tail
		if int64(len(body)) != DefaultRobotsMaxBodySize {
			t.Fatalf("constructed body len = %d, want %d", len(body), DefaultRobotsMaxBodySize)
		}

		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte(body))
		}))
		defer ts.Close()

		rc := NewRobotsCache(RobotsConfig{Timeout: 2 * time.Second, AllowLocal: true})
		defer rc.Close()

		decSecret, err := rc.Check(context.Background(), ts.URL+"/secret-end")
		if err != nil || decSecret.Allowed {
			t.Fatalf("expected /secret-end at exact 500 KiB boundary to be disallowed, dec=%+v err=%v", decSecret, err)
		}
		decOpen, err := rc.Check(context.Background(), ts.URL+"/open")
		if err != nil || !decOpen.Allowed {
			t.Fatalf("expected /open to be allowed, dec=%+v err=%v", decOpen, err)
		}
	})

	t.Run("over-500KiB trims back to final newline so partial line does not block /sections", func(t *testing.T) {
		header := "User-agent: *\nDisallow: /always-blocked\n"
		splitPrefix := "Disallow: /se" // 13 bytes before the 512000 boundary -> cuts inside "Disallow: /secret-admin"
		padLen := int(DefaultRobotsMaxBodySize) - len(header) - len(splitPrefix)
		commentLine := "#" + strings.Repeat("y", 998) + "\n"
		padding := strings.Repeat(commentLine, padLen/len(commentLine))
		if rem := padLen - len(padding); rem > 0 {
			if rem == 1 {
				padding += "\n"
			} else {
				padding += "#" + strings.Repeat("y", rem-2) + "\n"
			}
		}
		body := header + padding + "Disallow: /secret-admin\nDisallow: /after-cap\n"
		if int64(len(body)) <= DefaultRobotsMaxBodySize {
			t.Fatalf("expected body > 512000 bytes, got %d", len(body))
		}
		if !strings.HasSuffix(body[:DefaultRobotsMaxBodySize], splitPrefix) {
			t.Fatalf("expected 512000-byte boundary to cut inside %q", "Disallow: /secret-admin")
		}

		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte(body))
		}))
		defer ts.Close()

		rc := NewRobotsCache(RobotsConfig{Timeout: 2 * time.Second, AllowLocal: true})
		defer rc.Close()

		decAlways, err := rc.Check(context.Background(), ts.URL+"/always-blocked")
		if err != nil || decAlways.Allowed {
			t.Fatalf("expected prior complete rule /always-blocked to be disallowed, dec=%+v err=%v", decAlways, err)
		}
		decSections, err := rc.Check(context.Background(), ts.URL+"/sections")
		if err != nil || !decSections.Allowed {
			t.Fatalf("expected /sections to stay allowed when Disallow: /secret-admin spans 500 KiB cutoff, dec=%+v err=%v", decSections, err)
		}
		decAfter, err := rc.Check(context.Background(), ts.URL+"/after-cap")
		if err != nil || !decAfter.Allowed {
			t.Fatalf("expected /after-cap beyond 500 KiB to be allowed, dec=%+v err=%v", decAfter, err)
		}
	})

	t.Run("single-line >500KiB without newline falls back cleanly", func(t *testing.T) {
		body := "Disallow: /" + strings.Repeat("a", int(DefaultRobotsMaxBodySize)+100)
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte(body))
		}))
		defer ts.Close()

		rc := NewRobotsCache(RobotsConfig{Timeout: 2 * time.Second, AllowLocal: true})
		defer rc.Close()

		dec, err := rc.Check(context.Background(), ts.URL+"/anything")
		if err != nil || !dec.Allowed {
			t.Fatalf("expected single-line >500KiB without newline to fall back cleanly to allow-all, dec=%+v err=%v", dec, err)
		}
	})
}

func TestRobotsCache_SSRFAndRedirects(t *testing.T) {
	t.Run("AllowLocal false disables HTTP_PROXY and blocks local dial with errSSRFBlocked", func(t *testing.T) {
		var proxyHits atomic.Int32
		proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			proxyHits.Add(1)
			_, _ = fmt.Fprint(w, "User-agent: *\nAllow: /\n")
		}))
		defer proxy.Close()

		t.Setenv("HTTP_PROXY", proxy.URL)
		t.Setenv("HTTPS_PROXY", proxy.URL)

		target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = fmt.Fprint(w, "User-agent: *\nAllow: /\n")
		}))
		defer target.Close()

		rc := NewRobotsCache(RobotsConfig{
			Timeout:    2 * time.Second,
			AllowLocal: false,
		})
		defer rc.Close()

		tr, ok := rc.client.Transport.(*http.Transport)
		if !ok {
			t.Fatalf("expected *http.Transport, got %T", rc.client.Transport)
		}
		if tr.Proxy != nil {
			t.Fatal("expected Transport.Proxy to be nil when AllowLocal is false")
		}

		dec, err := rc.Check(context.Background(), target.URL+"/page")
		if !errors.Is(err, errSSRFBlocked) {
			t.Fatalf("expected errSSRFBlocked, got dec=%+v err=%v", dec, err)
		}
		if dec.Allowed {
			t.Fatal("SSRF blocked request must never allow-all")
		}
		if proxyHits.Load() != 0 {
			t.Fatalf("expected proxy hits == 0, got %d", proxyHits.Load())
		}
	})

	t.Run("redirects to SSRF targets fail closed without caching", func(t *testing.T) {
		targets := []struct {
			name     string
			location string
		}{
			{name: "IPv4 loopback", location: "http://127.0.0.1/robots.txt"},
			{name: "localhost", location: "http://localhost/robots.txt"},
			{name: "dot local", location: "http://printer.local/robots.txt"},
			{name: "link-local metadata", location: "http://169.254.169.254/latest/meta-data/"},
			{name: "unsupported ftp scheme", location: "ftp://example.com/robots.txt"},
			{name: "unresolvable DNS", location: "http://nonexistent.invalid.test/robots.txt"},
		}

		for _, tc := range targets {
			t.Run(tc.name, func(t *testing.T) {
				var attempt atomic.Int32
				rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
					n := attempt.Add(1)
					if n == 1 {
						hdr := make(http.Header)
						hdr.Set("Location", tc.location)
						return &http.Response{
							StatusCode: http.StatusFound,
							Header:     hdr,
							Body:       io.NopCloser(strings.NewReader("")),
							Request:    req,
						}, nil
					}
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     make(http.Header),
						Body:       io.NopCloser(strings.NewReader("User-agent: *\nDisallow: /blocked\n")),
						Request:    req,
					}, nil
				})

				rc := NewRobotsCache(RobotsConfig{
					Timeout:    2 * time.Second,
					AllowLocal: false,
					Transport:  rt,
				})
				defer rc.Close()

				dec, err := rc.Check(context.Background(), "https://public.example.com/blocked")
				if !errors.Is(err, errSSRFBlocked) {
					t.Fatalf("expected errSSRFBlocked for redirect to %s, got dec=%+v err=%v", tc.location, dec, err)
				}
				if dec.Allowed {
					t.Fatalf("redirect SSRF to %s must not allow", tc.location)
				}

				// Confirm SSRF error was NOT cached (2nd attempt hits origin again)
				dec2, err2 := rc.Check(context.Background(), "https://public.example.com/blocked")
				if err2 != nil || dec2.Allowed || dec2.Cached {
					t.Fatalf("expected uncached 2nd attempt after SSRF error, got dec=%+v err=%v", dec2, err2)
				}
				if attempt.Load() != 2 {
					t.Fatalf("expected 2 origin attempts (SSRF not cached), got %d", attempt.Load())
				}
			})
		}
	})

	t.Run("cross-host redirects up to 5 hops succeed and 6th redirect becomes allow-all", func(t *testing.T) {
		var leafHits atomic.Int32
		leafOK := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			leafHits.Add(1)
			w.Header().Set("Content-Type", "text/plain")
			_, _ = fmt.Fprint(w, "User-agent: *\nDisallow: /secret\n")
		}))
		defer leafOK.Close()

		buildChain := func(hops int, finalURL string) []*httptest.Server {
			servers := make([]*httptest.Server, hops)
			nextURL := finalURL
			for i := hops - 1; i >= 0; i-- {
				target := nextURL
				// Alternate hostnames localhost vs 127.0.0.1 to exercise cross-host hops
				if i%2 == 0 {
					target = strings.Replace(target, "http://127.0.0.1:", "http://localhost:", 1)
				}
				s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					http.Redirect(w, r, target, http.StatusFound)
				}))
				servers[i] = s
				nextURL = s.URL + "/robots.txt"
			}
			return servers
		}

		// 5 redirects -> succeeds
		chain5 := buildChain(5, leafOK.URL+"/robots.txt")
		defer func() {
			for _, s := range chain5 {
				s.Close()
			}
		}()

		rc := NewRobotsCache(RobotsConfig{Timeout: 2 * time.Second, AllowLocal: true})
		defer rc.Close()

		decSecret, err := rc.Check(context.Background(), chain5[0].URL+"/secret")
		if err != nil || decSecret.Allowed {
			t.Fatalf("5-hop redirect should enforce leaf Disallow /secret, dec=%+v err=%v", decSecret, err)
		}
		decOK, err := rc.Check(context.Background(), chain5[0].URL+"/open")
		if err != nil || !decOK.Allowed || !decOK.Cached {
			t.Fatalf("5-hop cached check for /open unexpected: dec=%+v err=%v", decOK, err)
		}
		if leafHits.Load() != 1 {
			t.Fatalf("leafHits = %d, want 1", leafHits.Load())
		}

		// 6 redirects -> stops on 6th hop and maps to allow-all cached for positive TTL
		var hop6Hits atomic.Int32
		leafBlocked := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hop6Hits.Add(1)
			_, _ = fmt.Fprint(w, "User-agent: *\nDisallow: /\n")
		}))
		defer leafBlocked.Close()

		chain6 := buildChain(6, leafBlocked.URL+"/robots.txt")
		defer func() {
			for _, s := range chain6 {
				s.Close()
			}
		}()

		decTooMany, err := rc.Check(context.Background(), chain6[0].URL+"/anything")
		if err != nil || !decTooMany.Allowed {
			t.Fatalf("6th redirect should stop as allow-all, dec=%+v err=%v", decTooMany, err)
		}
		if hop6Hits.Load() != 0 {
			t.Fatalf("expected 6th redirect target never to be fetched, got %d hits", hop6Hits.Load())
		}
		decTooManyCached, err := rc.Check(context.Background(), chain6[0].URL+"/other")
		if err != nil || !decTooManyCached.Allowed || !decTooManyCached.Cached {
			t.Fatalf("expected >5-redirect allow-all to be cached, dec=%+v err=%v", decTooManyCached, err)
		}
	})
}

func TestRobotsCache_StatusAndPathRules(t *testing.T) {
	t.Run("2xx longest match user-agent specificity query empty and scheme isolation", func(t *testing.T) {
		rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
			var body string
			switch req.URL.Scheme + "://" + req.URL.Host {
			case "http://rules.example":
				body = strings.Join([]string{
					"User-agent: *",
					"Disallow: /all-only",
					"Disallow: /dir/",
					"Allow: /dir/public/",
					"Disallow: /items?page=2",
					"",
					"User-agent: CrawlSync",
					"Disallow: /dir/",
					"Allow: /dir/public/",
					"Disallow: /items?page=2",
					"Disallow: /agent-only",
				}, "\n")
			case "https://rules.example":
				body = "User-agent: *\nDisallow: /https-only\n"
			case "http://empty.example":
				body = ""
			case "http://emptydisallow.example":
				body = "User-agent: *\nDisallow:\n"
			default:
				return &http.Response{
					StatusCode: http.StatusNotFound,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader("")),
					Request:    req,
				}, nil
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(body)),
				Request:    req,
			}, nil
		})

		rc := NewRobotsCache(RobotsConfig{
			Timeout:   2 * time.Second,
			UserAgent: "CrawlSync/1.0",
			Transport: rt,
		})
		defer rc.Close()

		cases := []struct {
			url  string
			want bool
		}{
			{"http://rules.example/dir/secret", false},
			{"http://rules.example/dir/public/file.html", true},
			{"http://rules.example/items?page=2", false},
			{"http://rules.example/items?page=1", true},
			{"http://rules.example/all-only", true},    // CrawlSync group overrides * group
			{"http://rules.example/agent-only", false}, // CrawlSync specific group applies
			{"http://rules.example/https-only", true},  // http isolated from https
			{"https://rules.example/https-only", false},
			{"https://rules.example/agent-only", true},
			{"http://empty.example/anything", true},
			{"http://emptydisallow.example/anything", true},
		}

		for _, tc := range cases {
			dec, err := rc.Check(context.Background(), tc.url)
			if err != nil {
				t.Fatalf("Check(%s) failed: %v", tc.url, err)
			}
			if dec.Allowed != tc.want {
				t.Errorf("Check(%s).Allowed = %v, want %v (reason=%q)", tc.url, dec.Allowed, tc.want, dec.Reason)
			}
		}
	})

	t.Run("status matrix 4xx 3xx malformed-2xx 5xx", func(t *testing.T) {
		tests := []struct {
			name        string
			statusCode  int
			body        string
			wantAllowed bool
		}{
			{name: "400 Bad Request", statusCode: http.StatusBadRequest, wantAllowed: true},
			{name: "401 Unauthorized", statusCode: http.StatusUnauthorized, wantAllowed: true},
			{name: "403 Forbidden", statusCode: http.StatusForbidden, wantAllowed: true},
			{name: "404 Not Found", statusCode: http.StatusNotFound, wantAllowed: true},
			{name: "410 Gone", statusCode: http.StatusGone, wantAllowed: true},
			{name: "300 non-redirect fallback", statusCode: http.StatusMultipleChoices, wantAllowed: true},
			{name: "200 malformed ParseError orphan rule", statusCode: http.StatusOK, body: "Disallow: /admin\n", wantAllowed: true},
			{name: "200 malformed ParseError bad delay", statusCode: http.StatusOK, body: "User-agent: *\nCrawl-delay: nope\nDisallow: /admin\n", wantAllowed: true},
			{name: "500 Internal Server Error", statusCode: http.StatusInternalServerError, wantAllowed: false},
			{name: "503 Service Unavailable", statusCode: http.StatusServiceUnavailable, wantAllowed: false},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.WriteHeader(tc.statusCode)
					_, _ = fmt.Fprint(w, tc.body)
				}))
				defer ts.Close()

				rc := NewRobotsCache(RobotsConfig{Timeout: 2 * time.Second, AllowLocal: true})
				defer rc.Close()

				dec, err := rc.Check(context.Background(), ts.URL+"/admin")
				if err != nil {
					t.Fatalf("unexpected error for status %d: %v", tc.statusCode, err)
				}
				if dec.Allowed != tc.wantAllowed {
					t.Fatalf("status %d Allowed = %v, want %v (reason=%q)", tc.statusCode, dec.Allowed, tc.wantAllowed, dec.Reason)
				}
			})
		}
	})

	t.Run("HTTP client timeout fails closed without wrapping context.DeadlineExceeded", func(t *testing.T) {
		var gets atomic.Int32
		release := make(chan struct{})
		defer close(release)

		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gets.Add(1)
			select {
			case <-release:
			case <-r.Context().Done():
			}
		}))
		defer ts.Close()

		rc := NewRobotsCache(RobotsConfig{
			Timeout:    60 * time.Millisecond,
			AllowLocal: true,
		})
		defer rc.Close()

		dec, err := rc.Check(context.Background(), ts.URL+"/page")
		if err != nil {
			t.Fatalf("expected fail-closed decision with nil error, got err=%v (DeadlineExceeded=%v)", err, errors.Is(err, context.DeadlineExceeded))
		}
		if dec.Allowed {
			t.Fatal("expected HTTP timeout to fail closed (Allowed == false)")
		}

		// Should be cached for NegativeTTL
		dec2, err2 := rc.Check(context.Background(), ts.URL+"/other")
		if err2 != nil || dec2.Allowed || !dec2.Cached || gets.Load() != 1 {
			t.Fatalf("expected cached fail-closed hit after timeout, dec=%+v err=%v gets=%d", dec2, err2, gets.Load())
		}
	})

	t.Run("caller context.Canceled returns verbatim without negative-caching", func(t *testing.T) {
		var gets atomic.Int32
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gets.Add(1)
			_, _ = fmt.Fprint(w, "User-agent: *\nAllow: /\n")
		}))
		defer ts.Close()

		rc := NewRobotsCache(RobotsConfig{Timeout: 2 * time.Second, AllowLocal: true})
		defer rc.Close()

		canceledCtx, cancel := context.WithCancel(context.Background())
		cancel()

		_, err := rc.Check(canceledCtx, ts.URL+"/page")
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled verbatim, got %v", err)
		}
		if gets.Load() != 0 {
			t.Fatalf("expected 0 origin fetches for already-canceled caller ctx, got %d", gets.Load())
		}

		// Subsequent live call succeeds cleanly (not negative-cached)
		dec, err := rc.Check(context.Background(), ts.URL+"/page")
		if err != nil || !dec.Allowed || dec.Cached || gets.Load() != 1 {
			t.Fatalf("expected live call after caller cancel to succeed, dec=%+v err=%v gets=%d", dec, err, gets.Load())
		}
	})
}

func TestRobotsCache_CrawlDelay(t *testing.T) {
	tests := []struct {
		name      string
		directive string
		want      time.Duration
	}{
		{name: "none", directive: "", want: 0},
		{name: "fractional 0.5s", directive: "Crawl-delay: 0.5\n", want: 500 * time.Millisecond},
		{name: "5s", directive: "Crawl-delay: 5\n", want: 5 * time.Second},
		{name: "30s exact cap", directive: "Crawl-delay: 30\n", want: 30 * time.Second},
		{name: "31s clamped to 30s", directive: "Crawl-delay: 31\n", want: MaxCrawlDelay},
		{name: "86400s clamped to 30s", directive: "Crawl-delay: 86400\n", want: MaxCrawlDelay},
		{name: "1e15 int64 overflow clamped to 30s", directive: "Crawl-delay: 1e15\n", want: MaxCrawlDelay},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/plain")
				_, _ = fmt.Fprintf(w, "User-agent: *\n%sAllow: /\n", tc.directive)
			}))
			defer ts.Close()

			rc := NewRobotsCache(RobotsConfig{Timeout: 2 * time.Second, AllowLocal: true})
			defer rc.Close()

			dec, err := rc.Check(context.Background(), ts.URL+"/page")
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !dec.Allowed {
				t.Fatalf("expected Allowed == true, got false (reason=%q)", dec.Reason)
			}
			if dec.CrawlDelay != tc.want {
				t.Fatalf("CrawlDelay = %v, want %v", dec.CrawlDelay, tc.want)
			}
		})
	}
}

