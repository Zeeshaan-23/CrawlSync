package cluster

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"crawlsync/internal/controller"
	"crawlsync/internal/urlmanager"
)

func writeTestJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"success": true,
		"data":    data,
	})
}

func writeTestErr(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"success": false,
		"error": map[string]string{
			"code":    code,
			"message": msg,
		},
	})
}

func mapClusterErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrInvalidRequest):
		writeTestErr(w, http.StatusBadRequest, "INVALID_REQUEST", err.Error())
	case errors.Is(err, ErrWorkerNotFound):
		writeTestErr(w, http.StatusNotFound, "WORKER_NOT_FOUND", err.Error())
	case errors.Is(err, ErrLeaseConflict):
		writeTestErr(w, http.StatusConflict, "LEASE_CONFLICT", err.Error())
	case errors.Is(err, ErrSessionActive):
		writeTestErr(w, http.StatusConflict, "SESSION_ACTIVE", err.Error())
	default:
		writeTestErr(w, http.StatusInternalServerError, "INTERNAL_ERROR", err.Error())
	}
}

func newCoordinatorTestServer(t *testing.T, coord *Coordinator, token string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	auth := func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if token != "" && !ConstantTimeBearerMatch(r.Header.Get("Authorization"), token) {
				writeTestErr(w, http.StatusUnauthorized, "UNAUTHORIZED", "unauthorized")
				return
			}
			next(w, r)
		}
	}

	mux.HandleFunc("POST /api/cluster/workers/register", auth(func(w http.ResponseWriter, r *http.Request) {
		var req RegisterWorkerRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeTestErr(w, http.StatusBadRequest, "BAD_JSON", err.Error())
			return
		}
		resp, err := coord.RegisterWorker(req)
		if err != nil {
			mapClusterErr(w, err)
			return
		}
		writeTestJSON(w, http.StatusOK, resp)
	}))

	mux.HandleFunc("POST /api/cluster/workers/{id}/heartbeat", auth(func(w http.ResponseWriter, r *http.Request) {
		var req HeartbeatRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeTestErr(w, http.StatusBadRequest, "BAD_JSON", err.Error())
			return
		}
		resp, err := coord.Heartbeat(r.PathValue("id"), req)
		if err != nil {
			mapClusterErr(w, err)
			return
		}
		writeTestJSON(w, http.StatusOK, resp)
	}))

	mux.HandleFunc("POST /api/cluster/tasks/claim", auth(func(w http.ResponseWriter, r *http.Request) {
		var req ClaimTasksRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeTestErr(w, http.StatusBadRequest, "BAD_JSON", err.Error())
			return
		}
		resp, err := coord.ClaimTasks(r.Context(), req)
		if err != nil {
			mapClusterErr(w, err)
			return
		}
		writeTestJSON(w, http.StatusOK, resp)
	}))

	mux.HandleFunc("POST /api/cluster/tasks/{leaseId}/ack", auth(func(w http.ResponseWriter, r *http.Request) {
		var req TaskAckRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeTestErr(w, http.StatusBadRequest, "BAD_JSON", err.Error())
			return
		}
		resp, err := coord.AckTask(r.Context(), r.PathValue("leaseId"), req)
		if err != nil {
			mapClusterErr(w, err)
			return
		}
		writeTestJSON(w, http.StatusOK, resp)
	}))

	mux.HandleFunc("POST /api/cluster/tasks/{leaseId}/nack", auth(func(w http.ResponseWriter, r *http.Request) {
		var req TaskNackRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeTestErr(w, http.StatusBadRequest, "BAD_JSON", err.Error())
			return
		}
		resp, err := coord.NackTask(r.Context(), r.PathValue("leaseId"), req)
		if err != nil {
			mapClusterErr(w, err)
			return
		}
		writeTestJSON(w, http.StatusOK, resp)
	}))

	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestWorker_LifecycleFetchAndAck(t *testing.T) {
	var robotsHits atomic.Int32
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/robots.txt":
			robotsHits.Add(1)
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("User-agent: *\nAllow: /\n"))
		case "/":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<html><body><a href="/page2">Next</a><a href="https://external.example/skip">Ext</a></body></html>`))
		case "/page2":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><body>page two</body></html>`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer origin.Close()

	coord := NewCoordinator(CoordinatorConfig{
		LeaseTTL:          5 * time.Second,
		HeartbeatInterval: 150 * time.Millisecond,
		ReaperInterval:    100 * time.Millisecond,
		AllowLocal:        true,
	})
	coordSrv := newCoordinatorTestServer(t, coord, "worker-secret")

	dir := t.TempDir()
	mgr := urlmanager.NewManager()
	runner, err := coord.AttachSession(controller.Config{
		StartURL:       origin.URL + "/",
		MaxPages:       10,
		MaxDepth:       1,
		StorageDir:     filepath.Join(dir, "pages"),
		CheckpointDir:  filepath.Join(dir, "cp"),
		SameDomainOnly: true,
		AllowLocal:     true,
		RespectRobots:  boolPtr(true),
		DomainDelay:    durPtr(0),
	}, mgr)
	if err != nil {
		t.Fatalf("AttachSession failed: %v", err)
	}

	runCtx, runCancel := context.WithCancel(context.Background())
	runDone := make(chan error, 1)
	go func() { runDone <- runner.Run(runCtx) }()
	defer func() {
		runCancel()
		<-runDone
	}()

	workerID := GenerateWorkerID()
	if err := ValidateWorkerID(workerID); err != nil {
		t.Fatalf("GenerateWorkerID produced invalid id %q: %v", workerID, err)
	}

	worker, err := NewWorker(WorkerConfig{
		CoordinatorURL: coordSrv.URL,
		WorkerID:       workerID,
		Concurrency:    2,
		AllowLocal:     true,
		ClusterToken:   "worker-secret",
	})
	if err != nil {
		t.Fatalf("NewWorker failed: %v", err)
	}

	wCtx, wCancel := context.WithCancel(context.Background())
	wDone := make(chan error, 1)
	go func() { wDone <- worker.Run(wCtx) }()

	waitForCondition(t, 5*time.Second, "both pages crawled and saved", func() bool {
		st := mgr.GetStats()
		return st.Completed == 2 && st.Pending == 0 && st.InProgress == 0
	})

	wCancel()
	<-wDone

	if hits := robotsHits.Load(); hits != 1 {
		t.Fatalf("expected exactly 1 central /robots.txt fetch, got %d", hits)
	}
	rootItem, ok := mgr.GetStatus(origin.URL + "/")
	if !ok || rootItem.SavedPath == "" {
		t.Fatalf("expected root SavedPath populated, got %+v", rootItem)
	}
	data, err := os.ReadFile(rootItem.SavedPath)
	if err != nil || !strings.Contains(string(data), "/page2") {
		t.Fatalf("saved HTML missing expected content: err=%v len=%d", err, len(data))
	}
}

