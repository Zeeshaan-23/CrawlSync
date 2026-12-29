package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"crawlsync/internal/cluster"
	"crawlsync/internal/fetcher"
)

const testClusterToken = "crawlsync-super-secret-cluster-token-2026"

func setupClusterTestHandler(t *testing.T, token string) (*CrawlerService, *cluster.Coordinator, http.Handler, string) {
	t.Helper()

	tempDir := t.TempDir()
	storageDir := filepath.Join(tempDir, "pages")
	checkpointDir := filepath.Join(tempDir, "checkpoints")

	coord := cluster.NewCoordinator(cluster.CoordinatorConfig{
		LeaseTTL:          5 * time.Second,
		HeartbeatInterval: 1 * time.Second,
		ReaperInterval:    100 * time.Millisecond,
		AllowLocal:        true,
	})

	svc := NewCrawlerService(ServiceOptions{
		DefaultStorageDir:    storageDir,
		DefaultCheckpointDir: checkpointDir,
		AllowLocal:           true,
		Coordinator:          coord,
	})
	t.Cleanup(func() { _ = svc.StopCrawl() })

	handler := NewHandler(HandlerConfig{
		Service:      svc,
		Coordinator:  coord,
		ClusterToken: token,
	})

	return svc, coord, handler, tempDir
}

func doClusterJSONRequest(handler http.Handler, method, target, token string, body []byte) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, bytes.NewReader(body))
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func decodeAPIError(t *testing.T, rec *httptest.ResponseRecorder) APIErrorResponse {
	t.Helper()
	var errResp APIErrorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &errResp); err != nil {
		t.Fatalf("failed decoding APIErrorResponse from %q: %v", rec.Body.String(), err)
	}
	if errResp.Success {
		t.Fatalf("expected success=false in error envelope, got body: %s", rec.Body.String())
	}
	return errResp
}

