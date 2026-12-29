package controller

import (
	"container/heap"
	"math"
	"net/url"
	"sort"
	"strings"
	"time"

	"golang.org/x/time/rate"
)

const defaultMaxTrackedHosts = 4096

// NormalizeHostKey extracts a scheme-agnostic, lowercased host[:port] key from rawURL,
// stripping default ports (:80 for http, :443 for https) while preserving non-default ports.
func NormalizeHostKey(rawURL string) string {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" {
		return strings.ToLower(trimmed)
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Host)
	if scheme == "http" && strings.HasSuffix(host, ":80") {
		host = strings.TrimSuffix(host, ":80")
	} else if scheme == "https" && strings.HasSuffix(host, ":443") {
		host = strings.TrimSuffix(host, ":443")
	}
	return host
}

// normalizeHostKey delegates to NormalizeHostKey for internal callers.
func normalizeHostKey(rawURL string) string {
	return NormalizeHostKey(rawURL)
}

type retryEntry struct {
	job         Job
	nextRetryAt time.Time
	seq         uint64
}

type retryMinHeap []retryEntry

func (h retryMinHeap) Len() int { return len(h) }

func (h retryMinHeap) Less(i, j int) bool {
	if !h[i].nextRetryAt.Equal(h[j].nextRetryAt) {
		return h[i].nextRetryAt.Before(h[j].nextRetryAt)
	}
	return h[i].seq < h[j].seq
}

func (h retryMinHeap) Swap(i, j int) { h[i], h[j] = h[j], h[i] }

func (h *retryMinHeap) Push(x any) { *h = append(*h, x.(retryEntry)) }

func (h *retryMinHeap) Pop() any {
	old := *h
	n := len(old)
	item := old[n-1]
	old[n-1] = retryEntry{}
	*h = old[:n-1]
	return item
}

type hostQueue struct {
	key           string
	pending       []Job
	pendingHead   int
	retrying      retryMinHeap
	limiter       *rate.Limiter
	cooldownUntil time.Time
	crawlDelay    time.Duration
	inReady       bool
	delayedIndex  int
	wakeAt        time.Time
	lastActive    time.Time
}

func (h *hostQueue) pendingCount() int {
	return len(h.pending) - h.pendingHead
}

func (h *hostQueue) hasWork() bool {
	return h.pendingCount() > 0 || len(h.retrying) > 0
}

func (h *hostQueue) popPending() Job {
	job := h.pending[h.pendingHead]
	h.pending[h.pendingHead] = Job{}
	h.pendingHead++
	if h.pendingHead == len(h.pending) {
		h.pending = h.pending[:0]
		h.pendingHead = 0
	} else if h.pendingHead > 64 && h.pendingHead*2 >= len(h.pending) {
		n := copy(h.pending, h.pending[h.pendingHead:])
		clear(h.pending[n:])
		h.pending = h.pending[:n]
		h.pendingHead = 0
	}
	return job
}

func (h *hostQueue) peekNextJob(now time.Time) (Job, bool) {
	if len(h.retrying) > 0 && !h.retrying[0].nextRetryAt.After(now) {
		return h.retrying[0].job, true
	}
	if h.pendingCount() > 0 {
		return h.pending[h.pendingHead], false
	}
	return Job{}, false
}

// durationToOneToken returns how long until lim accumulates at least 1.0 token
// starting at time at, without mutating limiter state.
func durationToOneToken(lim *rate.Limiter, at time.Time) time.Duration {
	if lim == nil || lim.Limit() == rate.Inf {
		return 0
	}
	tok := lim.TokensAt(at)
	if tok >= 1.0 {
		return 0
	}
	limit := float64(lim.Limit())
	if limit <= 0 {
		return 0
	}
	secs := (1.0 - tok) / limit
	nanos := math.Ceil(secs * float64(time.Second))
	if nanos >= float64(math.MaxInt64) {
		return time.Duration(math.MaxInt64)
	}
	d := time.Duration(nanos)
	if d <= 0 {
		return time.Nanosecond
	}
	return d
}

