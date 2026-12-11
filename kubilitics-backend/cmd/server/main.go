package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/gorilla/mux"
	"github.com/jmoiron/sqlx"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/rs/cors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	k8srest "k8s.io/client-go/rest"

	aiclient "github.com/kubilitics/kubilitics-backend/internal/ai/aiclient"
	aihandlers "github.com/kubilitics/kubilitics-backend/internal/ai/handlers"
	aiproxy "github.com/kubilitics/kubilitics-backend/internal/ai/proxy"
	grpcapi "github.com/kubilitics/kubilitics-backend/internal/api/grpc"
	"github.com/kubilitics/kubilitics-backend/internal/api/middleware"
	"github.com/kubilitics/kubilitics-backend/internal/api/rest"
	"github.com/kubilitics/kubilitics-backend/internal/autopilot"
	"github.com/kubilitics/kubilitics-backend/internal/cluster/discovery"
	"github.com/kubilitics/kubilitics-backend/internal/cluster/preflight"
	"github.com/kubilitics/kubilitics-backend/internal/api/websocket"
	"github.com/kubilitics/kubilitics-backend/internal/addon/notifications"
	"github.com/kubilitics/kubilitics-backend/internal/addon/helm"
	"github.com/kubilitics/kubilitics-backend/internal/addon/lifecycle"
	"github.com/kubilitics/kubilitics-backend/internal/addon/registry"
	"github.com/kubilitics/kubilitics-backend/internal/addon/resolver"
	"github.com/kubilitics/kubilitics-backend/internal/addon/scanner"
	"github.com/kubilitics/kubilitics-backend/internal/auth"
	"github.com/kubilitics/kubilitics-backend/internal/auth/agenttoken"
	"github.com/kubilitics/kubilitics-backend/internal/config"
	"github.com/kubilitics/kubilitics-backend/internal/events"
	"github.com/kubilitics/kubilitics-backend/internal/otel"
	"github.com/kubilitics/kubilitics-backend/internal/graph"
	"github.com/kubilitics/kubilitics-backend/internal/intelligence/diff"
	"github.com/kubilitics/kubilitics-backend/internal/models"
	"github.com/kubilitics/kubilitics-backend/internal/k8s"
	"github.com/kubilitics/kubilitics-backend/internal/kubeconfigwatch"
	"github.com/kubilitics/kubilitics-backend/internal/metrics"
	"github.com/kubilitics/kubilitics-backend/internal/pkg/logger"
	"github.com/kubilitics/kubilitics-backend/internal/pkg/safego"
	"github.com/kubilitics/kubilitics-backend/internal/pkg/topologycache"
	"github.com/kubilitics/kubilitics-backend/internal/pkg/tracing"
	"github.com/kubilitics/kubilitics-backend/internal/repository"
	"github.com/kubilitics/kubilitics-backend/internal/service"
	"github.com/kubilitics/kubilitics-backend/internal/topology"
	"github.com/kubilitics/kubilitics-backend/internal/version"
	dbmigrations "github.com/kubilitics/kubilitics-backend/migrations"
)

// enrichPath ensures exec-based kubeconfig credential plugins (aws, gcloud,
// az, oci, doctl, etc.) are discoverable regardless of how the process was
// launched. macOS/Linux GUI apps (Tauri, Electron) inherit a minimal PATH
// (/usr/bin:/bin) that excludes Homebrew, user-installed CLIs, and cloud SDKs.
//
// Strategy (defense-in-depth — if one method fails, the next covers it):
//  1. Append well-known tool directories for all platforms.
//  2. On macOS/Linux, read the user's actual login shell PATH.
//  3. Try the user's preferred shell ($SHELL), fall back to bash then zsh.
//  4. Validate: after enrichment, verify critical tools are findable and log.
func enrichPath() {
	sep := ":"
	if runtime.GOOS == "windows" {
		sep = ";"
	}

	current := os.Getenv("PATH")
	seen := make(map[string]bool)
	for _, p := range strings.Split(current, sep) {
		seen[p] = true
	}

	addPath := func(p string) {
		if p == "" || seen[p] {
			return
		}
		seen[p] = true
		current = current + sep + p
	}

	// ── 1. Well-known directories ──────────────────────────────────────
	wellKnown := []string{
		"/usr/local/bin",
		"/usr/local/sbin",
		"/opt/homebrew/bin",       // macOS ARM Homebrew
		"/opt/homebrew/sbin",
		"/snap/bin",               // Ubuntu snap packages
		"/home/linuxbrew/.linuxbrew/bin", // Linux Homebrew
	}

	home, _ := os.UserHomeDir()
	if home != "" {
		wellKnown = append(wellKnown,
			filepath.Join(home, ".local", "bin"),             // pip, pipx, etc.
			filepath.Join(home, "bin"),                       // user binaries
			filepath.Join(home, ".rd", "bin"),                // Rancher Desktop
			filepath.Join(home, "google-cloud-sdk", "bin"),   // gcloud SDK
			filepath.Join(home, ".google-cloud-sdk", "bin"),  // alternate gcloud
			filepath.Join(home, "Library", "Python", "3.11", "bin"), // macOS Python
			filepath.Join(home, "Library", "Python", "3.12", "bin"),
			filepath.Join(home, ".cargo", "bin"),             // Rust tools
			filepath.Join(home, "go", "bin"),                 // Go binaries
			filepath.Join(home, ".nix-profile", "bin"),       // Nix
			filepath.Join(home, ".asdf", "shims"),            // asdf version manager
			filepath.Join(home, ".volta", "bin"),             // Volta (Node)
		)
	}

	// AWS CLI v2 (macOS install location)
	if runtime.GOOS == "darwin" {
		wellKnown = append(wellKnown, "/usr/local/aws-cli/v2/current/bin")
	}

	for _, p := range wellKnown {
		addPath(p)
	}

	// ── 2. Read user's login shell PATH ────────────────────────────────
	// This is the most reliable method — gets the exact PATH the user has
	// in their terminal, including any modifications from .bashrc, .zshrc,
	// .profile, pyenv, nvm, conda, etc.
	if runtime.GOOS == "darwin" || runtime.GOOS == "linux" {
		shellPATH := readShellPATH()
		if shellPATH != "" {
			for _, p := range strings.Split(shellPATH, ":") {
				addPath(p)
			}
		}
	}

	_ = os.Setenv("PATH", current)
}

// readShellPATH attempts to read the user's full login shell PATH.
// Tries the user's configured $SHELL first, falls back to bash then zsh.
// Returns empty string on failure (non-fatal — well-known paths cover most cases).
func readShellPATH() string {
	shells := []string{}

	// Prefer user's configured shell
	if userShell := os.Getenv("SHELL"); userShell != "" {
		shells = append(shells, userShell)
	}

	// Fallbacks — try both in case one is missing
	shells = append(shells, "/bin/zsh", "/bin/bash")

	for _, shell := range shells {
		// Use -l (login) to source profile files, -i avoided (interactive mode
		// may hang), -c to execute and exit immediately. Timeout prevents hangs.
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		// nosemgrep: go.lang.security.audit.dangerous-exec-command.dangerous-exec-command
		// Safe: shell is resolved from a hardcoded list (/bin/zsh, /bin/bash) or $SHELL env var.
		// The only argument is the static string "echo $PATH" — no user input.
		cmd := exec.CommandContext(ctx, shell, "-l", "-c", "echo $PATH")
		cmd.Env = append(os.Environ(), "PS1=") // suppress prompt in case shell sources .bashrc
		out, err := cmd.Output()
		cancel()

		if err == nil {
			result := strings.TrimSpace(string(out))
			if result != "" && strings.Contains(result, "/") {
				return result
			}
		}
	}
	return ""
}

// routerHandleFuncAdapter wraps gorilla/mux.Router so it satisfies the
// narrower HandleFunc signature expected by aihandlers.Register (which takes
// func(string, func(http.ResponseWriter, *http.Request))). gorilla's
// Router.HandleFunc returns *mux.Route, which doesn't fit that interface.
type routerHandleFuncAdapter struct {
	r *mux.Router
}

func (a routerHandleFuncAdapter) HandleFunc(pattern string, h func(http.ResponseWriter, *http.Request)) {
	a.r.HandleFunc(pattern, h)
}

