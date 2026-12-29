package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"crawlsync/internal/cluster"
	"crawlsync/internal/controller"
	"crawlsync/internal/server"
	"crawlsync/internal/state"
	"crawlsync/internal/urlmanager"
)

func main() {
	mode := flag.String("mode", "standalone", "Execution mode: standalone, coordinator, or worker")
	targetURL := flag.String("url", "https://example.com", "Target start URL to crawl (new session)")
	workers := flag.Int("workers", 5, "Number of concurrent worker goroutines (1-20 standalone/coordinator, 1-64 worker)")
	maxPages := flag.Int("max-pages", 10, "Maximum number of pages to crawl")
	maxDepth := flag.Int("max-depth", 2, "Maximum link discovery depth (0 = seed only, -1 = unlimited)")
	timeoutSec := flag.Int("timeout", 10, "HTTP request timeout in seconds")
	checkpointInterval := flag.Duration("checkpoint-interval", 30*time.Second, "Interval between periodic checkpoints (e.g. 10s, 30s)")
	allowLocal := flag.Bool("allow-local", false, "Allow crawling localhost/private IP addresses")
	ignoreRobots := flag.Bool("ignore-robots", false, "Ignore robots.txt directives (use only for controlled local benchmarks/tests)")
	domainDelay := flag.Duration("domain-delay", controller.DefaultDomainDelay, "Minimum delay between requests per domain (e.g. 500ms, 1s; 0 = unthrottled)")
	maxRetries := flag.Int("max-retries", controller.DefaultMaxRetries, "Maximum retry attempts for transient errors (0 = disable retries)")
	resume := flag.Bool("resume", false, "Resume crawl session from checkpoint")
	retryFailed := flag.Bool("retry-failed", false, "Retry previously failed URLs when resuming")
	storageDirFlag := flag.String("dir", "data/pages", "Storage directory for downloaded HTML pages")
	checkpointDirFlag := flag.String("checkpoint-dir", "", "Directory containing checkpoints (defaults to data/checkpoints or relative to storage dir)")
	serve := flag.Bool("serve", false, "Enable REST API server mode")
	port := flag.Int("port", 8080, "REST API server port (1-65535)")
	host := flag.String("host", "127.0.0.1", "REST API server bind host")
	coordinatorURL := flag.String("coordinator", "http://127.0.0.1:8080", "Coordinator HTTP URL (worker mode)")
	workerIDFlag := flag.String("worker-id", "", "Worker node identifier (worker mode; auto-generated when empty)")
	clusterTokenFlag := flag.String("cluster-token", "", "Shared bearer token for cluster auth (falls back to CRAWLSYNC_CLUSTER_TOKEN)")
	leaseTTL := flag.Duration("lease-ttl", cluster.DefaultLeaseTTL, "Task lease TTL in coordinator mode (e.g. 30s)")
	heartbeatInterval := flag.Duration("heartbeat-interval", cluster.DefaultHeartbeatInterval, "Worker heartbeat interval in coordinator mode (e.g. 10s)")
	flag.Parse()

	explicitFlags := make(map[string]bool)
	flag.Visit(func(f *flag.Flag) {
		explicitFlags[f.Name] = true
	})

	normalizedMode := strings.ToLower(strings.TrimSpace(*mode))
	switch normalizedMode {
	case "standalone", "coordinator", "worker":
	default:
		fmt.Printf("[Config ERROR] Invalid mode %q: must be standalone, coordinator, or worker\n", *mode)
		os.Exit(1)
	}

	if *leaseTTL <= 0 {
		fmt.Printf("[Config ERROR] Invalid lease-ttl %v: must be > 0\n", *leaseTTL)
		os.Exit(1)
	}
	if *heartbeatInterval <= 0 {
		fmt.Printf("[Config ERROR] Invalid heartbeat-interval %v: must be > 0\n", *heartbeatInterval)
		os.Exit(1)
	}
	if *heartbeatInterval >= *leaseTTL {
		fmt.Printf("[Config ERROR] Invalid heartbeat-interval %v: must be less than lease-ttl %v\n", *heartbeatInterval, *leaseTTL)
		os.Exit(1)
	}

	if *domainDelay < 0 {
		fmt.Printf("[Config ERROR] Invalid domain-delay %v: must be >= 0\n", *domainDelay)
		os.Exit(1)
	}
	if *maxRetries < 0 {
		fmt.Printf("[Config ERROR] Invalid max-retries %d: must be >= 0\n", *maxRetries)
		os.Exit(1)
	}

	clusterToken := *clusterTokenFlag
	if !explicitFlags["cluster-token"] {
		clusterToken = os.Getenv("CRAWLSYNC_CLUSTER_TOKEN")
	}

	if normalizedMode == "coordinator" {
		if err := cluster.ValidateCoordinatorBind(*host, clusterToken); err != nil {
			fmt.Printf("[Config ERROR] %v\n", err)
			os.Exit(1)
		}
		checkpointDir := resolveCheckpointDir(*checkpointDirFlag, *storageDirFlag, explicitFlags["checkpoint-dir"])
		respectRobots := !*ignoreRobots
		coord := cluster.NewCoordinator(cluster.CoordinatorConfig{
			LeaseTTL:          *leaseTTL,
			HeartbeatInterval: *heartbeatInterval,
			AllowLocal:        *allowLocal,
		})
		runServerMode(*host, *port, *storageDirFlag, checkpointDir, *workers, *checkpointInterval, *domainDelay, *maxRetries, *allowLocal, respectRobots, *resume, *retryFailed, coord, clusterToken, *leaseTTL, *heartbeatInterval)
		return
	}

	if normalizedMode == "worker" {
		runWorkerMode(*coordinatorURL, *workerIDFlag, *workers, *allowLocal, clusterToken)
		return
	}

	if *serve {
		checkpointDir := resolveCheckpointDir(*checkpointDirFlag, *storageDirFlag, explicitFlags["checkpoint-dir"])
		respectRobots := !*ignoreRobots
		runServerMode(*host, *port, *storageDirFlag, checkpointDir, *workers, *checkpointInterval, *domainDelay, *maxRetries, *allowLocal, respectRobots, *resume, *retryFailed, nil, "", 0, 0)
		return
	}

	fmt.Println("==================================================")
	if *resume {
		fmt.Println(" CrawlSync - Phase 6 Session Recovery & Resume")
	} else {
		fmt.Println(" CrawlSync - Web Crawler Session")
	}
	fmt.Println("==================================================")

	var cfg controller.Config
	mgr := urlmanager.NewManager()

	if *resume {
		checkpointDir := resolveCheckpointDir(*checkpointDirFlag, *storageDirFlag, explicitFlags["checkpoint-dir"])

		// If storage dir was explicitly specified on CLI, validate with it; otherwise let ValidateForRecovery check checkpoint's StorageDir
		var validationStorageDir string
		if explicitFlags["dir"] {
			validationStorageDir = *storageDirFlag
		}

		fmt.Println("[Recovery] Inspecting checkpoint directory:", checkpointDir)
		cp, err := state.LoadWithFallback(checkpointDir, state.RecoveryValidationOptions{
			AllowLocal: *allowLocal,
			StorageDir: validationStorageDir,
		})
		if err != nil {
			fmt.Printf("[Recovery ERROR] Checkpoint recovery failed: %v\n", err)
			os.Exit(1)
		}

		if *maxDepth < -1 {
			fmt.Printf("[Config ERROR] Invalid max-depth %d: must be >= 0 or -1 for unlimited\n", *maxDepth)
			os.Exit(1)
		}

		storageDir := *storageDirFlag
		if !explicitFlags["dir"] && cp.Config.StorageDir != "" {
			storageDir = cp.Config.StorageDir
		}

		// Request timeout from checkpoint unless explicitly supplied
		reqTimeout := 10 * time.Second
		if cp.Config.RequestTimeout != "" {
			if parsedT, err := time.ParseDuration(cp.Config.RequestTimeout); err == nil && parsedT > 0 {
				reqTimeout = parsedT
			}
		}
		if explicitFlags["timeout"] {
			reqTimeout = time.Duration(*timeoutSec) * time.Second
		}

		// Workers: use checkpoint unless explicitly supplied
		workerCount := cp.Config.WorkerCount
		if explicitFlags["workers"] {
			workerCount = *workers
		}

		// Checkpoint interval: use default/flag if specified
		cpInterval := 30 * time.Second
		if explicitFlags["checkpoint-interval"] {
			cpInterval = *checkpointInterval
		}

		respectRobots := true
		if cp.Config.RespectRobots != nil {
			respectRobots = *cp.Config.RespectRobots
		}
		if explicitFlags["ignore-robots"] {
			respectRobots = !*ignoreRobots
		}

		resolvedDomainDelay := controller.DefaultDomainDelay
		if cp.Config.DomainDelayMs != nil && *cp.Config.DomainDelayMs >= 0 {
			resolvedDomainDelay = time.Duration(*cp.Config.DomainDelayMs) * time.Millisecond
		}
		if explicitFlags["domain-delay"] {
			resolvedDomainDelay = *domainDelay
		}

		resolvedMaxRetries := controller.DefaultMaxRetries
		if cp.Config.MaxRetries != nil && *cp.Config.MaxRetries >= 0 {
			resolvedMaxRetries = *cp.Config.MaxRetries
		}
		if explicitFlags["max-retries"] {
			resolvedMaxRetries = *maxRetries
		}

		cfg = controller.Config{
			StartURL:           cp.Config.StartURL,
			WorkerCount:        workerCount,
			MaxPages:           cp.Config.MaxPages,
			MaxDepth:           cp.Config.MaxDepth,
			RequestTimeout:     reqTimeout,
			StorageDir:         storageDir,
			CheckpointDir:      checkpointDir,
			CheckpointInterval: cpInterval,
			SameDomainOnly:     cp.Config.SameDomainOnly,
			AllowLocal:         *allowLocal, // Safety permissions come strictly from CLI
			RespectRobots:      &respectRobots,
			DomainDelay:        &resolvedDomainDelay,
			MaxRetries:         &resolvedMaxRetries,
			SessionID:          cp.SessionID,
			CumulativeElapsed:  cp.CumulativeElapsed,
			InitialSequence:    cp.Sequence,
			IsResumed:          true,
		}

		// Restore URL manager
		if err := mgr.Restore(cp.URLs, urlmanager.RestoreOptions{
			StorageDir:  storageDir,
			RetryFailed: *retryFailed,
		}); err != nil {
			fmt.Printf("[Recovery ERROR] URLManager state restoration failed: %v\n", err)
			os.Exit(1)
		}

		fmt.Printf("Recovered Session:   %s\n", cp.SessionID)
		fmt.Printf("Restored Checkpoint: #%d\n", cp.Sequence)
		fmt.Printf("Prior Runtime:       %v\n", cp.CumulativeElapsed)
		fmt.Printf("Start URL:           %s\n", cfg.StartURL)
		fmt.Printf("Worker Count:        %d\n", cfg.WorkerCount)
		fmt.Printf("Max Pages:           %d\n", cfg.MaxPages)
		fmt.Printf("Max Depth:           %d\n", cfg.MaxDepth)
		fmt.Printf("Allow Local IPs:     %t\n", cfg.AllowLocal)
		fmt.Printf("Respect Robots:      %t\n", respectRobots)
		fmt.Printf("Domain Delay:        %v\n", resolvedDomainDelay)
		fmt.Printf("Max Retries:         %d\n", resolvedMaxRetries)
		fmt.Printf("Retry Failed:        %t\n", *retryFailed)
	} else {
		if *maxDepth < -1 {
			fmt.Printf("[Config ERROR] Invalid max-depth %d: must be >= 0 or -1 for unlimited\n", *maxDepth)
			os.Exit(1)
		}

		storageDir := *storageDirFlag
		checkpointDir := *checkpointDirFlag
		if checkpointDir == "" {
			checkpointDir = filepath.Join(filepath.Dir(storageDir), "checkpoints")
		}

		respectRobots := !*ignoreRobots
		dd := *domainDelay
		mr := *maxRetries

		cfg = controller.Config{
			StartURL:           *targetURL,
			WorkerCount:        *workers,
			MaxPages:           *maxPages,
			MaxDepth:           *maxDepth,
			RequestTimeout:     time.Duration(*timeoutSec) * time.Second,
			StorageDir:         storageDir,
			CheckpointDir:      checkpointDir,
			CheckpointInterval: *checkpointInterval,
			SameDomainOnly:     true,
			AllowLocal:         *allowLocal,
			RespectRobots:      &respectRobots,
			DomainDelay:        &dd,
			MaxRetries:         &mr,
		}

		fmt.Printf("Seed URL:            %s\n", *targetURL)
		fmt.Printf("Worker Count:        %d\n", *workers)
		fmt.Printf("Max Pages:           %d\n", *maxPages)
		fmt.Printf("Max Depth:           %d\n", *maxDepth)
		fmt.Printf("Request Timeout:     %d seconds\n", *timeoutSec)
		fmt.Printf("Checkpoint Interval: %v\n", *checkpointInterval)
		fmt.Printf("Domain Delay:        %v\n", dd)
		fmt.Printf("Max Retries:         %d\n", mr)
		fmt.Printf("Allow Local IPs:     %t\n", *allowLocal)
		fmt.Printf("Respect Robots:      %t\n", respectRobots)
	}
	fmt.Println("--------------------------------------------------")

	// Context with interrupt signal handling (SIGINT, SIGTERM)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	ctrl, err := controller.NewController(cfg, mgr)
	if err != nil {
		fmt.Printf("[Controller ERROR] Initialization failed: %v\n", err)
		os.Exit(1)
	}

	if *resume {
		fmt.Println("[Controller] Resuming crawl session...")
	} else {
		fmt.Println("[Controller] Starting crawl session...")
	}

	err = ctrl.Run(ctx)

	fmt.Println("--------------------------------------------------")
	if err != nil && err != context.Canceled {
		fmt.Printf("[Controller] Session ended with notice: %v\n", err)
	} else {
		fmt.Println("[Controller] Crawl session completed successfully.")
	}

	stats := mgr.GetStats()
	fmt.Printf("Total Elapsed:   %v\n", ctrl.CumulativeElapsed())
	fmt.Printf("Discovered:      %d\n", stats.TotalDiscovered)
	fmt.Printf("Completed:       %d\n", stats.Completed)
	fmt.Printf("Pending:         %d\n", stats.Pending)
	fmt.Printf("Retrying:        %d\n", stats.Retrying)
	fmt.Printf("Failed:          %d\n", stats.Failed)
	fmt.Printf("Robots Blocked:  %d\n", stats.RobotsBlocked)
	fmt.Println("==================================================")
}