func (h *hostQueue) earliestReadyAt(now time.Time) time.Time {
	if !h.hasWork() {
		return time.Time{}
	}
	readyAt := now
	if h.cooldownUntil.After(readyAt) {
		readyAt = h.cooldownUntil
	}
	if h.pendingCount() == 0 && len(h.retrying) > 0 && h.retrying[0].nextRetryAt.After(readyAt) {
		readyAt = h.retrying[0].nextRetryAt
	}
	readyAt = readyAt.Add(durationToOneToken(h.limiter, readyAt))
	return readyAt
}

type delayedHostHeap []*hostQueue

func (h delayedHostHeap) Len() int { return len(h) }

func (h delayedHostHeap) Less(i, j int) bool {
	if !h[i].wakeAt.Equal(h[j].wakeAt) {
		return h[i].wakeAt.Before(h[j].wakeAt)
	}
	return h[i].key < h[j].key
}

func (h delayedHostHeap) Swap(i, j int) {
	h[i], h[j] = h[j], h[i]
	h[i].delayedIndex = i
	h[j].delayedIndex = j
}

func (h *delayedHostHeap) Push(x any) {
	item := x.(*hostQueue)
	item.delayedIndex = len(*h)
	*h = append(*h, item)
}

func (h *delayedHostHeap) Pop() any {
	old := *h
	n := len(old)
	item := old[n-1]
	old[n-1] = nil
	item.delayedIndex = -1
	*h = old[:n-1]
	return item
}

// HostFrontier is a single-owner, non-blocking per-host scheduler coordinating
// round-robin ready host selection, per-host FIFO and retry priority queues,
// token-bucket rate limiting, and host-wide cooldowns.
type HostFrontier struct {
	userDelay       time.Duration
	respectRobots   bool
	burst           int
	maxTrackedHosts int

	hosts        map[string]*hostQueue
	readyHosts   []*hostQueue
	delayedHeap  delayedHostHeap
	totalQueued  int
	nextRetrySeq uint64
}

// NewHostFrontier constructs a HostFrontier with per-host rate limits configured
// from userDelay and burst = min(workerCount, 3) clamped to [1, 3].
func NewHostFrontier(userDelay time.Duration, respectRobots bool, workerCount int) *HostFrontier {
	if userDelay < 0 {
		userDelay = 0
	}
	burst := workerCount
	if burst > 3 {
		burst = 3
	}
	if burst < 1 {
		burst = 1
	}
	return &HostFrontier{
		userDelay:       userDelay,
		respectRobots:   respectRobots,
		burst:           burst,
		maxTrackedHosts: defaultMaxTrackedHosts,
		hosts:           make(map[string]*hostQueue),
	}
}

// Len returns the total number of queued pending and retrying jobs across all hosts.
func (f *HostFrontier) Len() int {
	return f.totalQueued
}

func (f *HostFrontier) getOrCreateHost(hostKey string, now time.Time) *hostQueue {
	if h, ok := f.hosts[hostKey]; ok {
		h.lastActive = now
		return h
	}
	if len(f.hosts) >= f.maxTrackedHosts {
		f.evictIdleHosts(now)
	}
	h := &hostQueue{
		key:          hostKey,
		limiter:      rate.NewLimiter(rate.Every(f.userDelay), f.burst),
		delayedIndex: -1,
		lastActive:   now,
	}
	f.hosts[hostKey] = h
	return h
}

func (f *HostFrontier) evictIdleHosts(now time.Time) {
	need := len(f.hosts) - f.maxTrackedHosts + 1
	if need <= 0 {
		return
	}
	idle := make([]*hostQueue, 0)
	for _, h := range f.hosts {
		if !h.hasWork() && !now.Before(h.cooldownUntil) && !h.inReady && h.delayedIndex == -1 {
			idle = append(idle, h)
		}
	}
	if len(idle) == 0 {
		return
	}
	sort.Slice(idle, func(i, j int) bool {
		if !idle[i].lastActive.Equal(idle[j].lastActive) {
			return idle[i].lastActive.Before(idle[j].lastActive)
		}
		return idle[i].key < idle[j].key
	})
	if need > len(idle) {
		need = len(idle)
	}
	for i := 0; i < need; i++ {
		delete(f.hosts, idle[i].key)
	}
}