func registerClusterWorkerForTest(t *testing.T, handler http.Handler, token, workerID string, concurrency int) cluster.RegisterWorkerResponse {
	t.Helper()
	payload, err := json.Marshal(cluster.RegisterWorkerRequest{
		WorkerID:    workerID,
		Concurrency: concurrency,
	})
	if err != nil {
		t.Fatalf("failed marshaling register request: %v", err)
	}
	rec := doClusterJSONRequest(handler, http.MethodPost, "/api/cluster/workers/register", token, payload)
	if rec.Code != http.StatusOK {
		t.Fatalf("register worker expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var env struct {
		Success bool                           `json:"success"`
		Data    cluster.RegisterWorkerResponse `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil || !env.Success {
		t.Fatalf("invalid register response envelope: %v (body: %s)", err, rec.Body.String())
	}
	return env.Data
}

func claimClusterTasksForTest(t *testing.T, handler http.Handler, token, workerID string, maxTasks int) cluster.ClaimTasksResponse {
	t.Helper()
	payload, err := json.Marshal(cluster.ClaimTasksRequest{
		WorkerID: workerID,
		MaxTasks: maxTasks,
	})
	if err != nil {
		t.Fatalf("failed marshaling claim request: %v", err)
	}
	rec := doClusterJSONRequest(handler, http.MethodPost, "/api/cluster/tasks/claim", token, payload)
	if rec.Code != http.StatusOK {
		t.Fatalf("claim tasks expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var env struct {
		Success bool                       `json:"success"`
		Data    cluster.ClaimTasksResponse `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil || !env.Success {
		t.Fatalf("invalid claim response envelope: %v (body: %s)", err, rec.Body.String())
	}
	return env.Data
}

func waitForClaimedTask(t *testing.T, handler http.Handler, token, workerID string, timeout time.Duration) cluster.LeasedTask {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		resp := claimClusterTasksForTest(t, handler, token, workerID, 1)
		if len(resp.Tasks) > 0 {
			return resp.Tasks[0]
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting to claim task for worker %s", workerID)
	return cluster.LeasedTask{}
}

// Test 1: Unauthenticated GET /api/cluster/status works in standalone and coordinator modes without leaking token.
func TestCluster_StatusEndpointModes(t *testing.T) {
	t.Run("StandaloneMode", func(t *testing.T) {
		_, handler, _ := setupTestHandler(t)
		rec := doClusterJSONRequest(handler, http.MethodGet, "/api/cluster/status", "", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
		}

		var env struct {
			Success bool                  `json:"success"`
			Data    cluster.ClusterStatus `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil || !env.Success {
			t.Fatalf("invalid status envelope: %v (body: %s)", err, rec.Body.String())
		}
		if env.Data.Mode != "standalone" {
			t.Errorf("expected mode standalone, got %q", env.Data.Mode)
		}
		if env.Data.Workers == nil || len(env.Data.Workers) != 0 {
			t.Errorf("expected non-nil empty workers slice, got %#v", env.Data.Workers)
		}
		if !strings.Contains(rec.Body.String(), `"hosts":[]`) {
			t.Errorf("expected JSON array hosts:[], got %s", rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), `"workers":[]`) {
			t.Errorf("expected JSON array workers:[], got %s", rec.Body.String())
		}
	})

	t.Run("CoordinatorModeUnauthenticatedNoTokenLeak", func(t *testing.T) {
		_, _, handler, _ := setupClusterTestHandler(t, testClusterToken)
		rec := doClusterJSONRequest(handler, http.MethodGet, "/api/cluster/status", "", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), testClusterToken) {
			t.Fatalf("cluster token leaked in /api/cluster/status response")
		}

		var env struct {
			Success bool                  `json:"success"`
			Data    cluster.ClusterStatus `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil || !env.Success {
			t.Fatalf("invalid status envelope: %v (body: %s)", err, rec.Body.String())
		}
		if env.Data.Mode != "coordinator" {
			t.Errorf("expected mode coordinator, got %q", env.Data.Mode)
		}
		if env.Data.Workers == nil {
			t.Errorf("expected non-nil workers slice")
		}
	})
}

// Test 2: Bearer auth enforced across all 5 worker/task endpoints when ClusterToken is configured.
func TestCluster_BearerAuthEnforcement(t *testing.T) {
	_, _, handler, _ := setupClusterTestHandler(t, testClusterToken)

	endpoints := []struct {
		name string
		path string
		body string
	}{
		{"register", "/api/cluster/workers/register", `{"worker_id":"worker-1","concurrency":2}`},
		{"heartbeat", "/api/cluster/workers/worker-1/heartbeat", `{"draining":false}`},
		{"claim", "/api/cluster/tasks/claim", `{"worker_id":"worker-1","max_tasks":1}`},
		{"ack", "/api/cluster/tasks/lease-1/ack", `{"worker_id":"worker-1","session_id":"s1","outcome":"completed"}`},
		{"nack", "/api/cluster/tasks/lease-1/nack", `{"worker_id":"worker-1","session_id":"s1","reason":"worker_shutdown"}`},
	}

	for _, ep := range endpoints {
		t.Run(ep.name+"_MissingToken", func(t *testing.T) {
			rec := doClusterJSONRequest(handler, http.MethodPost, ep.path, "", []byte(ep.body))
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("expected 401, got %d: %s", rec.Code, rec.Body.String())
			}
			if !strings.HasPrefix(rec.Header().Get("WWW-Authenticate"), "Bearer") {
				t.Errorf("expected WWW-Authenticate Bearer header, got %q", rec.Header().Get("WWW-Authenticate"))
			}
			errResp := decodeAPIError(t, rec)
			if errResp.Error.Code != "UNAUTHORIZED" {
				t.Errorf("expected code UNAUTHORIZED, got %q", errResp.Error.Code)
			}
		})

		t.Run(ep.name+"_WrongToken", func(t *testing.T) {
			rec := doClusterJSONRequest(handler, http.MethodPost, ep.path, "wrong-token", []byte(ep.body))
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("expected 401, got %d: %s", rec.Code, rec.Body.String())
			}
			errResp := decodeAPIError(t, rec)
			if errResp.Error.Code != "UNAUTHORIZED" {
				t.Errorf("expected code UNAUTHORIZED, got %q", errResp.Error.Code)
			}
		})

		t.Run(ep.name+"_ValidSchemeRequired", func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, ep.path, strings.NewReader(ep.body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Basic "+testClusterToken)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("expected 401 for non-Bearer scheme, got %d: %s", rec.Code, rec.Body.String())
			}
		})
	}

	// Valid bearer token passes auth middleware on all 5 endpoints.
	registerClusterWorkerForTest(t, handler, testClusterToken, "worker-1", 2)

	hbRec := doClusterJSONRequest(handler, http.MethodPost, "/api/cluster/workers/worker-1/heartbeat", testClusterToken, []byte(`{"draining":false}`))
	if hbRec.Code != http.StatusOK {
		t.Fatalf("heartbeat with valid token expected 200, got %d: %s", hbRec.Code, hbRec.Body.String())
	}

	claimRec := doClusterJSONRequest(handler, http.MethodPost, "/api/cluster/tasks/claim", testClusterToken, []byte(`{"worker_id":"worker-1","max_tasks":1}`))
	if claimRec.Code != http.StatusOK {
		t.Fatalf("claim with valid token expected 200, got %d: %s", claimRec.Code, claimRec.Body.String())
	}

	ackRec := doClusterJSONRequest(handler, http.MethodPost, "/api/cluster/tasks/lease-1/ack", testClusterToken, []byte(`{"worker_id":"worker-1","session_id":"s1","outcome":"completed"}`))
	if ackRec.Code != http.StatusConflict {
		t.Fatalf("ack with valid token and missing lease expected 409, got %d: %s", ackRec.Code, ackRec.Body.String())
	}

	nackRec := doClusterJSONRequest(handler, http.MethodPost, "/api/cluster/tasks/lease-1/nack", testClusterToken, []byte(`{"worker_id":"worker-1","session_id":"s1","reason":"worker_shutdown"}`))
	if nackRec.Code != http.StatusConflict {
		t.Fatalf("nack with valid token and missing lease expected 409, got %d: %s", nackRec.Code, nackRec.Body.String())
	}
}

// Test 3: Strict JSON decoding, unknown-field rejection, content-type enforcement, and 64 KiB vs 10 MiB body caps.
func TestCluster_StrictJSONAndBodyLimits(t *testing.T) {
	ts := createTestHTTPSite()
	defer ts.Close()

	svc, _, handler, tempDir := setupClusterTestHandler(t, testClusterToken)
	outsideFile := filepath.Join(tempDir, "escaped.html")
	outsideDir := filepath.Join(tempDir, "escaped_dir")

	t.Run("AckRejectsSavedPathAndStorageDir", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			body string
		}{
			{
				name: "saved_path",
				body: fmt.Sprintf(`{"worker_id":"w1","session_id":"s1","outcome":"completed","saved_path":%q}`, outsideFile),
			},
			{
				name: "storage_dir",
				body: fmt.Sprintf(`{"worker_id":"w1","session_id":"s1","outcome":"completed","storage_dir":%q}`, outsideDir),
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				rec := doClusterJSONRequest(handler, http.MethodPost, "/api/cluster/tasks/lease-x/ack", testClusterToken, []byte(tc.body))
				if rec.Code != http.StatusBadRequest {
					t.Fatalf("expected 400 for %s injection, got %d: %s", tc.name, rec.Code, rec.Body.String())
				}
				errResp := decodeAPIError(t, rec)
				if errResp.Error.Code != "INVALID_JSON" {
					t.Errorf("expected INVALID_JSON, got %q", errResp.Error.Code)
				}
				if _, err := os.Stat(outsideFile); !os.IsNotExist(err) {
					t.Fatalf("unexpected file created at %s", outsideFile)
				}
				if _, err := os.Stat(outsideDir); !os.IsNotExist(err) {
					t.Fatalf("unexpected directory created at %s", outsideDir)
				}
			})
		}
	})

	t.Run("TrailingJSONRejected", func(t *testing.T) {
		body := []byte(`{"worker_id":"w1","concurrency":2}{"extra":true}`)
		rec := doClusterJSONRequest(handler, http.MethodPost, "/api/cluster/workers/register", testClusterToken, body)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for trailing JSON, got %d: %s", rec.Code, rec.Body.String())
		}
		errResp := decodeAPIError(t, rec)
		if errResp.Error.Code != "INVALID_JSON" {
			t.Errorf("expected INVALID_JSON, got %q", errResp.Error.Code)
		}
	})

	t.Run("UnsupportedMediaTypeRejected", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/cluster/workers/register", strings.NewReader(`{"worker_id":"w1","concurrency":2}`))
		req.Header.Set("Content-Type", "text/plain")
		req.Header.Set("Authorization", "Bearer "+testClusterToken)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnsupportedMediaType {
			t.Fatalf("expected 415, got %d: %s", rec.Code, rec.Body.String())
		}
		errResp := decodeAPIError(t, rec)
		if errResp.Error.Code != "UNSUPPORTED_MEDIA_TYPE" {
			t.Errorf("expected UNSUPPORTED_MEDIA_TYPE, got %q", errResp.Error.Code)
		}
	})

	t.Run("ControlEndpointsEnforce64KiBCap", func(t *testing.T) {
		padding := strings.Repeat("a", int(cluster.MaxControlBodyBytes)+128)
		cases := []struct {
			name string
			path string
			body string
		}{
			{"register", "/api/cluster/workers/register", fmt.Sprintf(`{"worker_id":"%s","concurrency":1}`, padding)},
			{"heartbeat", "/api/cluster/workers/w1/heartbeat", fmt.Sprintf(`{"draining":false,"pad":"%s"}`, padding)},
			{"claim", "/api/cluster/tasks/claim", fmt.Sprintf(`{"worker_id":"%s","max_tasks":1}`, padding)},
			{"nack", "/api/cluster/tasks/l1/nack", fmt.Sprintf(`{"worker_id":"w1","session_id":"s1","reason":"retryable_error","error":"%s"}`, padding)},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				rec := doClusterJSONRequest(handler, http.MethodPost, tc.path, testClusterToken, []byte(tc.body))
				if rec.Code != http.StatusRequestEntityTooLarge {
					t.Fatalf("expected 413 for oversized %s body, got %d: %s", tc.name, rec.Code, rec.Body.String())
				}
				errResp := decodeAPIError(t, rec)
				if errResp.Error.Code != "PAYLOAD_TOO_LARGE" {
					t.Errorf("expected PAYLOAD_TOO_LARGE, got %q", errResp.Error.Code)
				}
				if !strings.Contains(errResp.Error.Message, "64KB") {
					t.Errorf("expected 64KB cap in error message, got %q", errResp.Error.Message)
				}
			})
		}
	})

	t.Run("AckEnforces10MiBCap", func(t *testing.T) {
		oversized := fmt.Sprintf(`{"worker_id":"w1","session_id":"s1","outcome":"completed","error":"%s"}`,
			strings.Repeat("x", int(cluster.MaxAckBodyBytes)+128))
		rec := doClusterJSONRequest(handler, http.MethodPost, "/api/cluster/tasks/l1/ack", testClusterToken, []byte(oversized))
		if rec.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("expected 413 for oversized ack body, got %d: %s", rec.Code, rec.Body.String())
		}
		errResp := decodeAPIError(t, rec)
		if errResp.Error.Code != "PAYLOAD_TOO_LARGE" {
			t.Errorf("expected PAYLOAD_TOO_LARGE, got %q", errResp.Error.Code)
		}
		if !strings.Contains(errResp.Error.Message, "10MB") {
			t.Errorf("expected 10MB cap in error message, got %q", errResp.Error.Message)
		}
	})

	t.Run("AckAccepts5MiBRawBase64HTML", func(t *testing.T) {
		respectRobots := false
		zeroDelay := int64(0)
		if _, err := svc.StartCrawl(StartCrawlRequest{
			URL:           ts.URL + "/",
			Workers:       1,
			MaxPages:      1,
			MaxDepth:      intPtr(0),
			RespectRobots: &respectRobots,
			DomainDelayMs: &zeroDelay,
		}); err != nil {
			t.Fatalf("StartCrawl failed: %v", err)
		}

		registerClusterWorkerForTest(t, handler, testClusterToken, "worker-big", 1)
		task := waitForClaimedTask(t, handler, testClusterToken, "worker-big", 2*time.Second)

		rawHTML := make([]byte, fetcher.DefaultMaxBodySize)
		prefix := []byte("<html><body>")
		suffix := []byte("</body></html>")
		copy(rawHTML, prefix)
		for i := len(prefix); i < len(rawHTML)-len(suffix); i++ {
			rawHTML[i] = 'a'
		}
		copy(rawHTML[len(rawHTML)-len(suffix):], suffix)

		ackPayload, err := json.Marshal(cluster.TaskAckRequest{
			WorkerID:    "worker-big",
			SessionID:   task.SessionID,
			Outcome:     cluster.OutcomeCompleted,
			StatusCode:  http.StatusOK,
			DurationMs:  15,
			ContentType: "text/html; charset=utf-8",
			Body:        rawHTML,
		})
		if err != nil {
			t.Fatalf("failed marshaling 5MiB ack: %v", err)
		}
		if int64(len(ackPayload)) >= cluster.MaxAckBodyBytes {
			t.Fatalf("expected encoded 5MiB payload (%d bytes) < %d", len(ackPayload), cluster.MaxAckBodyBytes)
		}

		rec := doClusterJSONRequest(handler, http.MethodPost, "/api/cluster/tasks/"+task.LeaseID+"/ack", testClusterToken, ackPayload)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 for valid 5MiB raw HTML ack, got %d: %s", rec.Code, rec.Body.String())
		}
		waitForState(t, svc, StateCompleted, 2*time.Second)
	})
}

