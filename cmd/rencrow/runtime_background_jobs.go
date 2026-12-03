package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/config"
	knowledgememoryapp "github.com/Nyukimin/RenCrow_CORE/internal/application/knowledgememory"
	moviecatalogapp "github.com/Nyukimin/RenCrow_CORE/internal/application/moviecatalog"
	newsbriefapp "github.com/Nyukimin/RenCrow_CORE/internal/application/newsbrief"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/orchestrator"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/sourcefetcher"
	superagentapp "github.com/Nyukimin/RenCrow_CORE/internal/application/superagent"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/taskmanager"
	domconv "github.com/Nyukimin/RenCrow_CORE/internal/domain/conversation"
	domainsuperagent "github.com/Nyukimin/RenCrow_CORE/internal/domain/superagent"
	domaintask "github.com/Nyukimin/RenCrow_CORE/internal/domain/task"
	"github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/conversation/l1sqlite"
	webgatherinfra "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/webgather"
	modulecore "github.com/Nyukimin/RenCrow_CORE/modules/core"
)

// backgroundJobFailureReporter publishes a failed background job as events. The
// failure itself is the record: it does not create a Task. A Task is created
// only to be executed (CreateAndStartRun), and nothing in the runtime starts a
// Run-less queued Task later, so a Task made here would stay queued forever.
type backgroundJobFailureReporter struct {
	listener orchestrator.EventListener
}

func newBackgroundJobFailureReporter(listener orchestrator.EventListener) backgroundJobFailureReporter {
	if listener != nil {
		value := reflect.ValueOf(listener)
		if value.Kind() == reflect.Pointer && value.IsNil() {
			listener = nil
		}
	}
	return backgroundJobFailureReporter{listener: listener}
}

func (r backgroundJobFailureReporter) Failed(job string, err error, detail string) {
	r.failedWithTrace("", job, err, detail)
}

func (r backgroundJobFailureReporter) FailedWithTrace(traceID modulecore.TraceID, job string, err error, detail string) {
	r.failedWithTrace(traceID, job, err, detail)
}

func (r backgroundJobFailureReporter) failedWithTrace(traceID modulecore.TraceID, job string, err error, detail string) {
	if r.listener == nil || err == nil {
		return
	}
	if traceID.Validate() != nil {
		traceID = modulecore.NewTraceID()
	}
	job = normalizeBackgroundJobName(job)
	errorText := compactBackgroundJobText(err.Error(), 600)
	detail = compactBackgroundJobText(detail, 600)
	payload := map[string]string{
		"job":            job,
		"status":         "failed",
		"error":          errorText,
		"llm_policy":     "no_llm_until_failure",
		"shiro_action":   "investigate",
		"mio_action":     "report_if_user_visible",
		"background_job": "true",
	}
	if detail != "" {
		payload["detail"] = detail
	}
	payloadJSON, _ := json.Marshal(payload)
	if publishErr := r.listener.OnEvent(orchestrator.NewEventWithTraceID(traceID, "background_job.failed", "background_job", "shiro", string(payloadJSON), "OPS", "", "", "background", job)); publishErr != nil {
		log.Printf("[BackgroundJob] failure event publication failed job=%s: %v", job, publishErr)
		return
	}
	if publishErr := r.listener.OnEvent(orchestrator.NewEventWithTraceID(traceID, "task.notification", "shiro", "mio", backgroundJobFailureNotification(job, errorText, detail), "OPS", "", "", "background", job)); publishErr != nil {
		log.Printf("[BackgroundJob] notification event publication failed job=%s: %v", job, publishErr)
	}
}

func normalizeBackgroundJobName(job string) string {
	job = strings.TrimSpace(job)
	if job == "" {
		return "background_job"
	}
	return job
}

func compactBackgroundJobText(text string, limit int) string {
	text = strings.TrimSpace(text)
	if limit <= 0 || text == "" {
		return text
	}
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "..."
}

func backgroundJobFailureNotification(job string, errorText string, detail string) string {
	content := fmt.Sprintf("background job failed: job=%s error=%s. Shiro investigation requested; Mio should report only if this affects the user.", job, errorText)
	if detail != "" {
		content += " detail=" + detail
	}
	return content
}

