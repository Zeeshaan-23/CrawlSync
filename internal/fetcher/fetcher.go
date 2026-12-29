package fetcher

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"crawlsync/internal/parser"
)

const (
	// DefaultUserAgent identifies CrawlSync requests.
	DefaultUserAgent = "CrawlSync/1.0 (academic project)"

	// DefaultTimeout is the HTTP client timeout per request.
	DefaultTimeout = 10 * time.Second

	// DefaultMaxBodySize limits HTML content to 5MB to avoid memory exhaustion (OS resource bounds).
	DefaultMaxBodySize = 5 * 1024 * 1024
)

// FetchResult holds the outcome of an HTTP fetch operation.
type FetchResult struct {
	URL           string
	StatusCode    int
	ContentType   string
	Body          []byte
	Size          int64
	Duration      time.Duration
	Error         error
	Retryable     bool
	RetryAfter    time.Duration
	HasRetryAfter bool
	CrawlDelay    time.Duration
}

var (
	// errSSRFBlocked marks errors triggered by SSRF dial or redirect security checks.
	errSSRFBlocked = errors.New("SSRF policy blocked")

	// errCrossDomainRedirect marks redirects rejected by SameDomainOnly policy.
	errCrossDomainRedirect = errors.New("cross-domain redirect blocked")

	// errTooManyRedirects marks redirect chains exceeding the maximum hop limit.
	errTooManyRedirects = errors.New("stopped after 10 redirects")
)

// Config specifies options for HTTP Fetcher.
type Config struct {
	Timeout        time.Duration
	UserAgent      string
	MaxBodySize    int64
	AllowLocal     bool   // If false, disallows localhost and private RFC-1918/link-local IPs (SSRF safety)
	SameDomainOnly bool   // If true, CheckRedirect rejects cross-domain redirects
	SeedHost       string // Initial seed hostname for SameDomainOnly redirect checks
}

// Fetcher handles HTTP downloads with timeouts, size limits, and safety restrictions.
type Fetcher struct {
	config Config
	client *http.Client
}

// New creates a new Fetcher with the given configuration.
func New(cfg Config) *Fetcher {
	if cfg.Timeout <= 0 {
		cfg.Timeout = DefaultTimeout
	}
	if cfg.UserAgent == "" {
		cfg.UserAgent = DefaultUserAgent
	}
	if cfg.MaxBodySize <= 0 {
		cfg.MaxBodySize = DefaultMaxBodySize
	}

	f := &Fetcher{
		config: cfg,
	}

	transport := newSSRFTransport(cfg.AllowLocal, cfg.Timeout)

	f.client = &http.Client{
		Transport:     transport,
		Timeout:       cfg.Timeout,
		CheckRedirect: newCheckRedirect(cfg.AllowLocal, cfg.SameDomainOnly, cfg.SeedHost, 10, errTooManyRedirects),
	}

	return f
}

// Transport returns the Fetcher's underlying HTTP RoundTripper so sibling
// components (such as RobotsCache) share identical SSRF dial and proxy guards.
func (f *Fetcher) Transport() http.RoundTripper {
	if f == nil || f.client == nil {
		return nil
	}
	return f.client.Transport
}

// newSSRFTransport builds an *http.Transport with DNS-pinned DialContext checks
// and proxy disabling when allowLocal is false.
func newSSRFTransport(allowLocal bool, timeout time.Duration) *http.Transport {
	if timeout <= 0 {
		timeout = DefaultTimeout
	}

	// Custom transport to enforce private IP / SSRF limits at network dial time.
	// OS Concept: Network dial operates across socket boundaries via the OS network stack.
	// We intercept DNS resolution and socket connection to enforce security boundaries.
	dialer := &net.Dialer{
		Timeout:   timeout,
		KeepAlive: 30 * time.Second,
	}

	var proxyFunc func(*http.Request) (*url.URL, error)
	if allowLocal {
		proxyFunc = http.ProxyFromEnvironment
	}

	return &http.Transport{
		Proxy: proxyFunc,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if !allowLocal {
				host, port, err := net.SplitHostPort(addr)
				if err != nil {
					return nil, fmt.Errorf("invalid address: %w", err)
				}

				lowerHost := strings.ToLower(host)
				if lowerHost == "" || lowerHost == "localhost" || strings.HasSuffix(lowerHost, ".local") {
					return nil, fmt.Errorf("%w: connection to disallowed host blocked: %s", errSSRFBlocked, host)
				}

				// Resolve IP addresses to inspect whether any point to private/local networks
				ips, err := net.DefaultResolver.LookupIP(ctx, "ip", host)
				if err != nil {
					return nil, fmt.Errorf("dns resolution failed for %s: %w", host, err)
				}

				for _, ip := range ips {
					if isDisallowedIP(ip) {
						return nil, fmt.Errorf("%w: connection to private/local IP blocked: %s (%s)", errSSRFBlocked, host, ip.String())
					}
				}

				// Dial using first safe IP to prevent DNS rebinding race conditions
				if len(ips) > 0 {
					addr = net.JoinHostPort(ips[0].String(), port)
				}
			}
			return dialer.DialContext(ctx, network, addr)
		},
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
}