// Test 4: Error mapping (409 LEASE_CONFLICT, 404 WORKER_NOT_FOUND) and 405 on GET for POST-only cluster routes.
func TestCluster_ErrorMappingAndMethodGuards(t *testing.T) {
	ts := createTestHTTPSite()
	defer ts.Close()

	svc, _, handler, _ := setupClusterTestHandler(t, testClusterToken)

	t.Run("UnknownWorkerHeartbeatReturns404", func(t *testing.T) {
		rec := doClusterJSONRequest(handler, http.MethodPost, "/api/cluster/workers/no-such-worker/heartbeat", testClusterToken, []byte(`{"draining":false}`))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("expected 404, got %d: %s", rec.Code, rec.Body.String())
		}
		errResp := decodeAPIError(t, rec)
		if errResp.Error.Code != "WORKER_NOT_FOUND" {
			t.Errorf("expected WORKER_NOT_FOUND, got %q", errResp.Error.Code)
		}
	})

	t.Run("GetOnPostOnlyClusterRoutesReturns405", func(t *testing.T) {
		postRoutes := []string{
			"/api/cluster/workers/register",
			"/api/cluster/tasks/claim",
			"/api/cluster/workers/worker-1/heartbeat",
			"/api/cluster/tasks/lease-1/ack",
			"/api/cluster/tasks/lease-1/nack",
		}
		for _, p := range postRoutes {
			req := httptest.NewRequest(http.MethodGet, p, nil)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusMethodNotAllowed {
				t.Errorf("GET %s expected 405, got %d (body: %s)", p, rec.Code, rec.Body.String())
			}
			if allow := rec.Header().Get("Allow"); allow != "POST" {
				t.Errorf("GET %s expected Allow: POST, got %q", p, allow)
			}
		}
	})

	t.Run("WrongOwnerAckAndNackReturn409", func(t *testing.T) {
		respectRobots := false
		zeroDelay := int64(0)
		if _, err := svc.StartCrawl(StartCrawlRequest{
			URL:           ts.URL + "/",
			Workers:       1,
			MaxPages:      2,
			MaxDepth:      intPtr(0),
			RespectRobots: &respectRobots,
			DomainDelayMs: &zeroDelay,
		}); err != nil {
			t.Fatalf("StartCrawl failed: %v", err)
		}

		registerClusterWorkerForTest(t, handler, testClusterToken, "owner-w", 1)
		registerClusterWorkerForTest(t, handler, testClusterToken, "imposter-w", 1)
		task := waitForClaimedTask(t, handler, testClusterToken, "owner-w", 2*time.Second)

		wrongAck, _ := json.Marshal(cluster.TaskAckRequest{
			WorkerID:   "imposter-w",
			SessionID:  task.SessionID,
			Outcome:    cluster.OutcomeCompleted,
			StatusCode: http.StatusOK,
		})
		ackRec := doClusterJSONRequest(handler, http.MethodPost, "/api/cluster/tasks/"+task.LeaseID+"/ack", testClusterToken, wrongAck)
		if ackRec.Code != http.StatusConflict {
			t.Fatalf("wrong-owner ACK expected 409, got %d: %s", ackRec.Code, ackRec.Body.String())
		}
		if code := decodeAPIError(t, ackRec).Error.Code; code != "LEASE_CONFLICT" {
			t.Errorf("expected LEASE_CONFLICT, got %q", code)
		}

		wrongNack, _ := json.Marshal(cluster.TaskNackRequest{
			WorkerID:  "imposter-w",
			SessionID: task.SessionID,
			Reason:    cluster.ReasonWorkerShutdown,
		})
		nackRec := doClusterJSONRequest(handler, http.MethodPost, "/api/cluster/tasks/"+task.LeaseID+"/nack", testClusterToken, wrongNack)
		if nackRec.Code != http.StatusConflict {
			t.Fatalf("wrong-owner NACK expected 409, got %d: %s", nackRec.Code, nackRec.Body.String())
		}
		if code := decodeAPIError(t, nackRec).Error.Code; code != "LEASE_CONFLICT" {
			t.Errorf("expected LEASE_CONFLICT, got %q", code)
		}
	})
}