func startConversationBackgroundJobs(cfg *config.Config, runtime conversationRuntime, listener orchestrator.EventListener, events interface {
	HasPublicConversationFinalResponse(context.Context, modulecore.TraceID, modulecore.TurnID, modulecore.SessionID) (bool, error)
}) func() {
	reporter := newBackgroundJobFailureReporter(listener)
	if runtime.L1Store == nil && runtime.Manager == nil {
		return func() {}
	}
	if runtime.L1Store != nil {
		bootstrapDefaultNewsSources(runtime.L1Store, reporter)
	}
	ctx, cancel := context.WithCancel(context.Background())
	var sourceDone, memoryDone <-chan struct{}
	if runtime.L1Store != nil {
		sourceDone = startSourceRegistrySweeper(ctx, cfg, runtime.L1Store, reporter)
		memoryDone = startMemoryLifecycleJobRunner(ctx, runtime.L1Store, memoryLifecycleJobConfigFromEnv(time.Now), reporter)
	} else {
		sourceDone = closedBackgroundJobDone()
		memoryDone = closedBackgroundJobDone()
	}
	turnDone := startConversationTurnFollowerWorker(ctx, runtime.Manager, events, 5*time.Second)
	return func() {
		cancel()
		<-sourceDone
		<-memoryDone
		<-turnDone
	}
}

type conversationTurnFollowerBackgroundManager interface {
	ReconcileConversationTurnResponsePublications(context.Context, interface {
		HasPublicConversationFinalResponse(context.Context, modulecore.TraceID, modulecore.TurnID, modulecore.SessionID) (bool, error)
	}, int) error
	DrainConversationTurnOutbox(context.Context, int) error
}

func startConversationTurnFollowerWorker(ctx context.Context, manager conversationTurnFollowerBackgroundManager, events interface {
	HasPublicConversationFinalResponse(context.Context, modulecore.TraceID, modulecore.TurnID, modulecore.SessionID) (bool, error)
}, interval time.Duration) <-chan struct{} {
	done := make(chan struct{})
	if manager == nil || events == nil {
		close(done)
		return done
	}
	if interval <= 0 {
		interval = 5 * time.Second
	}
	go func() {
		defer close(done)
		runPass := func() {
			if ctx.Err() != nil {
				return
			}
			if err := manager.ReconcileConversationTurnResponsePublications(ctx, events, 100); err != nil && ctx.Err() == nil {
				code := domconv.ConversationTurnErrorCodeOf(err)
				if code == "" {
					code = domconv.ConversationTurnErrorInternal
				}
				log.Printf("[ConversationTurn] response publication reconciliation pending error_code=%s", code)
			}
			if ctx.Err() != nil {
				return
			}
			if err := manager.DrainConversationTurnOutbox(ctx, 100); err != nil && ctx.Err() == nil {
				code := domconv.ConversationTurnErrorCodeOf(err)
				if code == "" {
					code = domconv.ConversationTurnErrorInternal
				}
				log.Printf("[ConversationTurn] thread follower retry pending error_code=%s", code)
			}
		}
		runPass()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				runPass()
			}
		}
	}()
	return done
}

func closedBackgroundJobDone() <-chan struct{} {
	done := make(chan struct{})
	close(done)
	return done
}

func bootstrapDefaultNewsSources(store newsbriefapp.DefaultSourceRegistry, reporter backgroundJobFailureReporter) {
	result, err := newsbriefapp.BootstrapDefaultSources(context.Background(), store)
	if err != nil {
		log.Printf("WARN: default news source bootstrap partially failed: added=%d existing=%d failed=%d error=%v", result.Added, result.Existing, result.Failed, err)
		reporter.Failed("default_news_source_bootstrap", err, fmt.Sprintf("added=%d existing=%d failed=%d", result.Added, result.Existing, result.Failed))
		return
	}
	log.Printf("Default news sources ready: added=%d existing=%d", result.Added, result.Existing)
}