// resolveCheckpointDir determines the directory containing checkpoints.
// Priority:
// 1. Explicitly provided -checkpoint-dir flag.
// 2. Candidate directory containing checkpoint.json:
//   - <storageDir>/../checkpoints
//   - <storageDir>/checkpoints
//   - <storageDir>
//   - data/checkpoints
//
// 3. Fallback default: <storageDir>/../checkpoints
func resolveCheckpointDir(cliCheckpointDir, cliStorageDir string, explicitCheckpointDir bool) string {
	if explicitCheckpointDir && cliCheckpointDir != "" {
		return cliCheckpointDir
	}

	candidates := []string{
		filepath.Join(filepath.Dir(cliStorageDir), "checkpoints"),
		filepath.Join(cliStorageDir, "checkpoints"),
		cliStorageDir,
		filepath.Join("data", "checkpoints"),
	}

	for _, candidate := range candidates {
		primaryPath := filepath.Join(candidate, state.CheckpointFileName)
		if _, err := os.Stat(primaryPath); err == nil {
			return candidate
		}
	}

	if cliCheckpointDir != "" {
		return cliCheckpointDir
	}
	return filepath.Join(filepath.Dir(cliStorageDir), "checkpoints")
}

// runServerMode starts CrawlSync in REST API server mode (standalone or coordinator).
//
// OS CONCEPT - SERVICE DAEMONIZATION & CLEAN DECOUPLING:
// The server operates as an HTTP service daemon without spawning any crawler
// threads or controllers until an explicit client request is accepted.
func runServerMode(host string, port int, storageDir, checkpointDir string, workers int, cpInterval, domainDelay time.Duration, maxRetries int, allowLocal, respectRobots, resume, retryFailed bool, coord *cluster.Coordinator, clusterToken string, leaseTTL, heartbeatInterval time.Duration) {
	if port < 1 || port > 65535 {
		fmt.Printf("[Server ERROR] Invalid port %d: must be between 1 and 65535\n", port)
		os.Exit(1)
	}

	if checkpointDir == "" {
		checkpointDir = filepath.Join(filepath.Dir(storageDir), "checkpoints")
	}

	dd := domainDelay
	mr := maxRetries
	svc := server.NewCrawlerService(server.ServiceOptions{
		DefaultStorageDir:         storageDir,
		DefaultCheckpointDir:      checkpointDir,
		DefaultWorkerCount:        workers,
		DefaultCheckpointInterval: cpInterval,
		DefaultRespectRobots:      &respectRobots,
		DefaultDomainDelay:        &dd,
		DefaultMaxRetries:         &mr,
		AllowLocal:                allowLocal,
		Coordinator:               coord,
	})

	var recoveredSession *server.CrawlSessionInfo
	if resume {
		fmt.Println("[Recovery] Inspecting checkpoint directory for server mode:", checkpointDir)
		var err error
		recoveredSession, err = svc.RestoreSession(server.StartCrawlRequest{
			StorageDir:    storageDir,
			CheckpointDir: checkpointDir,
			Resume:        true,
			RetryFailed:   retryFailed,
		}, true) // pauseOnStart = true
		if err != nil {
			fmt.Printf("[Recovery ERROR] Checkpoint recovery failed: %v\n", err)
			os.Exit(1)
		}
	}

	srv, err := server.NewServer(server.ServerConfig{
		Host:         host,
		Port:         port,
		Service:      svc,
		Coordinator:  coord,
		ClusterToken: clusterToken,
	})
	if err != nil {
		fmt.Printf("[Server ERROR] Initialization failed: %v\n", err)
		os.Exit(1)
	}

	authStatus := "disabled (loopback only)"
	if strings.TrimSpace(clusterToken) != "" {
		authStatus = "enabled (bearer token)"
	}

	fmt.Println("==================================================")
	if coord != nil && resume {
		fmt.Println(" CrawlSync - Distributed Coordinator (Recovered)")
	} else if coord != nil {
		fmt.Println(" CrawlSync - Distributed Coordinator Mode")
	} else if resume {
		fmt.Println(" CrawlSync - Phase 8 Server & Recovered Dashboard")
	} else {
		fmt.Println(" CrawlSync - Phase 8 Server & Dashboard Mode")
	}
	fmt.Println("==================================================")
	fmt.Printf("Dashboard URL:       http://%s/\n", srv.Addr())
	if coord != nil {
		fmt.Printf("Mode:                coordinator\n")
		fmt.Printf("Cluster Auth:        %s\n", authStatus)
		fmt.Printf("Lease TTL:           %v\n", leaseTTL)
		fmt.Printf("Heartbeat Interval:  %v\n", heartbeatInterval)
	}
	fmt.Printf("Storage Directory:   %s\n", storageDir)
	fmt.Printf("Checkpoint Directory:%s\n", checkpointDir)
	fmt.Printf("Default Workers:     %d\n", workers)
	fmt.Printf("Checkpoint Interval: %v\n", cpInterval)
	fmt.Printf("Domain Delay:        %v\n", dd)
	fmt.Printf("Max Retries:         %d\n", mr)
	fmt.Printf("Allow Local IPs:     %t\n", allowLocal)
	fmt.Printf("Respect Robots:      %t\n", respectRobots)
	if recoveredSession != nil {
		fmt.Printf("Recovered Session:   %s (State: %s)\n", recoveredSession.SessionID, recoveredSession.State)
		fmt.Printf("Recovered Start URL: %s\n", recoveredSession.StartURL)
		fmt.Printf("Resume Instructions: Open dashboard and click 'Resume' or POST /api/crawl/resume\n")
	}
	fmt.Println("--------------------------------------------------")
	fmt.Println("Endpoints:")
	fmt.Println("  GET  /                     - CrawlSync Dashboard UI")
	fmt.Println("  POST /api/crawl/start      - Start or resume a crawl")
	fmt.Println("  GET  /api/crawl/status     - Get current crawl status")
	fmt.Println("  GET  /api/crawl/stats      - Get crawl statistics")
	fmt.Println("  POST /api/crawl/pause      - Pause crawling")
	fmt.Println("  POST /api/crawl/resume     - Resume crawling")
	fmt.Println("  POST /api/crawl/stop       - Stop crawling gracefully")
	fmt.Println("  POST /api/crawl/checkpoint - Trigger manual checkpoint")
	fmt.Println("  GET  /api/workers          - Worker pool monitoring")
	fmt.Println("  GET  /api/urls             - List and filter URLs")
	fmt.Println("  GET  /api/urls/{id}        - Get URL detail by sequence ID")
	fmt.Println("  GET  /api/cluster/status   - Cluster mode and worker telemetry")
	if coord != nil {
		fmt.Println("  POST /api/cluster/workers/register      - Register worker node")
		fmt.Println("  POST /api/cluster/workers/{id}/heartbeat - Renew worker leases")
		fmt.Println("  POST /api/cluster/tasks/claim           - Lease ready crawl tasks")
		fmt.Println("  POST /api/cluster/tasks/{leaseId}/ack   - Acknowledge task completion")
		fmt.Println("  POST /api/cluster/tasks/{leaseId}/nack  - Release or retry task lease")
	}
	fmt.Println("--------------------------------------------------")
	fmt.Println("[Server] Ready to accept API requests. Press Ctrl+C to shut down.")

	if err := srv.Start(); err != nil {
		fmt.Printf("[Server ERROR] Failed to start server: %v\n", err)
		os.Exit(1)
	}

	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, os.Interrupt, syscall.SIGTERM)
	<-sigChan

	fmt.Println("\n[Server] Shutdown signal received. Performing graceful shutdown...")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), srv.ShutdownTimeout())
	defer cancel()

	if err := srv.Shutdown(shutdownCtx); err != nil {
		fmt.Printf("[Server ERROR] Graceful shutdown error: %v\n", err)
		os.Exit(1)
	}

	fmt.Println("[Server] Server stopped cleanly.")
}