// Test 5: NewServer fails closed on non-loopback coordinator binds without ClusterToken.
func TestCluster_NewServerBindValidation(t *testing.T) {
	tempDir := t.TempDir()
	coord := cluster.NewCoordinator(cluster.CoordinatorConfig{AllowLocal: true})

	coordSvc := NewCrawlerService(ServiceOptions{
		DefaultStorageDir:    filepath.Join(tempDir, "coord_pages"),
		DefaultCheckpointDir: filepath.Join(tempDir, "coord_checkpoints"),
		AllowLocal:           true,
		Coordinator:          coord,
	})
	standaloneSvc := NewCrawlerService(ServiceOptions{
		DefaultStorageDir:    filepath.Join(tempDir, "std_pages"),
		DefaultCheckpointDir: filepath.Join(tempDir, "std_checkpoints"),
		AllowLocal:           true,
	})

	cases := []struct {
		name      string
		svc       *CrawlerService
		coord     *cluster.Coordinator
		host      string
		token     string
		wantError bool
	}{
		{"CoordinatorNonLoopback0000NoTokenFails", coordSvc, coord, "0.0.0.0", "", true},
		{"CoordinatorNonLoopbackLANNoTokenFails", coordSvc, coord, "192.168.1.5", "", true},
		{"CoordinatorEmptyHostDefaultsLoopbackSucceeds", coordSvc, coord, "", "", false},
		{"CoordinatorLoopbackNoTokenSucceeds", coordSvc, coord, "127.0.0.1", "", false},
		{"CoordinatorNonLoopbackWithTokenSucceeds", coordSvc, coord, "0.0.0.0", testClusterToken, false},
		{"StandaloneNonLoopbackNoTokenAllowed", standaloneSvc, nil, "0.0.0.0", "", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, err := NewServer(ServerConfig{
				Host:          tc.host,
				Port:          0,
				EphemeralPort: true,
				Service:       tc.svc,
				Coordinator:   tc.coord,
				ClusterToken:  tc.token,
			})
			if tc.wantError {
				if err == nil {
					t.Fatalf("expected NewServer to fail for %s, got nil error", tc.name)
				}
				return
			}
			if err != nil {
				t.Fatalf("expected NewServer to succeed for %s, got error: %v", tc.name, err)
			}
			if srv == nil {
				t.Fatalf("expected non-nil server")
			}
		})
	}
}

