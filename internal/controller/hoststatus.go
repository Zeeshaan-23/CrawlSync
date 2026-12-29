package controller

import (
	"sort"
	"time"
)

// Host scheduling states reported by HostStatuses.
const (
	HostStateReady     = "ready"      // next request may be dispatched now
	HostStatePacing    = "pacing"     // waiting for the per-host request spacing
	HostStateCooldown  = "cooldown"   // host asked us to back off (429 / Retry-After)
	HostStateRetryWait = "retry_wait" // only retries are queued and none is due yet
	HostStateIdle      = "idle"       // nothing queued
)

// HostStatus summarizes the politeness and retry state of one host.
type HostStatus struct {
	Host         string `json:"host"`
	State        string `json:"state"`
	DelayMs      int64  `json:"delay_ms"`       // effective spacing between requests
	CrawlDelayMs int64  `json:"crawl_delay_ms"` // robots.txt Crawl-delay, 0 if none
	WaitMs       int64  `json:"wait_ms"`        // time until the next request may start
	Pending      int    `json:"pending"`
	Retrying     int    `json:"retrying"`
	ActiveLeases int    `json:"active_leases"`
}

// HostStatuses returns the politeness state of up to limit hosts, most queued work first,
// and the total number of tracked hosts. It is read-only: no rate tokens are consumed and
// no schedule changes. Like the rest of HostFrontier it is not goroutine-safe.
func (f *HostFrontier) HostStatuses(now time.Time, limit int) ([]HostStatus, int) {
	hosts := make([]*hostQueue, 0, len(f.hosts))
	for _, h := range f.hosts {
		hosts = append(hosts, h)
	}
	queued := func(h *hostQueue) int { return h.pendingCount() + len(h.retrying) }
	sort.Slice(hosts, func(i, j int) bool {
		a, b := hosts[i], hosts[j]
		if qa, qb := queued(a), queued(b); qa != qb {
			return qa > qb
		}
		if ca, cb := a.cooldownUntil.After(now), b.cooldownUntil.After(now); ca != cb {
			return ca
		}
		return a.key < b.key
	})

	total := len(hosts)
	if limit >= 0 && total > limit {
		hosts = hosts[:limit]
	}
	out := make([]HostStatus, 0, len(hosts))
	for _, h := range hosts {
		out = append(out, f.hostStatus(h, now))
	}
	return out, total
}

func (f *HostFrontier) hostStatus(h *hostQueue, now time.Time) HostStatus {
	st := HostStatus{
		Host:         h.key,
		State:        HostStateIdle,
		DelayMs:      max(f.userDelay, h.crawlDelay).Milliseconds(),
		CrawlDelayMs: h.crawlDelay.Milliseconds(),
		Pending:      h.pendingCount(),
		Retrying:     len(h.retrying),
	}

	readyAt := h.earliestReadyAt(now) // zero when nothing is queued
	if h.cooldownUntil.After(readyAt) {
		readyAt = h.cooldownUntil
	}
	if wait := readyAt.Sub(now); wait > 0 {
		// Round up so a host that must still wait never reports 0 ms.
		st.WaitMs = int64((wait + time.Millisecond - 1) / time.Millisecond)
	}

	switch {
	case h.cooldownUntil.After(now):
		st.State = HostStateCooldown
	case !h.hasWork():
		st.State = HostStateIdle
	case st.WaitMs == 0:
		st.State = HostStateReady
	case st.Pending == 0 && h.retrying[0].nextRetryAt.After(now):
		st.State = HostStateRetryWait
	default:
		st.State = HostStatePacing
	}
	return st
}