func startSourceRegistrySweeper(ctx context.Context, cfg *config.Config, store interface {
	sourcefetcher.RegistryStore
	sourcefetcher.RegistrySourceLister
}, reporter backgroundJobFailureReporter) <-chan struct{} {
	done := make(chan struct{})
	if store == nil {
		close(done)
		return done
	}
	sweep := func() {
		if ctx.Err() != nil {
			return
		}
		now := time.Now().UTC()
		opts := sourceRegistrySweepOptions(cfg)
		result, err := sourcefetcher.SweepAllFeedSources(ctx, store, now, opts)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			log.Printf("WARN: all-feed source registry sweep failed: %v", err)
			reporter.Failed("source_registry_all_feed_sweep", err, "limit_per_source=10 minimum_trust_score=0.5")
		} else if result.Sources > 0 || result.Staged > 0 || result.Failed > 0 {
			log.Printf("All-feed source registry sweep complete: sources=%d staged=%d validated=%d promoted_news=%d article_fetched=%d article_reused=%d article_deferred=%d skipped_existing=%d failed=%d",
				result.Sources, result.Staged, result.Validated, result.PromotedNews, result.ArticleFetched, result.ArticleReused, result.ArticleDeferred, result.SkippedExisting, result.Failed)
		}

		if ctx.Err() != nil {
			return
		}
		dueResult, dueErr := sourcefetcher.SweepDueSources(ctx, store, now, opts)
		if dueErr != nil {
			if ctx.Err() != nil {
				return
			}
			log.Printf("WARN: due source registry sweep failed: %v", dueErr)
			reporter.Failed("source_registry_due_sweep", dueErr, "limit_per_source=10 minimum_trust_score=0.5")
		} else if dueResult.Sources > 0 || dueResult.Staged > 0 || dueResult.Failed > 0 {
			log.Printf("Due source registry sweep complete: sources=%d staged=%d validated=%d promoted_news=%d failed=%d",
				dueResult.Sources, dueResult.Staged, dueResult.Validated, dueResult.PromotedNews, dueResult.Failed)
		}
	}
	go func() {
		defer close(done)
		if ctx.Err() != nil {
			return
		}
		sweep()
		ticker := time.NewTicker(5 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				sweep()
			}
		}
	}()
	return done
}

func sourceRegistrySweepOptions(cfg *config.Config) sourcefetcher.SweepOptions {
	opts := sourcefetcher.SweepOptions{
		LimitPerSource:    10,
		MinimumTrustScore: 0.5,
	}
	if cfg != nil && cfg.WebGather.ArticleReader.Enabled {
		reader := cfg.WebGather.ArticleReader
		opts.ArticleFallback = webgatherinfra.NewArticleReaderFetcher(webgatherinfra.ArticleReaderFetcherConfig{
			Enabled: reader.Enabled, EndpointPrefix: reader.EndpointPrefix,
			AllowedSourceHosts: append([]string(nil), reader.AllowedSourceHosts...), TimeoutMS: reader.TimeoutMS,
		})
	}
	return opts
}

type memoryLifecycleJobConfig struct {
	Interval time.Duration
	Now      func() time.Time
	Label    string
}

const minimumAcceleratedMemoryLifecycleInterval = 100 * time.Millisecond

func memoryLifecycleJobConfigFromEnv(wallNow func() time.Time) memoryLifecycleJobConfig {
	if wallNow == nil {
		wallNow = time.Now
	}
	cfg := memoryLifecycleJobConfig{
		Interval: 24 * time.Hour,
		Now: func() time.Time {
			return wallNow().UTC()
		},
		Label: "normal",
	}
	explicitInterval, hasExplicitInterval := memoryLifecycleDurationFromEnv(
		"RENCROW_MEMORY_LIFECYCLE_INTERVAL_MS",
		"RENCROW_MEMORY_LIFECYCLE_INTERVAL_SEC",
	)
	if hasExplicitInterval {
		cfg.Interval = explicitInterval
	}
	monthDuration, hasAcceleration := memoryLifecycleDurationFromEnv(
		"RENCROW_MEMORY_LIFECYCLE_ACCEL_MONTH_MS",
		"RENCROW_MEMORY_LIFECYCLE_ACCEL_MONTH_SEC",
	)
	if !hasAcceleration {
		return cfg
	}
	startWall := wallNow().UTC()
	startSim := startWall
	scale := (30 * 24 * time.Hour).Seconds() / monthDuration.Seconds()
	cfg.Now = func() time.Time {
		elapsed := wallNow().UTC().Sub(startWall)
		if elapsed < 0 {
			elapsed = 0
		}
		return startSim.Add(time.Duration(float64(elapsed) * scale)).UTC()
	}
	if !hasExplicitInterval {
		tick := monthDuration / 120
		if tick < minimumAcceleratedMemoryLifecycleInterval {
			tick = minimumAcceleratedMemoryLifecycleInterval
		}
		if tick > 60*time.Second {
			tick = 60 * time.Second
		}
		cfg.Interval = tick
	}
	cfg.Label = fmt.Sprintf("accelerated:30d/%s interval=%s", monthDuration, cfg.Interval)
	return cfg
}