func TestWorker_EnforcesOwnAllowLocalAndCachesFetcher(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html>external</html>"))
	}))
	defer other.Close()

	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/dest", http.StatusFound)
	}))
	defer origin.Close()

	parsedOrigin, err := url.Parse(origin.URL)
	if err != nil {
		t.Fatalf("url.Parse failed: %v", err)
	}

	// 1. Worker with AllowLocal: false MUST block loopback target despite task payload.
	restrictedWorker, err := NewWorker(WorkerConfig{
		CoordinatorURL: "http://127.0.0.1:9",
		WorkerID:       "restricted-w1",
		Concurrency:    1,
		AllowLocal:     false,
	})
	if err != nil {
		t.Fatalf("NewWorker failed: %v", err)
	}
	task := LeasedTask{
		SeedHost:         parsedOrigin.Hostname(),
		SameDomainOnly:   true,
		RequestTimeoutMs: 2000,
	}
	f1 := restrictedWorker.getFetcher(task)
	f2 := restrictedWorker.getFetcher(task)
	if f1 != f2 {
		t.Fatal("expected cached *fetcher.Fetcher for identical (seedHost, sameDomainOnly, timeoutMs)")
	}
	res := f1.Fetch(context.Background(), origin.URL+"/")
	if res.Error == nil {
		t.Fatal("expected SSRF error when worker AllowLocal=false fetches loopback origin")
	}

	// 2. Worker with AllowLocal: true and SameDomainOnly: true blocks cross-domain redirect.
	localWorker, err := NewWorker(WorkerConfig{
		CoordinatorURL: "http://127.0.0.1:9",
		WorkerID:       "local-w1",
		Concurrency:    1,
		AllowLocal:     true,
	})
	if err != nil {
		t.Fatalf("NewWorker failed: %v", err)
	}
	localTask := LeasedTask{
		SeedHost:         "example.com",
		SameDomainOnly:   true,
		RequestTimeoutMs: 2000,
	}
	redirRes := localWorker.getFetcher(localTask).Fetch(context.Background(), origin.URL+"/")
	if redirRes.Error == nil || !strings.Contains(redirRes.Error.Error(), "cross-domain redirect") {
		t.Fatalf("expected cross-domain redirect error, got %v", redirRes.Error)
	}
}