// newCheckRedirect constructs an http.Client CheckRedirect guard enforcing max hop
// limits, scheme restrictions, optional same-domain policy, and SSRF host/IP checks.
func newCheckRedirect(allowLocal, sameDomainOnly bool, seedHost string, rejectAt int, tooManyErr error) func(*http.Request, []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		if rejectAt > 0 && len(via) >= rejectAt {
			return tooManyErr
		}

		scheme := strings.ToLower(req.URL.Scheme)
		if scheme != "http" && scheme != "https" {
			return fmt.Errorf("%w: redirect to unsupported scheme blocked: %s", errSSRFBlocked, req.URL.Scheme)
		}

		if sameDomainOnly {
			baseHost := seedHost
			if baseHost == "" && len(via) > 0 {
				baseHost = via[0].URL.Hostname()
			}
			if baseHost != "" && !parser.IsSameDomain(baseHost, req.URL.Hostname()) {
				return fmt.Errorf("%w: %s -> %s", errCrossDomainRedirect, baseHost, req.URL.Hostname())
			}
		}

		// Enforce DNS-resolved IP checks on redirects if local access is disallowed
		if !allowLocal {
			host := strings.ToLower(req.URL.Hostname())
			if host == "" || host == "localhost" || strings.HasSuffix(host, ".local") {
				return fmt.Errorf("%w: redirect to disallowed host blocked: %s", errSSRFBlocked, host)
			}
			if ip := net.ParseIP(host); ip != nil {
				if isDisallowedIP(ip) {
					return fmt.Errorf("%w: redirect to private IP blocked: %s", errSSRFBlocked, ip.String())
				}
				return nil
			}
			ips, err := net.DefaultResolver.LookupIP(req.Context(), "ip", host)
			if err != nil {
				return fmt.Errorf("%w: redirect dns resolution failed for %s: %w", errSSRFBlocked, host, err)
			}
			for _, ip := range ips {
				if isDisallowedIP(ip) {
					return fmt.Errorf("%w: redirect to private/local IP blocked: %s (%s)", errSSRFBlocked, host, ip.String())
				}
			}
		}
		return nil
	}
}

// isDisallowedIP verifies if an IP belongs to private/internal/loopback ranges.
func isDisallowedIP(ip net.IP) bool {
	return ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsPrivate()
}