func (f *HostFrontier) removeReadyAt(idx int) {
	h := f.readyHosts[idx]
	h.inReady = false
	copy(f.readyHosts[idx:], f.readyHosts[idx+1:])
	last := len(f.readyHosts) - 1
	f.readyHosts[last] = nil
	f.readyHosts = f.readyHosts[:last]
}

func (f *HostFrontier) removeFromReady(target *hostQueue) {
	for i, h := range f.readyHosts {
		if h == target {
			f.removeReadyAt(i)
			return
		}
	}
	target.inReady = false
}

func (f *HostFrontier) refreshHostSchedule(h *hostQueue, now time.Time) {
	if !h.hasWork() {
		if h.inReady {
			f.removeFromReady(h)
		}
		if h.delayedIndex >= 0 {
			heap.Remove(&f.delayedHeap, h.delayedIndex)
		}
		h.wakeAt = time.Time{}
		return
	}

	readyAt := h.earliestReadyAt(now)
	if !readyAt.After(now) {
		if h.delayedIndex >= 0 {
			heap.Remove(&f.delayedHeap, h.delayedIndex)
		}
		h.wakeAt = time.Time{}
		if !h.inReady {
			f.readyHosts = append(f.readyHosts, h)
			h.inReady = true
		}
		return
	}

	if h.inReady {
		f.removeFromReady(h)
	}
	h.wakeAt = readyAt
	if h.delayedIndex >= 0 {
		heap.Fix(&f.delayedHeap, h.delayedIndex)
	} else {
		heap.Push(&f.delayedHeap, h)
	}
}

// Enqueue adds a new pending job to its normalized host FIFO queue.
func (f *HostFrontier) Enqueue(job Job, now time.Time) {
	hostKey := normalizeHostKey(job.URL)
	h := f.getOrCreateHost(hostKey, now)
	h.pending = append(h.pending, job)
	f.totalQueued++
	f.refreshHostSchedule(h, now)
}

// ScheduleRetry adds a retrying job to its normalized host retry min-heap.
func (f *HostFrontier) ScheduleRetry(job Job, nextRetryAt, now time.Time) {
	hostKey := normalizeHostKey(job.URL)
	h := f.getOrCreateHost(hostKey, now)
	f.nextRetrySeq++
	heap.Push(&h.retrying, retryEntry{
		job:         job,
		nextRetryAt: nextRetryAt,
		seq:         f.nextRetrySeq,
	})
	f.totalQueued++
	f.refreshHostSchedule(h, now)
}

// ObserveCrawlDelay updates the target host's effective rate limit to max(userDelay, crawlDelay)
// when respectRobots is enabled.
func (f *HostFrontier) ObserveCrawlDelay(hostKey string, crawlDelay time.Duration, now time.Time) {
	if !f.respectRobots || crawlDelay <= 0 || hostKey == "" {
		return
	}
	h := f.getOrCreateHost(hostKey, now)
	if crawlDelay == h.crawlDelay {
		return
	}
	h.crawlDelay = crawlDelay
	eff := f.userDelay
	if crawlDelay > eff {
		eff = crawlDelay
	}
	h.limiter.SetLimitAt(now, rate.Every(eff))
	if h.hasWork() {
		f.refreshHostSchedule(h, now)
	}
}

// SetHostCooldown blocks dispatches to hostKey until the given timestamp without affecting other hosts.
func (f *HostFrontier) SetHostCooldown(hostKey string, until, now time.Time) {
	if hostKey == "" {
		return
	}
	h := f.getOrCreateHost(hostKey, now)
	if until.After(h.cooldownUntil) {
		h.cooldownUntil = until
	}
	f.refreshHostSchedule(h, now)
}