// runWorkerMode starts CrawlSync as a stateless distributed worker node.
func runWorkerMode(coordinatorURL, workerID string, concurrency int, allowLocal bool, clusterToken string) {
	if concurrency < 1 || concurrency > 64 {
		fmt.Printf("[Config ERROR] Invalid workers %d for worker mode: must be between 1 and 64\n", concurrency)
		os.Exit(1)
	}

	resolvedID := strings.TrimSpace(workerID)
	if resolvedID == "" {
		resolvedID = cluster.GenerateWorkerID()
	}

	w, err := cluster.NewWorker(cluster.WorkerConfig{
		CoordinatorURL: coordinatorURL,
		WorkerID:       resolvedID,
		Concurrency:    concurrency,
		AllowLocal:     allowLocal,
		ClusterToken:   clusterToken,
	})
	if err != nil {
		fmt.Printf("[Config ERROR] Worker initialization failed: %v\n", err)
		os.Exit(1)
	}

	authStatus := "disabled (loopback only)"
	if strings.TrimSpace(clusterToken) != "" {
		authStatus = "enabled (bearer token)"
	}

	fmt.Println("==================================================")
	fmt.Println(" CrawlSync - Distributed Worker Node")
	fmt.Println("==================================================")
	fmt.Printf("Mode:                worker\n")
	fmt.Printf("Worker ID:           %s\n", w.WorkerID())
	fmt.Printf("Coordinator URL:     %s\n", strings.TrimRight(strings.TrimSpace(coordinatorURL), "/"))
	fmt.Printf("Local Concurrency:   %d\n", concurrency)
	fmt.Printf("Allow Local IPs:     %t\n", allowLocal)
	fmt.Printf("Cluster Auth:        %s\n", authStatus)
	fmt.Println("--------------------------------------------------")
	fmt.Println("[Worker] Connecting to coordinator. Press Ctrl+C to drain and shut down.")

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := w.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
		fmt.Printf("[Worker ERROR] Worker exited with error: %v\n", err)
		os.Exit(1)
	}

	fmt.Println("[Worker] Worker drained active leases and stopped cleanly.")
}
