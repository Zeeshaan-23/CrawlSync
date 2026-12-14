package fetcher

import (
	"bytes"
	"container/list"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/temoto/robotstxt"
	"golang.org/x/sync/singleflight"
)

const (
	// DefaultRobotsTTL is the RFC 9309 maximum cache lifetime for robots.txt entries.
	DefaultRobotsTTL = 24 * time.Hour

	// DefaultRobotsNegativeTTL bounds temporary fail-closed caching on 5xx or transport errors.
	DefaultRobotsNegativeTTL = 5 * time.Minute

	// DefaultRobotsMaxBodySize limits /robots.txt reads to 500 KiB per RFC 9309.
	DefaultRobotsMaxBodySize int64 = 500 * 1024

	// DefaultRobotsCacheCapacity limits the number of cached hosts in the LRU cache.
	DefaultRobotsCacheCapacity = 1024

	// MaxCrawlDelay caps parsed Crawl-delay directives so hostile sites cannot stall crawls.
	MaxCrawlDelay = 30 * time.Second

	// MaxRobotsRedirects limits consecutive cross-host redirects while fetching /robots.txt.
	MaxRobotsRedirects = 5
)

var errTooManyRobotsRedirects = errors.New("stopped after too many robots.txt redirects")

// RobotsConfig configures RobotsCache timeouts, SSRF policy, and caching limits.
type RobotsConfig struct {
	Timeout       time.Duration
	UserAgent     string
	AllowLocal    bool
	Transport     http.RoundTripper
	TTL           time.Duration
	NegativeTTL   time.Duration
	MaxBodySize   int64
	Capacity      int
	MaxCrawlDelay time.Duration
	Now           func() time.Time
}

// RobotsDecision describes whether crawling a target URL is permitted and its Crawl-delay.
type RobotsDecision struct {
	Allowed    bool
	CrawlDelay time.Duration
	Reason     string
	Cached     bool
}

type robotsCacheEntry struct {
	key         string
	data        *robotstxt.RobotsData
	disallowAll bool
	reason      string
	expiresAt   time.Time
}

// RobotsCache fetches, coalesces, parses, and caches /robots.txt policies per host.
type RobotsCache struct {
	config  RobotsConfig
	client  *http.Client
	group   singleflight.Group
	baseCtx context.Context
	cancel  context.CancelFunc

	mu      sync.Mutex
	entries map[string]*list.Element
	lruList *list.List
}

// NewRobotsCache creates a RobotsCache sharing SSRF transport guards and bounded LRU storage.
func NewRobotsCache(cfg RobotsConfig) *RobotsCache {
	if cfg.Timeout <= 0 {
		cfg.Timeout = DefaultTimeout
	}
	if cfg.UserAgent == "" {
		cfg.UserAgent = DefaultUserAgent
	}
	if cfg.TTL <= 0 {
		cfg.TTL = DefaultRobotsTTL
	}
	if cfg.NegativeTTL <= 0 {
		cfg.NegativeTTL = DefaultRobotsNegativeTTL
	}
	if cfg.MaxBodySize <= 0 {
		cfg.MaxBodySize = DefaultRobotsMaxBodySize
	}
	if cfg.Capacity <= 0 {
		cfg.Capacity = DefaultRobotsCacheCapacity
	}
	if cfg.MaxCrawlDelay <= 0 {
		cfg.MaxCrawlDelay = MaxCrawlDelay
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}

	transport := cfg.Transport
	if transport == nil {
		transport = newSSRFTransport(cfg.AllowLocal, cfg.Timeout)
	}

	baseCtx, cancel := context.WithCancel(context.Background())

	return &RobotsCache{
		config: cfg,
		client: &http.Client{
			Transport:     transport,
			Timeout:       cfg.Timeout,
			CheckRedirect: newCheckRedirect(cfg.AllowLocal, false, "", MaxRobotsRedirects+1, errTooManyRobotsRedirects),
		},
		baseCtx: baseCtx,
		cancel:  cancel,
		entries: make(map[string]*list.Element),
		lruList: list.New(),
	}
}