// Fetch executes an HTTP GET request on the given URL, enforces timeouts, checks Content-Type,
// and bounds memory allocation by capping the response read.
// OS CONCURRENCY NOTE: Never hold locks during this call as it performs blocking network I/O.
func (f *Fetcher) Fetch(ctx context.Context, rawURL string) FetchResult {
	start := time.Now()
	res := FetchResult{
		URL: rawURL,
	}

	parsedURL, err := url.Parse(rawURL)
	if err != nil {
		res.Duration = time.Since(start)
		res.Error = fmt.Errorf("invalid URL: %w", err)
		return res
	}

	if parsedURL.Scheme != "http" && parsedURL.Scheme != "https" {
		res.Duration = time.Since(start)
		res.Error = fmt.Errorf("unsupported scheme: %s (only http and https supported)", parsedURL.Scheme)
		return res
	}

	if parsedURL.Hostname() == "" {
		res.Duration = time.Since(start)
		res.Error = fmt.Errorf("invalid URL: missing host")
		return res
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		res.Duration = time.Since(start)
		res.Error = fmt.Errorf("failed to create request: %w", err)
		return res
	}

	req.Header.Set("User-Agent", f.config.UserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml")

	// Execute HTTP request
	resp, err := f.client.Do(req)
	if err != nil {
		res.Duration = time.Since(start)
		res.Error, res.Retryable = classifyTransportError(ctx, err, "")
		return res
	}
	defer resp.Body.Close()

	res.StatusCode = resp.StatusCode

	// Only 2xx status codes are treated as fetch success.
	// Classify 429 and 5xx as retryable errors; all other non-2xx codes as permanent errors.
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		res.Duration = time.Since(start)
		if resp.StatusCode == http.StatusTooManyRequests || (resp.StatusCode >= 500 && resp.StatusCode <= 599) {
			res.Retryable = true
			res.Error = fmt.Errorf("retryable HTTP status %d", resp.StatusCode)
			ra, hasRA := parseRetryAfter(resp.Header.Get("Retry-After"), time.Now())
			res.RetryAfter = ra
			res.HasRetryAfter = hasRA
		} else {
			res.Retryable = false
			res.Error = fmt.Errorf("HTTP status %d", resp.StatusCode)
		}
		return res
	}

	// Verify Content-Type is HTML
	contentType := resp.Header.Get("Content-Type")
	res.ContentType = contentType
	if !isHTMLContentType(contentType) {
		res.Duration = time.Since(start)
		res.Error = fmt.Errorf("rejected non-HTML Content-Type: %s", contentType)
		return res
	}

	// Limit reader to prevent memory exhaustion (DoS / resource starvation in OS)
	// We read at most MaxBodySize + 1 bytes to detect truncation.
	limitReader := io.LimitReader(resp.Body, f.config.MaxBodySize+1)
	body, err := io.ReadAll(limitReader)
	if err != nil {
		res.Duration = time.Since(start)
		res.Error, res.Retryable = classifyTransportError(ctx, err, "failed reading response body")
		return res
	}

	if int64(len(body)) > f.config.MaxBodySize {
		res.Duration = time.Since(start)
		res.Error = fmt.Errorf("response exceeded maximum allowed size of %d bytes", f.config.MaxBodySize)
		return res
	}

	res.Body = body
	res.Size = int64(len(body))
	res.Duration = time.Since(start)
	return res
}

func isHTMLContentType(ct string) bool {
	ct = strings.ToLower(strings.TrimSpace(ct))
	// Often Content-Type is "text/html; charset=utf-8"
	return strings.HasPrefix(ct, "text/html") || strings.HasPrefix(ct, "application/xhtml+xml")
}

// parseRetryAfter parses an HTTP Retry-After header (delta-seconds or RFC 9110 HTTP-date)
// relative to now. Empty, negative, or malformed headers return (0, false), and large
// delta-seconds clamp to math.MaxInt64 without overflowing.
func parseRetryAfter(header string, now time.Time) (time.Duration, bool) {
	val := strings.TrimSpace(header)
	if val == "" {
		return 0, false
	}
	if secs, err := strconv.ParseInt(val, 10, 64); err == nil || errors.Is(err, strconv.ErrRange) {
		if secs < 0 {
			return 0, false
		}
		const maxSecs = math.MaxInt64 / int64(time.Second)
		if errors.Is(err, strconv.ErrRange) || secs > maxSecs {
			return time.Duration(math.MaxInt64), true
		}
		return time.Duration(secs) * time.Second, true
	}
	if t, err := http.ParseTime(val); err == nil {
		d := t.Sub(now)
		if d < 0 {
			d = 0
		}
		return d, true
	}
	return 0, false
}

// classifyTransportError classifies f.client.Do and io.ReadAll failures into an error
// and Retryable flag. Parent context cancellation/deadline returns ctx.Err() verbatim with
// Retryable=false; SSRF and redirect policy errors return Retryable=false; per-request
// http.Client.Timeout returns Retryable=true formatted with %v (not %w) so
// WorkerPool.IsInterruptedError does not mistake it for controller shutdown.
func classifyTransportError(ctx context.Context, err error, prefix string) (error, bool) {
	if ctx != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr, false
		}
	}
	if errors.Is(err, errSSRFBlocked) || errors.Is(err, errCrossDomainRedirect) || errors.Is(err, errTooManyRedirects) {
		return err, false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("request timeout: %v", err), true
	}
	if prefix != "" {
		return fmt.Errorf("%s: %w", prefix, err), true
	}
	return err, true
}