func memoryLifecycleDurationFromEnv(msKey string, secKey string) (time.Duration, bool) {
	if raw := strings.TrimSpace(os.Getenv(msKey)); raw != "" {
		ms, err := strconv.Atoi(raw)
		if err != nil || ms <= 0 {
			log.Printf("WARN: invalid %s=%q", msKey, raw)
			return 0, false
		}
		return time.Duration(ms) * time.Millisecond, true
	}
	if raw := strings.TrimSpace(os.Getenv(secKey)); raw != "" {
		sec, err := strconv.Atoi(raw)
		if err != nil || sec <= 0 {
			log.Printf("WARN: invalid %s=%q", secKey, raw)
			return 0, false
		}
		return time.Duration(sec) * time.Second, true
	}
	return 0, false
}

type memoryLifecycleMaintenanceRunner interface {
	RunMemoryLifecycleMaintenance(ctx context.Context, opts l1sqlite.MemoryLifecycleOptions) (*l1sqlite.MemoryLifecycleResult, error)
}

func startMemoryLifecycleJobRunner(ctx context.Context, store memoryLifecycleMaintenanceRunner, cfg memoryLifecycleJobConfig, reporter backgroundJobFailureReporter) <-chan struct{} {
	done := make(chan struct{})
	if store == nil {
		close(done)
		return done
	}
	if cfg.Interval <= 0 {
		cfg.Interval = 24 * time.Hour
	}
	if cfg.Now == nil {
		cfg.Now = func() time.Time { return time.Now().UTC() }
	}
	if cfg.Label != "" && cfg.Label != "normal" {
		log.Printf("Memory lifecycle job enabled: %s", cfg.Label)
	}
	run := func() {
		if ctx.Err() != nil {
			return
		}
		opts := l1sqlite.DefaultMemoryLifecycleOptions()
		opts.Now = cfg.Now()
		result, err := store.RunMemoryLifecycleMaintenance(ctx, opts)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			log.Printf("WARN: memory lifecycle maintenance failed: %v", err)
			reporter.Failed("memory_lifecycle", err, "label="+cfg.Label)
			return
		}
		if result.RawCompacted > 0 || result.CandidatesQueued > 0 || result.MonthlyHighlightsBuilt > 0 || result.ThreadSummarySeedsQueued > 0 || result.Decayed > 0 || result.VectorCleanupQueued > 0 || result.VectorCleanupExecuted > 0 {
			log.Printf("Memory lifecycle maintenance complete: raw_compacted=%d candidates_queued=%d monthly_highlights_built=%d thread_summary_seeds_queued=%d decayed=%d vector_cleanup_queued=%d vector_cleanup_executed=%d",
				result.RawCompacted, result.CandidatesQueued, result.MonthlyHighlightsBuilt, result.ThreadSummarySeedsQueued, result.Decayed, result.VectorCleanupQueued, result.VectorCleanupExecuted)
		}
	}
	go func() {
		defer close(done)
		if ctx.Err() != nil {
			return
		}
		run()
		ticker := time.NewTicker(cfg.Interval)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				run()
			case <-ctx.Done():
				return
			}
		}
	}()
	return done
}