func TestWorker_Handles409And404Heartbeat(t *testing.T) {
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html>ok</html>"))
	}))
	defer origin.Close()

	var registerCalls atomic.Int32
	var hbCalls atomic.Int32
	var claimedOnce atomic.Bool
	var ackGot409 atomic.Bool

	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/cluster/workers/register", func(w http.ResponseWriter, r *http.Request) {
		registerCalls.Add(1)
		writeTestJSON(w, http.StatusOK, RegisterWorkerResponse{
			WorkerID:            "w-resilient",
			LeaseTTLMs:          2000,
			HeartbeatIntervalMs: 100,
			SessionID:           "sess-1",
		})
	})
	mux.HandleFunc("POST /api/cluster/workers/{id}/heartbeat", func(w http.ResponseWriter, r *http.Request) {
		if hbCalls.Add(1) == 1 {
			// Force automatic re-registration on first heartbeat.
			writeTestErr(w, http.StatusNotFound, "WORKER_NOT_FOUND", "unknown worker")
			return
		}
		writeTestJSON(w, http.StatusOK, HeartbeatResponse{
			RenewedLeases:       0,
			LeaseTTLMs:          2000,
			HeartbeatIntervalMs: 100,
			SessionID:           "sess-1",
		})
	})
	mux.HandleFunc("POST /api/cluster/tasks/claim", func(w http.ResponseWriter, r *http.Request) {
		if claimedOnce.CompareAndSwap(false, true) {
			writeTestJSON(w, http.StatusOK, ClaimTasksResponse{
				Tasks: []LeasedTask{{
					LeaseID:          "stale-lease",
					SessionID:        "sess-1",
					URL:              origin.URL + "/",
					Depth:            0,
					SameDomainOnly:   true,
					RequestTimeoutMs: 2000,
				}},
			})
			return
		}
		writeTestJSON(w, http.StatusOK, ClaimTasksResponse{Tasks: []LeasedTask{}, PollAfterMs: 50})
	})
	mux.HandleFunc("POST /api/cluster/tasks/{leaseId}/ack", func(w http.ResponseWriter, r *http.Request) {
		ackGot409.Store(true)
		writeTestErr(w, http.StatusConflict, "LEASE_CONFLICT", "lease expired")
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	worker, err := NewWorker(WorkerConfig{
		CoordinatorURL: srv.URL,
		WorkerID:       "w-resilient",
		Concurrency:    1,
		AllowLocal:     true,
	})
	if err != nil {
		t.Fatalf("NewWorker failed: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- worker.Run(ctx) }()

	waitForCondition(t, 3*time.Second, "409 ACK handled and 404 heartbeat re-registered", func() bool {
		return ackGot409.Load() && registerCalls.Load() >= 2
	})

	cancel()
	<-done
}

func TestWorker_GracefulShutdownNacksActiveLeases(t *testing.T) {
	fetchStarted := make(chan struct{}, 1)
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case fetchStarted <- struct{}{}:
		default:
		}
		<-r.Context().Done()
	}))
	defer origin.Close()

	var mu sync.Mutex
	var sawDraining bool
	var nackReasons []string

	coord := NewCoordinator(CoordinatorConfig{
		LeaseTTL:          10 * time.Second,
		HeartbeatInterval: 5 * time.Second,
		ReaperInterval:    5 * time.Second,
		AllowLocal:        true,
	})
	dir := t.TempDir()
	mgr := urlmanager.NewManager()
	runner, err := coord.AttachSession(controller.Config{
		StartURL:      origin.URL + "/slow",
		MaxPages:      5,
		MaxDepth:      0,
		StorageDir:    filepath.Join(dir, "pages"),
		CheckpointDir: filepath.Join(dir, "cp"),
		AllowLocal:    true,
		RespectRobots: boolPtr(false),
		DomainDelay:   durPtr(0),
	}, mgr)
	if err != nil {
		t.Fatalf("AttachSession failed: %v", err)
	}
	runCtx, runCancel := context.WithCancel(context.Background())
	runDone := make(chan error, 1)
	go func() { runDone <- runner.Run(runCtx) }()
	defer func() {
		runCancel()
		<-runDone
	}()

	waitForCondition(t, time.Second, "seed scheduled", func() bool {
		return mgr.GetStats().TotalDiscovered == 1
	})

	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/cluster/workers/register", func(w http.ResponseWriter, r *http.Request) {
		var req RegisterWorkerRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		resp, err := coord.RegisterWorker(req)
		if err != nil {
			mapClusterErr(w, err)
			return
		}
		writeTestJSON(w, http.StatusOK, resp)
	})
	mux.HandleFunc("POST /api/cluster/workers/{id}/heartbeat", func(w http.ResponseWriter, r *http.Request) {
		var req HeartbeatRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Draining {
			mu.Lock()
			sawDraining = true
			mu.Unlock()
		}
		resp, err := coord.Heartbeat(r.PathValue("id"), req)
		if err != nil {
			mapClusterErr(w, err)
			return
		}
		writeTestJSON(w, http.StatusOK, resp)
	})
	mux.HandleFunc("POST /api/cluster/tasks/claim", func(w http.ResponseWriter, r *http.Request) {
		var req ClaimTasksRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		resp, err := coord.ClaimTasks(r.Context(), req)
		if err != nil {
			mapClusterErr(w, err)
			return
		}
		writeTestJSON(w, http.StatusOK, resp)
	})
	mux.HandleFunc("POST /api/cluster/tasks/{leaseId}/nack", func(w http.ResponseWriter, r *http.Request) {
		var req TaskNackRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		nackReasons = append(nackReasons, req.Reason)
		mu.Unlock()
		resp, err := coord.NackTask(r.Context(), r.PathValue("leaseId"), req)
		if err != nil {
			mapClusterErr(w, err)
			return
		}
		writeTestJSON(w, http.StatusOK, resp)
	})
	coordSrv := httptest.NewServer(mux)
	defer coordSrv.Close()

	worker, err := NewWorker(WorkerConfig{
		CoordinatorURL:  coordSrv.URL,
		WorkerID:        "w-shutdown",
		Concurrency:     1,
		AllowLocal:      true,
		ShutdownTimeout: 3 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewWorker failed: %v", err)
	}

	wCtx, wCancel := context.WithCancel(context.Background())
	wDone := make(chan error, 1)
	go func() { wDone <- worker.Run(wCtx) }()

	<-fetchStarted
	wCancel()
	<-wDone

	mu.Lock()
	draining := sawDraining
	reasons := append([]string(nil), nackReasons...)
	mu.Unlock()

	if !draining {
		t.Fatal("expected final draining=true heartbeat on shutdown")
	}
	if len(reasons) != 1 || reasons[0] != ReasonWorkerShutdown {
		t.Fatalf("expected single worker_shutdown NACK, got %v", reasons)
	}
	item, _ := mgr.GetStatus(origin.URL + "/slow")
	if item.Status != urlmanager.StatusPending {
		t.Fatalf("expected URL immediately returned to pending after shutdown NACK, got %+v", item)
	}
}