// resolveKubeconfigPaths honors the KUBECONFIG env var (os.PathListSeparator
// split) then falls back to $HOME/.kube/config. Returns nil when neither is
// usable — callers should treat nil as "no kubeconfig source to register".
func resolveKubeconfigPaths() []string {
	if env := os.Getenv("KUBECONFIG"); env != "" {
		return filepath.SplitList(env)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	return []string{filepath.Join(home, ".kube", "config")}
}

// clusterRepoAdapter adapts the existing repository's List(ctx) method to
// the minimal discovery.ClusterRepository read port (ListAll() returning a
// thin StoredCluster shape). The adapter isolates ManualSource from the
// rich models.Cluster type.
type clusterRepoAdapter struct {
	repo interface {
		List(ctx context.Context) ([]*models.Cluster, error)
	}
}

func (a *clusterRepoAdapter) ListAll() ([]discovery.StoredCluster, error) {
	rows, err := a.repo.List(context.Background())
	if err != nil {
		return nil, err
	}
	out := make([]discovery.StoredCluster, 0, len(rows))
	for _, r := range rows {
		if r == nil {
			continue
		}
		out = append(out, discovery.StoredCluster{
			Name:           r.Name,
			ServerURL:      r.ServerURL,
			SessionID:      r.ID,
			Provider:       r.Provider,
			KubeconfigPath: r.KubeconfigPath,
			ContextName:    r.Context,
		})
	}
	return out, nil
}

// maskDSN replaces the password in a DSN/URL with "***" for safe logging.
func maskDSN(dsn string) string {
	// Handle postgres://user:pass@host/db
	if idx := strings.Index(dsn, "@"); idx != -1 {
		if start := strings.LastIndex(dsn[:idx], ":"); start != -1 {
			return dsn[:start+1] + "***" + dsn[idx:]
		}
	}
	return dsn
}

// discoveryRefreshTimeout bounds every discoveryMgr.Refresh call (LOADING-4
// Phase B, docs/LOADING4-BOUNDED-IO-SWEEP.md). Refresh enumerates every
// registered DiscoverySource, including KubernetesSecretSource when running
// in-cluster (Helm hub/agent deployment mode) — a live
// Secrets().List(ctx,...) call against that in-cluster API server. Without
// this, a hung in-cluster API server could block backend startup
// indefinitely (the initial call, on main()'s synchronous startup path,
// before the HTTP server starts accepting connections), one AddCluster/
// RemoveCluster/reconnect HTTP response (the OnClusterMutation callback), or
// the 60s periodic ticker goroutine — consistent with the sibling
// ListClusters(refreshCtx) call immediately preceding the ticker's own
// Refresh call, which was already bounded. Manager.Refresh's own Enumerate
// loop already isolates one broken SOURCE from the others ("do NOT abort —
// one broken source should not blank out others" — internal/cluster/
// discovery/manager.go); this adds the missing bound for one HUNG source.
const discoveryRefreshTimeout = 15 * time.Second

func refreshDiscoveryBounded(discoveryMgr *discovery.Manager) error {
	ctx, cancel := context.WithTimeout(context.Background(), discoveryRefreshTimeout)
	defer cancel()
	return discoveryMgr.Refresh(ctx)
}

func main() {
	// Subcommand dispatch. Recognized subcommands handle their own config
	// loading and call os.Exit — they never return to main's normal server
	// wiring.
	if len(os.Args) >= 2 {
		switch os.Args[1] {
		case "restore-snapshot":
			if len(os.Args) < 3 {
				fmt.Fprintln(os.Stderr, "usage: kubilitics-backend restore-snapshot <path>")
				os.Exit(2)
			}
			runRestoreSnapshot(os.Args[2])
			os.Exit(0)
		}
	}

	// Enrich PATH for macOS GUI apps (Tauri sidecar).
	// macOS GUI apps don't inherit the user's shell PATH, so exec-based
	// credential plugins (aws, gcloud, azure) are not found.
	// Append common tool locations so client-go's exec provider works.
	enrichPath()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Load configuration
	cfg, err := config.Load()
	if err != nil {
		// Use defaults and create logger with defaults
		cfg = &config.Config{
			Port:           8190,
			DatabasePath:   "./kubilitics.db",
			LogLevel:       "info",
			LogFormat:      "json",
			AllowedOrigins: []string{
			"tauri://localhost",     // Tauri v2 WebView (desktop app)
			"tauri://",             // Tauri origin without host
			"http://localhost:5173", // Vite dev server
			"http://localhost:8190",  // Backend self-origin
		},
		}
	}
	if cfg.LogFormat == "" {
		cfg.LogFormat = "json"
	}
	if cfg.LogLevel == "" {
		cfg.LogLevel = "info"
	}
	// Phase 2D (docs/TOPOLOGY-CONCURRENCY-INVESTIGATION.md): apply the
	// configured client-go QPS/Burst before any K8s client is constructed.
	k8s.SetDefaultClientRateLimit(cfg.K8sClientQPS, cfg.K8sClientBurst)

	// BE-OBS-002: Initialize structured logger
	log := logger.StdLogger(cfg.LogFormat, cfg.LogLevel)
	log.Info("Kubilitics Backend starting", "port", cfg.Port, "db", cfg.DatabasePath, "log_format", cfg.LogFormat, "log_level", cfg.LogLevel)
	log.Info("CORS allowed_origins", "origins", cfg.AllowedOrigins)

	defer func() {
		if r := recover(); r != nil {
			log.Error("Critical crash", "error", r)
			os.Exit(1)
		}
	}()

	if err != nil {
		log.Warn("Failed to load config, using defaults", "error", err)
	}

	// BE-OBS-001: Initialize OpenTelemetry tracing
	var tracingCleanup func()
	if cfg.TracingEnabled && cfg.TracingEndpoint != "" {
		serviceName := cfg.TracingServiceName
		if serviceName == "" {
			serviceName = "kubilitics-backend"
		}
		samplingRate := cfg.TracingSamplingRate
		if samplingRate <= 0 {
			samplingRate = 1.0
		}
		cleanup, err := tracing.Init(serviceName, cfg.TracingEndpoint, samplingRate)
		if err != nil {
			log.Warn("Failed to initialize tracing", "error", err, "endpoint", cfg.TracingEndpoint)
		} else {
			tracingCleanup = cleanup
			log.Info("Tracing initialized", "endpoint", cfg.TracingEndpoint, "service", serviceName, "sampling_rate", samplingRate)
		}
	} else {
		tracingCleanup = func() {}
		log.Debug("Tracing disabled", "enabled", cfg.TracingEnabled, "endpoint", cfg.TracingEndpoint)
	}
	defer tracingCleanup()

	// Initialize database — driver selection via KUBILITICS_DATABASE_DRIVER
	// (or config.yaml database_driver).  Default: "sqlite".
	// PostgreSQL: set DATABASE_DRIVER=postgres + DATABASE_URL=postgres://...
	// NOTE: full PostgreSQL service wiring is in progress; all services
	// currently accept *repository.SQLiteRepository.  The PostgreSQL path
	// pre-warms the connection and validates the schema so the migration is
	// ready to land without a flag day on every service constructor.
	if cfg.DatabaseDriver == "postgres" {
		if cfg.DatabaseURL == "" {
			log.Error("DATABASE_DRIVER=postgres but DATABASE_URL is empty")
			os.Exit(1)
		}
		log.Info("PostgreSQL configured — connecting to verify schema", "url", maskDSN(cfg.DatabaseURL))
		pgRepo, pgErr := repository.NewPostgresRepository(cfg.DatabaseURL)
		if pgErr != nil {
			log.Error("Failed to connect to PostgreSQL", "error", pgErr)
			os.Exit(1)
		}
		pgSchema, pgErr := dbmigrations.FS.ReadFile("postgresql/001_full_schema.sql")
		if pgErr != nil {
			log.Error("Failed to read PostgreSQL schema", "error", pgErr)
			_ = pgRepo.Close()
			os.Exit(1)
		}
		if err := pgRepo.RunMigrations(string(pgSchema)); err != nil {
			log.Error("Failed to apply PostgreSQL schema", "error", err)
			_ = pgRepo.Close()
			os.Exit(1)
		}
		log.Info("PostgreSQL schema verified — service layer migration pending")
		_ = pgRepo.Close()
	}
	if cfg.RedisEnabled && cfg.RedisURL != "" {
		log.Info("Redis configured", "url", maskDSN(cfg.RedisURL))
	}

	log.Info("Initializing SQLite database", "path", cfg.DatabasePath)
	repo, err := repository.NewSQLiteRepository(cfg.DatabasePath)
	if err != nil {
		log.Error("Failed to initialize database", "error", err)
		os.Exit(1)
	}
	defer func() { _ = repo.Close() }()

	// Run migrations from embedded FS in lexicographic order.
	// Using ReadDir instead of a hardcoded list so newly added migration files
	// are picked up automatically without touching this file.
	log.Info("Running database migrations")
	migrationEntries, err := dbmigrations.FS.ReadDir(".")
	if err != nil {
		log.Error("Failed to read embedded migrations directory", "error", err)
		os.Exit(1)
	}
	for _, entry := range migrationEntries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		migrationSQL, err := dbmigrations.FS.ReadFile(name)
		if err != nil {
			log.Warn("Could not read embedded migration", "migration", name, "error", err)
			continue
		}
		if err := repo.RunMigrations(string(migrationSQL)); err != nil {
			log.Warn("Failed to run migration", "migration", name, "error", err)
		} else {
			log.Debug("Migration completed", "migration", name)
		}
	}

	// Initialize services (cluster repo for persistence)
	log.Info("Initializing services")
	clusterService := service.NewClusterService(repo, cfg)
	// Authoritative per-cluster reachability: probe on a fixed cadence with our
	// own bounded context rather than inferring it from user-request outcomes.
	if hm, ok := clusterService.(interface{ StartHealthMonitor(context.Context) }); ok {
		go hm.StartHealthMonitor(context.Background())
	}

	// STARTUP-1 completion (Phase 4, docs/PRODUCTION-HARDENING-EXECUTION.md):
	// Phase 2 bounded LoadClustersFromRepo's per-cluster connection fan-out
	// (concurrency=10), but the call here still blocked main() — and hence the
	// HTTP listener bind further below — until EVERY cluster's connection
	// attempt resolved. Measured at the target "100+ cluster" persona (15
	// hanging, 85 healthy): ~18s before the listener could bind, even with the
	// Phase 2 fix. The listener binding does not semantically depend on any
	// cluster's connection test completing — only on the persisted cluster
	// rows existing (read synchronously below, before branching), so the
	// connection-testing phase now runs in the background: the app becomes
	// reachable immediately, and clusters populate progressively as their
	// bounded-concurrent connection attempts resolve. ListClusters/GetCluster
	// already live-refresh on every read (pre-existing), so a cluster that's
	// still connecting simply shows as not-yet-connected until it resolves —
	// not a new state, not a data correctness change.
	existingClusters, listErr := repo.List(ctx)
	if listErr != nil {
		log.Warn("Failed to list persisted clusters; assuming clusters may exist and attempting background load rather than silently skipping", "error", listErr)
	}
	if len(existingClusters) > 0 || listErr != nil {
		// listErr != nil: fail safe toward attempting to load (LoadClustersFromRepo
		// re-queries and surfaces its own clear error if the DB is genuinely
		// unavailable) rather than silently registering zero clusters on a
		// transient read error — this is a real edge case caught during Phase 4's
		// own startup measurement (docs/PRODUCTION-HARDENING-EXECUTION.md).
		safego.Go("startup-load-clusters-from-repo", func() {
			if err := clusterService.LoadClustersFromRepo(ctx); err != nil {
				log.Warn("Failed to load clusters from repo", "error", err)
			}
		})
	} else if cfg.KubeconfigAutoLoad {
		// DB is empty (first run) — auto-load from the default kubeconfig.
		//
		// Task 9 (quality-attributes audit, 2026-10-14): this was previously
		// synchronous and deliberately left out of Phase 4's scope as a
		// documented, known gap (see docs/PRODUCTION-HARDENING-EXECUTION.md
		// Phase 4 record) — reasoned as "one-time, first-run-only" and
		// therefore lower priority than the recurring-restart path STARTUP-1
		// fixed. Measured empirically: a first run with even one unreachable
		// kubeconfig context blocked the listener bind for 5+ seconds (the
		// per-context connection-test timeout), compounding per unreachable
		// context — a real first-impression problem for any new user whose
		// kubeconfig has stale/unreachable contexts, which is a common case,
		// not an edge case. Fixed using the exact same background pattern as
		// the sibling branch above (safego.Go + clusterService.AddCluster is
		// already safe for progressive/eventual-consistency population, same
		// as LoadClustersFromRepo — ListClusters already live-refreshes on
		// every read).
		kubeconfigPath := cfg.KubeconfigPath
		if kubeconfigPath == "" {
			kubeconfigPath = os.Getenv("KUBECONFIG")
		}
		if kubeconfigPath == "" {
			if home, _ := os.UserHomeDir(); home != "" {
				kubeconfigPath = filepath.Join(home, ".kube", "config")
			}
		}
		if kubeconfigPath != "" {
			contexts, _, err := k8s.GetKubeconfigContexts(kubeconfigPath)
			if err != nil {
				log.Warn("Could not list kubeconfig contexts", "kubeconfig", kubeconfigPath, "error", err)
			} else {
				safego.Go("startup-first-run-kubeconfig-autoload", func() {
					for _, contextName := range contexts {
						_, err := clusterService.AddCluster(ctx, kubeconfigPath, contextName)
						if err != nil {
							log.Warn("Could not add cluster", "context", contextName, "error", err)
						} else {
							log.Info("Auto-added cluster context", "context", contextName)
						}
					}
				})
			}
		}
	}
	// Log registered clusters so operators see what is available; all resource APIs use these clusters.
	list, _ := clusterService.ListClusters(ctx)
	if len(list) > 0 {
		names := make([]string, 0, len(list))
		for _, c := range list {
			ctxName := c.Context
			if ctxName == "" {
				ctxName = c.Name
			}
			if ctxName == "" {
				ctxName = c.ID
			}
			names = append(names, ctxName)
		}
		log.Info("Registered clusters", "count", len(list), "clusters", strings.Join(names, ", "))
	} else {
		log.Info("No clusters registered yet", "hint", "add via Connect (POST /api/v1/clusters) or ensure kubeconfig_auto_load and default kubeconfig are set")
	}
	// Kubeconfig watcher — auto-syncs the cluster registry with the user's
	// kubeconfig file. Gated off in in-cluster deployment mode (no user
	// kubeconfig exists there) and behind the KUBILITICS_KUBECONFIG_SYNC_ENABLED
	// kill switch for paranoid enterprise operators.
	if cfg.KubeconfigSyncEnabled && cfg.DeploymentMode != config.ModeInCluster {
		paths := kubeconfigwatch.DefaultPaths()
		if len(paths) == 0 {
			log.Info("kubeconfig watcher not started", "reason", "no kubeconfig paths resolved")
		} else {
			home, _ := os.UserHomeDir()
			snapshotDir := filepath.Join(home, ".kubilitics", "snapshots")
			w, err := kubeconfigwatch.New(clusterService, repo, paths, snapshotDir, cfg)
			if err != nil {
				log.Warn("kubeconfig watcher disabled", "err", err)
			} else {
				go w.Start(ctx)
				log.Info("kubeconfig watcher started",
					"paths", paths,
					"snapshot_dir", snapshotDir,
					"health_interval_sec", cfg.KubeconfigSyncHealthIntervalSec,
					"poll_interval_sec", cfg.KubeconfigSyncPollIntervalSec,
					"max_absolute_removals", cfg.KubeconfigSyncMaxAbsoluteRemovals,
					"max_removal_ratio", cfg.KubeconfigSyncMaxRemovalRatio)
			}
		}
	} else {
		log.Info("kubeconfig sync disabled",
			"enabled", cfg.KubeconfigSyncEnabled,
			"deployment_mode", cfg.DeploymentMode)
	}

	var topologyCache *topologycache.Cache
	if cfg != nil && cfg.TopologyCacheTTLSec > 0 {
		topologyCache = topologycache.New(time.Duration(cfg.TopologyCacheTTLSec) * time.Second)
	} else {
		topologyCache = topologycache.New(0)
	}
	topologyService := service.NewTopologyService(clusterService, topologyCache)

	// Blast radius graph engines (internal/graph/lifecycle.go): lazy
	// activation, same REGISTERED != ACTIVE principle as the Hybrid Informer
	// Lifecycle (docs/INFORMER-LIFECYCLE-IMPLEMENTATION.md). Found during the
	// 2026-10 verification pass — this used to unconditionally construct and
	// Start() a full ~15-informer-type engine for EVERY reachable persisted
	// cluster, ~5s after boot, regardless of whether anyone ever opened
	// Blast Radius for it (live-measured: ~169 extra goroutines/cluster),
	// AND wrote into this same map with no lock while rest.Handler served
	// requests from it under its own mutex — an unsynchronized concurrent
	// map read/write (Go runtime fatal error, not a recoverable panic).
	// Engines now start only on first real Blast Radius request, via
	// EngineLifecycleManager.EnsureActive (rest/blast_radius.go), and are
	// released after an idle TTL, exactly mirroring OverviewCache/
	// ClusterLifecycleManager's already-proven activation model.
	graphEngineMgr := graph.NewEngineLifecycleManager(0, func(cid string) {
		rest.TopologyCacheInvalidateForCluster(cid) // V2 handler cache (sync.Map)
		topologyCache.InvalidateForCluster(cid)     // V1 service cache (topologycache.Cache)
	})
	defer graphEngineMgr.Shutdown()

	logsService := service.NewLogsService(clusterService)
	eventsService := service.NewEventsServiceWithRepo(clusterService, repo)
	metricsService := service.NewMetricsService(clusterService)
	metricsProvider := metrics.NewMetricsServerProvider()
	unifiedMetricsService := service.NewUnifiedMetricsService(
		clusterService,
		metricsProvider,
		metrics.NewControllerMetricsResolver(),
		metrics.NewInMemoryMetricsCache(10*time.Second),
		repo,
	)
	_ = service.NewExportService(topologyService)
	unifiedMetricsService.StartCollector(ctx, 15*time.Second)

	// Start persistent metrics collector (stores ALL pod metrics to SQLite every 30s)
	metricsCollector := service.NewMetricsCollector(clusterService, metricsProvider, repo)
	metricsCollector.Start(ctx)

	log.Info("Services initialized")

	// Start cleanup service for token expiry
	cleanupService := service.NewCleanupService(repo, cfg, log)
	cleanupService.Start(ctx)
	defer cleanupService.Stop()
	log.Info("Cleanup service started")

	// Initialize WebSocket hub (C1.3: topology cache invalidation on resource events)
	log.Info("Initializing WebSocket hub")
	wsHub := websocket.NewHub(ctx)
	aihandlers.SetAllowedOrigins(cfg.AllowedOrigins) // SEC-2
	wsHub.SetTopologyInvalidator(topologyCache.InvalidateForClusterNamespace)
	// REL-4: a UI subscribed over WebSocket must keep its cluster's informers
	// alive; the idle TTL otherwise only counts REST access.
	wsHub.SetClusterActivator(func(clusterID string) { _ = clusterService.GetInformerManager(clusterID) })
	go wsHub.Run()
	log.Info("WebSocket hub started")

	// Feed the hub: every cluster's informer manager broadcasts resource
	// changes to subscribed UIs. Without this the hub had no event source,
	// so pods stayed "ContainerCreating" in the UI until the 5-minute poll.
	if hooker, ok := clusterService.(interface {
		SetInformerHook(func(clusterID string, im *k8s.InformerManager))
	}); ok {
		hooker.SetInformerHook(wsHub.AttachInformerManager)
		log.Info("WebSocket hub attached to cluster informers")
	} else {
		log.Warn("cluster service does not support informer hooks; live resource updates disabled")
	}

	// Note: Kubernetes informer setup would be done when a cluster is added
	// For now, we'll initialize it when needed

	// Setup HTTP router
	log.Debug("Resource topology supported", "kinds", topology.ResourceTopologyKinds)
	// Fail fast if Node is missing (e.g. old binary); prevents 500 on Node detail topology.
	hasNode := false
	for _, k := range topology.ResourceTopologyKinds {
		if k == "Node" {
			hasNode = true
			break
		}
	}
	if !hasNode {
		log.Error("topology: Node must be in ResourceTopologyKinds; rebuild backend from current source (make clean && make backend)")
		os.Exit(1)
	}
	projectService := service.NewProjectService(repo, repo)

	// Validate AuthJWTSecret when auth is required: reject startup if secret is empty or too short.
	// This prevents a state where auth is "required" but tokens cannot be generated/validated.
	if strings.EqualFold(cfg.AuthMode, "required") {
		if cfg.AuthJWTSecret == "" {
			log.Error("FATAL: auth_mode is 'required' but auth_jwt_secret is empty — tokens cannot be generated; set KUBILITICS_AUTH_JWT_SECRET")
			os.Exit(1)
		}
		if len(cfg.AuthJWTSecret) < 32 {
			log.Error("FATAL: auth_jwt_secret is too short (must be >= 32 characters for security); set a stronger KUBILITICS_AUTH_JWT_SECRET")
			os.Exit(1)
		}
	}

	// Bootstrap admin user when auth is enabled and no users exist (BE-AUTH-001)
	if cfg.AuthMode != "" && cfg.AuthMode != "disabled" && cfg.AuthJWTSecret != "" && cfg.AuthAdminUser != "" && cfg.AuthAdminPass != "" {
		n, err := repo.CountUsers(ctx)
		if err != nil {
			log.Error("failed to count users during admin bootstrap — cannot determine if admin user exists", "error", err)
			os.Exit(1)
		}
		if n == 0 {
			hash, err := auth.HashPassword(cfg.AuthAdminPass)
			if err != nil {
				log.Warn("Failed to hash admin password", "error", err)
			} else {
				admin := &models.User{Username: cfg.AuthAdminUser, PasswordHash: hash, Role: "admin"}
				if err := repo.CreateUser(ctx, admin); err != nil {
					log.Warn("Failed to create admin user", "error", err)
				} else {
					log.Info("Created bootstrap admin user", "username", cfg.AuthAdminUser)
				}
			}
		}
	}
	// Add-on service and LMC (Part 4)
	var addonSvc service.AddOnService
	var lmc *lifecycle.LifecycleController
	reg := registry.NewRegistry(repo, log)
	if err := reg.SeedOnStartup(ctx); err != nil {
		log.Warn("Add-on catalog seed failed", "error", err)
	} else {
		if err := repo.SeedBuiltinProfiles(ctx); err != nil {
			log.Warn("Built-in profile seed failed", "error", err)
		}
		res := resolver.NewDependencyResolver(repo, log)
		helmFactory := func(clusterID string) (helm.HelmClient, error) {
			c, err := clusterService.GetCluster(context.Background(), clusterID)
			if err != nil {
				return nil, err
			}
			if c.KubeconfigPath == "" {
				return nil, fmt.Errorf("cluster has no kubeconfig path")
			}
			kube, err := os.ReadFile(c.KubeconfigPath)
			if err != nil {
				return nil, err
			}
			return helm.NewHelmClient(kube, "", log)
		}
		scan := scanner.NewClusterScanner(clusterService, repo, log)
		addonSvcImpl := service.NewAddOnServiceImpl(repo, reg, scan, res, helmFactory, nil, nil, clusterService, log)
		lmcHelmFactory := func(kubeconfig []byte, namespace string, logger *slog.Logger) (helm.HelmClient, error) {
			return helm.NewHelmClient(kubeconfig, namespace, logger)
		}
		lmc = lifecycle.NewLifecycleController(clusterService, repo, lmcHelmFactory, reg, log)
		addonSvcImpl.SetLMC(lmc)
		addonSvc = addonSvcImpl
		reg.StartArtifactHubSync(ctx)
		log.Info("Add-on service and LMC initialized")
	}
	router := mux.NewRouter()
	router.UseEncodedPath()
	var snapshotStore diff.SnapshotStore
	sqliteStore, err := diff.NewSQLiteSnapshotStore(repo.DB())
	if err != nil {
		log.Warn("Failed to initialize SQLite snapshot store, falling back to in-memory", "error", err)
		snapshotStore = diff.NewInMemorySnapshotStore()
	} else {
		snapshotStore = sqliteStore
	}
	handler := rest.NewHandler(clusterService, topologyService, cfg, logsService, eventsService, metricsService, unifiedMetricsService, projectService, addonSvc, repo, graphEngineMgr, snapshotStore)
	authHandler := rest.NewAuthHandler(repo, cfg)

	// Auto-Pilot initialization
	apRegistry := autopilot.NewRuleRegistry()
	apRepo := autopilot.NewMemRepository()
	apScheduler := autopilot.NewScheduler(apRegistry, nil, nil, nil, apRepo, graphEngineMgr, 0)
	rest.InitAutoPilot(apScheduler, apRepo, apRegistry)
	
	// OIDC handler (Phase 2: Enterprise Authentication)
	oidcHandler, err := rest.NewOIDCHandler(cfg, repo)
	if err != nil {
		log.Warn("Failed to initialize OIDC handler", "error", err)
	}
	
	// SAML handler (Phase 2: Enterprise Authentication)
	samlHandler, err := rest.NewSAMLHandler(cfg, repo)
	if err != nil {
		log.Warn("Failed to initialize SAML handler", "error", err)
	}

	// Groups handler (Phase 5: Group/Team Management)
	groupsHandler := rest.NewGroupsHandler(repo, cfg)

	// Security handler (Phase 5: Security Event Detection)
	securityHandler := rest.NewSecurityHandler(repo, cfg)

	// Compliance handler (Phase 5: Compliance Reporting)
	complianceHandler := rest.NewComplianceHandler(repo, cfg)

	// Scanner handler (DevSecOps scanning engine)
	scannerSvc := service.NewScannerService(repo, log)
	scannerHandler := rest.NewScannerHandler(scannerSvc, cfg.AuthMode, repo)

	// AI gRPC client is constructed below (after apiRouter exists), but declared
	// here at function scope so the shutdown handler can see it.
	var aiGRPCClient *aiclient.GRPCClient

	// Deployment rollout routes on main router (full path) so they always match regardless of subrouter path handling
	router.HandleFunc("/api/v1/clusters/{clusterId}/resources/deployments/{namespace}/{name}/rollout-history", handler.GetDeploymentRolloutHistory).Methods("GET")
	router.HandleFunc("/api/v1/clusters/{clusterId}/resources/deployments/{namespace}/{name}/rollback", handler.PostDeploymentRollback).Methods("POST")
	router.HandleFunc("/api/v1/clusters/{clusterId}/shell/stream", handler.GetShellStream).Methods("GET")

	// Presence layer (onboarding-v2). Mounted unconditionally — the V2
	// path is now the only path (FEATURE_PRESENCE_V2 flag removed in
	// Phase 7). Real composer of DiscoverySources (kubeconfig files,
	// in-cluster Secrets when reachable, manual DB). First-wins dedup
	// across sources: earlier entries in the slice take precedence.
	var presenceSources []discovery.DiscoverySource
	if kcPaths := resolveKubeconfigPaths(); len(kcPaths) > 0 {
		presenceSources = append(presenceSources, discovery.NewKubeconfigFileSource(kcPaths))
	}
	if inClusterCfg, inClusterErr := k8srest.InClusterConfig(); inClusterErr == nil {
		if inCS, csErr := kubernetes.NewForConfig(inClusterCfg); csErr == nil {
			presenceSources = append(presenceSources, discovery.NewKubernetesSecretSource(inCS, "kubilitics"))
		}
	}
	presenceSources = append(presenceSources, discovery.NewManualSource(&clusterRepoAdapter{repo: repo}))

	discoveryMgr := discovery.NewManager(presenceSources)

	// HEALTH-1/HEALTH-2 (docs/PRODUCTION-RELIABILITY-AUDIT.md): wire presence's
	// Reachable flag to ClusterService's live client registry instead of the
	// previous hardcoded `true`. A cluster only has a live client when its most
	// recent connection attempt (LoadClustersFromRepo, AddCluster, reconnect)
	// succeeded; GetClient returning an error (not found/not connected) means
	// not reachable. Client.HealthStatus()/LastCheckedAt() are the same
	// per-client health tracking TestConnection/GetClusterInfo already update
	// on every call — reused, not reimplemented.
	discoveryMgr.SetReachabilityChecker(newReachabilityChecker(clusterService))

	if refreshErr := refreshDiscoveryBounded(discoveryMgr); refreshErr != nil {
		log.Warn("initial discovery refresh failed; /api/v1/presence will start empty", "error", refreshErr.Error())
	}

	// RemoveKubeconfigContext is gated to desktop/browser mode (single local
	// user, same machine as the kubeconfig file) and restricted to exactly
	// the paths this backend was configured to read — see
	// docs/ai/KNOWN-ISSUES.md's "stale/duplicate cluster entries" entry and
	// PresenceHandler.RemoveKubeconfigContext's doc comment for why.
	presenceHandler := rest.NewPresenceHandler(discoveryMgr, resolveKubeconfigPaths(), cfg.DeploymentMode != config.ModeInCluster)
	router.HandleFunc("/api/v1/presence", presenceHandler.GetSnapshot).Methods("GET")
	router.HandleFunc("/api/v1/presence/events", presenceHandler.StreamEvents).Methods("GET")
	router.HandleFunc("/api/v1/presence/kubeconfig-context", presenceHandler.RemoveKubeconfigContext).Methods("DELETE")

	// Preflight verdicts (docs/superpowers/specs/2026-12-09-cluster-landing-preflight-design.md):
	// every discovered kubeconfig context — registered or not — gets a
	// truthful "can I use it right now, and if not why" verdict before the
	// user clicks anything. Observe-only: never logs in, never stores or
	// writes credentials.
	preflightSvc := preflight.NewService(func() []preflight.Target {
		discovered := discoveryMgr.Discovered()
		targets := make([]preflight.Target, 0, len(discovered))
		for _, d := range discovered {
			if d.KubeconfigPath == "" || d.ContextName == "" {
				continue // no on-disk context to probe; the UI falls back to presence reachability
			}
			targets = append(targets, preflight.Target{
				Key:            d.Identity.Key(),
				KubeconfigPath: d.KubeconfigPath,
				Context:        d.ContextName,
				Provider:       d.Provider,
			})
		}
		return targets
	}, preflight.Probe, preflight.Options{KubeconfigPaths: resolveKubeconfigPaths})
	preflightSvc.Start(ctx)
	preflightHandler := rest.NewPreflightHandler(preflightSvc)
	router.HandleFunc("/api/v1/preflight", preflightHandler.GetPreflight).Methods("GET")
	router.HandleFunc("/api/v1/preflight/recheck", preflightHandler.Recheck).Methods("POST")

	// When AddCluster / RemoveCluster / reconnect happens on the REST
	// handler, rebuild the presence snapshot so /api/v1/presence exposes
	// the change immediately instead of waiting for the 60s defensive
	// tick. Without this the onboarding-v2 picker lands users on a
	// dashboard that reports "no cluster connected" despite the backend
	// having just registered the cluster.
	handler.OnClusterMutation = func() {
		if err := refreshDiscoveryBounded(discoveryMgr); err != nil {
			log.Warn("discovery refresh after cluster mutation failed", "error", err.Error())
		}
	}

	// Periodic refresh (defensive — watch streams should keep state up to
	// date, but a dropped channel or misbehaving source shouldn't silently
	// stall the snapshot).
	//
	// HEALTH-2 (docs/PRODUCTION-RELIABILITY-AUDIT.md): also re-verify each
	// registered cluster's connectivity on every tick by calling ListClusters
	// (already does a live per-cluster GetClusterInfo refresh for the
	// dashboard's cluster list — reused here, not reimplemented), so presence's
	// Reachable/LastCheckedAt reflect a check from within the last tick
	// interval rather than whatever the last page view happened to leave
	// cached. A cluster that goes offline between page views now still gets
	// re-checked and shows stale/unreachable within this interval.
	safego.Go("presence-periodic-refresh", func() {
		t := time.NewTicker(60 * time.Second)
		defer t.Stop()
		for range t.C {
			refreshCtx, refreshCancel := context.WithTimeout(context.Background(), 30*time.Second)
			_, _ = clusterService.ListClusters(refreshCtx)
			refreshCancel()
			_ = refreshDiscoveryBounded(discoveryMgr)
		}
	})

	// actualPort is set after we bind; health handler includes it for discovery (e.g. desktop)
	var actualPort int

	// Health check endpoints
	healthzHandler := rest.NewHealthzHandler(repo)
	
	// Bare /healthz — delegates to liveness probe. The frontend health-check poller
	// previously called /healthz (not /healthz/live) and got 404 on every poll, which
	// caused the "Backend unreachable" banner to appear permanently. Register this
	// as defense-in-depth so any client calling /healthz gets a valid response.
	router.HandleFunc("/healthz", healthzHandler.Live).Methods("GET", "HEAD")

	// Liveness probe: /healthz/live - process is alive (no dependency checks)
	router.HandleFunc("/healthz/live", healthzHandler.Live).Methods("GET", "HEAD")

	// Readiness probe: /healthz/ready - dependencies are healthy (database connectivity)
	router.HandleFunc("/healthz/ready", healthzHandler.Ready).Methods("GET", "HEAD")
	
	// Legacy health endpoint (backward compatibility) — unconditionally
	// returns 200 and does NOT check dependency health; it does not
	// delegate to Ready. Kept as-is for whatever external consumers rely
	// on this always-200 behavior. Kubernetes probes must use
	// /healthz/live and /healthz/ready instead (see deploy/helm/kubilitics).
	router.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		body := map[string]interface{}{
			"status":         "healthy",
			"service":        "kubilitics-backend",
			"version":        version.Version,
			"topology_kinds": topology.ResourceTopologyKinds,
		}
		if actualPort != 0 {
			body["port"] = actualPort
		}
		_ = json.NewEncoder(w).Encode(body)
	}).Methods("GET", "HEAD")

	// Prometheus metrics (enterprise observability)
	router.Handle("/metrics", promhttp.Handler()).Methods("GET")

	// API routes
	apiRouter := router.PathPrefix("/api/v1").Subrouter()
	// UseEncodedPath must be set on the subrouter too — it is NOT inherited from the parent router.
	// Without this, Go's net/http decodes %2F → / before Gorilla Mux sees the path, so
	// addon IDs like "community%2Fjenkinsci%2Fjenkins" are split across multiple path segments
	// and {addonId} (pattern [^/]+) never matches. Handlers call url.PathUnescape() to decode.
	apiRouter.UseEncodedPath()
	authHandler.RegisterRoutes(apiRouter)
	if oidcHandler != nil {
		oidcHandler.RegisterRoutes(apiRouter)
	}
	if samlHandler != nil {
		samlHandler.RegisterRoutes(apiRouter)
	}
	groupsHandler.RegisterRoutes(apiRouter)
	securityHandler.RegisterRoutes(apiRouter)
	complianceHandler.RegisterRoutes(apiRouter)
	scannerHandler.RegisterRoutes(apiRouter)

	// ---- AI integration wiring (gated on cfg.AI.Enabled; routes always exposed
	// so the desktop can probe and render an "AI: Off" pill consistently).
	// Backend talks to in-cluster kubilitics-ai over gRPC (Chat + AIControl)
	// and HTTP (control-plane /status). Registered on apiRouter BEFORE
	// rest.SetupRoutes which sets apiRouter.NotFoundHandler — otherwise
	// /api/v1/ai/* returns 404.
	{
		opts := aiclient.DefaultOpts()
		if cfg.AI.RequestTimeoutSeconds > 0 {
			opts.UnaryTimeout = time.Duration(cfg.AI.RequestTimeoutSeconds) * time.Second
		}
		aiGRPCClient = aiclient.NewGRPCClient(cfg.AI.Endpoint, opts)
		aiHTTPClient := aiclient.NewHTTPClient(cfg.AI.HTTPEndpoint, opts)
		rateLimit := cfg.AI.RateLimitPerUserPerMin
		if !cfg.AI.Enabled {
			rateLimit = 0
		}
		aiPxy := aiproxy.New(aiGRPCClient, aiHTTPClient, rateLimit)
		aiH := aihandlers.New(aiPxy, aihandlers.Config{Enabled: cfg.AI.Enabled})
		aiH.Register(routerHandleFuncAdapter{r: apiRouter})
		if cfg.AI.Enabled {
			log.Info("AI enabled", "endpoint", cfg.AI.Endpoint, "http_endpoint", cfg.AI.HTTPEndpoint)
		} else {
			log.Info("AI disabled (ai.enabled=false)")
		}
	}

	// OTel trace ingestion (register BEFORE rest.SetupRoutes which sets NotFoundHandler)
	otelDB := sqlx.NewDb(repo.DB(), "sqlite3")
	otelStore := otel.NewStore(otelDB)
	otelReceiver := otel.NewReceiver(otelStore, "")
	otelHandler := otel.NewOTelHandler(otelReceiver, otelStore)
	otel.SetupOTelRoutes(apiRouter, otelHandler, cfg.AuthMode, repo)
	otel.SetupOTLPStandardRoute(router, otelHandler) // Standard OTLP endpoint: POST /v1/traces

	// Start span pruning goroutine (7 day retention)
	safego.Go("otel-span-pruning", func() {
		ticker := time.NewTicker(1 * time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				deleted, err := otelStore.PruneSpans(ctx, 7)
				if err != nil {
					log.Warn("Failed to prune old spans", "error", err)
				} else if deleted > 0 {
					log.Info("Pruned old spans", "deleted", deleted)
				}
			case <-ctx.Done():
				return
			}
		}
	})

	// Events Intelligence pipeline (register BEFORE rest.SetupRoutes which sets NotFoundHandler)
	eventsDB := sqlx.NewDb(repo.DB(), "sqlite3")
	// PipelineManager: one pipeline per cluster (fixes single-pipeline bug).
	pipelineManager := events.NewPipelineManager(eventsDB)
	// Wire real-time metrics into every pipeline's enrichment stage.
	pipelineManager.SetMetricsProvider(events.NewMetricsAdapter(
		func(ctx context.Context, clusterID, namespace, podName string) (string, string, error) {
			pm, err := metricsService.GetPodMetrics(ctx, clusterID, namespace, podName)
			if err != nil {
				return "", "", err
			}
			return pm.CPU, pm.Memory, nil
		},
		func(ctx context.Context, clusterID, nodeName string) (string, string, error) {
			nm, err := metricsService.GetNodeMetrics(ctx, clusterID, nodeName)
			if err != nil {
				return "", "", err
			}
			return nm.CPU, nm.Memory, nil
		},
	))
	// Wire insight alerts into the existing webhook/Slack notification system.
	addonNotifier := notifications.NewNotifier(repo.ListNotificationChannels, log)
	alertAdapter := events.NewAlertNotifierAdapter(addonNotifier.Notify)
	pipelineManager.SetAlertNotifier(alertAdapter)

	eventsHandler := events.NewEventsHandlerFromManager(pipelineManager)
	// Wire the shared ChainCache into the handler so GetInsightCausalChain can
	// short-circuit SQLite lookups for recently built causal chains.
	eventsHandler.SetChainCache(pipelineManager.GetSharedChainCache())
	// Register on main router with full /api/v1 prefix (not apiRouter subrouter)
	// because the main router's NotFoundHandler at line ~720 catches unmatched paths
	// before the subrouter gets a chance to match.
	events.SetupEventsRoutes(apiRouter, eventsHandler, cfg.AuthMode, repo)

	// Wire events pipeline lifecycle into cluster add/remove/reconnect handlers.
	handler.SetLifecycleHook(pipelineManager)
	// Wire graph-engine lifecycle into the same hook: on reconnect, stop any
	// engine still bound to the old client (forces a fresh lazy engine on
	// next Blast Radius use); on removal, stop and tombstone. Never starts
	// one eagerly — see graphEngineMgr's construction comment above.
	handler.SetLifecycleHook(graphEngineMgr)

	// Distributed tracing: Helm-based install model — no in-cluster puller needed.
	tracingHandler := rest.NewTracingHandler(clusterService, otelReceiver)
	handler.SetTracingHandler(tracingHandler)

	rest.SetupRoutes(apiRouter, handler)

	// ── Agent trust model endpoints ───────────────────────────────────────────
	// These endpoints use their own token-based access control and must NOT be
	// placed behind the existing user-auth middleware.
	//
	// Secret: loaded from KUBILITICS_AGENT_SIGNING_SECRET.  In dev mode (unset),
	// a random ephemeral 48-byte secret is generated with a loud warning so that
	// "go run ./cmd/server" still works.  The Helm chart always provides the env
	// var, so production is never ephemeral.
	agentSecret := []byte(os.Getenv("KUBILITICS_AGENT_SIGNING_SECRET"))
	if len(agentSecret) < 32 {
		raw := make([]byte, 48)
		if _, randErr := rand.Read(raw); randErr != nil {
			log.Error("Failed to generate ephemeral agent signing secret", "error", randErr)
			os.Exit(1)
		}
		agentSecret = []byte(hex.EncodeToString(raw)) // 96 ASCII chars — well above 32
		log.Warn("DEV MODE: agent signing secret is ephemeral; agents will be locked out across restarts. Set KUBILITICS_AGENT_SIGNING_SECRET to a stable 32+ byte value.")
	}
	agentSigner := agenttoken.NewSigner(agentSecret)
	agentRepo := repository.NewAgentRepo(repo.DB())

	// Optional same-cluster reviewer + hub cluster UID (only available in-cluster).
	var agentReviewer rest.Reviewer
	var hubClusterUID string
	if inClusterCfg, inClusterErr := k8srest.InClusterConfig(); inClusterErr == nil {
		if cs, csErr := kubernetes.NewForConfig(inClusterCfg); csErr == nil {
			agentReviewer = k8s.NewTokenReviewer(cs)
			if ns, nsErr := cs.CoreV1().Namespaces().Get(ctx, "kube-system", metav1.GetOptions{}); nsErr == nil {
				hubClusterUID = string(ns.UID)
			}

			// Seamless install: when the hub starts in-cluster and the legacy
			// clusters table has no rows, auto-register THIS cluster so the UI
			// shows insights immediately — no onboarding clicks. Adding remote
			// clusters is the explicit `helm install kubilitics-agent` flow.
			if existing, listErr := repo.List(ctx); listErr == nil && len(existing) == 0 {
				name := os.Getenv("KUBILITICS_HUB_CLUSTER_NAME")
				if name == "" { name = "in-cluster" }
				k8sVersion := ""
				if discoveryClient := cs.Discovery(); discoveryClient != nil {
					if vinfo, vErr := discoveryClient.ServerVersion(); vErr == nil {
						k8sVersion = vinfo.GitVersion
					}
				}
				selfCluster := &models.Cluster{
					Name:           name,
					Context:        "",                  // empty → k8s.NewClient uses InClusterConfig
					KubeconfigPath: "",                  // ditto
					ServerURL:      inClusterCfg.Host,
					Version:        k8sVersion,
					Status:         "connected",
					Provider:       "in-cluster",
					Source:         "in-cluster",
				}
				if err := repo.Create(ctx, selfCluster); err != nil {
					log.Warn("hub self-registration failed; UI will start with empty cluster list", "error", err.Error())
				} else {
					log.Info("hub auto-registered its own cluster — UI will show insights on first load",
						"cluster_id", selfCluster.ID, "name", selfCluster.Name, "k8s_version", k8sVersion)
				}
			}
		}
	}

	regH := rest.NewAgentRegisterHandler(agentRepo, agentSigner, agentReviewer, hubClusterUID)
	tokH := rest.NewAgentTokenHandler(agentRepo, agentSigner)
	hbH := rest.NewAgentHeartbeatHandler(agentRepo, agentSigner)
	admH := rest.NewAgentAdminHandlerWithAuth(agentRepo, agentSigner, cfg.AuthMode, cfg.AuthJWTSecret)

	// Register directly on the main router with full paths so they are not
	// subject to apiRouter subrouter path-encoding quirks or the NotFoundHandler
	// that will be set on apiRouter below.
	// Agent endpoints bypass the user-JWT Auth middleware (see middleware/auth.go);
	// they carry their own HS256 tokens validated by agenttoken.Signer.
	// The admin bootstrap-token endpoint enforces its own user-JWT guard inline
	// (see AgentAdminHandler.MintBootstrap). Full RBAC is a later spec item.
	// Register on apiRouter (the /api/v1 subrouter) — the subrouter intercepts
	// every /api/v1/* request and 404s anything not registered on IT, even if
	// registered on the parent router with the full prefix.
	apiRouter.Handle("/agent/register", regH).Methods("POST")
	apiRouter.Handle("/agent/token/refresh", tokH).Methods("POST")
	hbLimited := rest.NewClusterRateLimitMiddleware(agentSigner, 10, 50)(hbH)
	apiRouter.Handle("/agent/heartbeat", hbLimited).Methods("POST")
	apiRouter.HandleFunc("/admin/clusters/bootstrap-token", admH.MintBootstrap).Methods("POST")
	log.Info("Agent trust endpoints registered",
		"register", "POST /api/v1/agent/register",
		"token_refresh", "POST /api/v1/agent/token/refresh",
		"heartbeat", "POST /api/v1/agent/heartbeat",
		"bootstrap_mint", "POST /api/v1/admin/clusters/bootstrap-token",
	)
	// ── End agent trust model endpoints ──────────────────────────────────────

	// API 404 — set AFTER all routes (events-intelligence, otel, rest) are registered
	// so the NotFoundHandler doesn't shadow any routes.
	apiRouter.NotFoundHandler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		json.NewEncoder(w).Encode(map[string]string{"error": "Not found"})
	})

	// Start events pipelines for ALL connected clusters (not just the first one).
	safego.Go("events-pipeline-startup", func() {
		time.Sleep(10 * time.Second) // wait for cluster connections to establish
		clusters, err := clusterService.ListClusters(ctx)
		if err != nil {
			log.Warn("Failed to list clusters for events pipeline", "error", err)
			return
		}
		// Set default OTel cluster ID for single-cluster desktop setups.
		if len(clusters) == 1 {
			otelReceiver.SetDefaultClusterID(clusters[0].ID)
			log.Info("Set OTel default cluster ID", "cluster", clusters[0].ID)
		}

		for _, cl := range clusters {
			client, clientErr := clusterService.GetClient(cl.ID)
			if clientErr != nil {
				log.Warn("Skipping events pipeline — cannot get client", "cluster", cl.Name, "id", cl.ID, "error", clientErr)
				continue
			}
			if err := pipelineManager.StartCluster(client.Clientset, cl.ID); err != nil {
				log.Warn("Failed to start events pipeline", "cluster", cl.Name, "id", cl.ID, "error", err)
				continue
			}
			log.Info("Started events pipeline", "cluster", cl.Name, "id", cl.ID)

			// Start log collector for this cluster.
			pipelineManager.StartLogCollector(logsService, client.Clientset, cl.ID)
			log.Info("Started log collector", "cluster", cl.Name, "id", cl.ID)
		}
	})

	// WebSocket routes
	wsHandler := websocket.NewHandler(ctx, wsHub, nil, cfg, repo) // informerMgr will be set per cluster
	router.HandleFunc("/ws/resources", wsHandler.ServeWS).Methods("GET")

	// Main router 404: return JSON so frontend never sees Go default "404 page not found"
	router.NotFoundHandler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		json.NewEncoder(w).Encode(map[string]string{"error": "Not found"})
	})

	// Enterprise middleware: tracing (BE-OBS-001), body limit (BE-DATA-001), secure headers (D1.2), request ID, rate limit (BE-FUNC-003), auth (BE-AUTH-001), structured log, audit (BE-SEC-002), recovery
	// Tracing must be early to propagate trace context
	if cfg.TracingEnabled {
		router.Use(middleware.Tracing)
	}
	router.Use(middleware.MaxBodySize(middleware.DefaultStandardMaxBodyBytes, middleware.DefaultApplyMaxBodyBytes))
	router.Use(middleware.CORSValidation(cfg, log)) // Validate CORS config
	router.Use(middleware.SecureHeaders(cfg))
	router.Use(middleware.RequestID)
	router.Use(middleware.RateLimit())
	router.Use(middleware.MetricsAuth(cfg, repo)) // Protect /metrics if enabled
	router.Use(middleware.Auth(cfg, repo))
	router.Use(middleware.StructuredLog)
	router.Use(middleware.AuditLog(repo))
	router.Use(recoveryMiddleware(log))

	// Rollout path-intercept: handle rollout-history and rollback before the router so they never 404
	routerWrapped := rolloutPathInterceptor(handler, router)

	// Setup CORS.
	// rs/cors only validates http:// and https:// origins. Tauri WebView uses the custom
	// tauri:// scheme which rs/cors silently rejects. Use AllowOriginFunc so we can match
	// tauri:// and other custom-scheme origins ourselves while still using rs/cors for the
	// rest of the CORS handling (preflight, headers, credentials).
	allowedOriginsSet := make(map[string]struct{}, len(cfg.AllowedOrigins))
	for _, o := range cfg.AllowedOrigins {
		allowedOriginsSet[strings.ToLower(strings.TrimRight(o, "/"))] = struct{}{}
	}
	c := cors.New(cors.Options{
		// AllowOriginFunc overrides AllowedOrigins; we handle matching for ALL origins here.
		AllowOriginFunc: func(origin string) bool {
			normalized := strings.ToLower(strings.TrimRight(origin, "/"))
			_, ok := allowedOriginsSet[normalized]
			if !ok && origin != "" {
				// Log CORS rejections for debugging (only log once per origin to avoid spam)
				log.Debug("CORS request rejected", "origin", origin, "normalized", normalized, "allowed_origins", cfg.AllowedOrigins)
			}
			return ok
		},
		AllowedMethods: []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"},
		AllowedHeaders: []string{
			"Content-Type", "Authorization", "X-Request-ID",
			"X-Confirm-Destructive", "X-API-Key",
			"X-Kubeconfig",         // Desktop: kubeconfig sent per-request (Headlamp/Lens model)
			"X-Kubeconfig-Context", // Desktop: active context name
		},
		ExposedHeaders:   []string{"X-RateLimit-Limit", "X-RateLimit-Remaining", "X-RateLimit-Reset", "Retry-After"},
		AllowCredentials: true,
	})
	handlerWithCORS := middleware.Gzip(c.Handler(routerWrapped))

	readTimeout := 15 * time.Second
	writeTimeout := 15 * time.Second
	if cfg.RequestTimeoutSec > 0 {
		readTimeout = time.Duration(cfg.RequestTimeoutSec) * time.Second
		writeTimeout = time.Duration(cfg.RequestTimeoutSec) * time.Second
		// REL-8: the write deadline must outlast the handler budget, or a
		// handler using its full budget has the response cut off the moment
		// it finishes. Add a grace period for serialising/flushing.
		writeTimeout += 15 * time.Second
	}
	shutdownTimeout := 10 * time.Second
	if cfg.ShutdownTimeoutSec > 0 {
		shutdownTimeout = time.Duration(cfg.ShutdownTimeoutSec) * time.Second
	}

	// Bind to configured address and port. Default is 127.0.0.1 (loopback only)
	// for desktop security. In-cluster deployments set KUBILITICS_BIND_ADDRESS=0.0.0.0.
	bindAddr := cfg.BindAddress
	if bindAddr == "" {
		bindAddr = "127.0.0.1"
	}
	addr := fmt.Sprintf("%s:%d", bindAddr, cfg.Port)
	// SEC-1: authentication disabled + a network-reachable bind means anyone who
	// can reach the port gets shell/exec/apply on every connected cluster. That
	// is a legitimate choice for a trusted network, but it must never be
	// silent. (Wildcard CORS origins never match here: origins are compared
	// exactly, so "*" in AllowedOrigins is inert — warn so it isn't mistaken
	// for protection.)
	if warns := securityPostureWarnings(cfg, bindAddr); len(warns) > 0 {
		for _, w := range warns {
			log.Warn("SECURITY: " + w)
		}
	}
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		log.Error("Failed to listen", "address", addr, "error", err)
		os.Exit(1)
	}
	actualPort = cfg.Port
	defer func() { _ = listener.Close() }()

	// Write the actual HTTP port to a well-known tempfile so co-process sidecars
	// (e.g. the brain) can discover the real port when a fallback port was chosen.
	if portFile := os.Getenv("KUBILITICS_PORT_FILE"); portFile != "" {
		_ = os.WriteFile(portFile, []byte(fmt.Sprintf("%d", actualPort)), 0o644)
	} else {
		// nosemgrep: go.lang.security.bad_tmp.bad-tmp-file-creation
		// Fixed path under /tmp is intentional: this is an IPC rendezvous file written by
		// the server and read by co-process sidecars. It contains only a port number (no secrets),
		// so symlink races are not a concern; the directory is process-owned.
		_ = os.WriteFile("/tmp/kubilitics-backend.port", []byte(fmt.Sprintf("%d", actualPort)), 0o600)
	}

	srv := &http.Server{
		Handler:      handlerWithCORS,
		ReadTimeout:  readTimeout,
		WriteTimeout: writeTimeout,
		IdleTimeout:  60 * time.Second,
	}

	// BE-TLS-001: TLS Support
	protocol := "http"
	wsProtocol := "ws"
	if cfg.TLSEnabled {
		if cfg.TLSCertPath == "" || cfg.TLSKeyPath == "" {
			log.Error("TLS enabled but certificate or key path not configured", "hint", "Set KUBILITICS_TLS_CERT_PATH and KUBILITICS_TLS_KEY_PATH")
			os.Exit(1)
		}
		// Verify cert and key files exist
		if _, err := os.Stat(cfg.TLSCertPath); os.IsNotExist(err) {
			log.Error("TLS certificate file not found", "path", cfg.TLSCertPath)
			os.Exit(1)
		}
		if _, err := os.Stat(cfg.TLSKeyPath); os.IsNotExist(err) {
			log.Error("TLS key file not found", "path", cfg.TLSKeyPath)
			os.Exit(1)
		}
		protocol = "https"
		wsProtocol = "wss"
	} else {
		log.Warn("TLS is disabled", "hint", "not recommended for production")
	}

	// Start gRPC server for kubilitics-ai integration.
	// Bind semantics (see internal/config/config.go):
	//   GRPCDisabled=true → skip entirely (desktop coexists with standalone brain)
	//   GRPCPort  < 0     → skip (legacy "disabled" signal, kept for back-compat)
	//   GRPCPort == 0     → ephemeral OS-assigned port (useful for tests + side-by-side
	//                       runs where brain owns :50051)
	//   GRPCPort  > 0     → explicit port
	var grpcServer *grpcapi.Server
	if !cfg.GRPCDisabled && cfg.GRPCPort >= 0 {
		grpcServer = grpcapi.NewServer(cfg, clusterService, topologyService, metricsService, log)
		if err := grpcServer.Start(ctx); err != nil {
			log.Error("Failed to start gRPC server", "error", err, "port", cfg.GRPCPort)
		} else {
			log.Info("gRPC server started", "port", grpcServer.BoundPort())
		}
		defer func() {
			if grpcServer != nil {
				grpcServer.Stop()
			}
		}()
	} else {
		log.Info("gRPC server disabled",
			"grpc_disabled", cfg.GRPCDisabled, "grpc_port", cfg.GRPCPort,
			"hint", "set grpc_port >= 0 and grpc_disabled=false to enable")
	}

	// Start LMC after server is ready (Part 4)
	if lmc != nil {
		safego.Go("lmc-start", func() {
			if err := lmc.Start(ctx); err != nil {
				log.Warn("LMC start failed", "error", err)
			}
		})
	}
	// Start HTTP server in goroutine
	safego.Go("http-server-listen", func() {
		log.Info("Server starting",
			"version", version.Version,
			"protocol", protocol,
			"address", addr,
			"api", fmt.Sprintf("%s://localhost:%d/api/v1", protocol, actualPort),
			"websocket", fmt.Sprintf("%s://localhost:%d/ws/resources", wsProtocol, actualPort),
			"health", fmt.Sprintf("%s://localhost:%d/health", protocol, actualPort),
			"metrics", fmt.Sprintf("%s://localhost:%d/metrics", protocol, actualPort),
		)
		if cfg.TLSEnabled {
			log.Info("TLS enabled", "cert", cfg.TLSCertPath, "key", cfg.TLSKeyPath)
		}

		var err error
		if cfg.TLSEnabled {
			err = srv.ServeTLS(listener, cfg.TLSCertPath, cfg.TLSKeyPath)
		} else {
			err = srv.Serve(listener)
		}
		if err != nil && err != http.ErrServerClosed {
			log.Error("Server failed", "error", err)
			os.Exit(1)
		}
	})

	// Wait for interrupt signal
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit

	log.Info("Shutting down server")

	// Stop port-forward background cleaner
	rest.StopPortForwardCleaner()
	log.Info("Port-forward cleaner stopped")

	// Stop LMC before draining HTTP (Part 4)
	if lmc != nil {
		lmc.Stop()
		log.Info("LMC stopped")
	}
	// Graceful shutdown: drain in-flight requests first (REL-10), then stop
	// the hub so clients get their last frames and flushes don't hit a dead hub.
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer shutdownCancel()

	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Warn("Server forced to shutdown", "error", err)
	}

	wsHub.Stop()
	log.Info("WebSocket hub stopped")

	// Close the AI gRPC client after HTTP shutdown so any in-flight AI
	// requests get a chance to finish.
	if aiGRPCClient != nil {
		if err := aiGRPCClient.Close(); err != nil {
			log.Warn("AI client close error", "error", err)
		}
	}

	log.Info("Server exited gracefully")
}

