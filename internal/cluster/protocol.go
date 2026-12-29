package cluster

import (
	"errors"
	"fmt"
	"regexp"
	"time"

	"crawlsync/internal/controller"
)

// Cluster protocol defaults and bounds.
const (
	DefaultLeaseTTL          = 30 * time.Second
	DefaultHeartbeatInterval = 10 * time.Second
	DefaultMaxLeaseReclaims  = 3

	MaxAckBodyBytes     int64 = 10 * 1024 * 1024
	MaxControlBodyBytes int64 = 64 * 1024
	MaxAckLinks               = 10000
	MaxLinkLength             = 4096
	MaxTrackedWorkers         = 1024
	maxHeartbeatLeases        = 256
	maxStatusHosts            = 20

	ReasonWorkerShutdown = "worker_shutdown"
	ReasonRetryableError = "retryable_error"

	OutcomeCompleted = "completed"
	OutcomeFailed    = "failed"

	WorkerStatusOnline   = "online"
	WorkerStatusDraining = "draining"
	WorkerStatusStale    = "stale"
	WorkerStatusOffline  = "offline"
)

var workerIDPattern = regexp.MustCompile(`^[a-zA-Z0-9._-]{1,128}$`)

// Sentinel errors returned by Coordinator operations.
var (
	ErrLeaseConflict  = errors.New("lease conflict or expired")
	ErrWorkerNotFound = errors.New("worker not found")
	ErrInvalidRequest = errors.New("invalid cluster request")
	ErrSessionActive  = errors.New("crawl session already active")
)

// ValidateWorkerID enforces strict alphanumeric/._- worker identifiers of length 1..128.
func ValidateWorkerID(id string) error {
	if !workerIDPattern.MatchString(id) {
		return fmt.Errorf("%w: invalid worker_id (must match ^[a-zA-Z0-9._-]{1,128}$)", ErrInvalidRequest)
	}
	return nil
}

// RegisterWorkerRequest registers or refreshes a worker node with the Coordinator.
type RegisterWorkerRequest struct {
	WorkerID    string `json:"worker_id"`
	Concurrency int    `json:"concurrency"`
}

// RegisterWorkerResponse returns Coordinator timing parameters to a registered worker.
type RegisterWorkerResponse struct {
	WorkerID            string `json:"worker_id"`
	LeaseTTLMs          int64  `json:"lease_ttl_ms"`
	HeartbeatIntervalMs int64  `json:"heartbeat_interval_ms"`
	SessionID           string `json:"session_id"`
}

// HeartbeatRequest reports worker liveness, draining state, and the leases this worker
// process still holds. The Coordinator renews only the listed leases, so a lease the
// worker lost track of (restart, lost claim response, failed ACK) expires and is reclaimed.
type HeartbeatRequest struct {
	Draining bool     `json:"draining"`
	LeaseIDs []string `json:"lease_ids"`
}

// HeartbeatResponse confirms how many active non-expired leases were renewed.
type HeartbeatResponse struct {
	RenewedLeases       int    `json:"renewed_leases"`
	LeaseTTLMs          int64  `json:"lease_ttl_ms"`
	HeartbeatIntervalMs int64  `json:"heartbeat_interval_ms"`
	SessionID           string `json:"session_id"`
}

// ClaimTasksRequest asks the Coordinator for up to MaxTasks leases.
type ClaimTasksRequest struct {
	WorkerID string `json:"worker_id"`
	MaxTasks int    `json:"max_tasks"`
}

// ClaimTasksResponse carries leased tasks and a suggested poll interval when empty.
type ClaimTasksResponse struct {
	Tasks       []LeasedTask `json:"tasks"`
	PollAfterMs int64        `json:"poll_after_ms"`
}

// LeasedTask describes a single leased crawl task issued by the Coordinator.
// It intentionally omits allow_local and storage paths so workers enforce local policy.
type LeasedTask struct {
	LeaseID          string    `json:"lease_id"`
	SessionID        string    `json:"session_id"`
	URL              string    `json:"url"`
	Depth            int       `json:"depth"`
	RetryCount       int       `json:"retry_count"`
	SeedHost         string    `json:"seed_host"`
	SameDomainOnly   bool      `json:"same_domain_only"`
	RequestTimeoutMs int64     `json:"request_timeout_ms"`
	ExpiresAt        time.Time `json:"expires_at"`
}

// TaskAckRequest reports a terminal fetch outcome (completed or permanently failed).
// Body is JSON base64-encoded HTML bytes; saved_path, storage_dir, and allow_local are
// intentionally excluded so the Coordinator remains the sole persistence authority.
type TaskAckRequest struct {
	WorkerID      string   `json:"worker_id"`
	SessionID     string   `json:"session_id"`
	Outcome       string   `json:"outcome"`
	StatusCode    int      `json:"status_code"`
	DurationMs    int64    `json:"duration_ms"`
	ContentType   string   `json:"content_type"`
	Body          []byte   `json:"body"`
	Links         []string `json:"links"`
	CrawlDelayMs  int64    `json:"crawl_delay_ms"`
	Error         string   `json:"error"`
	RetryAfterMs  int64    `json:"retry_after_ms"`
	HasRetryAfter bool     `json:"has_retry_after"`
}

// TaskAckResponse acknowledges a processed task completion or permanent failure.
type TaskAckResponse struct {
	Status        string `json:"status"`
	AcceptedLinks int    `json:"accepted_links"`
}

// TaskNackRequest releases a lease without marking it completed (shutdown or retryable error).
type TaskNackRequest struct {
	WorkerID      string `json:"worker_id"`
	SessionID     string `json:"session_id"`
	Reason        string `json:"reason"`
	StatusCode    int    `json:"status_code"`
	Error         string `json:"error"`
	RetryAfterMs  int64  `json:"retry_after_ms"`
	HasRetryAfter bool   `json:"has_retry_after"`
	CrawlDelayMs  int64  `json:"crawl_delay_ms"`
}

// TaskNackResponse confirms disposition of a released lease.
type TaskNackResponse struct {
	Status string `json:"status"`
}

// WorkerNodeStatus summarizes an individual worker node for cluster monitoring.
type WorkerNodeStatus struct {
	WorkerID       string    `json:"worker_id"`
	Status         string    `json:"status"`
	Concurrency    int       `json:"concurrency"`
	LastHeartbeat  time.Time `json:"last_heartbeat"`
	HeartbeatAgeMs int64     `json:"heartbeat_age_ms"`
	ActiveLeases   int       `json:"active_leases"`
	CompletedCount int64     `json:"completed_count"`
	FailedCount    int64     `json:"failed_count"`
}

// ClusterStatus exposes coordinator lease, reaper, and worker fleet telemetry.
type ClusterStatus struct {
	Mode                string             `json:"mode"`
	SessionID           string             `json:"session_id"`
	LeaseTTLMs          int64              `json:"lease_ttl_ms"`
	HeartbeatIntervalMs int64              `json:"heartbeat_interval_ms"`
	ActiveLeases        int                `json:"active_leases"`
	ReclaimedLeases     int64              `json:"reclaimed_leases"`
	TotalWorkers        int                `json:"total_workers"`
	OnlineWorkers       int                `json:"online_workers"`
	StaleWorkers        int                `json:"stale_workers"`
	Workers             []WorkerNodeStatus `json:"workers"`

	// Hosts lists per-host politeness and retry state for the active session, busiest first
	// and capped at maxStatusHosts; TotalHosts counts every tracked host.
	Hosts      []controller.HostStatus `json:"hosts"`
	TotalHosts int                     `json:"total_hosts"`
}