func TestWorker_RetryableVsPermanentErrors(t *testing.T) {
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/retry":
			w.Header().Set("Retry-After", "5")
			w.WriteHeader(http.StatusTooManyRequests)
		case "/perm":
			http.NotFound(w, r)
		case "/nonhtml":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"hello":"world"}`))
		}
	}))
	defer origin.Close()

	var mu sync.Mutex
	var nacks []TaskNackRequest
	var acks []TaskAckRequest
	tasks := []LeasedTask{
		{LeaseID: "l1", SessionID: "s1", URL: origin.URL + "/retry", SameDomainOnly: true, RequestTimeoutMs: 2000},
		{LeaseID: "l2", SessionID: "s1", URL: origin.URL + "/perm", SameDomainOnly: true, RequestTimeoutMs: 2000},
		{LeaseID: "l3", SessionID: "s1", URL: origin.URL + "/nonhtml", SameDomainOnly: true, RequestTimeoutMs: 2000},
	}
	var dispatched atomic.Bool

	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/cluster/workers/register", func(w http.ResponseWriter, r *http.Request) {
		writeTestJSON(w, http.StatusOK, RegisterWorkerResponse{
			WorkerID:            "w-errors",
			LeaseTTLMs:          10000,
			HeartbeatIntervalMs: 5000,
			SessionID:           "s1",
		})
	})
	mux.HandleFunc("POST /api/cluster/workers/{id}/heartbeat", func(w http.ResponseWriter, r *http.Request) {
		writeTestJSON(w, http.StatusOK, HeartbeatResponse{LeaseTTLMs: 10000, HeartbeatIntervalMs: 5000, SessionID: "s1"})
	})
	mux.HandleFunc("POST /api/cluster/tasks/claim", func(w http.ResponseWriter, r *http.Request) {
		if dispatched.CompareAndSwap(false, true) {
			writeTestJSON(w, http.StatusOK, ClaimTasksResponse{Tasks: tasks})
			return
		}
		writeTestJSON(w, http.StatusOK, ClaimTasksResponse{Tasks: []LeasedTask{}, PollAfterMs: 50})
	})
	mux.HandleFunc("POST /api/cluster/tasks/{leaseId}/nack", func(w http.ResponseWriter, r *http.Request) {
		var req TaskNackRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		nacks = append(nacks, req)
		mu.Unlock()
		writeTestJSON(w, http.StatusOK, TaskNackResponse{Status: "retrying"})
	})
	mux.HandleFunc("POST /api/cluster/tasks/{leaseId}/ack", func(w http.ResponseWriter, r *http.Request) {
		var req TaskAckRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		acks = append(acks, req)
		mu.Unlock()
		writeTestJSON(w, http.StatusOK, TaskAckResponse{Status: "ok"})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	worker, err := NewWorker(WorkerConfig{
		CoordinatorURL: srv.URL,
		WorkerID:       "w-errors",
		Concurrency:    3,
		AllowLocal:     true,
	})
	if err != nil {
		t.Fatalf("NewWorker failed: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- worker.Run(ctx) }()

	waitForCondition(t, 3*time.Second, "1 nack and 2 failed acks received", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(nacks) == 1 && len(acks) == 2
	})

	cancel()
	<-done

	mu.Lock()
	defer mu.Unlock()
	if nacks[0].Reason != ReasonRetryableError || nacks[0].StatusCode != http.StatusTooManyRequests || !nacks[0].HasRetryAfter {
		t.Fatalf("unexpected retryable NACK payload: %+v", nacks[0])
	}
	for _, a := range acks {
		if a.Outcome != OutcomeFailed {
			t.Fatalf("expected OutcomeFailed ACK for permanent error, got %+v", a)
		}
	}
}

// A result upload that fails must never strand the crawl: transient failures are retried, and
// an undeliverable result leads to the lease expiring and the URL being handed out again,
// all while the same worker keeps heartbeating.
func TestWorker_FailedAckDoesNotStrandCrawl(t *testing.T) {
	cases := []struct {
		name          string
		failAcks      int32
		status        int
		wantReclaimed int64
		wantFetches   int32
	}{
		{"transient failure is retried", 1, http.StatusServiceUnavailable, 0, 1},
		{"undeliverable result is reclaimed", 1, http.StatusRequestEntityTooLarge, 1, 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var fetches atomic.Int32
			site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				fetches.Add(1)
				w.Header().Set("Content-Type", "text/html")
				_, _ = w.Write([]byte("<html>ok</html>"))
			}))
			defer site.Close()

			coord := NewCoordinator(CoordinatorConfig{
				LeaseTTL:          800 * time.Millisecond,
				HeartbeatInterval: 100 * time.Millisecond,
				ReaperInterval:    50 * time.Millisecond,
				AllowLocal:        true,
			})
			backend := newCoordinatorTestServer(t, coord, "")
			var acks atomic.Int32
			front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/ack") && acks.Add(1) <= tc.failAcks {
					writeTestErr(w, tc.status, "INJECTED", "injected failure")
					return
				}
				backend.Config.Handler.ServeHTTP(w, r)
			}))
			defer front.Close()

			dir := t.TempDir()
			mgr := urlmanager.NewManager()
			_, cancel, done := startTestSession(t, coord, controller.Config{
				StartURL:      site.URL + "/",
				MaxPages:      1,
				StorageDir:    filepath.Join(dir, "pages"),
				CheckpointDir: filepath.Join(dir, "cp"),
				AllowLocal:    true,
				RespectRobots: boolPtr(false),
				DomainDelay:   durPtr(0),
			}, mgr)
			defer cancel()

			worker, err := NewWorker(WorkerConfig{CoordinatorURL: front.URL, WorkerID: "w1", AllowLocal: true})
			if err != nil {
				t.Fatalf("NewWorker failed: %v", err)
			}
			wctx, wcancel := context.WithCancel(context.Background())
			wdone := make(chan struct{})
			go func() {
				defer close(wdone)
				_ = worker.Run(wctx)
			}()
			defer func() {
				wcancel()
				<-wdone
			}()

			select {
			case err := <-done:
				if err != nil {
					t.Fatalf("session failed: %v", err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("crawl never completed after a failed ACK")
			}
			if st := mgr.GetStats(); st.Completed != 1 {
				t.Fatalf("expected 1 completed URL, got %+v", st)
			}
			if got := coord.ClusterStatus().ReclaimedLeases; got != tc.wantReclaimed {
				t.Errorf("reclaimed leases = %d, want %d", got, tc.wantReclaimed)
			}
			if got := fetches.Load(); got != tc.wantFetches {
				t.Errorf("page fetches = %d, want %d", got, tc.wantFetches)
			}
		})
	}
}