// Close aborts all in-flight /robots.txt origin requests owned by the cache.
func (rc *RobotsCache) Close() {
	if rc == nil || rc.cancel == nil {
		return
	}
	rc.cancel()
}

// Check evaluates whether rawURL may be crawled under the host's /robots.txt rules.
// OS CONCURRENCY NOTE: Never hold rc.mu during network I/O or singleflight waits.
func (rc *RobotsCache) Check(ctx context.Context, rawURL string) (RobotsDecision, error) {
	if err := ctx.Err(); err != nil {
		return RobotsDecision{}, err
	}

	cacheKey, robotsURL, targetPath, err := normalizeAuthority(rawURL)
	if err != nil {
		return RobotsDecision{}, err
	}

	if entry, ok := rc.getCached(cacheKey, rc.config.Now()); ok {
		return rc.evaluateEntry(entry, targetPath, true), nil
	}

	ch := rc.group.DoChan(cacheKey, func() (any, error) {
		if entry, ok := rc.getCached(cacheKey, rc.config.Now()); ok {
			return entry, nil
		}
		entry, fetchErr := rc.fetchAndParse(cacheKey, robotsURL)
		if fetchErr != nil {
			return nil, fetchErr
		}
		rc.putCached(cacheKey, entry)
		return entry, nil
	})

	select {
	case <-ctx.Done():
		return RobotsDecision{}, ctx.Err()
	case res := <-ch:
		if res.Err != nil {
			return RobotsDecision{}, res.Err
		}
		entry := res.Val.(*robotsCacheEntry)
		return rc.evaluateEntry(entry, targetPath, false), nil
	}
}

func (rc *RobotsCache) evaluateEntry(entry *robotsCacheEntry, targetPath string, cached bool) RobotsDecision {
	allowed := !entry.disallowAll && entry.data.TestAgent(targetPath, rc.config.UserAgent)

	delay := entry.data.FindGroup(rc.config.UserAgent).CrawlDelay
	if delay < 0 || delay > rc.config.MaxCrawlDelay {
		delay = rc.config.MaxCrawlDelay
	}

	reason := entry.reason
	if !allowed && reason == "" {
		reason = "disallowed by robots.txt rule"
	}

	return RobotsDecision{
		Allowed:    allowed,
		CrawlDelay: delay,
		Reason:     reason,
		Cached:     cached,
	}
}

func (rc *RobotsCache) getCached(key string, now time.Time) (*robotsCacheEntry, bool) {
	rc.mu.Lock()
	defer rc.mu.Unlock()

	elem, ok := rc.entries[key]
	if !ok {
		return nil, false
	}
	entry := elem.Value.(*robotsCacheEntry)
	if !now.Before(entry.expiresAt) {
		rc.lruList.Remove(elem)
		delete(rc.entries, key)
		return nil, false
	}
	rc.lruList.MoveToFront(elem)
	return entry, true
}

func (rc *RobotsCache) putCached(key string, entry *robotsCacheEntry) {
	rc.mu.Lock()
	defer rc.mu.Unlock()

	if elem, ok := rc.entries[key]; ok {
		elem.Value = entry
		rc.lruList.MoveToFront(elem)
		return
	}

	elem := rc.lruList.PushFront(entry)
	rc.entries[key] = elem

	for rc.lruList.Len() > rc.config.Capacity {
		oldest := rc.lruList.Back()
		if oldest == nil {
			break
		}
		rc.lruList.Remove(oldest)
		oldEntry := oldest.Value.(*robotsCacheEntry)
		delete(rc.entries, oldEntry.key)
	}
}