// Test 6: Full CrawlerService coordinator-mode crawlRunner lifecycle (start -> claim -> ack -> pause -> resume -> stop).
func TestCluster_CoordinatorCrawlRunnerLifecycle(t *testing.T) {
	ts := createTestHTTPSite()
	defer ts.Close()

	svc, _, handler, _ := setupClusterTestHandler(t, testClusterToken)

	// Start via HTTP /api/crawl/start to verify full REST API reuse in coordinator mode.
	startBody := fmt.Sprintf(`{"url":"%s/","workers":2,"max_pages":4,"max_depth":2,"respect_robots":false,"domain_delay_ms":0}`, ts.URL)
	startRec := doClusterJSONRequest(handler, http.MethodPost, "/api/crawl/start", testClusterToken, []byte(startBody))
	if startRec.Code != http.StatusAccepted {
		t.Fatalf("POST /api/crawl/start expected 202, got %d: %s", startRec.Code, startRec.Body.String())
	}

	reg := registerClusterWorkerForTest(t, handler, testClusterToken, "worker-life-1", 2)
	if reg.SessionID == "" {
		t.Fatalf("expected active session_id on register response")
	}

	// Claim and ACK seed URL with discovered child link /p1.
	seedTask := waitForClaimedTask(t, handler, testClusterToken, "worker-life-1", 2*time.Second)
	seedAck, _ := json.Marshal(cluster.TaskAckRequest{
		WorkerID:    "worker-life-1",
		SessionID:   seedTask.SessionID,
		Outcome:     cluster.OutcomeCompleted,
		StatusCode:  http.StatusOK,
		DurationMs:  10,
		ContentType: "text/html; charset=utf-8",
		Body:        []byte(`<html><body><a href="` + ts.URL + `/p1">P1</a></body></html>`),
		Links:       []string{ts.URL + "/p1"},
	})
	ackRec := doClusterJSONRequest(handler, http.MethodPost, "/api/cluster/tasks/"+seedTask.LeaseID+"/ack", testClusterToken, seedAck)
	if ackRec.Code != http.StatusOK {
		t.Fatalf("seed ACK expected 200, got %d: %s", ackRec.Code, ackRec.Body.String())
	}

	// Pause via /api/crawl/pause; claims must return zero tasks while paused.
	pauseRec := doClusterJSONRequest(handler, http.MethodPost, "/api/crawl/pause", testClusterToken, nil)
	if pauseRec.Code != http.StatusOK {
		t.Fatalf("POST /api/crawl/pause expected 200, got %d: %s", pauseRec.Code, pauseRec.Body.String())
	}
	if st := svc.GetStatus().State; st != StatePaused {
		t.Fatalf("expected StatePaused, got %s", st)
	}
	pausedClaim := claimClusterTasksForTest(t, handler, testClusterToken, "worker-life-1", 2)
	if len(pausedClaim.Tasks) != 0 {
		t.Fatalf("expected 0 tasks claimed while paused, got %d", len(pausedClaim.Tasks))
	}

	// Resume via /api/crawl/resume; child task /p1 must become claimable again.
	resumeRec := doClusterJSONRequest(handler, http.MethodPost, "/api/crawl/resume", testClusterToken, nil)
	if resumeRec.Code != http.StatusOK {
		t.Fatalf("POST /api/crawl/resume expected 200, got %d: %s", resumeRec.Code, resumeRec.Body.String())
	}
	if st := svc.GetStatus().State; st != StateRunning {
		t.Fatalf("expected StateRunning, got %s", st)
	}

	childTask := waitForClaimedTask(t, handler, testClusterToken, "worker-life-1", 2*time.Second)
	if !strings.HasSuffix(childTask.URL, "/p1") {
		t.Errorf("expected claimed child URL ending in /p1, got %s", childTask.URL)
	}

	// Verify /api/workers and /api/cluster/status expose live coordinator telemetry.
	workersRec := doClusterJSONRequest(handler, http.MethodGet, "/api/workers", "", nil)
	if workersRec.Code != http.StatusOK {
		t.Fatalf("GET /api/workers expected 200, got %d: %s", workersRec.Code, workersRec.Body.String())
	}
	clusterStatus := svc.ClusterStatus()
	if clusterStatus.Mode != "coordinator" || clusterStatus.TotalWorkers != 1 || clusterStatus.ActiveLeases != 1 {
		t.Errorf("unexpected cluster status: %+v", clusterStatus)
	}

	// Stop cleanly while child lease is active.
	stopRec := doClusterJSONRequest(handler, http.MethodPost, "/api/crawl/stop", testClusterToken, nil)
	if stopRec.Code != http.StatusOK {
		t.Fatalf("POST /api/crawl/stop expected 200, got %d: %s", stopRec.Code, stopRec.Body.String())
	}
	if st := svc.GetStatus().State; st != StateStopped {
		t.Fatalf("expected StateStopped after stop, got %s", st)
	}

	// Late ACK after Stop must fail with 409 LEASE_CONFLICT.
	lateAck, _ := json.Marshal(cluster.TaskAckRequest{
		WorkerID:   "worker-life-1",
		SessionID:  childTask.SessionID,
		Outcome:    cluster.OutcomeCompleted,
		StatusCode: http.StatusOK,
	})
	lateAckRec := doClusterJSONRequest(handler, http.MethodPost, "/api/cluster/tasks/"+childTask.LeaseID+"/ack", testClusterToken, lateAck)
	if lateAckRec.Code != http.StatusConflict {
		t.Fatalf("late ACK after stop expected 409, got %d: %s", lateAckRec.Code, lateAckRec.Body.String())
	}
}