func startDailyIntakeSweeper(rules knowledgememoryapp.DailyIntakeRuleStore, registry knowledgememoryapp.DailyIntakeRegistryStore, reporter backgroundJobFailureReporter) {
	if rules == nil || registry == nil {
		return
	}
	sweep := func() {
		result, err := knowledgememoryapp.RunDailyIntakeSweep(context.Background(), rules, registry, knowledgememoryapp.DailyIntakeSweepOptions{
			RuleLimit:         100,
			SourceLimit:       10,
			MinimumTrustScore: 0.5,
		})
		if err != nil {
			log.Printf("WARN: daily intake sweep failed: %v", err)
			reporter.Failed("daily_intake_sweep", err, "rule_limit=100 source_limit=10 minimum_trust_score=0.5")
			return
		}
		if result.SourcesEnabled > 0 || result.RegistrySweep.Staged > 0 || result.RegistrySweep.Failed > 0 {
			log.Printf("Daily intake sweep complete: rules=%d enabled=%d skipped=%d staged=%d promoted_knowledge=%d failed=%d",
				result.RulesScanned, result.SourcesEnabled, result.SourcesSkipped, result.RegistrySweep.Staged, result.RegistrySweep.PromotedKnowledge, result.RegistrySweep.Failed)
		}
	}
	go func() {
		sweep()
		ticker := time.NewTicker(24 * time.Hour)
		defer ticker.Stop()
		for range ticker.C {
			sweep()
		}
	}()
}

func startMovieCatalogBackfillJob(cfg *config.Config, reporter backgroundJobFailureReporter) *movieBackfillObservation {
	if cfg == nil {
		return nil
	}
	if movieCatalogBackfillDisabled() {
		log.Printf("[MovieCatalogBackfill] disabled by environment")
		return nil
	}
	dbPath := resolveMovieCatalogBackfillDBPath(cfg.Storage.Databases.MovieCatalog)
	if dbPath == "" {
		log.Printf("[MovieCatalogBackfill] skipped: movie catalog DB not found")
		return nil
	}
	crawlerURL := resolveMovieCatalogCrawlerBaseURL(cfg)
	if crawlerURL == "" {
		log.Printf("[MovieCatalogBackfill] skipped: movie_catalog.crawler_url is not configured")
		return nil
	}
	interval := movieCatalogBackfillDurationEnv("RENCROW_MOVIE_CATALOG_BACKFILL_INTERVAL_SEC", 5*time.Minute, time.Minute)
	initialDelay := movieCatalogBackfillDurationEnv("RENCROW_MOVIE_CATALOG_BACKFILL_INITIAL_DELAY_SEC", 10*time.Second, 0)
	timeout := movieCatalogBackfillDurationEnv("RENCROW_MOVIE_CATALOG_BACKFILL_TIMEOUT_SEC", 90*time.Second, 10*time.Second)
	maxPages := movieCatalogBackfillIntEnv("RENCROW_MOVIE_CATALOG_BACKFILL_MAX_PAGES", 1, 1, 3)
	crawlerDelay := movieCatalogBackfillDurationEnv("RENCROW_MOVIE_CATALOG_BACKFILL_CRAWLER_DELAY_SEC", 2*time.Second, time.Second)

	job := moviecatalogapp.NewBackfillService(moviecatalogapp.BackfillOptions{
		DBPath:       dbPath,
		Interval:     interval,
		InitialDelay: initialDelay,
		Timeout:      timeout,
		MaxPages:     maxPages,
		CrawlerDelay: crawlerDelay,
		Crawler:      moviecatalogapp.NewHTTPCrawler(crawlerURL, timeout),
	})
	observed := &movieBackfillObservation{}
	go func() {
		for result := range job.Start(context.Background()) {
			if result.Status == "idle" {
				continue
			}
			observed.record(result.Status, time.Now().UTC())
			moviecatalogapp.LogBackfillResult("[MovieCatalogBackfill]", result)
			if result.Status == "error" {
				detail := fmt.Sprintf("kind=%s id=%s title=%q url=%s", result.Target.Kind, result.Target.ID, result.Target.Title, result.Target.URL)
				errText := strings.TrimSpace(result.Output)
				if errText == "" {
					errText = "movie catalog backfill failed"
				}
				reporter.Failed("movie_catalog_backfill", fmt.Errorf("%s", errText), detail)
			}
		}
	}()
	log.Printf("[MovieCatalogBackfill] enabled: db=%s interval=%s initial_delay=%s timeout=%s max_pages=%d crawler_delay=%s",
		dbPath, interval, initialDelay, timeout, maxPages, crawlerDelay)
	return observed
}

func resolveMovieCatalogCrawlerBaseURL(cfg *config.Config) string {
	if cfg == nil {
		return ""
	}
	return strings.TrimSpace(cfg.MovieCatalog.CrawlerURL)
}

