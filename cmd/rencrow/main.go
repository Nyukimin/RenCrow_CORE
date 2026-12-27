package main

import (
	"context"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/http/pprof"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/config"
	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/viewer"
	"github.com/Nyukimin/RenCrow_CORE/internal/buildinfo"
	"github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/security"
)

// Version 情報（go build -ldflags で注入）
var (
	Version   = "dev"
	Commit    = "unknown"
	BuildDate = "unknown"
)

func logStartupPhase(phase string, startedAt time.Time) {
	elapsed := time.Since(startedAt)
	if elapsed < 0 {
		elapsed = 0
	}
	log.Printf("startup_phase phase=%s elapsed_ms=%d", phase, elapsed.Milliseconds())
}

func main() {
	if buildInfoHandled, buildInfoExitCode := buildinfo.HandleBuildInfoFlag(os.Args[1:], os.Stdout, os.Stderr); buildInfoHandled {
		os.Exit(buildInfoExitCode)
	}

	cmd := "run"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}

	switch cmd {
	case "run":
		cmdRun()
	case "version", "-v", "--version":
		cmdVersion()
	case "health":
		cmdHealth()
	case "status":
		cmdStatus()
	case "doctor":
		cmdDoctor()
	case "config":
		cmdConfig()
	case "migration-hook":
		cmdMigrationHook()
	case "resilience":
		cmdResilience()
	case "owner-fixture-broker":
		cmdOwnerFixtureBroker()
	case "owner-fixture-preflight":
		cmdOwnerFixturePreflight()
	case "channels":
		cmdChannels()
	case "gateway":
		cmdGateway()
	case "control":
		cmdLiveControl()
	case "logs":
		cmdLogs()
	case "evidence":
		cmdEvidence()
	case "tasks":
		cmdTasks()
	case "actions":
		cmdActions()
	case "source-registry":
		cmdSourceRegistry()
	case "web-gather":
		cmdWebGather()
	case "browser-actor":
		cmdBrowserActor()
	case "knowledge":
		cmdKnowledge()
	case "person-related":
		cmdPersonRelated()
	case "knowledge-memory":
		cmdKnowledgeMemory()
	case "bookshelf":
		cmdBookshelf()
	case "storage-host":
		cmdStorageHost()
	case "help", "-h", "--help":
		cmdHelp()
	default:
		fmt.Fprintf(os.Stderr, "unknown command: %s\n", cmd)
		cmdHelp()
		os.Exit(1)
	}
}