func (rc *RobotsCache) fetchAndParse(cacheKey, robotsURL string) (*robotsCacheEntry, error) {
	if err := rc.baseCtx.Err(); err != nil {
		return nil, err
	}

	fetchCtx, cancel := context.WithTimeout(rc.baseCtx, rc.config.Timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(fetchCtx, http.MethodGet, robotsURL, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create robots.txt request: %w", err)
	}
	req.Header.Set("User-Agent", rc.config.UserAgent)
	req.Header.Set("Accept", "text/plain,*/*;q=0.8")

	failClosedEntry := func(reason string) *robotsCacheEntry {
		data, _ := robotstxt.FromStatusAndBytes(http.StatusInternalServerError, nil)
		return &robotsCacheEntry{
			key:         cacheKey,
			data:        data,
			disallowAll: true,
			reason:      reason,
			expiresAt:   rc.config.Now().Add(rc.config.NegativeTTL),
		}
	}
	allowAllEntry := func(reason string) *robotsCacheEntry {
		data, _ := robotstxt.FromBytes(nil)
		return &robotsCacheEntry{
			key:       cacheKey,
			data:      data,
			reason:    reason,
			expiresAt: rc.config.Now().Add(rc.config.TTL),
		}
	}

	resp, err := rc.client.Do(req)
	if err != nil {
		if rc.baseCtx.Err() != nil {
			return nil, rc.baseCtx.Err()
		}
		if errors.Is(err, errTooManyRobotsRedirects) {
			return allowAllEntry("robots.txt exceeded max redirects (allow-all)"), nil
		}
		if errors.Is(err, errSSRFBlocked) {
			return nil, err
		}
		return failClosedEntry("robots.txt fetch failed (fail-closed)"), nil
	}
	defer resp.Body.Close()

	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, rc.config.MaxBodySize+1))
		if readErr != nil {
			if rc.baseCtx.Err() != nil {
				return nil, rc.baseCtx.Err()
			}
			return failClosedEntry("robots.txt fetch failed (fail-closed)"), nil
		}
		if int64(len(body)) > rc.config.MaxBodySize {
			body = body[:rc.config.MaxBodySize]
			if idx := bytes.LastIndexByte(body, '\n'); idx >= 0 {
				body = body[:idx+1]
			} else {
				body = nil
			}
		}

		data, parseErr := robotstxt.FromStatusAndBytes(resp.StatusCode, body)
		if parseErr != nil {
			log.Printf("[RobotsCache WARN] failed parsing robots.txt from %s: %v (falling back to allow-all)", robotsURL, parseErr)
			return allowAllEntry("robots.txt parse error fallback (allow-all)"), nil
		}

		return &robotsCacheEntry{
			key:       cacheKey,
			data:      data,
			expiresAt: rc.config.Now().Add(rc.config.TTL),
		}, nil

	case resp.StatusCode >= 400 && resp.StatusCode < 500:
		return allowAllEntry(fmt.Sprintf("robots.txt returned HTTP %d (allow-all)", resp.StatusCode)), nil

	case resp.StatusCode >= 500 && resp.StatusCode < 600:
		return failClosedEntry(fmt.Sprintf("robots.txt returned HTTP %d (fail-closed)", resp.StatusCode)), nil

	default:
		return allowAllEntry(fmt.Sprintf("robots.txt returned HTTP %d (allow-all)", resp.StatusCode)), nil
	}
}

func normalizeAuthority(rawURL string) (cacheKey, robotsURL, targetPath string, err error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return "", "", "", fmt.Errorf("empty URL")
	}

	u, err := url.Parse(rawURL)
	if err != nil {
		return "", "", "", fmt.Errorf("invalid URL: %w", err)
	}

	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", "", "", fmt.Errorf("unsupported scheme: %s", u.Scheme)
	}

	host := strings.ToLower(u.Host)
	if host == "" || u.Hostname() == "" {
		return "", "", "", fmt.Errorf("missing host in URL")
	}

	if scheme == "http" && strings.HasSuffix(host, ":80") {
		host = strings.TrimSuffix(host, ":80")
	} else if scheme == "https" && strings.HasSuffix(host, ":443") {
		host = strings.TrimSuffix(host, ":443")
	}

	cacheKey = scheme + "://" + host
	robotsURL = cacheKey + "/robots.txt"
	targetPath = u.RequestURI()
	return cacheKey, robotsURL, targetPath, nil
}