// Test 7: Mutating crawl controls require the cluster token when one is configured (SEC-01);
// read-only endpoints stay open, and without a token nothing changes.
func TestCluster_CrawlControlsRequireToken(t *testing.T) {
	controls := []string{"start", "pause", "resume", "stop", "checkpoint"}

	svc, _, handler, _ := setupClusterTestHandler(t, testClusterToken)
	before := svc.GetStatus().State
	for _, action := range controls {
		target := "/api/crawl/" + action
		for _, token := range []string{"", "wrong-token"} {
			rec := doClusterJSONRequest(handler, http.MethodPost, target, token, []byte(`{"url":"http://127.0.0.1:1/"}`))
			if rec.Code != http.StatusUnauthorized {
				t.Errorf("%s with token %q: expected 401, got %d: %s", target, token, rec.Code, rec.Body.String())
			}
		}
	}
	if st := svc.GetStatus().State; st != before {
		t.Errorf("rejected requests changed crawl state from %s to %s", before, st)
	}
	rec := doClusterJSONRequest(handler, http.MethodPost, "/api/crawl/pause", testClusterToken, nil)
	if rec.Code == http.StatusUnauthorized {
		t.Errorf("valid token was rejected: %s", rec.Body.String())
	}
	if rec := doClusterJSONRequest(handler, http.MethodGet, "/api/crawl/status", "", nil); rec.Code != http.StatusOK {
		t.Errorf("GET /api/crawl/status should stay open, got %d", rec.Code)
	}

	_, _, open, _ := setupClusterTestHandler(t, "")
	for _, action := range controls {
		rec := doClusterJSONRequest(open, http.MethodPost, "/api/crawl/"+action, "", []byte(`{}`))
		if rec.Code == http.StatusUnauthorized {
			t.Errorf("%s must not require a token when none is configured", action)
		}
	}
}