// cmdRun はHTTPサーバーを起動する（デフォルトコマンド）
func cmdRun() {
	startupStartedAt := time.Now()
	configPath := getConfigPath()

	configStartedAt := time.Now()
	cfg, err := config.LoadConfig(configPath)
	logStartupPhase("config_load", configStartedAt)
	if err != nil {
		log.Fatalf("Failed to load config: %v", err)
	}
	classifierTestConfig, err := loadRuntimeClassifierTestConfig()
	if err != nil {
		log.Fatalf("Failed to load routing classifier test config: %v", err)
	}

	log.Printf("RenCrow %s (commit: %s, built: %s)", Version, Commit, BuildDate)
	log.Printf("Loaded config from: %s", configPath)

	llmGatewayStartedAt := time.Now()
	llmGatewayStatus := ensureLLMGateway(cfg)
	logStartupPhase("llm_gateway", llmGatewayStartedAt)
	dependenciesStartedAt := time.Now()
	dependencies := buildDependenciesWithClassifierTestConfig(cfg, classifierTestConfig)
	logStartupPhase("dependencies_total", dependenciesStartedAt)
	dependencies.llmGatewayProcess = llmGatewayStatus.Process

	// Graceful shutdown用シグナル
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGTERM, syscall.SIGINT)

	go func() {
		sig := <-sigCh
		log.Printf("Received signal: %v, shutting down...", sig)
		dependencies.Shutdown()
		os.Exit(0)
	}()

	// HTTPサーバー起動
	addr := fmt.Sprintf("%s:%d", cfg.Server.Host, cfg.Server.Port)
	log.Printf("Starting RenCrow server on %s", addr)

	mux := http.NewServeMux()
	registerLocalPprofRoutes(mux)
	registerResponseFirstTimingRoutes(mux, dependencies.responseFirst)

	// Live Viewer
	sttRuntime := buildSTTRuntime(cfg, dependencies.taskManager, dependencies.actionManager, dependencies.transportManager)
	dependencies.sttRecorderClose = sttRuntime.CloseRecorder
	voiceChatRuntime := buildVoiceChatRuntime(cfg, dependencies.voiceDirectHandler, dependencies.idleChatOrch, voiceChatExecutionOwners{
		actions: dependencies.actionManager, tasks: dependencies.taskManager, transport: dependencies.transportManager,
	})
	debugSystemOpts := sttRuntime.DebugOptions
	debugSystemOpts.RuntimeReadiness = buildRuntimeDependencyReadiness(cfg, dependencies)
	debugSystemOpts.RedisHealthCheck = dependencies.redisHealthCheck
	debugSystemOpts.LLMGateway = viewer.LLMGatewayRuntimeConfig{
		BaseURL:            llmGatewayStatus.BaseURL,
		Ready:              llmGatewayStatus.Ready,
		AutoStartAttempted: llmGatewayStatus.AutoStartAttempted,
		AutoStarted:        llmGatewayStatus.AutoStarted,
		Warning:            llmGatewayStatus.Warning,
	}
	debugSystemOpts.LLMGatewayHealthCheck = func(ctx context.Context) error {
		return llmGatewayReady(ctx, llmGatewayStatus.BaseURL)
	}
	debugSystemOpts.SecretRefs = buildSecretRefsFromConfig(cfg)
	debugSystemOpts.WebwrightFetch = viewer.WebwrightFetchRuntimeConfig{
		Enabled:           cfg.WebwrightFetch.Enabled,
		RunnerPath:        cfg.WebwrightFetch.RunnerPath,
		ConfigPath:        cfg.WebwrightFetch.ConfigPath,
		OutputDir:         cfg.WebwrightFetch.OutputDir,
		StagingOutputDir:  cfg.WebwrightFetch.StagingOutputDir,
		UvxFrom:           cfg.WebwrightFetch.UvxFrom,
		UvxBinary:         cfg.WebwrightFetch.UvxBinary,
		Python:            cfg.WebwrightFetch.Python,
		ResponsesEndpoint: cfg.WebwrightFetch.ResponsesEndpoint,
		Model:             cfg.WebwrightFetch.Model,
		APIKeyConfigured:  strings.TrimSpace(cfg.WebwrightFetch.APIKey) != "",
	}
	debugSystemOpts.WebGather = viewer.WebGatherRuntimeConfig{
		SearXNGBaseURL: strings.TrimSpace(cfg.WebGather.SearXNGBaseURL),
		YaCyBaseURL:    strings.TrimSpace(cfg.WebGather.YaCyBaseURL),
		FetchCache:     true,
		FailureCache:   true,
		RateState:      true,
	}
	debugSystemOpts.BrowserActor = viewer.BrowserActorRuntimeConfig{
		Enabled:            cfg.BrowserActor.Enabled,
		RunnerPath:         cfg.BrowserActor.RunnerPath,
		NodeBinary:         cfg.BrowserActor.NodeBinary,
		Browser:            cfg.BrowserActor.Browser,
		HeadlessDefault:    cfg.BrowserActor.HeadlessDefaultEnabled(),
		ProfileRoot:        cfg.BrowserActor.ProfileRoot,
		ArtifactRoot:       cfg.BrowserActor.ArtifactRoot,
		TimeoutMS:          cfg.BrowserActor.TimeoutMS,
		MaxActions:         cfg.BrowserActor.MaxActions,
		NetworkScope:       cfg.BrowserActor.NetworkScope,
		AllowedOriginCount: len(cfg.BrowserActor.AllowedOrigins),
		SaveTrace:          cfg.BrowserActor.SaveTraceEnabled(),
		SaveScreenshot:     cfg.BrowserActor.SaveScreenshotEnabled(),
		MaskSecrets:        cfg.BrowserActor.MaskSecretsEnabled(),
	}
	voiceChatOpts := voiceChatDebugOptions(cfg, voiceChatRuntime)
	debugSystemOpts.VoiceChatEnabled = voiceChatOpts.VoiceChatEnabled
	debugSystemOpts.VoiceChatGatewayConfigured = voiceChatOpts.VoiceChatGatewayConfigured
	debugSystemOpts.VoiceInputMode = voiceChatOpts.VoiceInputMode
	registerFeatureRoutes(mux, cfg, dependencies, sttRuntime, voiceChatRuntime, debugSystemOpts)

	server := &http.Server{
		Addr:    addr,
		Handler: withTailscaleViewerOnlyGuard(withInteractionProfileGuard(mux)),
	}
	if envBool("RENCROW_DEBUG_CONNSTATE") {
		server.ConnState = func(conn net.Conn, state http.ConnState) {
			log.Printf("[ConnState] %s -> %s (remote: %s)", state.String(), conn.LocalAddr(), conn.RemoteAddr())
		}
	}
	listenerStartedAt := time.Now()
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		log.Fatalf("Server failed: %v", err)
	}
	logStartupPhase("server_listen_ready", listenerStartedAt)
	logStartupPhase("startup_total", startupStartedAt)
	if cfg.Server.TLS.Enabled {
		err = server.ServeTLS(listener, cfg.Server.TLS.CertFile, cfg.Server.TLS.KeyFile)
	} else {
		err = server.Serve(listener)
	}
	if err != nil {
		log.Fatalf("Server failed: %v", err)
	}
}

func registerLocalPprofRoutes(mux *http.ServeMux) {
	if mux == nil {
		return
	}
	mux.HandleFunc("/debug/pprof/", localOnlyHandler(pprof.Index))
	mux.HandleFunc("/debug/pprof/cmdline", localOnlyHandler(pprof.Cmdline))
	mux.HandleFunc("/debug/pprof/profile", localOnlyHandler(pprof.Profile))
	mux.HandleFunc("/debug/pprof/symbol", localOnlyHandler(pprof.Symbol))
	mux.HandleFunc("/debug/pprof/trace", localOnlyHandler(pprof.Trace))
}

func localOnlyHandler(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !security.IsDirectLoopbackRequest(r) {
			http.NotFound(w, r)
			return
		}
		next(w, r)
	}
}

// getConfigPath は設定ファイルパスを取得
func getConfigPath() string {
	if path := os.Getenv("RENCROW_CONFIG"); path != "" {
		return path
	}
	return "./config.yaml"
}

func defaultAssetsGitRepoPath() string {
	homeDir, err := os.UserHomeDir()
	if err != nil || homeDir == "" {
		return filepath.Join(".rencrow", "assets-repo")
	}
	return filepath.Join(homeDir, ".rencrow", "assets-repo")
}