func movieCatalogBackfillDisabled() bool {
	disabled := strings.ToLower(strings.TrimSpace(os.Getenv("RENCROW_MOVIE_CATALOG_BACKFILL_DISABLED")))
	switch disabled {
	case "1", "true", "yes", "on":
		return true
	}
	enabled := strings.ToLower(strings.TrimSpace(os.Getenv("RENCROW_MOVIE_CATALOG_BACKFILL")))
	switch enabled {
	case "0", "false", "no", "off", "disabled":
		return true
	}
	return false
}

func resolveMovieCatalogBackfillDBPath(configured string) string {
	if configured = strings.TrimSpace(configured); configured != "" {
		if st, err := os.Stat(configured); err == nil && !st.IsDir() {
			return configured
		}
		return ""
	}
	candidates := []string{}
	if env := strings.TrimSpace(os.Getenv("RENCROW_MOVIE_CATALOG_DB")); env != "" {
		candidates = append(candidates, env)
	}
	candidates = append(candidates,
		filepath.Join("tmp", "eiga_catalog", "eiga_catalog.sqlite"),
		filepath.Join("tmp", "eiga_catalog_smoke", "eiga_catalog.sqlite"),
	)
	for _, p := range candidates {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return ""
}

func movieCatalogBackfillDurationEnv(name string, fallback time.Duration, min time.Duration) time.Duration {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return fallback
	}
	sec, err := strconv.Atoi(raw)
	if err != nil || sec < 0 {
		log.Printf("WARN: invalid %s=%q; using %s", name, raw, fallback)
		return fallback
	}
	d := time.Duration(sec) * time.Second
	if d < min {
		log.Printf("WARN: %s=%s is too small; using minimum %s", name, d, min)
		return min
	}
	return d
}

func movieCatalogBackfillIntEnv(name string, fallback int, min int, max int) int {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return fallback
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		log.Printf("WARN: invalid %s=%q; using %d", name, raw, fallback)
		return fallback
	}
	if n < min {
		return min
	}
	if n > max {
		return max
	}
	return n
}

type superAgentRunQueueMessageProcessor interface {
	ProcessMessage(context.Context, orchestrator.ProcessMessageRequest) (orchestrator.ProcessMessageResponse, error)
}

type superAgentRunQueueStore interface {
	superagentapp.RunQueueStore
	superagentapp.InterruptedRunRecoveryStore
}

type superAgentRunQueueTaskOwner interface {
	superagentapp.RunQueueTaskOwner
	superagentapp.InterruptedRunRecoveryTaskOwner
}