// PeekReady inspects the next dispatchable job at time now without consuming any rate tokens
// or popping the job from its host queue. If no host is currently ready, ok is false and wakeAt
// reports the earliest time a delayed host could become ready.
func (f *HostFrontier) PeekReady(now time.Time) (job Job, hostKey string, fromRetry bool, ok bool, wakeAt time.Time) {
	for len(f.delayedHeap) > 0 && !f.delayedHeap[0].wakeAt.After(now) {
		h := heap.Pop(&f.delayedHeap).(*hostQueue)
		if !h.hasWork() {
			h.wakeAt = time.Time{}
			continue
		}
		nextWake := h.earliestReadyAt(now)
		if !nextWake.After(now) {
			h.wakeAt = time.Time{}
			if !h.inReady {
				f.readyHosts = append(f.readyHosts, h)
				h.inReady = true
			}
		} else {
			h.wakeAt = nextWake
			heap.Push(&f.delayedHeap, h)
		}
	}

	for len(f.readyHosts) > 0 {
		h := f.readyHosts[0]
		if !h.hasWork() {
			f.removeReadyAt(0)
			continue
		}
		r := h.earliestReadyAt(now)
		if r.After(now) {
			f.removeReadyAt(0)
			h.wakeAt = r
			heap.Push(&f.delayedHeap, h)
			continue
		}
		nextJob, retry := h.peekNextJob(now)
		return nextJob, h.key, retry, true, time.Time{}
	}

	if len(f.delayedHeap) > 0 {
		return Job{}, "", false, false, f.delayedHeap[0].wakeAt
	}
	return Job{}, "", false, false, time.Time{}
}

// ConfirmDispatched commits the dispatch previously returned by PeekReady, popping strictly from
// the selected sub-queue (retry vs pending), consuming one rate token, and rotating the host
// to the back of readyHosts (round-robin) or into delayedHeap.
func (f *HostFrontier) ConfirmDispatched(hostKey string, fromRetry bool, now time.Time) {
	h := f.hosts[hostKey]
	if h == nil {
		return
	}
	h.lastActive = now
	var popped bool
	if fromRetry {
		if len(h.retrying) > 0 {
			heap.Pop(&h.retrying)
			popped = true
		}
	} else {
		if h.pendingCount() > 0 {
			h.popPending()
			popped = true
		}
	}
	if popped {
		f.totalQueued--
	}
	h.limiter.AllowN(now, 1)
	if h.inReady {
		f.removeFromReady(h)
	}
	if h.hasWork() {
		f.refreshHostSchedule(h, now)
	} else {
		if h.delayedIndex >= 0 {
			heap.Remove(&f.delayedHeap, h.delayedIndex)
		}
		h.wakeAt = time.Time{}
	}
}

// ShiftBackoffs advances all active host cooldowns and retrying timestamps by delta,
// preserving remaining waits across administrative pauses, and rebuilds ready/delayed scheduling.
func (f *HostFrontier) ShiftBackoffs(delta time.Duration, now time.Time) {
	if delta <= 0 {
		return
	}

	ordered := make([]*hostQueue, 0, len(f.readyHosts)+len(f.delayedHeap))
	ordered = append(ordered, f.readyHosts...)
	ordered = append(ordered, f.delayedHeap...)

	f.readyHosts = f.readyHosts[:0]
	f.delayedHeap = f.delayedHeap[:0]

	for _, h := range f.hosts {
		h.inReady = false
		h.delayedIndex = -1
		h.wakeAt = time.Time{}

		if !h.cooldownUntil.IsZero() {
			h.cooldownUntil = h.cooldownUntil.Add(delta)
			if !h.cooldownUntil.After(now) {
				h.cooldownUntil = time.Time{}
			}
		}
		for i := range h.retrying {
			h.retrying[i].nextRetryAt = h.retrying[i].nextRetryAt.Add(delta)
		}
	}

	for _, h := range ordered {
		if !h.hasWork() {
			continue
		}
		readyAt := h.earliestReadyAt(now)
		if !readyAt.After(now) {
			h.inReady = true
			f.readyHosts = append(f.readyHosts, h)
		} else {
			h.wakeAt = readyAt
			h.delayedIndex = len(f.delayedHeap)
			f.delayedHeap = append(f.delayedHeap, h)
		}
	}
	heap.Init(&f.delayedHeap)
}
