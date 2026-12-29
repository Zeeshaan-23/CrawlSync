package controller

import (
	"time"

	"crawlsync/internal/state"
	"crawlsync/internal/urlmanager"
)

// Frontier abstracts the per-host scheduling queue consumed by Controller.Run.
//
// Contract: Single-owner, non-blocking. Implementations are NOT required to be
// goroutine-safe; Controller.Run is the sole owner of a Frontier instance for a run.
type Frontier interface {
	Len() int
	Enqueue(job Job, now time.Time)
	ScheduleRetry(job Job, nextRetryAt, now time.Time)
	ObserveCrawlDelay(hostKey string, crawlDelay time.Duration, now time.Time)
	SetHostCooldown(hostKey string, until, now time.Time)
	PeekReady(now time.Time) (job Job, hostKey string, fromRetry bool, ok bool, wakeAt time.Time)
	ConfirmDispatched(hostKey string, fromRetry bool, now time.Time)
	ShiftBackoffs(delta time.Duration, now time.Time)
}

// URLStore abstracts URL deduplication, lifecycle tracking, and snapshotting consumed by Controller.
type URLStore interface {
	TrySchedule(rawURL string, depth int) (bool, string, error)
	MarkInProgress(normURL string) error
	MarkCompletedWithMetadata(normURL string, statusCode int, size int64, duration time.Duration, savedPath string) error
	MarkFailed(normURL string, statusCode int, err error) error
	MarkRetrying(normURL string, statusCode int, err error, retryCount int, nextRetryAt time.Time) error
	GetStats() urlmanager.Stats
	Snapshot() urlmanager.Snapshot
	GetPendingItems() []urlmanager.URLItem
	GetRetryingItems() []urlmanager.URLItem
	ShiftRetryingNextRetryAt(delta time.Duration)
}

// SessionStore abstracts durable checkpoint persistence consumed by Controller.
type SessionStore interface {
	Save(sessionID string, cfg state.CheckpointConfig, snap urlmanager.Snapshot, elapsed ...time.Duration) (*state.Checkpoint, error)
	SaveCount() int64
	SetSaveCount(seq int64)
}

// Deps allows injecting custom or fake Frontier, URLStore, SessionStore, and PageStore
// implementations into NewControllerWithDeps. Any nil field defaults to its single-node implementation.
type Deps struct {
	URLStore        URLStore
	SessionStore    SessionStore
	PageStore       PageStore
	FrontierFactory func(userDelay time.Duration, respectRobots bool, workerCount int) Frontier
}

var (
	_ Frontier     = (*HostFrontier)(nil)
	_ URLStore     = (*urlmanager.Manager)(nil)
	_ SessionStore = (*state.CheckpointManager)(nil)
)