func startSuperAgentRunQueueScheduler(cfg *config.Config, store superAgentRunQueueStore, processor superAgentRunQueueMessageProcessor, taskOwner superAgentRunQueueTaskOwner, reporter backgroundJobFailureReporter, gameAdmission *gameTaskRuntimeAdmission, privateRunner ...*privateTaskRunQueueRunner) *superagentapp.RunQueueScheduler {
	if cfg == nil || (!cfg.SuperAgentHarness.RunQueueSchedulerEnabled && !cfg.Heartbeat.AgentSchedulerEnabled) {
		return nil
	}
	if store == nil || processor == nil || taskOwner == nil {
		err := fmt.Errorf("superagent run queue scheduler requested but store, processor, or task owner is unavailable")
		log.Printf("WARN: %v", err)
		reporter.Failed("superagent_run_queue", err, "")
		return nil
	}
	queued, blocked, err := superagentapp.RecoverInterruptedAgentRuns(context.Background(), store, taskOwner, time.Now().UTC())
	if err != nil {
		log.Printf("WARN: superagent interrupted run recovery failed: %v", err)
		reporter.Failed("superagent_run_recovery", err, "")
		return nil
	}
	log.Printf("SuperAgent interrupted run recovery: queued=%d blocked=%d", queued, blocked)
	interval := time.Duration(cfg.SuperAgentHarness.RunQueueSchedulerIntervalSec) * time.Second
	claimLimit := cfg.SuperAgentHarness.RunQueueSchedulerClaimLimit
	var actorTaskLister superagentapp.RunQueueActorTaskLister
	if cfg.Heartbeat.AgentSchedulerEnabled {
		listOwner, ok := taskOwner.(interface {
			List(context.Context, domaintask.Filter) ([]domaintask.Task, error)
		})
		if !ok {
			err := fmt.Errorf("agent scheduler requested but TaskManager does not expose bounded List")
			log.Printf("WARN: %v", err)
			reporter.Failed("superagent_run_queue", err, "")
			return nil
		}
		actorTaskLister = func(ctx context.Context, actor string, limit int) ([]domaintask.Task, error) {
			queued, err := listOwner.List(ctx, domaintask.Filter{Assignee: actor, Status: domaintask.StatusQueued, Limit: limit})
			if err != nil {
				return nil, fmt.Errorf("list queued Tasks for actor %s: %w", actor, err)
			}
			waiting, err := listOwner.List(ctx, domaintask.Filter{Assignee: actor, Status: domaintask.StatusWaiting, Limit: limit})
			if err != nil {
				return nil, fmt.Errorf("list waiting Tasks for actor %s: %w", actor, err)
			}
			running, err := listOwner.List(ctx, domaintask.Filter{Assignee: actor, Status: domaintask.StatusRunning, Route: domaintask.RouteGAME, Limit: limit})
			if err != nil {
				return nil, fmt.Errorf("list running GAME Tasks for actor %s: %w", actor, err)
			}
			candidates := make([]domaintask.Task, 0, len(queued)+len(waiting)+len(running))
			candidates = append(candidates, queued...)
			candidates = append(candidates, running...)
			for _, task := range waiting {
				if task.WaitingReason == domaintask.PrivateTextWaitingReason || task.WaitingReason == domaintask.GameTaskWaitingReason {
					candidates = append(candidates, task)
				}
			}
			return candidates, nil
		}
	}
	var gameRunner *gameTaskRunQueueRunner
	if manager, ok := taskOwner.(*taskmanager.Manager); ok {
		gameRunner, err = newGameTaskRunQueueRunner(manager, cfg.Games.ObserverURL, gameAdmission)
		if err != nil {
			log.Printf("WARN: GAME Task queue controller unavailable: %v", err)
			reporter.Failed("game_task_queue", err, "")
		}
	}
	scheduler := superagentapp.NewRunQueueScheduler(store, newSuperAgentRunQueueProcessorWithGameRunner(processor, reporter, cfg.Heartbeat.AgentSchedulerEnabled, gameRunner, privateRunner...), taskOwner, superagentapp.RunQueueSchedulerOptions{
		Interval: interval, ClaimLimit: claimLimit, ActorTaskLister: actorTaskLister,
	})
	if !cfg.Heartbeat.AgentSchedulerEnabled {
		scheduler.Start(context.Background())
		log.Printf("SuperAgent run queue scheduler enabled: interval=%s claim_limit=%d", interval, claimLimit)
	}
	return scheduler
}

func newSuperAgentRunQueueProcessor(processor superAgentRunQueueMessageProcessor, reporter backgroundJobFailureReporter, heartbeatSchedulerEnabled bool, privateRunner ...*privateTaskRunQueueRunner) superagentapp.RunQueueProcessorFunc {
	return newSuperAgentRunQueueProcessorWithGameRunner(processor, reporter, heartbeatSchedulerEnabled, nil, privateRunner...)
}

