package server

import (
	"errors"
	"net/http"
	"strings"

	"crawlsync/internal/cluster"
)

// clusterHandler encapsulates HTTP endpoints for the distributed coordinator protocol.
type clusterHandler struct {
	service     *CrawlerService
	coordinator *cluster.Coordinator
}

// requireClusterAuth enforces constant-time bearer token authentication when expectedToken is non-empty.
// The token value is never logged or echoed in responses.
func requireClusterAuth(expectedToken string, next http.HandlerFunc) http.HandlerFunc {
	if expectedToken == "" {
		return next
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if !cluster.ConstantTimeBearerMatch(r.Header.Get("Authorization"), expectedToken) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="crawlsync-cluster"`)
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "Missing or invalid cluster bearer token")
			return
		}
		next(w, r)
	}
}

// isDynamicClusterPostRoute matches parameterized POST-only cluster endpoints so GET requests
// return 405 Method Not Allowed instead of falling through to the root static file handler.
func isDynamicClusterPostRoute(cleanPath string) bool {
	if rest, ok := strings.CutPrefix(cleanPath, "/api/cluster/workers/"); ok {
		if id, ok := strings.CutSuffix(rest, "/heartbeat"); ok {
			return id != "" && !strings.Contains(id, "/")
		}
		return false
	}
	if rest, ok := strings.CutPrefix(cleanPath, "/api/cluster/tasks/"); ok {
		if leaseID, ok := strings.CutSuffix(rest, "/ack"); ok {
			return leaseID != "" && !strings.Contains(leaseID, "/")
		}
		if leaseID, ok := strings.CutSuffix(rest, "/nack"); ok {
			return leaseID != "" && !strings.Contains(leaseID, "/")
		}
		return false
	}
	return false
}

// GET /api/cluster/status
// Mounted unauthenticated and read-only in both standalone and coordinator modes.
func (h *clusterHandler) handleClusterStatus(w http.ResponseWriter, r *http.Request) {
	status := h.service.ClusterStatus()
	writeJSON(w, http.StatusOK, status)
}

// POST /api/cluster/workers/register
func (h *clusterHandler) handleClusterWorkerRegister(w http.ResponseWriter, r *http.Request) {
	var req cluster.RegisterWorkerRequest
	if err := decodeJSONBodyWithLimit(w, r, &req, cluster.MaxControlBodyBytes); err != nil {
		writeDecodeError(w, err)
		return
	}

	resp, err := h.coordinator.RegisterWorker(req)
	if err != nil {
		mapClusterError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// POST /api/cluster/workers/{id}/heartbeat
func (h *clusterHandler) handleClusterWorkerHeartbeat(w http.ResponseWriter, r *http.Request) {
	workerID := r.PathValue("id")
	var req cluster.HeartbeatRequest
	if err := decodeJSONBodyWithLimit(w, r, &req, cluster.MaxControlBodyBytes); err != nil {
		writeDecodeError(w, err)
		return
	}

	resp, err := h.coordinator.Heartbeat(workerID, req)
	if err != nil {
		mapClusterError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// POST /api/cluster/tasks/claim
func (h *clusterHandler) handleClusterTaskClaim(w http.ResponseWriter, r *http.Request) {
	var req cluster.ClaimTasksRequest
	if err := decodeJSONBodyWithLimit(w, r, &req, cluster.MaxControlBodyBytes); err != nil {
		writeDecodeError(w, err)
		return
	}

	resp, err := h.coordinator.ClaimTasks(r.Context(), req)
	if err != nil {
		mapClusterError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// POST /api/cluster/tasks/{leaseId}/ack
func (h *clusterHandler) handleClusterTaskAck(w http.ResponseWriter, r *http.Request) {
	leaseID := r.PathValue("leaseId")
	var req cluster.TaskAckRequest
	if err := decodeJSONBodyWithLimit(w, r, &req, cluster.MaxAckBodyBytes); err != nil {
		writeDecodeError(w, err)
		return
	}

	resp, err := h.coordinator.AckTask(r.Context(), leaseID, req)
	if err != nil {
		mapClusterError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// POST /api/cluster/tasks/{leaseId}/nack
func (h *clusterHandler) handleClusterTaskNack(w http.ResponseWriter, r *http.Request) {
	leaseID := r.PathValue("leaseId")
	var req cluster.TaskNackRequest
	if err := decodeJSONBodyWithLimit(w, r, &req, cluster.MaxControlBodyBytes); err != nil {
		writeDecodeError(w, err)
		return
	}

	resp, err := h.coordinator.NackTask(r.Context(), leaseID, req)
	if err != nil {
		mapClusterError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func writeDecodeError(w http.ResponseWriter, err error) {
	var he *httpError
	if errors.As(err, &he) {
		writeError(w, he.statusCode, he.code, he.message)
		return
	}
	writeError(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
}

func mapClusterError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, cluster.ErrInvalidRequest):
		writeError(w, http.StatusBadRequest, "INVALID_REQUEST", err.Error())
	case errors.Is(err, cluster.ErrWorkerNotFound):
		writeError(w, http.StatusNotFound, "WORKER_NOT_FOUND", "Worker not found")
	case errors.Is(err, cluster.ErrLeaseConflict):
		writeError(w, http.StatusConflict, "LEASE_CONFLICT", "Lease conflict or expired")
	case errors.Is(err, cluster.ErrSessionActive):
		writeError(w, http.StatusConflict, "SESSION_ACTIVE", "A crawl session is already active")
	default:
		// Never expose local filesystem paths or internal persistence errors.
		writeError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "An unexpected internal error occurred")
	}
}