func recoveryMiddleware(log *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				if err := recover(); err != nil {
					log.Error("Panic recovered", "error", err, "path", r.URL.Path, "method", r.Method)
					http.Error(w, "Internal server error", http.StatusInternalServerError)
				}
			}()
			next.ServeHTTP(w, r)
		})
	}
}

// rolloutPathInterceptor handles GET .../rollout-history and POST .../rollback before the router so they never 404.
// Path: /api/v1/clusters/{clusterId}/resources/deployments/{namespace}/{name}/rollout-history or /rollback
func rolloutPathInterceptor(restHandler *rest.Handler, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		if path == "" {
			path = "/"
		}
		segs := strings.Split(strings.Trim(path, "/"), "/")
		if len(segs) >= 9 && segs[0] == "api" && segs[1] == "v1" && segs[2] == "clusters" && segs[4] == "resources" && segs[5] == "deployments" {
			clusterID := segs[3]
			namespace := segs[6]
			name := segs[7]
			suffix := segs[8]
			if suffix == "rollout-history" && r.Method == http.MethodGet {
				r = rest.SetPathVars(r, map[string]string{"clusterId": clusterID, "namespace": namespace, "name": name})
				restHandler.GetDeploymentRolloutHistory(w, r)
				return
			}
			if suffix == "rollback" && r.Method == http.MethodPost {
				r = rest.SetPathVars(r, map[string]string{"clusterId": clusterID, "namespace": namespace, "name": name})
				restHandler.PostDeploymentRollback(w, r)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// securityPostureWarnings returns human-readable warnings for risky but
// permitted configurations. Pure function so it is unit-testable.
func securityPostureWarnings(cfg *config.Config, bindAddr string) []string {
	var out []string
	mode := strings.ToLower(strings.TrimSpace(cfg.AuthMode))
	if mode == "" || mode == "disabled" {
		ip := net.ParseIP(strings.Trim(bindAddr, "[]"))
		loopback := bindAddr == "localhost" || (ip != nil && ip.IsLoopback())
		if !loopback {
			out = append(out, fmt.Sprintf("authentication is DISABLED while listening on %s: anyone who can reach this port can open shells, exec into pods and apply/delete resources on every connected cluster. Set auth_mode=required (KUBILITICS_AUTH_MODE) or restrict network access.", bindAddr))
		}
	}
	for _, o := range cfg.AllowedOrigins {
		if strings.TrimSpace(o) == "*" {
			out = append(out, "allowed_origins contains \"*\": wildcard origins are not supported and provide no protection; list explicit origins")
			break
		}
	}
	return out
}