func newSuperAgentRunQueueProcessorWithGameRunner(processor superAgentRunQueueMessageProcessor, reporter backgroundJobFailureReporter, heartbeatSchedulerEnabled bool, gameRunner *gameTaskRunQueueRunner, privateRunner ...*privateTaskRunQueueRunner) superagentapp.RunQueueProcessorFunc {
	return superagentapp.RunQueueProcessorFunc(func(ctx context.Context, item domainsuperagent.RunQueueItem, traceID modulecore.TraceID) (string, error) {
		fail := func(err error) (string, error) {
			detail := fmt.Sprintf("queue_item_id=%s task_id=%s run_id=%s workstream_id=%s action=%s", string(item.QueueItemID), item.TaskID, item.RunID, strings.TrimSpace(item.WorkstreamID), strings.TrimSpace(item.Action))
			reporter.FailedWithTrace(traceID, "superagent_run_queue", err, detail)
			return "", err
		}
		if err := traceID.Validate(); err != nil {
			return fail(fmt.Errorf("trace_id must be canonical: %w", err))
		}
		if err := item.TaskID.Validate(); err != nil {
			return fail(fmt.Errorf("task_id must be canonical: %w", err))
		}
		if err := item.RunID.Validate(); err != nil {
			return fail(fmt.Errorf("run_id must be canonical: %w", err))
		}
		action := strings.TrimSpace(item.Action)
		if action != "resume" && action != "process_message" && action != "chat" && action != "game" {
			return fail(fmt.Errorf("unsupported run queue action: %s", action))
		}
		if action == "game" {
			if !domainsuperagent.IsGameTaskQueueItem(item) {
				return fail(errors.New("GAME run queue intent is malformed"))
			}
			if !heartbeatSchedulerEnabled {
				return fail(errors.New("GAME Task execution requires the agent scheduler"))
			}
			if gameRunner == nil {
				return fail(errors.New("GAME Task controller is unavailable"))
			}
			return gameRunner.process(ctx, item)
		}
		if strings.HasPrefix(item.IdempotencyKey, domainsuperagent.RunQueueIntentPrivateTextResumePrefix) && !domainsuperagent.IsPrivateTextResumeQueueItem(item) {
			return fail(errors.New("private text checkpoint resume queue intent is malformed"))
		}
		privateTextItem := item.IdempotencyKey == domainsuperagent.RunQueueIntentPrivateFirstChat || domainsuperagent.IsPrivateTextResumeQueueItem(item)
		if privateTextItem {
			if action != "chat" {
				return fail(errors.New("private text queue intent requires chat action"))
			}
			if !heartbeatSchedulerEnabled {
				return fail(errors.New("private text queue execution requires the agent scheduler"))
			}
			if len(privateRunner) == 0 || privateRunner[0] == nil {
				return fail(errors.New("private text task runner is unavailable"))
			}
			summary, err := privateRunner[0].process(ctx, item, traceID)
			if err != nil {
				if superagentapp.IsRunQueuePauseOutcome(err) {
					return summary, err
				}
				privateErr := errors.New("private task execution failed")
				reporter.FailedWithTrace(traceID, "superagent_run_queue", privateErr,
					fmt.Sprintf("queue_item_id=%s task_id=%s run_id=%s action=chat", string(item.QueueItemID), item.TaskID, item.RunID))
				return "", privateErr
			}
			return summary, nil
		}
		sessionID := strings.TrimSpace(item.WorkstreamID)
		if sessionID == "" {
			sessionID = "superagent:" + string(item.QueueItemID)
		}
		chatID := string(item.QueueItemID)
		resp, err := processor.ProcessMessage(ctx, orchestrator.ProcessMessageRequest{
			TraceID:                  string(traceID),
			RootTaskID:               item.TaskID.String(),
			CanonicalRunID:           item.RunID,
			SessionID:                sessionID,
			Channel:                  "superagent",
			ChatID:                   chatID,
			UserMessage:              strings.TrimSpace(item.Goal),
			ResumeCheckpointID:       item.CheckpointID,
			ResumeCheckpointRevision: item.CheckpointRevision,
			ResumeCheckpointSummary:  strings.TrimSpace(item.CheckpointSummary),
			ResumeNextAction:         strings.TrimSpace(item.NextAction),
		})
		if err != nil {
			return fail(err)
		}
		if resp.Route == "" {
			return fail(fmt.Errorf("run queue item did not produce a route"))
		}
		if action != "chat" && resp.Route == "CHAT" {
			return fail(fmt.Errorf("run queue item fell back to CHAT route"))
		}
		if strings.TrimSpace(resp.TaskID) == "" {
			return fail(fmt.Errorf("run queue item did not produce a task_id"))
		}
		responseTaskID, err := modulecore.ParseTaskID(resp.TaskID)
		if err != nil {
			return fail(fmt.Errorf("run queue response task_id is not canonical: %w", err))
		}
		if responseTaskID != item.TaskID || resp.TaskID != item.TaskID.String() {
			return fail(fmt.Errorf("run queue response task_id %s does not match item task_id %s", responseTaskID, item.TaskID))
		}
		return fmt.Sprintf("route=%s task_id=%s", resp.Route, resp.TaskID), nil
	})
}
