package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/boardcommunication"
	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/config"
	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/viewer"
	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/worldread"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/agentheartbeat"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/agentroutine"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/taskmanager"
	"github.com/Nyukimin/RenCrow_CORE/internal/domain/agent"
	"github.com/Nyukimin/RenCrow_CORE/internal/domain/conversation"
	"github.com/Nyukimin/RenCrow_CORE/internal/domain/execution"
	"github.com/Nyukimin/RenCrow_CORE/internal/domain/llm"
	domainrouting "github.com/Nyukimin/RenCrow_CORE/internal/domain/routing"
	domaintask "github.com/Nyukimin/RenCrow_CORE/internal/domain/task"
	domaintool "github.com/Nyukimin/RenCrow_CORE/internal/domain/tool"
	browseractorinfra "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/browseractor"
	"github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/systemjobcli"
	modulecore "github.com/Nyukimin/RenCrow_CORE/modules/core"
	modulewebgather "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
)

const (
	agentRoutineModuleID               = "agent_routine"
	agentRoutineDiaryBodyMax           = 120 << 10
	agentRoutineReflectionMax          = 24 << 10
	agentRoutineSnapshotMaxAge         = 250 * time.Millisecond
	agentRoutineProviderTimeout        = 2 * time.Minute
	agentRoutineWebTimeout             = 45 * time.Second
	agentRoutinePersistTimeout         = 15 * time.Second
	agentRoutineRetryDelay             = 15 * time.Minute
	agentRoutineDiaryReflectionVersion = "character-v3"
)

var errAgentRoutineStopped = errors.New("agent routine stopped")
var errRoutineGameAdmission = errors.New("routine work is deferred while a GAMES session owns an actor")
var errRoutineTaskMeetingAdmission = errors.New("routine movement is deferred while a TaskMeeting owns an actor")

type agentRoutineRuntime struct {
	cfg              *config.Config
	deps             *Dependencies
	store            *agentroutine.Store
	tasks            *taskmanager.Manager
	journal          any
	ownerID          string
	workers          map[string]privateTaskWorker
	bookReading      *bookReadingRuntime
	tools            agent.ToolRunner
	mediaRunner      routineMediaRunner
	world            *worldread.Client
	worldLife        *worldread.LifeClient
	gameSessions     gameObserverActiveSessionsReader
	worldActorIDs    map[string]string // WORLD actor ID -> exact CORE actor ID alias configured by the operator.
	canStartIdle     func(string) bool
	webReady         bool
	now              func() time.Time
	worldNow         func() time.Time // authoritative UTC owner clock for WORLD due times; scheduler/test time is separate.
	routineEnabled   bool
	systemJobsOnly   bool
	systemJobsReader viewer.SystemJobsReader
	systemJobRunner  interface {
		Run(context.Context, string) error
	}
	systemJobsMu            sync.Mutex
	systemJobsSnapshot      viewer.SystemJobsSnapshot
	systemJobsSnapshotUntil time.Time
	systemJobReleased       func(context.Context, string) (bool, error)

	snapshotMu           sync.Mutex
	snapshot             worldread.Snapshot
	snapshotReadAt       time.Time
	snapshotPending      chan struct{}
	livingConversationMu sync.Mutex
	livingConversation   map[string]livingSeatActivity
	amendmentMu          sync.Mutex
	lastAmendmentCheck   map[string]time.Time
}

type routineSnapshotRead struct {
	snapshot worldread.Snapshot
	readAt   time.Time
}

type routineProgress struct {
	Actors                 []routineActorProgress `json:"actors"`
	Media                  *routineMediaProgress  `json:"media,omitempty"`
	World                  *routineWorldProgress  `json:"world,omitempty"`
	SearchResult           string                 `json:"search_result,omitempty"`
	HobbyText              string                 `json:"hobby_text,omitempty"`
	DiaryBody              string                 `json:"diary_body,omitempty"`
	DiaryReflection        string                 `json:"diary_reflection,omitempty"`
	DiaryReflectionVersion string                 `json:"diary_reflection_version,omitempty"`
	DiaryRevision          int64                  `json:"diary_revision,omitempty"`
	DiaryPostingKey        string                 `json:"diary_posting_key,omitempty"`
	DiaryReceipt           string                 `json:"diary_receipt,omitempty"`
	DiaryReceiptRevision   string                 `json:"diary_receipt_revision,omitempty"`
	CompletedAt            time.Time              `json:"completed_at,omitempty"`
	EffectCompleted        bool                   `json:"effect_completed,omitempty"`
}

type routineActorProgress struct {
	ActorID string            `json:"actor_id"`
	TaskID  modulecore.TaskID `json:"task_id"`
	RunID   modulecore.RunID  `json:"run_id,omitempty"`
	Output  string            `json:"output,omitempty"`
}

type routinePreparedRun struct {
	progressIndex int
	task          domaintask.Task
	run           domaintask.Run
}

func newAgentRoutineRuntime(cfg *config.Config, deps *Dependencies, workers map[string]privateTaskWorker, tools agent.ToolRunner) (*agentRoutineRuntime, error) {
	if cfg == nil || deps == nil || (!cfg.Heartbeat.Routine.Enabled && !cfg.Heartbeat.Routine.SystemJobs.AnyEnabled()) {
		return nil, nil
	}
	if deps.taskManager == nil {
		return nil, errors.New("agent routine requires the canonical TaskManager")
	}
	storePath := filepath.Join(cfg.WorkspaceDir, "data", "agent_routine", "routine.sqlite")
	store, err := agentroutine.Open(storePath)
	if err != nil {
		return nil, fmt.Errorf("open agent routine state: %w", err)
	}
	runtime := &agentRoutineRuntime{
		cfg: cfg, deps: deps, store: store, tasks: deps.taskManager, journal: deps.canonicalEventStore,
		bookReading: deps.bookReading,
		ownerID:     strings.TrimSpace(cfg.LocalAgentOps.UserID), workers: cloneRoutineWorkers(workers),
		tools: tools, now: time.Now, worldActorIDs: make(map[string]string), routineEnabled: cfg.Heartbeat.Routine.Enabled,
		systemJobsOnly:   !cfg.Heartbeat.Routine.Enabled && cfg.Heartbeat.Routine.SystemJobs.AnyEnabled(),
		systemJobsReader: newConfiguredSystemJobsReader(newSystemJobsReader(), cfg.Heartbeat.Routine.SystemJobs),
		systemJobRunner:  systemjobcli.NewRunner(),
	}
	if runtime.systemJobsOnly {
		return runtime, nil
	}
	if observerURL := strings.TrimSpace(cfg.Games.ObserverURL); observerURL != "" {
		gameSessions, clientErr := newGameObserverSessionsHTTPClient(observerURL)
		if clientErr != nil {
			return nil, fmt.Errorf("configure GAMES session reader: %w", clientErr)
		}
		runtime.gameSessions = gameSessions
	}
	if routineWorldConfigured(cfg.Heartbeat.Routine) {
		credential, tokenErr := config.ReadRoutineWorldBearerToken(cfg.Heartbeat.Routine.WorldReadTokenFile)
		if tokenErr != nil {
			log.Printf("agent routine WORLD reader unavailable: %v", tokenErr)
		} else {
			worldActorIDs := make([]string, 0, len(cfg.Heartbeat.Routine.WorldActors))
			for coreActorID, worldActorID := range cfg.Heartbeat.Routine.WorldActors {
				if coreActorID == "lumina" {
					// The visitor is read separately from routine and life actors.
					continue
				}
				runtime.worldActorIDs[worldActorID] = coreActorID
				worldActorIDs = append(worldActorIDs, worldActorID)
			}
			sort.Strings(worldActorIDs)
			worldClient, clientErr := worldread.New(worldread.Config{
				HomeVisitorID: cfg.Heartbeat.Routine.WorldActors["lumina"],
				BaseURL:       cfg.Heartbeat.Routine.WorldURL, Credential: string(credential),
				WorldID: cfg.Heartbeat.Routine.WorldID, TimelineID: cfg.Heartbeat.Routine.TimelineID,
				TimelineEpoch: cfg.Heartbeat.Routine.TimelineEpoch, ActorIDs: worldActorIDs,
				Timeout: 750 * time.Millisecond,
			})
			if clientErr != nil {
				log.Printf("agent routine WORLD reader unavailable: %v", clientErr)
			} else {
				runtime.world = worldClient
				if lifePath := cfg.Heartbeat.Routine.WorldLifeTokenFile; lifePath != "" {
					lifeCredential, lifeTokenErr := config.ReadRoutineWorldLifeBearerToken(lifePath)
					if lifeTokenErr != nil {
						log.Printf("agent routine WORLD life actions unavailable: %v", lifeTokenErr)
					} else if string(credential) == lifeCredential {
						log.Printf("agent routine WORLD life actions unavailable: life token must be distinct from the read token")
					} else {
						worldLife, lifeClientErr := worldread.NewLife(worldread.LifeConfig{
							BaseURL: cfg.Heartbeat.Routine.WorldURL, Credential: lifeCredential,
							WorldID: cfg.Heartbeat.Routine.WorldID, TimelineID: cfg.Heartbeat.Routine.TimelineID,
							TimelineEpoch: cfg.Heartbeat.Routine.TimelineEpoch, ActorIDs: worldActorIDs,
							Timeout: 750 * time.Millisecond,
						})
						if lifeClientErr != nil {
							log.Printf("agent routine WORLD life actions unavailable: %v", lifeClientErr)
						} else {
							runtime.worldLife = worldLife
						}
					}
				}
			}
		}
	}
	if cfg.BrowserActor.Enabled && len(cfg.Heartbeat.Routine.Media) > 0 {
		runtime.mediaRunner = browseractorinfra.NewRunner(browserActorConfigFromRuntime(cfg.BrowserActor))
	}
	if runtime.routineEnabled {
		if err := runtime.initializeActors(context.Background()); err != nil {
			_ = store.Close()
			return nil, fmt.Errorf("initialize actor routine schedules: %w", err)
		}
	}
	runtime.webReady = routineWebGatherAvailable(context.Background(), tools)
	if runtime.routineEnabled && runtime.world == nil {
		log.Printf("agent routine enabled; WORLD room-dependent activities remain unavailable until an authenticated reader is configured")
	}
	if runtime.routineEnabled && !runtime.webReady {
		log.Printf("agent routine enabled; WebGather hobby work is unavailable")
	}
	return runtime, nil
}

func (r *agentRoutineRuntime) initializeActors(ctx context.Context) error {
	now := r.now().In(r.location())
	date := now.Format("2006-01-02")
	scheduleDate := date
	if now.Hour() >= 22 {
		scheduleDate = now.AddDate(0, 0, 1).Format("2006-01-02")
	}
	for _, actorID := range agentHeartbeatActorIDs {
		state, err := routinePersist(ctx, func(persistCtx context.Context) (agentroutine.State, error) {
			return r.store.EnsureSchedule(persistCtx, actorID, scheduleDate)
		})
		if err != nil {
			return fmt.Errorf("initialize schedule for actor %s: %w", actorID, err)
		}
		if state.ActivatedOn == "" {
			activationDate := date
			priorDate := now.AddDate(0, 0, -1).Format("2006-01-02")
			if facts, factsErr := r.collectRoutineGameFacts(ctx, actorID, priorDate); factsErr != nil {
				log.Printf("agent routine prior-day GAMES history unavailable for %s; activation starts today: %v", actorID, factsErr)
			} else if len(facts) > 0 {
				activationDate = priorDate
				log.Printf("agent routine confirmed prior-day GAMES history for %s; first diary date is %s", actorID, priorDate)
			}
			state.ActivatedOn, state.NextDiaryDate = activationDate, activationDate
			state, err = routinePersist(ctx, func(persistCtx context.Context) (agentroutine.State, error) {
				return r.store.Save(persistCtx, state, state.Revision)
			})
			if err != nil {
				return fmt.Errorf("persist activation date for actor %s: %w", actorID, err)
			}
		}
	}
	return nil
}

func routineWorldConfigured(cfg config.RoutineHeartbeatConfig) bool {
	return strings.TrimSpace(cfg.WorldURL) != "" && strings.TrimSpace(cfg.WorldID) != "" &&
		strings.TrimSpace(cfg.TimelineID) != "" && strings.TrimSpace(cfg.TimelineEpoch) != "" &&
		strings.TrimSpace(cfg.WorldReadTokenFile) != "" && len(cfg.WorldActors) > 0
}

func routineWebGatherAvailable(ctx context.Context, runner agent.ToolRunner) bool {
	if runner == nil {
		return false
	}
	listCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	tools, err := runner.ListTools(listCtx)
	if err != nil {
		return false
	}
	for _, item := range tools {
		if item.ToolID == "web_gather.search_and_fetch" {
			return true
		}
	}
	return false
}

func cloneRoutineWorkers(input map[string]privateTaskWorker) map[string]privateTaskWorker {
	workers := make(map[string]privateTaskWorker, len(input))
	for actorID, worker := range input {
		if isAgentHeartbeatActor(actorID) && worker != nil {
			workers[actorID] = worker
		}
	}
	return workers
}

func agentRoutineWorkers(mio, shiroChat *agent.MioAgent, midori *agent.WildAgent, textWorkers map[string]privateTaskWorker) map[string]privateTaskWorker {
	workers := make(map[string]privateTaskWorker, len(textWorkers)+3)
	if mio != nil {
		workers["mio"] = mio
	}
	if shiroChat != nil {
		workers["shiro"] = shiroChat
	}
	if midori != nil {
		workers["midori"] = midori
	}
	for actorID, worker := range textWorkers {
		if worker != nil {
			workers[actorID] = worker
		}
	}
	return workers
}

func (r *agentRoutineRuntime) Close() error {
	if r == nil || r.store == nil {
		return nil
	}
	return r.store.Close()
}

func (r *agentRoutineRuntime) idleSource(daytimeFallback agentheartbeat.Source) agentheartbeat.Source {
	if r == nil || r.store == nil {
		return daytimeFallback
	}
	return func(ctx context.Context, actorID string) (agentheartbeat.Work, bool, error) {
		if err := ctx.Err(); err != nil {
			return agentheartbeat.Work{}, false, err
		}
		if work, found, err := r.expiredPassiveActivityWork(ctx, actorID, r.now()); err != nil || found {
			return work, found, err
		}
		state, now, err := r.loadDecisionState(ctx, actorID)
		if err != nil {
			return agentheartbeat.Work{}, false, err
		}
		read, snapshotErr := r.readSnapshot(ctx)
		if snapshotErr != nil {
			// A failed WORLD read leaves all room facts unknown. Diary timing and
			// daytime delegation are still computable from CORE's persisted schedule.
			read = routineSnapshotRead{}
		}
		presence := r.presence(read.snapshot, actorID, read.readAt, true, nil)
		planState := r.routinePlanState(ctx, actorID, state, now)
		decision := r.selectRoutineActivity(actorID, planState, now, presence)
		if decision.DaytimeFallback {
			if daytimeFallback != nil {
				fallbackWork, found, fallbackErr := daytimeFallback(ctx, actorID)
				if fallbackErr != nil || found {
					return fallbackWork, found, fallbackErr
				}
			}
		}
		work, found, err := r.routineWorkForDecision(ctx, actorID, state, decision, true, now)
		if err != nil || found {
			return work, found, err
		}
		return r.localReadingActivityWork(ctx, actorID, now)
	}
}

// localReadingActivityWork reserves the current local text only after the
// ordinary routine and daytime sources have no eligible work. It uses the
// normal optional idle sweep and never outranks an existing candidate.
func (r *agentRoutineRuntime) localReadingActivityWork(ctx context.Context, actorID string, now time.Time) (agentheartbeat.Work, bool, error) {
	if r == nil || r.tasks == nil || r.workers[actorID] == nil {
		return agentheartbeat.Work{}, false, nil
	}
	snapshots, err := r.tasks.SnapshotCurrentActivities(ctx, []string{actorID})
	if err != nil {
		return agentheartbeat.Work{}, false, err
	}
	snapshot, found := snapshots[actorID]
	if !found || snapshot.Task.Activity == nil || snapshot.Task.Activity.Kind != domaintask.ActivityKindHobby ||
		snapshot.Task.Activity.Label != "reading" || snapshot.Task.Status != domaintask.StatusRunning {
		return agentheartbeat.Work{}, false, nil
	}
	if snapshot.Task.IsBookshelfReading() {
		if r.bookReading == nil || (!snapshot.Task.Activity.Passive && snapshot.Task.Activity.Phase != "reading") {
			return agentheartbeat.Work{}, false, nil
		}
	} else if _, ok := domaintask.LocalReadingText(snapshot.Task); !ok || !snapshot.Task.Activity.Passive {
		return agentheartbeat.Work{}, false, nil
	}
	if snapshot.Task.Timing != nil && snapshot.Task.Timing.NotBefore != nil && snapshot.Task.Timing.NotBefore.After(now) {
		return agentheartbeat.Work{}, false, nil
	}
	actor := actorID
	expectedTaskID, expectedRevision := snapshot.Task.TaskID, snapshot.Participant.Revision
	return agentheartbeat.Work{
		ID: "local-reading:" + actor + ":" + string(expectedTaskID), Priority: domaintask.PriorityLow,
		CooperativeDrain: true,
		CreatedAt:        snapshot.Task.CreatedAt, ActivityKind: agentheartbeat.ActivityKindRoutine,
		Run: func(runCtx context.Context, stop <-chan struct{}) error {
			if routineStopRequested(runCtx, stop) {
				return nil
			}
			current, err := r.tasks.SnapshotCurrentActivities(runCtx, []string{actor})
			if err != nil {
				return err
			}
			latest, exists := current[actor]
			if !exists || latest.Task.TaskID != expectedTaskID || latest.Participant.Revision != expectedRevision ||
				latest.Task.Activity == nil || latest.Task.Activity.Kind != domaintask.ActivityKindHobby || latest.Task.Activity.Label != "reading" {
				return nil
			}
			if r.bookReading != nil {
				handled, readErr := r.runBookshelfActivity(runCtx, stop, latest)
				if handled || readErr != nil {
					return readErr
				}
			}
			text, ok := domaintask.LocalReadingText(latest.Task)
			if !ok {
				return errors.New("current local reading Task no longer resolves its exact text")
			}
			task, run, err := r.tasks.StartCurrentLocalReadingRun(runCtx, actor, expectedTaskID, expectedRevision)
			if errors.Is(err, domaintask.ErrCurrentActivityConflict) {
				return nil
			}
			if err != nil {
				return fmt.Errorf("start current local reading Run: %w", err)
			}
			prepared := routinePreparedRun{task: task, run: run}
			prompt := "Read this exact short text carefully. Then give one specific observation grounded in its imagery or wording and a concise progress note. Do not use tools or external sources.\n\n" + text
			providerCtx, cancelProvider := responseFirstContextWithStop(runCtx, stop)
			observation, workErr := r.executePrivateWorker(providerCtx, prepared, actor, prompt)
			cancelProvider()
			if routineStopRequested(runCtx, stop) || errors.Is(workErr, context.Canceled) || errors.Is(workErr, context.DeadlineExceeded) {
				return r.closeLocalReadingRun(runCtx, task, run, actor, domaintask.StatusCancelled,
					"Local reading stopped before its observation was durably recorded", "reading was preempted before completion")
			}
			if workErr != nil {
				closeErr := r.closeLocalReadingRun(runCtx, task, run, actor, domaintask.StatusFailed,
					"Local reading did not produce a saved observation", workErr.Error())
				return errors.Join(workErr, closeErr)
			}
			observation = strings.TrimSpace(observation)
			if !validPrivateTaskOutput(observation) || len(observation) > 2048 {
				failure := errors.New("local reading worker returned no bounded observation")
				closeErr := r.closeLocalReadingRun(runCtx, task, run, actor, domaintask.StatusFailed,
					"Local reading did not produce a saved observation", failure.Error())
				return errors.Join(failure, closeErr)
			}
			if routineStopRequested(runCtx, stop) {
				return r.closeLocalReadingRun(runCtx, task, run, actor, domaintask.StatusCancelled,
					"Local reading stopped before its observation was durably recorded", "reading was preempted before completion")
			}
			digest := sha256.Sum256([]byte(text))
			summary := fmt.Sprintf("Read %s (text_sha256=%x). Observation: %s", task.Title, digest, observation)
			return r.closeLocalReadingRun(runCtx, task, run, actor, domaintask.StatusSucceeded, summary, "")
		},
	}, true, nil
}

func (r *agentRoutineRuntime) closeLocalReadingRun(ctx context.Context, task domaintask.Task, run domaintask.Run, actorID string, status domaintask.Status, summary, reason string) error {
	persistCtx, cancel := privateTaskPersistenceContext(ctx)
	defer cancel()
	if _, err := r.tasks.CompleteRun(persistCtx, task.TaskID, run.RunID, actorID, status, summary, reason); err != nil {
		return fmt.Errorf("close interrupted local reading Run: %w", err)
	}
	return nil
}

// dueRoutineSource exposes only Sleep, Wake, Diary, and passive expiry work.
// Optional activity, queued Tasks, and deferred retries keep their existing paths.
func (r *agentRoutineRuntime) dueRoutineSource() agentheartbeat.Source {
	if r == nil || r.store == nil {
		return nil
	}
	return func(ctx context.Context, actorID string) (agentheartbeat.Work, bool, error) {
		if r.systemJobsOnly {
			return r.systemJobsDueWork(ctx, actorID)
		}
		if err := ctx.Err(); err != nil {
			return agentheartbeat.Work{}, false, err
		}
		if work, found, err := r.expiredPassiveActivityWork(ctx, actorID, r.now()); err != nil || found {
			return work, found, err
		}
		state, now, err := r.loadDecisionState(ctx, actorID)
		if err != nil {
			return agentheartbeat.Work{}, false, err
		}
		planState := r.routinePlanState(ctx, actorID, state, now)
		decision := r.selectRoutineActivity(actorID, planState, now, agentroutine.Presence{})
		if decision.Plan.Kind != agentroutine.ActivitySleep && decision.Plan.Kind != agentroutine.ActivityWake {
			// Sleep entry is the only due boundary whose selection needs a room
			// observation. Probe even when the unknown-room policy selected a
			// pending diary, because a verified sleep boundary takes precedence.
			// Diary, wake, and passive-expiry scans otherwise avoid WORLD reads.
			probe := r.selectRoutineActivity(actorID, planState, now, agentroutine.Presence{OwnRoom: agentroutine.AvailabilityAvailable})
			if !probe.Deferred && probe.Plan.Kind == agentroutine.ActivitySleep {
				read, snapshotErr := r.readSnapshot(ctx)
				if snapshotErr != nil {
					read = routineSnapshotRead{}
				}
				presence := r.presence(read.snapshot, actorID, read.readAt, true, nil)
				decision = r.selectRoutineActivity(actorID, planState, now, presence)
			}
		}
		if decision.Deferred && state.Pending == nil && decision.Plan.Kind == agentroutine.ActivitySleep &&
			decision.DeferredActivity == domaintask.ActivityKindSleep {
			return r.routineWorkForDecision(ctx, actorID, state, decision, true, now)
		}
		if decision.Deferred || (decision.Plan.Kind != agentroutine.ActivitySleep &&
			decision.Plan.Kind != agentroutine.ActivityWake && decision.Plan.Kind != agentroutine.ActivityDiary) {
			return r.systemJobsDueWork(ctx, actorID)
		}
		work, found, routineErr := r.routineWorkForDecision(ctx, actorID, state, decision, false, now)
		if routineErr != nil || found {
			return work, found, routineErr
		}
		return r.systemJobsDueWork(ctx, actorID)
	}
}

func (r *agentRoutineRuntime) routinePlanState(ctx context.Context, actorID string, state agentroutine.State, now time.Time) agentroutine.State {
	planState := state
	if state.Pending == nil {
		localNow := now.In(r.location())
		hour := localNow.Hour()
		priorDate := localNow.AddDate(0, 0, -1).Format("2006-01-02")
		if hour >= 9 && hour < 22 && state.ActivatedOn != "" && priorDate >= state.ActivatedOn {
			if changed, err := r.checkDiaryAmendment(ctx, actorID, priorDate); err == nil && changed &&
				(planState.NextDiaryDate == "" || priorDate < planState.NextDiaryDate) {
				planState.NextDiaryDate = priorDate
			}
		}
	}
	return planState
}

func (r *agentRoutineRuntime) routineWorkForDecision(ctx context.Context, actorID string, state agentroutine.State, decision routineActivitySelection, allowDeferred bool, now time.Time) (agentheartbeat.Work, bool, error) {
	plan := decision.Plan
	if decision.Deferred || plan.Kind == agentroutine.ActivityWait || plan.Kind == agentroutine.ActivityDaytime {
		if !allowDeferred {
			return agentheartbeat.Work{}, false, nil
		}
		return r.deferredRoutineActivityWork(ctx, actorID, state, decision)
	}
	participants := []string(nil)
	if state.Pending != nil {
		if state.Pending.Kind == agentroutine.ActivityMorningChat {
			participants = append(participants, state.Pending.Participants...)
		}
	} else if plan.Kind == agentroutine.ActivityMorningChat && len(plan.Participants) > 0 {
		// A two-party exchange is enough for the daily morning chat and keeps
		// the exact participant set durable and auditable.
		participants = []string{plan.Participants[0]}
		plan.Participants = participants
	} else {
		plan.Participants = nil
	}
	var pendingProgress routineProgress
	if state.Pending != nil {
		progress, err := decodeRoutineProgress(state.Pending.Output)
		if err != nil {
			return agentheartbeat.Work{}, false, err
		}
		pendingProgress = progress
	}
	gameActors := routineGameActors(actorID, state.Pending, participants, plan.Participants)
	activeGame, gameErr := r.hasActiveRoutineGame(ctx, gameActors...)
	wakeValidation := r.worldLife != nil &&
		((state.Pending == nil && plan.Kind == agentroutine.ActivityWake) ||
			(state.Pending != nil && state.Pending.Kind == agentroutine.ActivityWake))
	if (activeGame || gameErr != nil) && !routineGameRecoveryAllowed(state.Pending, pendingProgress) && !wakeValidation {
		return agentheartbeat.Work{}, false, nil
	}
	workID := "agent-routine:" + actorID + ":" + plan.Date + ":" + string(plan.Kind)
	return agentheartbeat.Work{
		ID: workID, Priority: domaintask.PriorityLow, CreatedAt: now.UTC(),
		ActivityKind: agentheartbeat.ActivityKindRoutine,
		Participants: participants,
		Run: func(runCtx context.Context, stop <-chan struct{}) error {
			return r.run(runCtx, stop, actorID, plan)
		},
	}, true, nil
}

// routineActivitySelection is the one policy result consumed by discovery and
// execution-time revalidation. A retry/cooldown is not a selected activity.
type routineActivitySelection struct {
	Plan             agentroutine.Plan
	DaytimeFallback  bool
	Deferred         bool
	DeferredUntil    time.Time
	DeferredActivity domaintask.ActivityKind
}

func (r *agentRoutineRuntime) selectRoutineActivity(actorID string, state agentroutine.State, now time.Time, presence agentroutine.Presence) routineActivitySelection {
	canHobby := r.canHobby(actorID)
	policyState := state
	retrying := state.Pending != nil && state.Pending.RetryAfter.After(now)
	retryingDiary := retrying && state.Pending.Kind == agentroutine.ActivityDiary
	if retryingDiary {
		policyState.Pending = nil
		policyState.NextDiaryDate = ""
	}
	plan := agentroutine.Decide(now, agentroutine.ActorState{ID: actorID, HobbyConfigured: canHobby}, policyState, presence, canHobby)
	result := routineActivitySelection{Plan: plan}
	cleanup := state.Pending != nil && (r.pendingRoutineIntentAtBedtime(state.Pending, state.ScheduleDate, state.PlannedSleep, now) || r.pendingRoutineSleepExpired(state.Pending, now))
	if retrying && !cleanup && !(retryingDiary && (plan.Kind == agentroutine.ActivitySleep || plan.Kind == agentroutine.ActivityWake)) {
		result.Deferred = true
		result.Plan.Reason = "routine retry deadline has not arrived"
		result.DeferredUntil = state.Pending.RetryAfter
		if state.Pending.Kind != agentroutine.ActivitySleep && state.Pending.Kind != agentroutine.ActivityWake {
			result.DeferredActivity = domaintask.ActivityKindRest
		}
		hour := now.In(r.location()).Hour()
		result.DaytimeFallback = retryingDiary && hour >= 9 && hour < 22
		return result
	}
	if state.Pending == nil && plan.Kind == agentroutine.ActivitySleep && plan.LogicalSleep && state.LogicalSleepUntil.After(now) {
		result.Deferred = true
		result.DeferredUntil = state.LogicalSleepUntil
		if routineSleepWindowLive(state, now) {
			result.DeferredActivity = domaintask.ActivityKindSleep
		}
		return result
	}
	if state.Pending == nil && plan.Kind == agentroutine.ActivityWait && state.CooldownUntil.After(now) {
		result.DeferredUntil, result.DeferredActivity = state.CooldownUntil, domaintask.ActivityKindRest
		return result
	}
	if plan.Kind == agentroutine.ActivityDaytime {
		result.DaytimeFallback = true
		result.Plan = daytimeRelaxPlan(plan, presence)
	}
	if plan.Kind == agentroutine.ActivityDiary && r.boardClient(actorID) == nil {
		result.Deferred = true
		result.Plan.Reason = "pinned BOARD diary writer is unavailable"
		result.DeferredUntil, result.DeferredActivity = now.Add(agentRoutineRetryDelay), domaintask.ActivityKindRest
	}
	return result
}

// deferredRoutineActivityWork chooses a bounded passive activity while retaining
// the exact deferred intent/checkpoint. Rest requires a freshly verified allowed
// WORLD room; logical sleep uses CORE's exact planned interval and claims no WORLD action.
func (r *agentRoutineRuntime) deferredRoutineActivityWork(ctx context.Context, actorID string, state agentroutine.State, decision routineActivitySelection) (agentheartbeat.Work, bool, error) {
	if decision.DeferredActivity == "" || !decision.DeferredUntil.After(r.now()) || r.tasks == nil ||
		(decision.DeferredActivity == domaintask.ActivityKindRest && r.world == nil) {
		return agentheartbeat.Work{}, false, nil
	}
	current, err := r.tasks.SnapshotCurrentActivities(ctx, []string{actorID})
	if err != nil {
		return agentheartbeat.Work{}, false, err
	}
	expected := current[actorID]
	if !expected.Participant.IsCurrent || expected.Task.Status != domaintask.StatusRunning || !isPassiveLocalReadingActivity(expected.Task) {
		return agentheartbeat.Work{}, false, nil
	}
	if state.Pending != nil {
		progress, err := decodeRoutineProgress(state.Pending.Output)
		if err != nil {
			return agentheartbeat.Work{}, false, err
		}
		if routineProgressNeedsWorldSettlement(progress) || routineProgressHasUnresolvedWorldAction(progress) {
			return agentheartbeat.Work{}, false, nil
		}
	}
	if decision.DeferredActivity == domaintask.ActivityKindRest {
		eligible, eligibilityErr := r.verifiedRestRoomEligible(ctx, actorID, r.now())
		if eligibilityErr != nil || !eligible {
			return agentheartbeat.Work{}, false, nil
		}
	}
	until := decision.DeferredUntil
	if decision.DeferredActivity == domaintask.ActivityKindRest {
		if limit := r.now().Add(routineCooldown(agentroutine.ActivityRelax)); until.After(limit) {
			until = limit
		}
		if state.PlannedSleep.After(r.now()) && state.PlannedSleep.Before(until) {
			until = state.PlannedSleep
		}
	}
	return agentheartbeat.Work{
		ID:       "routine-deferred-activity:" + actorID + ":" + string(expected.Task.TaskID),
		Priority: domaintask.PriorityLow, CreatedAt: r.now().UTC(), ActivityKind: agentheartbeat.ActivityKindRoutine,
		Run: func(runCtx context.Context, stop <-chan struct{}) error {
			if routineStopRequested(runCtx, stop) {
				return nil
			}
			latestState, now, err := r.loadDecisionState(runCtx, actorID)
			if err != nil {
				return err
			}
			if latestState.Revision != state.Revision || !until.After(now) {
				return nil
			}
			if decision.DeferredActivity == domaintask.ActivityKindSleep &&
				(!routineSleepWindowLive(latestState, now) || !latestState.LogicalSleepUntil.Equal(until)) {
				return nil
			}
			blocked, err := r.routineGameAdmissionBlocked(runCtx, actorID)
			if blocked || err != nil {
				return err
			}
			phase, label, reason := "resting", "Rest", "next activity selected: bounded rest during routine deferral"
			if decision.DeferredActivity == domaintask.ActivityKindRest {
				eligible, eligibilityErr := r.verifiedRestRoomEligible(runCtx, actorID, now)
				if eligibilityErr != nil {
					return eligibilityErr
				}
				if !eligible {
					return errors.New("next activity rest requires an idle actor in a verified allowed room")
				}
			} else if decision.DeferredActivity == domaintask.ActivityKindSleep {
				phase, label, reason = "sleep_window", "Sleep", "next activity selected: verified CORE logical sleep window"
			} else {
				return nil
			}
			if routineStopRequested(runCtx, stop) {
				return nil
			}
			timing := modulecore.TaskTiming{Timezone: r.location().String(), DeadlineAt: &until}
			draft := domaintask.Task{Title: "Agent activity: " + label, ModuleID: agentActivityModuleID, OwnerID: r.ownerID,
				Assignee: actorID, Route: domaintask.RouteCHAT, Priority: domaintask.PriorityLow,
				InterruptPolicy: domaintask.InterruptSilent, ReadOnly: true, Timing: &timing}
			activity := activityMetadataForActor(decision.DeferredActivity, label, phase, true, actorID, "")
			_, err = r.tasks.CompleteAndTransitionCurrentActivity(runCtx, actorID, expected.Task.TaskID, expected.Participant.Revision,
				domaintask.StatusCancelled, reason, draft, activity)
			return err
		},
	}, true, nil
}

func (r *agentRoutineRuntime) verifiedRestRoomEligible(ctx context.Context, actorID string, now time.Time) (bool, error) {
	_, actor, err := r.routineWorldFreshActor(ctx, actorID)
	if err != nil {
		return false, err
	}
	if !actor.Present || actor.ActivityID != "" || actor.ActivityKind != "" || !r.routineRelaxRoomAllowed(actorID, actor.RoomID) {
		return false, nil
	}
	hour := now.In(r.location()).Hour()
	if (hour < 6 || hour >= 22) && actor.RoomID != r.routinePrivateRoom(actorID) {
		return false, nil
	}
	return true, nil
}

func (r *agentRoutineRuntime) hasActiveRoutineGame(ctx context.Context, actorIDs ...string) (bool, error) {
	if r == nil || r.gameSessions == nil {
		return false, nil
	}
	sessions, err := r.gameSessions.ActiveAgentSessions(ctx)
	if err != nil {
		return false, fmt.Errorf("read GAMES sessions for routine admission: %w", err)
	}
	wanted := make(map[string]struct{}, len(actorIDs))
	for _, actorID := range actorIDs {
		if strings.TrimSpace(actorID) != "" {
			wanted[actorID] = struct{}{}
		}
	}
	if len(wanted) == 0 {
		return false, nil
	}
	for _, session := range sessions {
		if session.Status != "launching" && session.Status != "running" {
			continue
		}
		for _, persona := range session.Personas {
			if _, ok := wanted[persona]; ok {
				return true, nil
			}
		}
	}
	return false, nil
}

func (r *agentRoutineRuntime) routineGameAdmissionBlocked(ctx context.Context, actorIDs ...string) (bool, error) {
	active, err := r.hasActiveRoutineGame(ctx, actorIDs...)
	if err != nil {
		return true, fmt.Errorf("%w: %v", errRoutineGameAdmission, err)
	}
	if active {
		return true, errRoutineGameAdmission
	}
	return false, nil
}

func (r *agentRoutineRuntime) routineTaskMeetingAdmissionBlocked(ctx context.Context, actorID string) (bool, error) {
	audience, active, err := r.activeTaskMeetingAudience(ctx)
	if err != nil || !active {
		return active, err
	}
	if coreActorID, ok := r.worldActorIDs[actorID]; ok {
		actorID = coreActorID
	} else if _, configuredCoreActor := audience[actorID]; !configuredCoreActor {
		return true, fmt.Errorf("%w: WORLD actor has no meeting roster binding", errRoutineTaskMeetingAdmission)
	}
	_, blocked := audience[actorID]
	return blocked, nil
}

func (r *agentRoutineRuntime) activeTaskMeetingAudience(ctx context.Context) (map[string]struct{}, bool, error) {
	if r == nil || r.cfg == nil || !r.cfg.Heartbeat.Routine.DailyReportMeetings.Enabled {
		return nil, false, nil
	}
	if r.deps == nil {
		return nil, true, fmt.Errorf("%w: meeting dependencies are unavailable", errRoutineTaskMeetingAdmission)
	}
	meetingCfg := r.cfg.Heartbeat.Routine.DailyReportMeetings
	ownerID := meetingCfg.OwnerUserID
	if ownerID == "" || !r.deps.taskMeetingBindingsReady || r.deps.taskMeetingScheduleID == "" || r.deps.taskMeetingScheduleID.Validate() != nil {
		return nil, true, fmt.Errorf("%w: meeting owner, roster, or schedule is unavailable", errRoutineTaskMeetingAdmission)
	}
	registeredActors := taskMeetingDailyRegisteredActors(meetingCfg)
	if len(registeredActors) != 8 {
		return nil, true, fmt.Errorf("%w: meeting roster is invalid", errRoutineTaskMeetingAdmission)
	}
	scope, err := domaintool.NewToolExecutionScope(string(modulecore.NewTraceID()), domaintool.ActorKindAgent,
		meetingCfg.CoordinatorActorID, ownerID, []string{domaintool.DataScopeUser}, domaintool.AuthenticationSourceAgentOrchestrator)
	if err != nil {
		return nil, true, fmt.Errorf("%w: create meeting read scope: %v", errRoutineTaskMeetingAdmission, err)
	}
	ctx = domaintool.WithToolExecutionScope(ctx, scope)
	snapshot := readTaskMeetingOccurrenceSummaries(ctx, r.deps, scope, ownerID, r.deps.taskMeetingScheduleID, registeredActors, true)
	if snapshot.err != nil {
		return nil, true, fmt.Errorf("%w: read meeting progress: %v", errRoutineTaskMeetingAdmission, snapshot.err)
	}
	if snapshot.hasMore {
		return nil, true, fmt.Errorf("%w: bounded meeting history is incomplete", errRoutineTaskMeetingAdmission)
	}
	audience := make(map[string]struct{}, len(registeredActors))
	now := time.Now().UTC()
	if r.now != nil {
		now = r.now().UTC()
	}
	for _, occurrence := range snapshot.occurrences {
		if taskMeetingOccurrenceIsActiveAt(occurrence, now) {
			for _, actorID := range occurrence.Audience {
				audience[actorID] = struct{}{}
			}
		}
	}
	return audience, len(audience) > 0, nil
}

func routineGameActors(actorID string, intent *agentroutine.Intent, discovered, planned []string) []string {
	actors := []string{actorID}
	if intent != nil && intent.Kind == agentroutine.ActivityMorningChat {
		actors = append(actors, intent.Participants...)
	}
	actors = append(actors, discovered...)
	actors = append(actors, planned...)
	return actors
}

func routineGameRecoveryAllowed(intent *agentroutine.Intent, progress routineProgress) bool {
	if intent == nil {
		return false
	}
	if routineGameAuthenticatedWakeRecovery(intent, progress) || progress.EffectCompleted || routineProgressNeedsWorldSettlement(progress) ||
		routineProgressHasUnresolvedWorldAction(progress) || progress.DiaryPostingKey != "" || progress.DiaryReceipt != "" ||
		progress.HobbyText != "" || (progress.Media != nil && progress.Media.Verified) {
		return true
	}
	return false
}

func routineGameAuthenticatedWakeRecovery(intent *agentroutine.Intent, progress routineProgress) bool {
	if intent == nil || intent.Kind != agentroutine.ActivityWake || progress.World == nil || progress.World.SleepStart == nil {
		return false
	}
	binding := progress.World.SleepStart
	return routineWorldActionIsRecovery(intent, progress, worldread.HomeActionWake,
		worldread.HomeActionPayload{ActorID: intent.ActorID, ActivityID: binding.ActivityID}, false)
}

func (r *agentRoutineRuntime) requireNoActiveRoutineGame(ctx context.Context, intent *agentroutine.Intent) error {
	if intent == nil {
		return errRoutineGameAdmission
	}
	blocked, err := r.routineGameAdmissionBlocked(ctx, routineGameActors(intent.ActorID, intent, nil, nil)...)
	if err != nil || blocked {
		return errRoutineGameAdmission
	}
	return nil
}

func routineProgressHasUnresolvedWorldAction(progress routineProgress) bool {
	if progress.World == nil {
		return false
	}
	for _, operation := range progress.World.Operations {
		if operation.ReceiptStatus == "rejected" {
			continue
		}
		if operation.ReceiptID == "" || !operation.EventVerified {
			return true
		}
	}
	return false
}

func (r *agentRoutineRuntime) ensureState(ctx context.Context, actorID string) (agentroutine.State, time.Time, error) {
	now := r.now().In(r.location())
	date := now.Format("2006-01-02")
	scheduleDate := date
	if now.Hour() >= 22 {
		scheduleDate = now.AddDate(0, 0, 1).Format("2006-01-02")
	}
	state, err := r.store.EnsureSchedule(ctx, actorID, scheduleDate)
	if err != nil {
		return agentroutine.State{}, now, err
	}
	if state.ActivatedOn == "" {
		state.ActivatedOn = date
		state.NextDiaryDate = date
		saved, saveErr := r.store.Save(ctx, state, state.Revision)
		if saveErr != nil {
			return agentroutine.State{}, now, saveErr
		}
		state = saved
	}
	return state, now, nil
}

// loadDecisionState makes scheduler discovery read-only. A schedule is
// projected into this local copy; the reserved Work.Run persists it before
// drafting any intent or starting a canonical Task.
func (r *agentRoutineRuntime) loadDecisionState(ctx context.Context, actorID string) (agentroutine.State, time.Time, error) {
	now := r.now().In(r.location())
	state, err := r.store.Load(ctx, actorID)
	if err != nil {
		return agentroutine.State{}, now, err
	}
	date := now.Format("2006-01-02")
	scheduleDate := date
	if now.Hour() >= 22 {
		scheduleDate = now.AddDate(0, 0, 1).Format("2006-01-02")
	}
	if state.ScheduleDate != scheduleDate {
		sleepAt, wakeAt, scheduleErr := agentroutine.ScheduleFor(actorID, scheduleDate)
		if scheduleErr != nil {
			return agentroutine.State{}, now, scheduleErr
		}
		state.ScheduleDate, state.PlannedSleep, state.PlannedWake = scheduleDate, sleepAt, wakeAt
		state.LogicalSleepUntil = time.Time{}
	}
	if state.ActivatedOn == "" {
		state.ActivatedOn, state.NextDiaryDate = date, date
	}
	return state, now, nil
}

func (r *agentRoutineRuntime) location() *time.Location {
	loc, err := time.LoadLocation(agentroutine.JST)
	if err != nil {
		return time.FixedZone(agentroutine.JST, 9*60*60)
	}
	return loc
}

func (r *agentRoutineRuntime) pendingRoutineIntentAtBedtime(
	intent *agentroutine.Intent,
	scheduleDate string,
	plannedSleep time.Time,
	now time.Time,
) bool {
	deadline := routinePendingIntentSleepDeadline(intent, scheduleDate, plannedSleep, r.location())
	return !deadline.IsZero() && !now.In(r.location()).Before(deadline)
}

func (r *agentRoutineRuntime) pendingRoutineSleepExpired(intent *agentroutine.Intent, now time.Time) bool {
	deadline := routinePendingSleepDeadline(intent, r.location())
	return !deadline.IsZero() && !now.In(r.location()).Before(deadline)
}

func routinePendingSleepDeadline(intent *agentroutine.Intent, location *time.Location) time.Time {
	if intent == nil || intent.Kind != agentroutine.ActivitySleep || strings.TrimSpace(intent.Date) == "" {
		return time.Time{}
	}
	if location == nil {
		location = time.FixedZone(agentroutine.JST, 9*60*60)
	}
	day, err := time.ParseInLocation("2006-01-02", intent.Date, location)
	if err != nil || day.Format("2006-01-02") != intent.Date {
		return time.Time{}
	}
	return day.Add(2 * time.Hour)
}

func routinePendingIntentSleepDeadline(
	intent *agentroutine.Intent,
	scheduleDate string,
	plannedSleep time.Time,
	location *time.Location,
) time.Time {
	if intent == nil || (intent.Kind != agentroutine.ActivityHobby && intent.Kind != agentroutine.ActivityRelax) {
		return time.Time{}
	}
	if location == nil {
		location = time.FixedZone(agentroutine.JST, 9*60*60)
	}

	sleepDate := ""
	createdAt := time.Time{}
	if !intent.CreatedAt.IsZero() {
		createdAt = intent.CreatedAt.In(location)
		if createdAt.Hour() >= 2 && createdAt.Hour() < 22 {
			return time.Time{} // Daytime and post-bedtime intentions are outside this expiry rule.
		}
		sleepDate = createdAt.Format("2006-01-02")
		if createdAt.Hour() >= 22 {
			sleepDate = createdAt.AddDate(0, 0, 1).Format("2006-01-02")
		}
	} else {
		// Older persisted intents can lack CreatedAt. Only infer the original
		// night when their saved date precedes this actor's current schedule date.
		if intent.Date == "" || scheduleDate == "" || scheduleDate <= intent.Date {
			return time.Time{}
		}
		sleepDate = scheduleDate
	}

	sleepAt := time.Time{}
	if scheduleDate == sleepDate && !plannedSleep.IsZero() {
		projected := plannedSleep.In(location)
		if projected.Format("2006-01-02") == sleepDate && projected.Hour() < 2 {
			sleepAt = projected
		}
	}
	if sleepAt.IsZero() {
		var err error
		sleepAt, _, err = agentroutine.ScheduleFor(intent.ActorID, sleepDate)
		if err != nil {
			return time.Time{}
		}
	}
	if !createdAt.IsZero() && createdAt.After(sleepAt) {
		return time.Time{} // Do not invent a missed sleep for an activity started after bedtime.
	}
	return sleepAt.In(location)
}

func (r *agentRoutineRuntime) canHobby(actorID string) bool {
	return len(r.availableRoutineHobbyOptions(actorID)) > 0
}

func (r *agentRoutineRuntime) availableRoutineHobbyOptions(actorID string) []string {
	options := make([]string, 0, len(routineHobbyOptions(actorID)))
	for _, label := range routineHobbyOptions(actorID) {
		if routineWorldHomeHobby(actorID, label) && r.worldLife != nil {
			options = append(options, label)
			continue
		}
		if r.routineMediaConfiguredFor(actorID, label) {
			options = append(options, label)
			continue
		}
		if r.webReady && r.tools != nil && r.workers[actorID] != nil {
			options = append(options, label)
		}
	}
	return options
}

func (r *agentRoutineRuntime) routineMediaConfiguredFor(actorID, label string) bool {
	if r == nil || r.cfg == nil || r.mediaRunner == nil || !r.cfg.BrowserActor.Enabled {
		return false
	}
	kind, ok := routineMediaKindForLabel(label)
	if !ok {
		return false
	}
	for _, item := range r.cfg.Heartbeat.Routine.Media[actorID] {
		if item.Kind == kind {
			return true
		}
	}
	return false
}

func (r *agentRoutineRuntime) readSnapshot(ctx context.Context) (routineSnapshotRead, error) {
	if r.world == nil {
		return routineSnapshotRead{}, nil
	}
	for {
		r.snapshotMu.Lock()
		now := r.now()
		if !r.snapshotReadAt.IsZero() && now.Sub(r.snapshotReadAt) >= 0 && now.Sub(r.snapshotReadAt) <= agentRoutineSnapshotMaxAge {
			result := routineSnapshotRead{snapshot: cloneWorldReadSnapshot(r.snapshot), readAt: r.snapshotReadAt}
			r.snapshotMu.Unlock()
			return result, nil
		}
		if pending := r.snapshotPending; pending != nil {
			r.snapshotMu.Unlock()
			select {
			case <-ctx.Done():
				return routineSnapshotRead{}, ctx.Err()
			case <-pending:
				continue
			}
		}
		pending := make(chan struct{})
		r.snapshotPending = pending
		r.snapshotMu.Unlock()

		snapshot, err := r.world.Snapshot(ctx)
		readAt := r.now()
		r.snapshotMu.Lock()
		if err == nil {
			r.snapshot = cloneWorldReadSnapshot(snapshot)
			r.snapshotReadAt = readAt
		}
		r.snapshotPending = nil
		close(pending)
		r.snapshotMu.Unlock()
		if err != nil {
			return routineSnapshotRead{}, err
		}
		return routineSnapshotRead{snapshot: snapshot, readAt: readAt}, nil
	}
}

func (r *agentRoutineRuntime) readSnapshotFresh(ctx context.Context) (routineSnapshotRead, error) {
	if r.world == nil {
		return routineSnapshotRead{}, nil
	}
	snapshot, err := r.world.Snapshot(ctx)
	if err != nil {
		return routineSnapshotRead{}, err
	}
	return routineSnapshotRead{snapshot: snapshot, readAt: r.now()}, nil
}

func cloneWorldReadSnapshot(input worldread.Snapshot) worldread.Snapshot {
	input.Actors = append([]worldread.Actor(nil), input.Actors...)
	return input
}

func (r *agentRoutineRuntime) presence(snapshot worldread.Snapshot, actorID string, observedAt time.Time, filterBusy bool, reservedParticipants []string) agentroutine.Presence {
	presence := agentroutine.Presence{SharedRoom: agentroutine.AvailabilityUnknown, OwnRoom: agentroutine.AvailabilityUnknown}
	if snapshot.WorldID == "" {
		return presence
	}
	actors := make(map[string]worldread.Actor, len(snapshot.Actors))
	for _, actor := range snapshot.Actors {
		coreActorID := r.worldActorIDs[actor.ActorID]
		if coreActorID != "" {
			actors[coreActorID] = actor
		}
	}
	actor, found := actors[actorID]
	actorSleeping := found && (strings.EqualFold(strings.TrimSpace(actor.ActivityKind), "sleep") || strings.EqualFold(strings.TrimSpace(actor.ActivityID), "sleep"))
	canMoveForRoutine := found && r.worldLife != nil && actor.Present && actor.ActivityID == "" && actor.ActivityKind == ""
	if !found || !actor.Present || actor.RoomID == "" || actorSleeping {
		if found && (!actor.Present || actorSleeping) {
			presence.SharedRoom = agentroutine.AvailabilityUnavailable
			presence.OwnRoom = agentroutine.AvailabilityUnavailable
		}
		return presence
	}
	for _, roomID := range r.cfg.Heartbeat.Routine.SharedRooms {
		if actor.RoomID == roomID {
			presence.SharedRoom = agentroutine.AvailabilityAvailable
			break
		}
	}
	if presence.SharedRoom != agentroutine.AvailabilityAvailable && canMoveForRoutine && len(r.cfg.Heartbeat.Routine.SharedRooms) > 0 {
		presence.SharedRoom = agentroutine.AvailabilityAvailable
	} else if presence.SharedRoom != agentroutine.AvailabilityAvailable {
		presence.SharedRoom = agentroutine.AvailabilityUnavailable
	}
	if roomID := r.cfg.Heartbeat.Routine.PrivateRooms[actorID]; roomID != "" && (actor.RoomID == roomID || canMoveForRoutine) {
		presence.OwnRoom = agentroutine.AvailabilityAvailable
	} else {
		presence.OwnRoom = agentroutine.AvailabilityUnavailable
	}
	if presence.SharedRoom == agentroutine.AvailabilityAvailable {
		for _, candidateID := range agentHeartbeatActorIDs {
			if candidateID == actorID || r.workers[candidateID] == nil || (filterBusy && !containsRoutineActor(reservedParticipants, candidateID) && r.canStartIdle != nil && !r.canStartIdle(candidateID)) {
				continue
			}
			candidate, ok := actors[candidateID]
			candidateSleeping := ok && (strings.EqualFold(strings.TrimSpace(candidate.ActivityKind), "sleep") || strings.EqualFold(strings.TrimSpace(candidate.ActivityID), "sleep"))
			coLocated := ok && candidate.RoomID == actor.RoomID
			canMoveCandidate := ok && r.worldLife != nil && candidate.ActivityID == "" && candidate.ActivityKind == ""
			if ok && candidate.Present && !candidateSleeping && (coLocated || (canMoveForRoutine && canMoveCandidate)) && r.routinePeerAvailableForChat(candidateID, observedAt) {
				presence.ChatParticipants = append(presence.ChatParticipants, candidateID)
			}
		}
		sort.Strings(presence.ChatParticipants)
	}
	return presence
}

func (r *agentRoutineRuntime) routinePeerAvailableForChat(actorID string, observedAt time.Time) bool {
	if r.store == nil {
		return true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	state, err := r.store.Load(ctx, actorID)
	if err != nil || state.Pending != nil {
		return false
	}
	if observedAt.IsZero() {
		observedAt = r.now()
	}
	return !state.LogicalSleepUntil.After(observedAt)
}

func routineHobbyOptions(actorID string) []string {
	switch actorID {
	case "mio":
		return []string{"fashion", "video_creativity"}
	case "shiro":
		return []string{"film_research", "fitness_research"}
	case "kuro":
		return []string{"otaku_culture", "creative_mirror_ideas"}
	case "midori":
		return []string{"reading", "manga_culture", "music_culture", "bl_story_ideas"}
	default:
		return nil
	}
}

func routineHobbyLabel(actorID, date string, slot uint64) string {
	options := routineHobbyOptions(actorID)
	if len(options) == 0 {
		return ""
	}
	day, _ := time.Parse("2006-01-02", date)
	seed := uint64(day.Unix()/86400) + slot
	for _, char := range actorID {
		seed = seed*33 + uint64(char)
	}
	return options[seed%uint64(len(options))]
}

func (r *agentRoutineRuntime) availableRoutineHobbyLabel(actorID, date string, slot uint64) string {
	options := r.availableRoutineHobbyOptions(actorID)
	if len(options) == 0 {
		return ""
	}
	seed := sha256.Sum256([]byte(actorID + "\x00" + date + "\x00" + fmt.Sprint(slot)))
	index := int(uint64(seed[0])<<8|uint64(seed[1])) % len(options)
	return options[index]
}

func (r *agentRoutineRuntime) run(ctx context.Context, stop <-chan struct{}, actorID string, planned agentroutine.Plan) error {
	activityCtx, cancel := context.WithCancel(ctx)
	stopDone := make(chan struct{})
	go func() {
		defer close(stopDone)
		select {
		case <-stop:
			cancel()
		case <-activityCtx.Done():
		}
	}()
	defer func() {
		cancel()
		<-stopDone
	}()
	if routineStopRequested(activityCtx, stop) {
		state, loadErr := r.store.Load(context.Background(), actorID)
		if loadErr != nil || state.Pending == nil {
			return loadErr
		}
		progress, decodeErr := decodeRoutineProgress(state.Pending.Output)
		if decodeErr != nil {
			return decodeErr
		}
		_, _, settleErr := r.routineWorldStopActiveOperations(context.Background(), state, progress)
		return settleErr
	}

	state, err := r.store.Load(activityCtx, actorID)
	if err != nil {
		return err
	}
	allowWorldWakeValidation := r.worldLife != nil &&
		((state.Pending == nil && planned.Kind == agentroutine.ActivityWake) ||
			(state.Pending != nil && state.Pending.Kind == agentroutine.ActivityWake))
	if state.Pending == nil {
		blocked, admissionErr := r.routineGameAdmissionBlocked(activityCtx, routineGameActors(actorID, nil, nil, planned.Participants)...)
		if (admissionErr != nil || blocked) && !(planned.Kind == agentroutine.ActivityWake && r.worldLife != nil) {
			return nil
		}
	}
	if state.Pending == nil {
		fresh, now, err := r.planFresh(activityCtx, actorID, false, planned.Participants)
		if err != nil {
			return err
		}
		if fresh.Kind != planned.Kind || !sameRoutineParticipants(fresh.Participants, planned.Participants) {
			if planned.Kind != agentroutine.ActivityDiary || !r.diaryAmendmentWindow(now) || r.boardClient(actorID) == nil {
				return nil // The discovery snapshot changed before the reservation ran.
			}
			changed, checkErr := r.readDiaryAmendment(activityCtx, actorID, planned.Date)
			if checkErr != nil || !changed {
				return nil // Revalidate changed evidence before creating a canonical Task.
			}
			fresh = planned
		}
		blocked, admissionErr := r.routineGameAdmissionBlocked(activityCtx, routineGameActors(actorID, nil, nil, fresh.Participants)...)
		if (admissionErr != nil || blocked) && !(fresh.Kind == agentroutine.ActivityWake && r.worldLife != nil) {
			return nil
		}
		allowWorldWakeValidation = fresh.Kind == agentroutine.ActivityWake && r.worldLife != nil
		state, err = r.draftIntent(activityCtx, actorID, fresh, now)
		if err != nil {
			return err
		}
	} else {
		pendingProgress, decodeErr := decodeRoutineProgress(state.Pending.Output)
		if decodeErr != nil {
			return decodeErr
		}
		blocked, admissionErr := r.routineGameAdmissionBlocked(activityCtx, routineGameActors(actorID, state.Pending, nil, nil)...)
		gameAdmissionRestricted := admissionErr != nil || blocked
		worldRecoveryPending := routineProgressNeedsWorldSettlement(pendingProgress) || routineProgressHasUnresolvedWorldAction(pendingProgress)
		if gameAdmissionRestricted && worldRecoveryPending {
			var recoveryErr error
			state, pendingProgress, recoveryErr = r.recoverRoutineWorldForGame(activityCtx, state, pendingProgress)
			pauseErr := r.pausePersistedRoutineRuns(activityCtx, state.Pending, pendingProgress,
				"routine World recovery settled and paused while a GAMES session owns an involved actor")
			return errors.Join(recoveryErr, pauseErr)
		}
		if admissionErr != nil || blocked {
			if !routineGameRecoveryAllowed(state.Pending, pendingProgress) && !allowWorldWakeValidation {
				return r.pausePersistedRoutineRuns(activityCtx, state.Pending, pendingProgress,
					"routine Run paused while a GAMES session owns an involved actor")
			}
		}
		fresh, now, err := r.planFresh(activityCtx, actorID, true, nil)
		if err != nil {
			return err
		}
		if state.Pending.Kind == agentroutine.ActivityDiary && (fresh.Kind == agentroutine.ActivitySleep || fresh.Kind == agentroutine.ActivityWake) {
			state, err = r.pauseDiaryForBoundary(activityCtx, state, pendingProgress, fresh, now)
			if err != nil || state.Pending == nil {
				return err
			}
			return r.run(activityCtx, stop, actorID, fresh)
		}
		bedtimeCleanup := r.pendingRoutineIntentAtBedtime(
			state.Pending, fresh.ScheduleDate, fresh.PlannedSleep, now,
		)
		sleepCleanup := r.pendingRoutineSleepExpired(state.Pending, now)
		if (bedtimeCleanup || sleepCleanup) && !(gameAdmissionRestricted && routineProgressHasUnresolvedWorldAction(pendingProgress)) {
			latest, loadErr := r.store.Load(activityCtx, actorID)
			if loadErr != nil {
				return loadErr
			}
			if latest.Pending == nil || latest.Pending.ID != state.Pending.ID {
				return nil // The exact pending reservation changed while its projected schedule was refreshed.
			}
			state = latest
			pendingProgress, decodeErr = decodeRoutineProgress(state.Pending.Output)
			if decodeErr != nil {
				return decodeErr
			}
			if !pendingProgress.EffectCompleted {
				if routineProgressNeedsWorldSettlement(pendingProgress) && (r.world == nil || r.worldLife == nil) {
					return errors.Join(errRoutineWorldUnavailable, errors.New("exact active WORLD operation cannot be settled before the routine bedtime boundary"))
				}
				settledState, settledProgress, settleErr := r.routineWorldStopActiveOperations(activityCtx, state, pendingProgress)
				if settleErr != nil {
					return settleErr
				}
				state, pendingProgress = settledState, settledProgress
				if completedAt, completed := r.routineVerifiedBedtimeHobbyCompletion(state.Pending, pendingProgress); completed {
					pendingProgress.EffectCompleted = true
					pendingProgress.CompletedAt = completedAt.UTC()
					state, pendingProgress, err = r.saveProgress(activityCtx, state, "bedtime_world_hobby_completed", pendingProgress)
					if err != nil {
						return err
					}
				} else if sleepCleanup {
					canResume, resumeErr := r.routineMissedSleepCanResume(activityCtx, state, pendingProgress)
					if resumeErr != nil {
						return resumeErr
					}
					if !canResume {
						return r.cancelStaleIntentWithCooldown(activityCtx, state, time.Time{})
					}
				} else {
					return r.cancelStaleIntent(activityCtx, state)
				}
			}
		} else if state.Pending.RetryAfter.After(now) && !(gameAdmissionRestricted && worldRecoveryPending) {
			return nil
		}
		if routineStopRequested(activityCtx, stop) {
			_, _, settleErr := r.routineWorldStopActiveOperations(context.Background(), state, pendingProgress)
			return settleErr
		}
		if !pendingProgress.EffectCompleted && (state.Pending.Kind == agentroutine.ActivityHobby || state.Pending.Kind == agentroutine.ActivityMorningChat) &&
			!r.pendingIntentStillEligible(activityCtx, state, now, fresh, pendingProgress) &&
			!(gameAdmissionRestricted && worldRecoveryPending) {
			settledState, _, settleErr := r.routineWorldStopActiveOperations(context.Background(), state, pendingProgress)
			if settleErr != nil {
				return settleErr
			}
			return r.cancelStaleIntent(activityCtx, settledState)
		}
		if !pendingProgress.EffectCompleted && state.Pending.Kind == agentroutine.ActivityRelax && fresh.Kind != agentroutine.ActivityRelax {
			settledState, _, settleErr := r.routineWorldStopActiveOperations(context.Background(), state, pendingProgress)
			if settleErr != nil {
				return settleErr
			}
			return r.cancelStaleIntent(activityCtx, settledState)
		}
		state, err = r.store.Load(activityCtx, actorID)
		if err != nil {
			return err
		}
	}
	if state.Pending == nil {
		return nil
	}
	intent := *state.Pending
	progress, err := decodeRoutineProgress(intent.Output)
	if err != nil {
		return err
	}
	blocked, admissionErr := r.routineGameAdmissionBlocked(activityCtx, routineGameActors(intent.ActorID, &intent, nil, nil)...)
	if admissionErr != nil || blocked {
		if !routineGameRecoveryAllowed(&intent, progress) && !allowWorldWakeValidation {
			return r.pausePersistedRoutineRuns(activityCtx, &intent, progress,
				"routine Run paused while a GAMES session owns an involved actor")
		}
	}
	if intent.Kind == agentroutine.ActivityDiary && r.boardClient(actorID) == nil {
		return r.deferIntent(activityCtx, state, progress, errors.New("pinned BOARD diary writer is unavailable"))
	}
	prepared, state, progress, err := r.prepareRuns(activityCtx, stop, state, progress)
	if err != nil {
		if routineStopRequested(activityCtx, stop) {
			_, _, settleErr := r.routineWorldStopActiveOperations(context.Background(), state, progress)
			pauseErr := r.pauseRuns(activityCtx, prepared, "routine stopped while starting canonical runs")
			if (errors.Is(err, errAgentRoutineStopped) || errors.Is(err, context.Canceled)) && !errors.Is(err, taskmanager.ErrStartedRunNotClosed) {
				err = nil
			}
			return errors.Join(err, settleErr, pauseErr)
		}
		return r.deferIntent(activityCtx, state, progress, err)
	}
	if routineStopRequested(activityCtx, stop) {
		_, _, settleErr := r.routineWorldStopActiveOperations(context.Background(), state, progress)
		pauseErr := r.pauseRuns(activityCtx, prepared, "routine stopped before provider work")
		return errors.Join(settleErr, pauseErr)
	}
	blocked, admissionErr = r.routineGameAdmissionBlocked(activityCtx, routineGameActors(intent.ActorID, &intent, nil, nil)...)
	if admissionErr != nil || blocked {
		if !routineGameRecoveryAllowed(&intent, progress) && !allowWorldWakeValidation {
			pauseErr := r.pauseRuns(activityCtx, prepared, "routine deferred while an active game owns an involved actor")
			return errors.Join(pauseErr)
		}
	}
	if state.Pending.ChoiceEligible && !state.Pending.ChoiceCommitted && r.worldLife != nil {
		windowCtx, cancelWindow := r.withRoutineWindow(activityCtx, state.Pending, state)
		state, progress, err = r.prepareRoutineWorldChoice(windowCtx, stop, state, progress)
		cancelWindow()
		if err != nil {
			if errors.Is(err, errRoutineGameAdmission) {
				pauseErr := r.pauseRuns(activityCtx, prepared, "WORLD choice deferred while an active game owns an involved actor")
				return errors.Join(pauseErr)
			}
			if errors.Is(err, errRoutineTaskMeetingAdmission) {
				pauseErr := r.pauseRuns(activityCtx, prepared, "WORLD choice deferred while a TaskMeeting owns an involved actor")
				return errors.Join(pauseErr)
			}
			if routineStopRequested(activityCtx, stop) || errors.Is(err, errAgentRoutineStopped) {
				_, _, settleErr := r.routineWorldStopActiveOperations(context.Background(), state, progress)
				pauseErr := r.pauseRuns(activityCtx, prepared, "routine stopped before WORLD choice confirmation")
				if (errors.Is(err, errAgentRoutineStopped) || errors.Is(err, context.Canceled)) && !errors.Is(err, taskmanager.ErrStartedRunNotClosed) {
					err = nil
				}
				return errors.Join(err, settleErr, pauseErr)
			}
			pauseErr := r.pauseRuns(activityCtx, prepared, "WORLD choice location was not confirmed")
			return errors.Join(r.deferIntent(activityCtx, state, progress, err), pauseErr)
		}
	}
	if state.Pending.ChoiceEligible && !state.Pending.ChoiceCommitted {
		previousChoiceIndex := state.ChoiceIndex
		state, err = routinePersist(activityCtx, func(persistCtx context.Context) (agentroutine.State, error) {
			return r.store.CommitInitiatorSelection(persistCtx, actorID, state.Pending.ID, state.Revision, true)
		})
		if err != nil {
			pauseErr := r.pauseRuns(activityCtx, prepared, "routine stopped or failed before candidate commit")
			return errors.Join(r.deferIntent(activityCtx, state, progress, err), pauseErr)
		}
		if state.Pending != nil && state.ChoiceIndex != previousChoiceIndex {
			log.Printf("agent morning choice actor=%s position=%d kind=%s task_id=%s", actorID, state.ChoiceIndex, state.Pending.Kind, state.Pending.TaskID)
		}
	}
	if !progress.EffectCompleted {
		switch intent.Kind {
		case agentroutine.ActivityRelax:
			state, progress, err = r.executeRelaxation(activityCtx, stop, state, progress)
		case agentroutine.ActivitySleep, agentroutine.ActivityWake:
			if r.worldLife != nil {
				state, progress, err = r.executeRoutineWorldActivity(activityCtx, stop, state, progress)
			} else {
				state, progress, err = r.applyLogicalActivity(activityCtx, state, progress)
			}
		case agentroutine.ActivityMorningChat:
			state, progress, err = r.executeMorningChat(activityCtx, stop, state, progress, prepared)
		case agentroutine.ActivityHobby:
			if progress.Media != nil || r.routineMediaConfiguredFor(intent.ActorID, intent.Label) {
				state, progress, err = r.executeRoutineMedia(activityCtx, stop, state, progress)
			} else if r.worldLife != nil && routineWorldHomeHobby(intent.ActorID, intent.Label) {
				state, progress, err = r.executeRoutineWorldActivity(activityCtx, stop, state, progress)
			} else {
				state, progress, err = r.executeHobby(activityCtx, stop, state, progress, prepared[0])
			}
		case agentroutine.ActivityDiary:
			state, progress, err = r.executeDiary(activityCtx, stop, state, progress, prepared[0])
		default:
			err = fmt.Errorf("unsupported routine intent kind %q", intent.Kind)
		}
		if err != nil && intent.Kind == agentroutine.ActivityDiary && errors.Is(err, context.DeadlineExceeded) && !routineStopRequested(activityCtx, stop) {
			boundary, boundaryAt, boundaryErr := r.planFresh(activityCtx, actorID, true, nil)
			if boundaryErr == nil && (boundary.Kind == agentroutine.ActivitySleep || boundary.Kind == agentroutine.ActivityWake) {
				state, progress, checkpointErr := r.saveProgress(activityCtx, state, "diary_window_checkpoint", progress)
				if checkpointErr != nil {
					pauseErr := r.pauseRuns(activityCtx, prepared, "routine reached sleep before its diary boundary checkpoint was saved")
					return errors.Join(err, checkpointErr, pauseErr)
				}
				paused, pauseErr := r.pauseDiaryForBoundary(activityCtx, state, progress, boundary, boundaryAt)
				if pauseErr != nil {
					return pauseErr
				}
				if paused.Pending == nil {
					return nil
				}
				return r.run(activityCtx, stop, actorID, boundary)
			}
		}
		if routineStopRequested(activityCtx, stop) || errors.Is(err, errAgentRoutineStopped) {
			_, _, settleErr := r.routineWorldStopActiveOperations(context.Background(), state, progress)
			pauseErr := r.pauseRuns(activityCtx, prepared, "routine stopped; checkpoint retained")
			if (errors.Is(err, errAgentRoutineStopped) || errors.Is(err, context.Canceled)) && !errors.Is(err, taskmanager.ErrStartedRunNotClosed) {
				err = nil
			}
			return errors.Join(err, settleErr, pauseErr)
		}
		if err != nil {
			if errors.Is(err, errRoutineGameAdmission) {
				pauseErr := r.pauseRuns(activityCtx, prepared, "routine effect deferred while an active game owns an involved actor")
				return errors.Join(pauseErr)
			}
			if errors.Is(err, errRoutineTaskMeetingAdmission) {
				pauseErr := r.pauseRuns(activityCtx, prepared, "routine movement deferred while a TaskMeeting owns an involved actor")
				return errors.Join(pauseErr)
			}
			pauseErr := r.pauseRuns(activityCtx, prepared, "routine step failed; checkpoint retained")
			return errors.Join(r.deferIntent(activityCtx, state, progress, err), pauseErr)
		}
	}
	if progress.Media != nil {
		if !progress.Media.Verified {
			return errors.New("routine media is marked complete without a verified playback receipt")
		}
		if err := r.saveRoutineMediaFact(activityCtx, state, *progress.Media); err != nil {
			return err
		}
	}
	if progress.CompletedAt.IsZero() {
		progress.CompletedAt = r.now().UTC()
		state, progress, err = r.saveProgress(activityCtx, state, "activity_timestamp_persisted", progress)
		if err != nil {
			return err
		}
	}
	if err := r.completeRuns(activityCtx, prepared, routineTaskSummary(intent.Kind, progress)); err != nil {
		return err
	}
	if err := r.recordRoutineFacts(activityCtx, intent, progress, progress.CompletedAt); err != nil {
		return err
	}
	if intent.Kind == agentroutine.ActivityDiary {
		state, err = r.advanceDiaryDate(activityCtx, actorID, intent.Date)
		if err != nil {
			return err
		}
	} else {
		state, err = r.store.Load(activityCtx, actorID)
		if err != nil {
			return err
		}
	}
	_, err = routinePersist(activityCtx, func(persistCtx context.Context) (agentroutine.State, error) {
		return r.finishRoutineIntent(persistCtx, state, progress)
	})
	return err
}

func routineProgressNeedsWorldSettlement(progress routineProgress) bool {
	if progress.World == nil {
		return false
	}
	for _, operation := range progress.World.Operations {
		if operation.ActivityID == "" || operation.ReceiptStatus != "committed" || !operation.EventVerified ||
			(!routineWorldSettlementActivityKind(operation.ActivityKind)) ||
			operation.Action == worldread.HomeActionFinish || operation.Action == worldread.HomeActionStop {
			continue
		}
		settled := false
		for _, terminal := range progress.World.Operations {
			if terminal.ActorID == operation.ActorID && terminal.ActivityID == operation.ActivityID &&
				(terminal.Action == worldread.HomeActionFinish || terminal.Action == worldread.HomeActionStop) &&
				terminal.ReceiptID != "" && terminal.ReceiptStatus == "committed" && terminal.EventVerified {
				settled = true
				break
			}
		}
		if !settled {
			return true
		}
	}
	return false
}

func (r *agentRoutineRuntime) routineVerifiedBedtimeHobbyCompletion(intent *agentroutine.Intent, progress routineProgress) (time.Time, bool) {
	if intent == nil || intent.Kind != agentroutine.ActivityHobby || progress.World == nil ||
		!routineWorldHomeHobby(intent.ActorID, intent.Label) {
		return time.Time{}, false
	}
	spec, ok := routineWorldHomeHobbyFor(intent.ActorID, intent.Label)
	if !ok {
		return time.Time{}, false
	}
	var start routineWorldOperation
	startFound := false
	for index := len(progress.World.Operations) - 1; index >= 0; index-- {
		candidate := progress.World.Operations[index]
		if (candidate.Purpose == spec.startPurpose || strings.HasPrefix(candidate.Purpose, spec.startPurpose+":retry:")) &&
			candidate.Action == spec.startAction && candidate.EventKind == spec.startEvent && candidate.ActorID == intent.ActorID {
			start, startFound = candidate, true
			break
		}
	}
	if !startFound || start.Key != routineWorldOperationKey(intent.ID, intent.ActorID, start.Purpose) || start.Action != spec.startAction ||
		start.EventKind != spec.startEvent || start.ActorID != intent.ActorID || start.Payload.ActorID != intent.ActorID ||
		start.ActivityKind != spec.activityKind || start.ActivityID == "" || start.ReceiptID == "" ||
		start.ReceiptStatus != "committed" || !start.EventVerified || start.StartedAt.IsZero() || start.DueAt.IsZero() {
		return time.Time{}, false
	}
	terminal, ok := routineWorldActivityWasConfirmedFinished(progress, intent.ActorID, start.ActivityID)
	if !ok || terminal.Action != worldread.HomeActionFinish || terminal.EventKind != spec.finishEvent ||
		terminal.ActorID != intent.ActorID || terminal.Payload.ActorID != intent.ActorID ||
		terminal.Payload.ActivityID != start.ActivityID || terminal.ActivityKind != spec.activityKind ||
		terminal.ReceiptID == "" || terminal.ReceiptStatus != "committed" || !terminal.EventVerified || terminal.EndedAt.IsZero() {
		return time.Time{}, false
	}
	regularFinishPurpose := start.Purpose + ":finish:" + start.ActivityID
	interruptFinishPurpose := "interrupt-finish:" + start.ActivityID
	if terminal.Purpose != regularFinishPurpose && terminal.Purpose != interruptFinishPurpose {
		return time.Time{}, false
	}
	if terminal.Key != routineWorldOperationKey(intent.ID, intent.ActorID, terminal.Purpose) {
		return time.Time{}, false
	}
	if spec.activityKind == "mirror_pose" && (!progress.World.MirrorCompletionBaseSet || terminal.MirrorCompletions != progress.World.MirrorCompletionBase+1) {
		return time.Time{}, false
	}
	return terminal.EndedAt.UTC(), true
}

func routineWorldSettlementActivityKind(kind string) bool {
	switch kind {
	case "move", "exercise", "mirror_pose", worldread.HomeActivityFashionShow, worldread.HomeActivityReading:
		return true
	default:
		return false
	}
}

func routineWorldActionEventAllowed(action, eventKind string) bool {
	switch action {
	case worldread.HomeActionMove:
		return eventKind == "life.home.move.started" || eventKind == "life.home.move.arrived"
	case worldread.HomeActionSleep:
		return eventKind == "life.home.sleep.started"
	case worldread.HomeActionWake:
		return eventKind == "life.home.sleep.woke"
	case worldread.HomeActionExercise:
		return eventKind == "life.home.exercise.started" || eventKind == "life.home.exercise.completed"
	case worldread.HomeActionMirror:
		return eventKind == "life.home.mirror_pose.started" || eventKind == "life.home.mirror_pose.completed"
	case worldread.HomeActionFashionShow:
		return eventKind == worldread.HomeEventFashionShowStarted || eventKind == worldread.HomeEventFashionShowCompleted
	case worldread.HomeActionReading:
		return eventKind == worldread.HomeEventReadingStarted || eventKind == worldread.HomeEventReadingCompleted
	case worldread.HomeActionFinish:
		return eventKind == "life.home.move.arrived" || eventKind == "life.home.exercise.completed" ||
			eventKind == "life.home.mirror_pose.completed" || eventKind == worldread.HomeEventFashionShowCompleted ||
			eventKind == worldread.HomeEventReadingCompleted
	case worldread.HomeActionStop:
		return eventKind == "life.home.activity.stopped"
	default:
		return false
	}
}

func (r *agentRoutineRuntime) planFresh(ctx context.Context, actorID string, clearPending bool, reservedParticipants []string) (agentroutine.Plan, time.Time, error) {
	state, now, err := r.ensureState(ctx, actorID)
	if err != nil {
		return agentroutine.Plan{}, now, err
	}
	if clearPending {
		state.Pending = nil
	}
	read, snapshotErr := r.readSnapshotFresh(ctx)
	if snapshotErr != nil {
		read = routineSnapshotRead{}
	}
	presence := r.presence(read.snapshot, actorID, read.readAt, !clearPending, reservedParticipants)
	plan := r.selectRoutineActivity(actorID, state, now, presence).Plan
	if plan.Kind == agentroutine.ActivityMorningChat {
		if len(reservedParticipants) == 1 && containsRoutineActor(presence.ChatParticipants, reservedParticipants[0]) {
			plan.Participants = append([]string(nil), reservedParticipants...)
		} else {
			plan.Participants = firstRoutineParticipant(plan.Participants)
		}
	} else {
		plan.Participants = nil
	}
	return plan, now, nil
}

// daytimeRelaxPlan converts an otherwise empty daytime slot into a bounded
// quiet-time activity only when the latest WORLD observation confirms a room.
func daytimeRelaxPlan(plan agentroutine.Plan, presence agentroutine.Presence) agentroutine.Plan {
	if plan.Kind != agentroutine.ActivityDaytime {
		return plan
	}
	if presence.SharedRoom == agentroutine.AvailabilityAvailable {
		plan.Kind = agentroutine.ActivityRelax
		plan.RelaxRoom = agentroutine.RelaxRoomShared
		plan.Reason = "no daytime fallback work; relax in confirmed shared room"
		return plan
	}
	if presence.OwnRoom == agentroutine.AvailabilityAvailable {
		plan.Kind = agentroutine.ActivityRelax
		plan.RelaxRoom = agentroutine.RelaxRoomPrivate
		plan.Reason = "no daytime fallback work; relax in confirmed own room"
	}
	return plan
}

func containsRoutineActor(values []string, actorID string) bool {
	for _, value := range values {
		if value == actorID {
			return true
		}
	}
	return false
}

func (r *agentRoutineRuntime) pendingIntentStillEligible(ctx context.Context, state agentroutine.State, now time.Time, fresh agentroutine.Plan, progress routineProgress) bool {
	intent := state.Pending
	if intent == nil {
		return false
	}
	localNow := now.In(r.location())
	currentDate := localNow.Format("2006-01-02")
	if intent.Date != currentDate {
		previousDate := localNow.AddDate(0, 0, -1).Format("2006-01-02")
		if intent.Date != previousDate || !routineWorldHomeHobby(intent.ActorID, intent.Label) || localNow.Hour() >= 9 {
			return false
		}
	}
	if !state.LogicalSleepUntil.IsZero() && state.LogicalSleepUntil.After(now) {
		return false
	}
	read, err := r.readSnapshotFresh(ctx)
	if err != nil {
		return false
	}
	presence := r.presence(read.snapshot, intent.ActorID, read.readAt, false, nil)
	if intent.Kind == agentroutine.ActivityMorningChat {
		if progress.World != nil && r.worldLife != nil {
			return r.routineWorldPendingMorningEligible(ctx, state, now, fresh, progress)
		}
		if now.In(r.location()).Hour() >= 9 || fresh.PlannedWake.After(now) || presence.SharedRoom != agentroutine.AvailabilityAvailable || len(intent.Participants) != 1 {
			return false
		}
		for _, participant := range presence.ChatParticipants {
			if participant == intent.Participants[0] {
				return true
			}
		}
		return false
	}
	if intent.Kind == agentroutine.ActivityHobby {
		if routineWorldHomeHobby(intent.ActorID, intent.Label) && progress.World != nil && r.worldLife != nil {
			return r.routineWorldPendingHobbyEligible(ctx, state, now, progress)
		}
		if !r.canHobby(intent.ActorID) || presence.OwnRoom != agentroutine.AvailabilityAvailable {
			return false
		}
		hour := now.In(r.location()).Hour()
		if hour >= 22 || hour < 6 {
			if hour < 2 && !fresh.PlannedSleep.After(now) {
				return false
			}
			return true
		}
		return hour < 9 && !fresh.PlannedWake.After(now)
	}
	return true
}

func firstRoutineParticipant(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	return []string{values[0]}
}

func sameRoutineParticipants(left, right []string) bool {
	left = firstRoutineParticipant(left)
	right = firstRoutineParticipant(right)
	return len(left) == len(right) && (len(left) == 0 || left[0] == right[0])
}

func (r *agentRoutineRuntime) draftIntent(ctx context.Context, actorID string, plan agentroutine.Plan, now time.Time) (agentroutine.State, error) {
	intent, err := r.newRoutineIntent(actorID, plan, now)
	if err != nil || intent.ID == "" {
		return agentroutine.State{}, err
	}
	state, err := r.store.DraftIntent(ctx, intent)
	if err != nil {
		return agentroutine.State{}, err
	}
	return state, nil
}

func (r *agentRoutineRuntime) newRoutineIntent(actorID string, plan agentroutine.Plan, now time.Time) (agentroutine.Intent, error) {
	if plan.Kind == agentroutine.ActivityWait || plan.Kind == agentroutine.ActivityDaytime {
		return agentroutine.Intent{}, nil
	}
	label := string(plan.Kind)
	if plan.Kind == agentroutine.ActivityHobby {
		slot := uint64(now.In(r.location()).UnixNano() / int64(30*time.Minute))
		label = r.availableRoutineHobbyLabel(actorID, plan.Date, slot)
		if label == "" {
			return agentroutine.Intent{}, errors.New("no configured routine hobby execution is available")
		}
	}
	progress := routineProgress{Actors: []routineActorProgress{{ActorID: actorID, TaskID: modulecore.NewTaskID()}}}
	if plan.Kind == agentroutine.ActivityMorningChat {
		if len(plan.Participants) != 1 || r.workers[actorID] == nil || r.workers[plan.Participants[0]] == nil {
			return agentroutine.Intent{}, errors.New("morning chat does not have two eligible private workers")
		}
		progress.Actors = append(progress.Actors, routineActorProgress{ActorID: plan.Participants[0], TaskID: modulecore.NewTaskID()})
	}
	encoded, err := json.Marshal(progress)
	if err != nil {
		return agentroutine.Intent{}, err
	}
	intentID := string(modulecore.NewRequestID())
	intent := agentroutine.Intent{
		ID: intentID, ActorID: actorID, Date: plan.Date, TaskID: string(progress.Actors[0].TaskID),
		Kind: plan.Kind, Label: label, Participants: append([]string(nil), plan.Participants...),
		ChoiceEligible: plan.CountChoice, Step: "planned", Output: string(encoded), CreatedAt: now.UTC(),
	}
	return intent, nil
}

func decodeRoutineProgress(raw string) (routineProgress, error) {
	var progress routineProgress
	if strings.TrimSpace(raw) == "" {
		return routineProgress{}, errors.New("pending routine intent has no persisted progress payload")
	}
	if err := json.Unmarshal([]byte(raw), &progress); err != nil {
		return routineProgress{}, fmt.Errorf("decode private routine progress: %w", err)
	}
	if len(progress.Actors) == 0 {
		return routineProgress{}, errors.New("pending routine intent has no persisted canonical TaskIDs")
	}
	for _, item := range progress.Actors {
		if !isAgentHeartbeatActor(item.ActorID) || item.TaskID == "" {
			return routineProgress{}, errors.New("pending routine progress contains an invalid actor or TaskID")
		}
		if err := item.TaskID.Validate(); err != nil {
			return routineProgress{}, fmt.Errorf("pending routine TaskID is invalid: %w", err)
		}
		if item.RunID != "" {
			if err := item.RunID.Validate(); err != nil {
				return routineProgress{}, fmt.Errorf("pending routine RunID is invalid: %w", err)
			}
		}
	}
	return progress, nil
}

func (r *agentRoutineRuntime) saveProgress(ctx context.Context, state agentroutine.State, step string, progress routineProgress) (agentroutine.State, routineProgress, error) {
	encoded, err := json.Marshal(progress)
	if err != nil {
		return state, progress, err
	}
	saved, err := routinePersist(ctx, func(persistCtx context.Context) (agentroutine.State, error) {
		return r.store.Checkpoint(persistCtx, state.ActorID, state.Pending.ID, step, string(encoded), state.Revision)
	})
	if err != nil {
		return state, progress, err
	}
	return saved, progress, nil
}

func routinePersist[T any](ctx context.Context, action func(context.Context) (T, error)) (T, error) {
	base := context.Background()
	if ctx != nil {
		base = context.WithoutCancel(ctx)
	}
	persistCtx, cancel := context.WithTimeout(base, agentRoutinePersistTimeout)
	defer cancel()
	return action(persistCtx)
}

func routinePersistErr(ctx context.Context, action func(context.Context) error) error {
	_, err := routinePersist(ctx, func(persistCtx context.Context) (struct{}, error) {
		return struct{}{}, action(persistCtx)
	})
	return err
}

func routineStopRequested(ctx context.Context, stop <-chan struct{}) bool {
	if ctx != nil && ctx.Err() != nil {
		return true
	}
	select {
	case <-stop:
		return true
	default:
		return false
	}
}

func (r *agentRoutineRuntime) prepareRuns(ctx context.Context, stop <-chan struct{}, state agentroutine.State, progress routineProgress) ([]routinePreparedRun, agentroutine.State, routineProgress, error) {
	prepared := make([]routinePreparedRun, 0, len(progress.Actors))
	abortPrepared := func(cause error) ([]routinePreparedRun, agentroutine.State, routineProgress, error) {
		if pauseErr := r.pauseRuns(ctx, prepared, "routine Run preparation ended before provider work: "+cause.Error()); pauseErr != nil {
			return prepared, state, progress, errors.Join(cause, fmt.Errorf("pause partially prepared routine Runs: %w", pauseErr))
		}
		return nil, state, progress, cause
	}
	for index := range progress.Actors {
		if routineStopRequested(ctx, stop) {
			return abortPrepared(errAgentRoutineStopped)
		}
		task, run, err := r.prepareRun(ctx, state.Pending, progress.Actors[index])
		if err != nil {
			return abortPrepared(err)
		}
		prepared = append(prepared, routinePreparedRun{progressIndex: index, task: task, run: run})
		progress.Actors[index].RunID = run.RunID
		state, progress, err = r.saveProgress(ctx, state, "canonical_run_ready", progress)
		if err != nil {
			return abortPrepared(err)
		}
	}
	return prepared, state, progress, nil
}

func (r *agentRoutineRuntime) prepareRun(ctx context.Context, intent *agentroutine.Intent, actorProgress routineActorProgress) (domaintask.Task, domaintask.Run, error) {
	taskID := actorProgress.TaskID
	task, err := r.tasks.Get(ctx, taskID)
	if errors.Is(err, domaintask.ErrNotFound) {
		draft := domaintask.Task{
			TaskID: taskID, Title: routineTaskTitle(intent.Kind), ModuleID: agentRoutineModuleID,
			OwnerID: r.ownerID, Assignee: actorProgress.ActorID, Route: domaintask.RouteCHAT,
			Priority: domaintask.PriorityLow, InterruptPolicy: domaintask.InterruptSilent, ReadOnly: true,
		}
		started, run, createErr := r.tasks.CreateAndStartActivityRun(ctx, draft, agentRoutineTaskActivity(intent, actorProgress.ActorID), domaintask.SharedRoleContext{
			TaskID: taskID, UserIntent: "CORE routine step", CurrentPlan: routineTaskTitle(intent.Kind),
		})
		if createErr != nil {
			return domaintask.Task{}, domaintask.Run{}, fmt.Errorf("create canonical routine Task and Run: %w", createErr)
		}
		return started, run, nil
	}
	if err != nil {
		return domaintask.Task{}, domaintask.Run{}, fmt.Errorf("read canonical routine Task: %w", err)
	}
	if task.TaskID != taskID || task.OwnerID != r.ownerID || task.ModuleID != agentRoutineModuleID || task.Assignee != actorProgress.ActorID || task.Route != domaintask.RouteCHAT {
		return domaintask.Task{}, domaintask.Run{}, errors.New("pending routine Task does not match its exact module, assignee, and route")
	}
	runs, err := r.tasks.ListRuns(ctx, domaintask.RunFilter{TaskID: taskID})
	if err != nil {
		return domaintask.Task{}, domaintask.Run{}, fmt.Errorf("list canonical routine Runs: %w", err)
	}
	if len(runs) == 0 {
		return domaintask.Task{}, domaintask.Run{}, errors.New("persisted routine Task has no canonical Run")
	}
	latest := runs[len(runs)-1]
	if latest.TaskID != taskID || latest.Assignee != actorProgress.ActorID || latest.Validate() != nil {
		return domaintask.Task{}, domaintask.Run{}, errors.New("latest routine Run does not match its canonical Task")
	}
	switch {
	case task.Status == domaintask.StatusRunning && latest.Status == domaintask.RunStatusRunning:
		if !routineRunMatchesCheckpoint(intent, actorProgress, latest) {
			return domaintask.Task{}, domaintask.Run{}, errors.New("running routine Run does not match its persisted checkpoint")
		}
		task, err = r.ensureExistingRoutineTaskCurrent(ctx, taskID, intent, actorProgress.ActorID)
		if err != nil {
			return domaintask.Task{}, domaintask.Run{}, fmt.Errorf("bind resumed canonical routine Task: %w", err)
		}
		if err := r.validateRoutineRun(ctx, task, latest, actorProgress.ActorID); err == nil {
			return task, latest, nil
		}
		_, recovered, recoverErr := r.tasks.RecoverRunAfterProcessRestart(ctx, taskID, latest.RunID, actorProgress.ActorID,
			domaintask.StatusWaiting, "CORE routine resumed after process restart", "CORE restarted during a routine step")
		if recoverErr != nil {
			return domaintask.Task{}, domaintask.Run{}, fmt.Errorf("recover stale routine Run: %w", recoverErr)
		}
		if !recovered {
			return domaintask.Task{}, domaintask.Run{}, errors.New("active routine Run is not owned by this process and is not an exact stale generation")
		}
		return r.resumeRoutineRun(ctx, taskID, latest.RunID, actorProgress.ActorID, intent)
	case task.Status == domaintask.StatusWaiting && latest.Status == domaintask.RunStatusWaiting:
		if _, err := r.ensureExistingRoutineTaskCurrent(ctx, taskID, intent, actorProgress.ActorID); err != nil {
			return domaintask.Task{}, domaintask.Run{}, fmt.Errorf("bind checkpointed canonical routine Task: %w", err)
		}
		return r.resumeRoutineRun(ctx, taskID, latest.RunID, actorProgress.ActorID, intent)
	case task.Status == domaintask.StatusSucceeded && latest.Status == domaintask.RunStatusSucceeded:
		if !routineProgressHasEffect(intent, actorProgress.ActorID) {
			return domaintask.Task{}, domaintask.Run{}, errors.New("routine Task succeeded without a persisted routine result")
		}
		return task, latest, nil
	default:
		return domaintask.Task{}, domaintask.Run{}, fmt.Errorf("routine Task/Run lifecycle is not resumable: task=%s run=%s", task.Status, latest.Status)
	}
}

func routineRunMatchesCheckpoint(intent *agentroutine.Intent, progress routineActorProgress, run domaintask.Run) bool {
	if run.RunID == progress.RunID {
		return true
	}
	if progress.RunID == "" && run.StartReason == domaintask.RunStartReasonFirst {
		return true
	}
	return run.StartReason == domaintask.RunStartReasonCheckpointResume && run.StartCheckpointSHA256 == routineCheckpointDigest(intent)
}

func (r *agentRoutineRuntime) pauseDiaryForBoundary(ctx context.Context, state agentroutine.State, progress routineProgress, plan agentroutine.Plan, now time.Time) (agentroutine.State, error) {
	if state.Pending == nil || state.Pending.Kind != agentroutine.ActivityDiary ||
		(plan.Kind != agentroutine.ActivitySleep && plan.Kind != agentroutine.ActivityWake) {
		return agentroutine.State{}, errors.New("routine boundary cannot pause this pending intent")
	}
	if err := r.pauseExistingDiaryRuns(ctx, state.Pending, progress); err != nil {
		return agentroutine.State{}, err
	}
	var boundary *agentroutine.Intent
	alreadySleeping := plan.Kind == agentroutine.ActivitySleep && state.ScheduleDate == plan.ScheduleDate && state.LogicalSleepUntil.After(now)
	if !alreadySleeping {
		intent, err := r.newRoutineIntent(state.ActorID, plan, now)
		if err != nil {
			return agentroutine.State{}, err
		}
		boundary = &intent
	}
	saved, err := routinePersist(ctx, func(persistCtx context.Context) (agentroutine.State, error) {
		latest, loadErr := r.store.Load(persistCtx, state.ActorID)
		if loadErr != nil {
			return agentroutine.State{}, loadErr
		}
		if latest.Revision != state.Revision || latest.Pending == nil || latest.Pending.ID != state.Pending.ID {
			return agentroutine.State{}, agentroutine.ErrConflict
		}
		if latest.PausedDiary != nil {
			return agentroutine.State{}, agentroutine.ErrPendingIntent
		}
		latest.PausedDiary = latest.Pending
		latest.Pending = boundary
		return r.store.Save(persistCtx, latest, latest.Revision)
	})
	return saved, err
}

// pauseExistingDiaryRuns closes only the canonical Run already linked by the
// pending checkpoint. It never creates or resumes a Run merely to defer sleep.
func (r *agentRoutineRuntime) pauseExistingDiaryRuns(ctx context.Context, intent *agentroutine.Intent, progress routineProgress) error {
	if r.tasks == nil {
		return errors.New("routine boundary requires the canonical TaskManager to close a started Run")
	}
	if len(progress.Actors) != 1 || progress.Actors[0].ActorID != intent.ActorID {
		return errors.New("pending diary checkpoint does not contain exactly its canonical actor")
	}
	for _, actor := range progress.Actors {
		task, err := routinePersist(ctx, func(persistCtx context.Context) (domaintask.Task, error) {
			return r.tasks.Get(persistCtx, actor.TaskID)
		})
		if errors.Is(err, domaintask.ErrNotFound) {
			continue
		}
		if err != nil {
			return fmt.Errorf("read pending diary Task before sleep: %w", err)
		}
		if task.TaskID != actor.TaskID || task.OwnerID != r.ownerID || task.ModuleID != agentRoutineModuleID ||
			task.Assignee != actor.ActorID || task.Route != domaintask.RouteCHAT {
			return errors.New("pending diary Task does not match its exact owner/module/assignee/route")
		}
		runs, err := routinePersist(ctx, func(persistCtx context.Context) ([]domaintask.Run, error) {
			return r.tasks.ListRuns(persistCtx, domaintask.RunFilter{TaskID: task.TaskID})
		})
		if err != nil {
			return fmt.Errorf("list pending diary Task Runs before sleep: %w", err)
		}
		if len(runs) == 0 {
			if task.Status == domaintask.StatusRunning {
				return errors.Join(taskmanager.ErrStartedRunNotClosed, errors.New("pending diary Task is running without a verifiable Run"))
			}
			continue
		}
		latest := runs[len(runs)-1]
		if latest.TaskID != task.TaskID || latest.Assignee != actor.ActorID || latest.Validate() != nil {
			return errors.New("latest pending diary Run does not match its canonical Task")
		}
		if latest.Status != domaintask.RunStatusRunning && task.Status != domaintask.StatusRunning {
			continue
		}
		if task.Status != domaintask.StatusRunning || latest.Status != domaintask.RunStatusRunning ||
			!routineRunMatchesCheckpoint(intent, actor, latest) {
			return errors.Join(taskmanager.ErrStartedRunNotClosed, errors.New("pending diary has a started Run that does not match its persisted checkpoint"))
		}
		if validateErr := r.validateRoutineRun(ctx, task, latest, actor.ActorID); validateErr != nil {
			_, recovered, recoverErr := r.tasks.RecoverRunAfterProcessRestart(ctx, task.TaskID, latest.RunID, actor.ActorID,
				domaintask.StatusWaiting, "CORE routine deferred for planned sleep", "started diary Run retained at its exact checkpoint")
			if recoverErr != nil {
				return errors.Join(taskmanager.ErrStartedRunNotClosed, fmt.Errorf("recover exact diary Run before sleep: %w", recoverErr))
			}
			if recovered {
				continue
			}
		}
		if err := routinePersistErr(ctx, func(persistCtx context.Context) error {
			_, completeErr := r.tasks.CompleteRun(persistCtx, task.TaskID, latest.RunID, actor.ActorID,
				domaintask.StatusWaiting, "CORE agent routine paused", "diary retained for after planned wake")
			return completeErr
		}); err != nil {
			return errors.Join(taskmanager.ErrStartedRunNotClosed, fmt.Errorf("pause exact diary Run before sleep: %w", err))
		}
	}
	return nil
}

func routineProgressHasEffect(intent *agentroutine.Intent, actorID string) bool {
	if intent == nil {
		return false
	}
	progress, err := decodeRoutineProgress(intent.Output)
	if err != nil {
		return false
	}
	if progress.EffectCompleted {
		return true
	}
	for _, actor := range progress.Actors {
		if actor.ActorID == actorID && actor.Output != "" {
			return true
		}
	}
	return false
}

func (r *agentRoutineRuntime) resumeRoutineRun(ctx context.Context, taskID modulecore.TaskID, predecessor modulecore.RunID, actorID string, intent *agentroutine.Intent) (domaintask.Task, domaintask.Run, error) {
	digest := routineCheckpointDigest(intent)
	run, err := r.tasks.StartRunFromCheckpoint(ctx, taskID, predecessor, actorID, domaintask.RunStartReasonCheckpointResume, digest)
	if err != nil {
		return domaintask.Task{}, domaintask.Run{}, fmt.Errorf("resume routine from checkpoint: %w", err)
	}
	task, err := r.tasks.Get(ctx, taskID)
	if err != nil {
		cause := fmt.Errorf("read canonical Task after checkpoint resume: %w", err)
		pauseErr := r.pauseRuns(ctx, []routinePreparedRun{{
			task: domaintask.Task{TaskID: taskID, Assignee: actorID}, run: run,
		}}, "CORE routine checkpoint resume Task read failed: "+err.Error())
		if pauseErr != nil {
			return domaintask.Task{}, domaintask.Run{}, errors.Join(cause, fmt.Errorf("requeue started checkpoint Run %s: %w", run.RunID, pauseErr))
		}
		return domaintask.Task{}, domaintask.Run{}, cause
	}
	return task, run, nil
}

func routineCheckpointDigest(intent *agentroutine.Intent) string {
	if intent == nil {
		digest := sha256.Sum256(nil)
		return hex.EncodeToString(digest[:])
	}
	digest := sha256.Sum256([]byte(intent.Step + "\n" + intent.Output))
	return hex.EncodeToString(digest[:])
}

func (r *agentRoutineRuntime) validateRoutineRun(ctx context.Context, task domaintask.Task, run domaintask.Run, actorID string) error {
	traceID := modulecore.NewTraceID()
	actorCtx, err := execution.WithIdentity(ctx, task.TaskID, run.RunID, traceID)
	if err != nil {
		return err
	}
	scope, err := routineToolScope(traceID, actorID)
	if err != nil {
		return err
	}
	actorCtx = domaintool.WithToolExecutionScope(actorCtx, scope)
	_, err = r.tasks.ValidateExecutionContext(actorCtx)
	return err
}

func routineToolScope(traceID modulecore.TraceID, actorID string) (domaintool.ToolExecutionScope, error) {
	scope, err := domaintool.NewToolExecutionScope(string(traceID), domaintool.ActorKindAgent, actorID, "",
		[]string{domaintool.DataScopePublic}, domaintool.AuthenticationSourceAgentOrchestrator)
	if err != nil {
		return domaintool.ToolExecutionScope{}, err
	}
	scope.AgentRole = "worker"
	scope.Purpose = "private_task_execution"
	if err := scope.Validate(); err != nil {
		return domaintool.ToolExecutionScope{}, err
	}
	return scope, nil
}

func routineTaskTitle(kind agentroutine.ActivityKind) string {
	switch kind {
	case agentroutine.ActivityMorningChat:
		return "CORE agent routine: private conversation"
	case agentroutine.ActivityHobby:
		return "CORE agent routine: public research and private note"
	case agentroutine.ActivityDiary:
		return "CORE agent routine: daily diary"
	case agentroutine.ActivityRelax:
		return "CORE agent routine: quiet time"
	case agentroutine.ActivitySleep, agentroutine.ActivityWake:
		return "CORE agent routine: logical sleep eligibility"
	default:
		return "CORE agent routine: scheduled step"
	}
}

func routineTaskSummary(kind agentroutine.ActivityKind, progress routineProgress) string {
	switch kind {
	case agentroutine.ActivitySleep:
		if routineWorldHasVerifiedEvent(progress, worldread.HomeActionSleep, "life.home.sleep.started") {
			return "Started and verified sleep in the configured WORLD bed."
		}
		return "Logical sleep gate updated; no physical sleep or WORLD action was performed."
	case agentroutine.ActivityWake:
		if routineWorldHasVerifiedEvent(progress, worldread.HomeActionWake, "life.home.sleep.woke") {
			return "Completed and verified the WORLD wake transition."
		}
		return "Logical wake gate updated; no physical WORLD action was performed."
	case agentroutine.ActivityMorningChat:
		return "Completed a private two-actor text exchange; dialogue remains local."
	case agentroutine.ActivityHobby:
		if progress.Media != nil && progress.Media.Verified {
			return "Recorded a verified bounded playback interval from configured media."
		}
		if routineWorldHasVerifiedEvent(progress, worldread.HomeActionFinish, "life.home.exercise.completed") {
			return "Completed a verified WORLD exercise activity."
		}
		if routineWorldHasVerifiedEvent(progress, worldread.HomeActionFinish, "life.home.mirror_pose.completed") {
			return "Completed a verified WORLD mirror pose activity."
		}
		if routineWorldHasVerifiedEvent(progress, worldread.HomeActionFinish, worldread.HomeEventFashionShowCompleted) {
			return "Completed a verified WORLD fashion show activity."
		}
		if routineWorldHasVerifiedEvent(progress, worldread.HomeActionFinish, worldread.HomeEventReadingCompleted) {
			return "Completed a verified WORLD reading activity."
		}
		if progress.SearchResult != "" && progress.HobbyText != "" {
			return "Read bounded public WebGather results and saved a private generated note."
		}
		return "Completed a CORE hobby step; activity details were not confirmed."
	case agentroutine.ActivityRelax:
		if progress.World != nil && progress.World.RelaxRoomID != "" && !progress.World.RelaxObservedAt.IsZero() {
			return "Confirmed quiet time in the configured home room."
		}
		return "Completed the scheduled relaxation step; no room activity was confirmed."
	case agentroutine.ActivityDiary:
		return "Submitted the exact saved diary revision to the pinned BOARD client."
	default:
		return "Completed a CORE routine bookkeeping step."
	}
}

func routineWorldHasVerifiedEvent(progress routineProgress, action, eventKind string) bool {
	if progress.World == nil {
		return false
	}
	for _, operation := range progress.World.Operations {
		if operation.Action == action && operation.EventKind == eventKind && operation.ReceiptID != "" &&
			operation.ReceiptStatus == "committed" && operation.EventVerified && operation.ActivityID != "" {
			return true
		}
	}
	return false
}

func (r *agentRoutineRuntime) executeMorningChat(ctx context.Context, stop <-chan struct{}, state agentroutine.State, progress routineProgress, prepared []routinePreparedRun) (agentroutine.State, routineProgress, error) {
	if len(prepared) != 2 || len(state.Pending.Participants) != 1 {
		return state, progress, errors.New("morning chat checkpoint does not contain exactly two eligible actors")
	}
	windowCtx, cancelWindow := r.withRoutineWindow(ctx, state.Pending, state)
	defer cancelWindow()
	ctx = windowCtx
	if ctx.Err() != nil {
		return state, progress, errAgentRoutineStopped
	}
	if r.worldLife != nil {
		var err error
		state, progress, err = r.ensureRoutineMorningArrivals(ctx, stop, state, progress)
		if err != nil {
			return state, progress, err
		}
	}
	conversationStarted := false
	for _, actor := range progress.Actors {
		conversationStarted = conversationStarted || actor.Output != ""
	}
	if !conversationStarted {
		if err := r.requireNoActiveRoutineGame(ctx, state.Pending); err != nil {
			return state, progress, err
		}
	}
	if err := r.revalidateChat(ctx, state.Pending); err != nil {
		return state, progress, err
	}
	if progress.World != nil {
		endPresentation := r.showLivingConversation(state.Pending.ActorID, state.Pending.Participants[0], progress.World.MorningRoom)
		defer endPresentation()
		if err := r.readyLivingConversation(ctx, state.Pending.ActorID, state.Pending.Participants[0]); err != nil {
			endPresentation()
			if ctx.Err() != nil {
				return state, progress, errAgentRoutineStopped
			}
			log.Printf("LIVING morning conversation seats unavailable actor=%s: %v", state.Pending.ActorID, err)
		}
	}
	for index := range prepared {
		if routineStopRequested(ctx, stop) {
			return state, progress, errAgentRoutineStopped
		}
		actor := &progress.Actors[prepared[index].progressIndex]
		if actor.Output != "" {
			continue
		}
		prompt := "朝の共有時間です。短い挨拶から始めて、今日の穏やかな過ごし方について一往復の会話をしてください。個人情報やユーザー向け報告は含めず、自然な一言で返してください。"
		if index > 0 {
			prompt = "相手からの朝の返事を受けて、会話を短く自然に続けてください。会話内容を外部へ持ち出さないでください。相手の発言:\n" + progress.Actors[0].Output
		}
		r.livingConversationSpeaking(actor.ActorID, true)
		output, err := r.executePrivateWorker(ctx, prepared[index], actor.ActorID, prompt)
		r.livingConversationSpeaking(actor.ActorID, false)
		if err != nil {
			if ctx.Err() != nil {
				return state, progress, errAgentRoutineStopped
			}
			return state, progress, err
		}
		actor.Output = truncateRoutineRunes(strings.TrimSpace(output), 4000)
		if actor.Output == "" {
			return state, progress, errors.New("private morning chat worker returned empty text")
		}
		state, progress, err = r.saveProgress(ctx, state, "morning_chat_turn_saved", progress)
		if err != nil {
			return state, progress, err
		}
	}
	progress.EffectCompleted = true
	return r.saveProgress(ctx, state, "morning_chat_completed", progress)
}

func (r *agentRoutineRuntime) revalidateChat(ctx context.Context, intent *agentroutine.Intent) error {
	read, err := r.readSnapshotFresh(ctx)
	if err != nil {
		return err
	}
	if read.snapshot.WorldID == "" || len(intent.Participants) != 1 {
		return errors.New("morning chat requires a fresh authenticated WORLD co-location snapshot")
	}
	presence := r.presence(read.snapshot, intent.ActorID, read.readAt, false, nil)
	for _, participant := range presence.ChatParticipants {
		if participant == intent.Participants[0] && presence.SharedRoom == agentroutine.AvailabilityAvailable {
			return nil
		}
	}
	return errors.New("morning chat participants are no longer confirmed together in a configured shared room")
}

func (r *agentRoutineRuntime) executeHobby(ctx context.Context, stop <-chan struct{}, state agentroutine.State, progress routineProgress, prepared routinePreparedRun) (agentroutine.State, routineProgress, error) {
	if !r.canHobby(state.Pending.ActorID) {
		return state, progress, errors.New("public hobby research is unavailable for this actor")
	}
	windowCtx, cancelWindow := r.withRoutineWindow(ctx, state.Pending, state)
	defer cancelWindow()
	ctx = windowCtx
	if ctx.Err() != nil {
		return state, progress, errAgentRoutineStopped
	}
	if r.worldLife != nil {
		roomID := r.cfg.Heartbeat.Routine.PrivateRooms[state.Pending.ActorID]
		if roomID == "" {
			return state, progress, errors.New("WORLD WebGather hobby requires the actor's configured private room")
		}
		var err error
		state, progress, _, err = r.ensureRoutineWorldArrival(ctx, stop, state, progress, state.Pending.ActorID, roomID, "", "hobby-private-room", routineWorldMoveWait)
		if err != nil {
			return state, progress, err
		}
	}
	read, err := r.readSnapshotFresh(ctx)
	if err != nil {
		return state, progress, err
	}
	if r.presence(read.snapshot, state.Pending.ActorID, read.readAt, false, nil).OwnRoom != agentroutine.AvailabilityAvailable {
		return state, progress, errors.New("private hobby requires the actor's configured private room in a fresh WORLD snapshot")
	}
	if progress.SearchResult == "" {
		if err := r.requireNoActiveRoutineGame(ctx, state.Pending); err != nil {
			return state, progress, err
		}
		if routineStopRequested(ctx, stop) {
			return state, progress, errAgentRoutineStopped
		}
		searchCtx, cancel := context.WithTimeout(ctx, agentRoutineWebTimeout)
		searchResult, err := r.searchHobby(searchCtx, prepared, state.Pending.ActorID, state.Pending.Label)
		cancel()
		if err != nil {
			if ctx.Err() != nil {
				return state, progress, errAgentRoutineStopped
			}
			return state, progress, err
		}
		progress.SearchResult = searchResult
		state, progress, err = r.saveProgress(ctx, state, "web_gather_read_saved", progress)
		if err != nil {
			return state, progress, err
		}
	}
	if routineStopRequested(ctx, stop) {
		return state, progress, errAgentRoutineStopped
	}
	if progress.HobbyText == "" {
		if err := r.requireNoActiveRoutineGame(ctx, state.Pending); err != nil {
			return state, progress, err
		}
		prompt := fmt.Sprintf("次の公開検索結果を読んで、趣味として楽しめる短い創作メモを日本語で書いてください。検索結果の範囲を超えた事実は断定せず、動画再生・映画鑑賞・運動など実行していない行動をしたとは書かないでください。テーマ=%s\n検索結果:\n%s", state.Pending.Label, progress.SearchResult)
		output, err := r.executePrivateWorker(ctx, prepared, state.Pending.ActorID, prompt)
		if err != nil {
			if ctx.Err() != nil {
				return state, progress, errAgentRoutineStopped
			}
			return state, progress, err
		}
		progress.HobbyText = truncateRoutineRunes(strings.TrimSpace(output), 4000)
		if progress.HobbyText == "" {
			return state, progress, errors.New("named actor hobby provider returned empty text")
		}
		state, progress, err = r.saveProgress(ctx, state, "hobby_generation_saved", progress)
		if err != nil {
			return state, progress, err
		}
	}
	progress.Actors[prepared.progressIndex].Output = progress.HobbyText
	progress.EffectCompleted = true
	return r.saveProgress(ctx, state, "hobby_completed", progress)
}

func (r *agentRoutineRuntime) searchHobby(ctx context.Context, prepared routinePreparedRun, actorID, label string) (string, error) {
	if err := r.validateRoutineRun(ctx, prepared.task, prepared.run, actorID); err != nil {
		return "", fmt.Errorf("validate routine web search Run: %w", err)
	}
	actorCtx, traceID, err := r.executionContext(ctx, prepared, actorID)
	if err != nil {
		return "", err
	}
	actorCtx, err = withTrustedAgentPublicToolScope(actorCtx, string(traceID), actorID)
	if err != nil {
		return "", fmt.Errorf("bind public hobby search scope: %w", err)
	}
	actorCtx = llm.WithExecutionObservationDefaults(actorCtx, llm.ExecutionObservation{
		TaskID: prepared.task.TaskID, TraceID: string(traceID), Initiator: actorID, Caller: "agent_routine", Purpose: "public_hobby_research",
	})
	query := routineHobbyQuery(actorID, label)
	args := map[string]any{
		"query": query, "limit": 5, "max_fetches": 5, "language": "ja", "freshness": "month",
		"namespace": "agent-routine:" + actorID, "store_staging": false,
	}
	args["provider"] = routineHobbySearchProvider(r.cfg)
	callCtx, cancel := context.WithTimeout(actorCtx, agentRoutineWebTimeout)
	defer cancel()
	response, err := r.tools.ExecuteV2(callCtx, "web_gather.search_and_fetch", args)
	if err != nil {
		return "", errors.New("read public hobby sources: WebGather call failed")
	}
	if response == nil || response.IsError() {
		return "", errors.New("read public hobby sources: WebGather returned an error")
	}
	encoded, err := json.Marshal(response.Result)
	if err != nil {
		return "", errors.New("WebGather result could not be decoded")
	}
	var result modulewebgather.SearchAndFetchResponse
	if err := json.Unmarshal(encoded, &result); err != nil {
		return "", errors.New("WebGather returned an unexpected search-and-fetch shape")
	}
	type savedSource struct {
		Title   string `json:"title"`
		URL     string `json:"url"`
		Preview string `json:"preview"`
	}
	sources := make([]savedSource, 0, 5)
	remaining := 10_000
	for _, item := range result.Items {
		if !strings.EqualFold(strings.TrimSpace(item.Fetch.Status), "ok") {
			continue
		}
		sourceURL := strings.TrimSpace(item.Fetch.FinalURL)
		if sourceURL == "" {
			sourceURL = strings.TrimSpace(item.SearchResult.URL)
		}
		parsed, parseErr := url.Parse(sourceURL)
		if parseErr != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || parsed.User != nil {
			continue
		}
		preview := strings.TrimSpace(item.Fetch.TextPreview)
		if preview == "" {
			continue
		}
		preview = truncateRoutineRunes(preview, min(900, remaining))
		if preview == "" {
			break
		}
		title := truncateRoutineRunes(strings.TrimSpace(item.Fetch.Title), 160)
		if title == "" {
			title = truncateRoutineRunes(strings.TrimSpace(item.SearchResult.Title), 160)
		}
		sources = append(sources, savedSource{Title: title, URL: parsed.String(), Preview: preview})
		remaining -= len([]rune(preview))
		if len(sources) >= 5 || remaining <= 0 {
			break
		}
	}
	if len(sources) == 0 {
		return "", errors.New("WebGather did not return a fetched readable source")
	}
	bounded, err := json.Marshal(sources)
	if err != nil {
		return "", errors.New("could not save bounded public references")
	}
	return string(bounded), nil
}

func routineHobbySearchProvider(cfg *config.Config) string {
	if cfg == nil {
		return modulewebgather.DefaultSearchProvider
	}
	if strings.TrimSpace(cfg.WebGather.SearXNGBaseURL) != "" {
		return "searxng"
	}
	if strings.TrimSpace(cfg.WebGather.YaCyBaseURL) != "" {
		return "yacy"
	}
	return modulewebgather.DefaultSearchProvider
}

func truncateRoutineRunes(value string, limit int) string {
	if limit <= 0 {
		return ""
	}
	runes := []rune(value)
	if len(runes) > limit {
		return strings.TrimSpace(string(runes[:limit]))
	}
	return value
}

func routineHobbyQuery(actorID, label string) string {
	queries := map[string]map[string]string{
		"mio":    {"fashion": "ファッション コーディネート", "video_creativity": "動画編集 アイデア"},
		"shiro":  {"film_research": "映画 映像表現", "fitness_research": "筋トレ 初心者"},
		"kuro":   {"otaku_culture": "anime manga culture", "creative_mirror_ideas": "cosplay mirror pose photography"},
		"midori": {"reading": "BL小説 読書 書評", "manga_culture": "manga new releases", "music_culture": "音楽 新譜", "bl_story_ideas": "BL 小説"},
	}
	if query := queries[actorID][label]; query != "" {
		return query
	}
	return "日本 文化 創作 アイデア"
}

func (r *agentRoutineRuntime) executePrivateWorker(ctx context.Context, prepared routinePreparedRun, actorID, prompt string) (string, error) {
	worker := r.workers[actorID]
	if worker == nil {
		return "", fmt.Errorf("private worker for actor %s is unavailable", actorID)
	}
	actorCtx, traceID, err := r.executionContext(ctx, prepared, actorID)
	if err != nil {
		return "", err
	}
	address, err := conversation.NewChannelAddress("agent_routine", string(prepared.task.TaskID))
	if err != nil {
		return "", err
	}
	input, err := conversation.ReconstructTurnInput(
		prepared.task.TaskID, modulecore.NewTurnID(), traceID, modulecore.NewMessageID(), modulecore.NewMessageID(), prompt, address,
	)
	if err != nil {
		return "", fmt.Errorf("build private routine input: %w", err)
	}
	input = input.WithViewerRecipient(actorID).WithRoute(domainrouting.RouteCHAT)
	callCtx, cancel := context.WithTimeout(actorCtx, agentRoutineProviderTimeout)
	defer cancel()
	output, err := worker.ExecutePrivateWork(callCtx, input, []string{})
	if err != nil {
		return "", fmt.Errorf("named private routine provider %s failed", actorID)
	}
	return output, nil
}

func (r *agentRoutineRuntime) executionContext(ctx context.Context, prepared routinePreparedRun, actorID string) (context.Context, modulecore.TraceID, error) {
	traceID := modulecore.NewTraceID()
	actorCtx, err := execution.WithIdentity(ctx, prepared.task.TaskID, prepared.run.RunID, traceID)
	if err != nil {
		return nil, "", fmt.Errorf("bind routine Task/Run identity: %w", err)
	}
	scope, err := routineToolScope(traceID, actorID)
	if err != nil {
		return nil, "", fmt.Errorf("create routine actor scope: %w", err)
	}
	actorCtx = domaintool.WithToolExecutionScope(actorCtx, scope)
	actorCtx = llm.WithExecutionObservationDefaults(actorCtx, llm.ExecutionObservation{
		TaskID: prepared.task.TaskID, TraceID: string(traceID), Initiator: actorID, Caller: "agent_routine", Purpose: "private_task_execution",
	})
	if _, err := r.tasks.ValidateExecutionContext(actorCtx); err != nil {
		return nil, "", fmt.Errorf("validate routine canonical Task/Run: %w", err)
	}
	return actorCtx, traceID, nil
}

func (r *agentRoutineRuntime) applyLogicalActivity(ctx context.Context, state agentroutine.State, progress routineProgress) (agentroutine.State, routineProgress, error) {
	intent := state.Pending
	switch intent.Kind {
	case agentroutine.ActivitySleep:
		if !state.LogicalSleepUntil.Equal(state.PlannedWake) {
			state.LogicalSleepUntil = state.PlannedWake
			saved, err := routinePersist(ctx, func(persistCtx context.Context) (agentroutine.State, error) {
				return r.store.Save(persistCtx, state, state.Revision)
			})
			if err != nil {
				return state, progress, err
			}
			state = saved
		}
	case agentroutine.ActivityWake:
		if !state.LogicalSleepUntil.IsZero() {
			state.LogicalSleepUntil = time.Time{}
			saved, err := routinePersist(ctx, func(persistCtx context.Context) (agentroutine.State, error) {
				return r.store.Save(persistCtx, state, state.Revision)
			})
			if err != nil {
				return state, progress, err
			}
			state = saved
		}
	}
	progress.EffectCompleted = true
	return r.saveProgress(ctx, state, "logical_gate_updated", progress)
}

func (r *agentRoutineRuntime) executeDiary(ctx context.Context, stop <-chan struct{}, state agentroutine.State, progress routineProgress, prepared routinePreparedRun) (agentroutine.State, routineProgress, error) {
	actorID := state.Pending.ActorID
	boardClient := r.boardClient(actorID)
	var err error
	if boardClient == nil {
		return state, progress, errors.New("pinned BOARD diary writer is unavailable")
	}
	if progress.DiaryPostingKey == "" && progress.DiaryReceipt == "" {
		if err := r.requireNoActiveRoutineGame(ctx, state.Pending); err != nil {
			return state, progress, err
		}
	}
	diary, diaryErr := r.store.GetDiary(ctx, actorID, state.Pending.Date)
	if diaryErr != nil && !errors.Is(diaryErr, agentroutine.ErrNotFound) {
		return state, progress, diaryErr
	}
	if diaryErr == nil && diary.Receipt != "" {
		if progress.DiaryRevision == diary.Revision && progress.DiaryBody == diary.Body &&
			progress.DiaryReflection == diary.Reflection && progress.DiaryReflectionVersion == diary.ReflectionVersion &&
			diary.ReflectionVersion == agentRoutineDiaryReflectionVersion {
			progress.DiaryReceipt, progress.DiaryReceiptRevision = diary.Receipt, diary.ReceiptRevision
			progress.DiaryPostingKey = diary.PostingKey
			progress.EffectCompleted = true
			return r.saveProgress(ctx, state, "diary_receipt_recovered", progress)
		}
		if err := r.requireNoActiveRoutineGame(ctx, state.Pending); err != nil {
			return state, progress, err
		}
		latestBody, bodyErr := r.buildRoutineDiaryBody(ctx, state)
		if bodyErr != nil {
			return state, progress, bodyErr
		}
		if latestBody == diary.Body && diary.ReflectionVersion == agentRoutineDiaryReflectionVersion {
			progress.DiaryBody, progress.DiaryReflection = diary.Body, diary.Reflection
			progress.DiaryReflectionVersion = diary.ReflectionVersion
			progress.DiaryRevision, progress.DiaryPostingKey = diary.Revision, diary.PostingKey
			progress.DiaryReceipt, progress.DiaryReceiptRevision = diary.Receipt, diary.ReceiptRevision
			progress.EffectCompleted = true
			return r.saveProgress(ctx, state, "diary_receipt_recovered", progress)
		}
		// This is a bounded catch-up for the latest previously published day.
		// Changed confirmed facts or a newer reflection instruction create a revision.
		if progress.DiaryRevision != diary.Revision+1 || progress.DiaryBody != latestBody ||
			progress.DiaryReflectionVersion != agentRoutineDiaryReflectionVersion {
			progress.DiaryBody, progress.DiaryReflection = latestBody, ""
			progress.DiaryReflectionVersion = ""
			progress.DiaryRevision, progress.DiaryPostingKey = diary.Revision+1, ""
		}
		progress.DiaryReceipt, progress.DiaryReceiptRevision = "", ""
		progress.EffectCompleted = false
		state, progress, err = r.saveProgress(ctx, state, "diary_amendment_body_saved", progress)
		if err != nil {
			return state, progress, err
		}
		diaryErr = agentroutine.ErrNotFound // The changed body now follows the new-revision path below.
	} else if diaryErr == nil {
		// An unacknowledged outbox draft must be replayed exactly before a newer
		// body or reflection can be generated.
		progress.DiaryBody, progress.DiaryReflection = diary.Body, diary.Reflection
		progress.DiaryReflectionVersion = diary.ReflectionVersion
		progress.DiaryRevision, progress.DiaryPostingKey = diary.Revision, diary.PostingKey
	}
	if errors.Is(diaryErr, agentroutine.ErrNotFound) {
		newDiaryDraft := progress.DiaryPostingKey == "" && progress.DiaryReceipt == ""
		if newDiaryDraft {
			if err := r.requireNoActiveRoutineGame(ctx, state.Pending); err != nil {
				return state, progress, err
			}
		}
		if progress.DiaryBody == "" {
			body, err := r.buildRoutineDiaryBody(ctx, state)
			if err != nil {
				return state, progress, err
			}
			progress.DiaryBody = body
		}
		if progress.DiaryReflection == "" {
			if newDiaryDraft {
				if err := r.requireNoActiveRoutineGame(ctx, state.Pending); err != nil {
					return state, progress, err
				}
			}
			if routineStopRequested(ctx, stop) {
				return state, progress, errAgentRoutineStopped
			}
			prompt := routineDiaryReflectionPrompt(progress.DiaryBody)
			windowCtx, cancelWindow := r.withRoutineWindow(ctx, state.Pending, state)
			reflection, err := r.executePrivateWorker(windowCtx, prepared, actorID, prompt)
			windowErr := windowCtx.Err()
			cancelWindow()
			if err != nil {
				if errors.Is(windowErr, context.DeadlineExceeded) {
					return state, progress, errors.Join(err, context.DeadlineExceeded)
				}
				return state, progress, err
			}
			progress.DiaryReflection = truncateRoutineRunes(strings.TrimSpace(reflection), 2000)
			if progress.DiaryReflection == "" {
				return state, progress, errors.New("diary reflection provider returned empty text")
			}
			progress.DiaryReflectionVersion = agentRoutineDiaryReflectionVersion
			state, progress, err = r.saveProgress(ctx, state, "diary_reflection_saved", progress)
			if err != nil {
				return state, progress, err
			}
		}
		diary, err = routinePersist(ctx, func(persistCtx context.Context) (agentroutine.Diary, error) {
			return r.store.SaveDiary(persistCtx, agentroutine.Diary{
				ActorID: actorID, Date: state.Pending.Date, Revision: progress.DiaryRevision,
				Body: progress.DiaryBody, Reflection: progress.DiaryReflection,
				ReflectionVersion: progress.DiaryReflectionVersion, PostingKey: progress.DiaryPostingKey,
			})
		})
		if err != nil {
			return state, progress, err
		}
		if newDiaryDraft {
			if err := r.requireNoActiveRoutineGame(ctx, state.Pending); err != nil {
				return state, progress, err
			}
		}
	}
	progress.DiaryRevision, progress.DiaryPostingKey = diary.Revision, diary.PostingKey
	state, progress, err = r.saveProgress(ctx, state, "diary_put_pending", progress)
	if err != nil {
		return state, progress, err
	}
	if routineStopRequested(ctx, stop) {
		return state, progress, errAgentRoutineStopped
	}
	if progress.DiaryReceipt == "" && errors.Is(diaryErr, agentroutine.ErrNotFound) {
		if err := r.requireNoActiveRoutineGame(ctx, state.Pending); err != nil {
			return state, progress, err
		}
	}
	if err := r.validateRoutineRun(ctx, prepared.task, prepared.run, actorID); err != nil {
		return state, progress, fmt.Errorf("validate diary BOARD write Run: %w", err)
	}
	write := boardcommunication.DiaryWrite{
		ActorID: actorID, Date: diary.Date, Revision: diary.Revision, Body: diary.Body, Reflection: diary.Reflection,
	}
	windowCtx, cancelWindow := r.withRoutineWindow(ctx, state.Pending, state)
	writeCtx, cancel := context.WithTimeout(windowCtx, agentRoutineWebTimeout)
	entry, putErr := boardClient.PutDiary(writeCtx, write)
	writeErr := writeCtx.Err()
	cancel()
	cancelWindow()
	if putErr != nil {
		publishErr := errors.New("publish exact routine diary to pinned BOARD failed; saved draft retained for exact retry")
		if errors.Is(writeErr, context.DeadlineExceeded) {
			return state, progress, errors.Join(publishErr, context.DeadlineExceeded)
		}
		return state, progress, publishErr
	}
	if entry.ActorID != write.ActorID || entry.Date != write.Date || entry.Revision != write.Revision ||
		entry.Body != write.Body || entry.Reflection != write.Reflection || entry.UpdatedAt.IsZero() {
		return state, progress, errors.New("pinned BOARD diary response does not match the exact submitted revision and content")
	}
	if strings.TrimSpace(entry.CorrelationID) == "" {
		return state, progress, errors.New("pinned BOARD diary response did not include its verified correlation ID")
	}
	acknowledged, err := routinePersist(ctx, func(persistCtx context.Context) (agentroutine.Diary, error) {
		return r.store.SaveDiary(persistCtx, agentroutine.Diary{
			ActorID: write.ActorID, Date: write.Date, Revision: write.Revision, Body: write.Body, Reflection: write.Reflection,
			ReflectionVersion: diary.ReflectionVersion, PostingKey: diary.PostingKey,
			Receipt: entry.CorrelationID, ReceiptRevision: fmt.Sprintf("%d", entry.Revision), UpdatedAt: entry.UpdatedAt.UTC(),
		})
	})
	if err != nil {
		return state, progress, fmt.Errorf("persist validated BOARD diary receipt: %w", err)
	}
	progress.DiaryReceipt, progress.DiaryReceiptRevision = acknowledged.Receipt, acknowledged.ReceiptRevision
	progress.DiaryReflectionVersion = acknowledged.ReflectionVersion
	progress.EffectCompleted = true
	return r.saveProgress(ctx, state, "diary_receipt_saved", progress)
}

func (r *agentRoutineRuntime) buildRoutineDiaryBody(ctx context.Context, state agentroutine.State) (string, error) {
	windowCtx, cancelWindow := r.withRoutineWindow(ctx, state.Pending, state)
	body, err := r.buildDiaryBody(windowCtx, state.Pending.ActorID, state.Pending.Date)
	windowErr := windowCtx.Err()
	cancelWindow()
	if err != nil && errors.Is(windowErr, context.DeadlineExceeded) {
		return "", errors.Join(err, context.DeadlineExceeded)
	}
	return body, err
}

func (r *agentRoutineRuntime) buildDiaryBody(ctx context.Context, actorID, date string) (string, error) {
	routineFacts, err := r.store.ListFacts(ctx, actorID, date)
	if err != nil {
		return "", err
	}
	workFacts, err := collectRoutineWorkFacts(ctx, r.tasks, r.journal, actorID, r.ownerID, date)
	if err != nil {
		return "", err
	}
	gameFacts, err := r.collectRoutineGameFacts(ctx, actorID, date)
	if err != nil {
		return "", err
	}
	worldFacts, err := r.collectRoutineWorldFacts(ctx, actorID, date)
	if err != nil {
		return "", err
	}
	facts := append(routineFacts, workFacts...)
	facts = append(facts, gameFacts...)
	facts = append(facts, worldFacts...)
	confirmed := make([]agentroutine.Activity, 0, len(facts))
	for _, fact := range facts {
		if fact.ActorID == actorID && fact.Date == date && fact.Confirmed && fact.Kind != agentroutine.ActivityDiary && strings.TrimSpace(fact.Summary) != "" {
			confirmed = append(confirmed, fact)
		}
	}
	body := renderRoutineDiary(date, confirmed, r.location())
	if len(body) > agentRoutineDiaryBodyMax {
		return "", fmt.Errorf("confirmed daily life summary exceeds the %d-byte BOARD diary body limit; refusing incomplete diary", agentRoutineDiaryBodyMax)
	}
	return body, nil
}

func routineDiaryActivitySummary(fact agentroutine.Activity) string {
	summary := truncateRoutineRunes(strings.TrimSpace(fact.Summary), 1200)
	if fact.Source != "routine_media_playback" {
		return summary
	}
	receipt, valid := validatedRoutineMediaFactReference(fact)
	if !valid {
		return summary + "（再生範囲は確認できません）"
	}
	return fmt.Sprintf("%s（再生範囲 %s〜%s）", summary, routineMediaOffsetLabel(receipt.StartMS), routineMediaOffsetLabel(receipt.EndMS))
}

func routineMediaOffsetLabel(milliseconds int64) string {
	return fmt.Sprintf("%02d:%02d:%02d.%03d", milliseconds/3_600_000, (milliseconds/60_000)%60,
		(milliseconds/1000)%60, milliseconds%1000)
}

func routineDiaryReflectionPrompt(body string) string {
	const prefix = "昨日の記録を読んだ今の胸の内だけを、あなた自身の日記として一人称で書いてください。あなたに設定された性格・口調・価値観を前面に出し、記録を読んだ今の感情、迷い、本音、願いを自然な2〜3段落、200〜400文字程度で綴ってください。出来事の時系列や要約は本文にあるので、感想では再説明・再現しないでください。日時、過去の具体的な動作、部屋や風景・音、他者や会話、作品の場面を記録外から補わないでください。「今思う」「気になる」「次はこうしたい」など、振り返る今の内省として書いてください。感情の例を義務にせず、本人に合うものを選んでください。キャラクター設定を作り足したり、他者の内心を断定したりしないでください。出力は感想本文のみとし、指示や実装の説明は含めないでください。本文:\n"
	if len(prefix)+len(body) <= agentRoutineReflectionMax {
		return prefix + body
	}
	const marker = "\n（本文が長いため先頭と末尾の一部を示します。中略した事実を推測せず、表示された記録だけを踏まえてください。）\n"
	available := agentRoutineReflectionMax - len(prefix) - len(marker)
	headLimit, tailLimit := available/2, available-available/2
	headEnd := strings.LastIndexByte(body[:min(headLimit, len(body))], '\n')
	if headEnd >= 0 {
		headEnd++
	}
	tailStart := len(body) - tailLimit
	if tailStart < 0 {
		tailStart = 0
	}
	if nextLine := strings.IndexByte(body[tailStart:], '\n'); nextLine >= 0 {
		tailStart += nextLine + 1
	}
	if headEnd == 0 {
		headEnd = diaryUTF8PrefixEnd(body, headLimit)
	}
	if tailStart >= len(body) {
		tailStart = diaryUTF8SuffixStart(body, tailLimit)
	}
	return prefix + body[:headEnd] + marker + body[tailStart:]
}

func diaryUTF8PrefixEnd(value string, limit int) int {
	if limit >= len(value) {
		return len(value)
	}
	for limit > 0 && value[limit]&0xc0 == 0x80 {
		limit--
	}
	return limit
}

func diaryUTF8SuffixStart(value string, limit int) int {
	start := len(value) - limit
	if start < 0 {
		return 0
	}
	for start < len(value) && value[start]&0xc0 == 0x80 {
		start++
	}
	return start
}

func (r *agentRoutineRuntime) recordRoutineFacts(ctx context.Context, intent agentroutine.Intent, progress routineProgress, completedAt time.Time) error {
	if intent.Kind == agentroutine.ActivityHobby &&
		(progress.Media != nil || (r.worldLife != nil && routineWorldHomeHobby(intent.ActorID, intent.Label))) {
		return nil // Media receipts and committed WORLD lifecycle events own these activity facts.
	}
	var kind agentroutine.ActivityKind
	summary := ""
	switch intent.Kind {
	case agentroutine.ActivityMorningChat:
		kind = agentroutine.ActivityMorningChat
		summary = "朝に短いテキスト会話をしました。"
	case agentroutine.ActivityHobby:
		kind = agentroutine.ActivityHobby
		topic := routineHobbyTopic(intent.ActorID, intent.Label)
		summary = fmt.Sprintf("%sに関する公開情報を読み、個人用の創作メモを作成しました。", topic)
	case agentroutine.ActivityRelax:
		if progress.World == nil || progress.World.RelaxRoomID == "" || progress.World.RelaxObservedAt.IsZero() || r.cfg == nil {
			return nil
		}
		roomAllowed := r.cfg.Heartbeat.Routine.PrivateRooms[intent.ActorID] == progress.World.RelaxRoomID
		for _, sharedRoom := range r.cfg.Heartbeat.Routine.SharedRooms {
			roomAllowed = roomAllowed || sharedRoom == progress.World.RelaxRoomID
		}
		if !roomAllowed {
			return nil
		}
		kind = agentroutine.ActivityRelax
		completedAt = progress.World.RelaxObservedAt
		summary = fmt.Sprintf("%sで静かに過ごしました。", routineWorldRoomDiaryLabel(progress.World.RelaxRoomID))
	case agentroutine.ActivityDiary:
		kind = agentroutine.ActivityDiary
		summary = "日記の改訂版をBOARDへ投稿しました。"
	default:
		return nil // Logical sleep/wake gates and unexecuted relaxation are not physical activity facts.
	}
	date := completedAt.In(r.location()).Format("2006-01-02")
	if date != intent.Date {
		// The activity timestamp determines its JST day, even if the step crossed midnight.
		intent.Date = date
	}
	if intent.Kind == agentroutine.ActivityMorningChat {
		transcript := make([]map[string]string, 0, len(progress.Actors))
		for _, actor := range progress.Actors {
			transcript = append(transcript, map[string]string{"actor_id": actor.ActorID, "text": actor.Output})
		}
		privateTranscript, err := json.Marshal(transcript)
		if err != nil {
			return err
		}
		for _, participant := range intent.Participants {
			fact := agentroutine.Activity{
				ActorID: participant, Date: date, Key: intent.ID + ":conversation", Kind: kind,
				At: completedAt.UTC(), Source: agentRoutineModuleID, SourceID: intent.ID, Confirmed: true, Summary: summary, Reference: string(privateTranscript),
			}
			if _, err := routinePersist(ctx, func(persistCtx context.Context) (agentroutine.Activity, error) {
				return r.store.SaveFact(persistCtx, fact)
			}); err != nil {
				return err
			}
		}
	}
	fact := agentroutine.Activity{
		ActorID: intent.ActorID, Date: date, Key: intent.ID + ":" + string(kind), Kind: kind,
		At: completedAt.UTC(), Source: agentRoutineModuleID, SourceID: intent.ID, Confirmed: true, Summary: summary,
	}
	if intent.Kind == agentroutine.ActivityMorningChat {
		transcript := make([]map[string]string, 0, len(progress.Actors))
		for _, actor := range progress.Actors {
			transcript = append(transcript, map[string]string{"actor_id": actor.ActorID, "text": actor.Output})
		}
		privateTranscript, err := json.Marshal(transcript)
		if err != nil {
			return err
		}
		fact.Reference = string(privateTranscript)
	}
	if intent.Kind == agentroutine.ActivityHobby {
		artifact := struct {
			Label   string `json:"label"`
			Sources string `json:"sources"`
			Note    string `json:"note"`
		}{Label: intent.Label, Sources: progress.SearchResult, Note: progress.HobbyText}
		privateArtifact, err := json.Marshal(artifact)
		if err != nil {
			return err
		}
		fact.Reference = string(privateArtifact)
	}
	_, err := routinePersist(ctx, func(persistCtx context.Context) (agentroutine.Activity, error) {
		return r.store.SaveFact(persistCtx, fact)
	})
	return err
}

func routineHobbyTopic(actorID, label string) string {
	topics := map[string]map[string]string{
		"mio":    {"fashion": "ファッション", "video_creativity": "ショート動画の表現"},
		"shiro":  {"film_research": "映画の表現", "fitness_research": "運動科学"},
		"kuro":   {"otaku_culture": "オタクカルチャー", "creative_mirror_ideas": "鏡を題材にした創作"},
		"midori": {"reading": "BL読書", "manga_culture": "漫画文化", "music_culture": "音楽文化", "bl_story_ideas": "BL物語の創作"},
	}
	if topic := topics[actorID][label]; topic != "" {
		return topic
	}
	return "趣味のアイデア"
}

func (r *agentRoutineRuntime) advanceDiaryDate(ctx context.Context, actorID, diaryDate string) (agentroutine.State, error) {
	state, err := r.store.Load(ctx, actorID)
	if err != nil {
		return agentroutine.State{}, err
	}
	day, err := time.ParseInLocation("2006-01-02", diaryDate, r.location())
	if err != nil {
		return agentroutine.State{}, err
	}
	nextDate := day.AddDate(0, 0, 1).Format("2006-01-02")
	if state.NextDiaryDate == "" || state.NextDiaryDate < nextDate {
		state.NextDiaryDate = nextDate
	}
	return routinePersist(ctx, func(persistCtx context.Context) (agentroutine.State, error) {
		return r.store.Save(persistCtx, state, state.Revision)
	})
}

func (r *agentRoutineRuntime) completeRuns(ctx context.Context, prepared []routinePreparedRun, summary string) error {
	for _, item := range prepared {
		if item.run.Status == domaintask.RunStatusSucceeded {
			continue
		}
		if _, err := r.tasks.CompleteRun(ctx, item.task.TaskID, item.run.RunID, item.task.Assignee, domaintask.StatusSucceeded, summary, ""); err != nil {
			return fmt.Errorf("complete canonical routine Task/Run: %w", err)
		}
	}
	return nil
}

func (r *agentRoutineRuntime) pauseRuns(ctx context.Context, prepared []routinePreparedRun, reason string) error {
	var firstErr error
	for _, item := range prepared {
		if item.run.Status != domaintask.RunStatusRunning {
			continue
		}
		if err := routinePersistErr(ctx, func(persistCtx context.Context) error {
			_, completeErr := r.tasks.CompleteRun(persistCtx, item.task.TaskID, item.run.RunID, item.task.Assignee,
				domaintask.StatusWaiting, "CORE agent routine paused", reason)
			if completeErr != nil {
				return completeErr
			}
			return r.handoffPausedRoutineTask(persistCtx, item.task)
		}); err != nil && firstErr == nil {
			firstErr = errors.Join(taskmanager.ErrStartedRunNotClosed, fmt.Errorf("pause exact routine Run %s for Task %s: %w", item.run.RunID, item.task.TaskID, err))
		}
	}
	return firstErr
}

func (r *agentRoutineRuntime) handoffPausedRoutineTask(ctx context.Context, task domaintask.Task) error {
	if r == nil || r.tasks == nil || task.TaskID == "" || task.Assignee == "" {
		return errors.New("paused routine Task has no canonical current-activity owner binding")
	}
	snapshots, err := r.tasks.SnapshotCurrentActivities(ctx, []string{task.Assignee})
	if err != nil {
		return err
	}
	current, found := snapshots[task.Assignee]
	if !found || current.Task.TaskID != task.TaskID || current.Task.Activity == nil || !current.Participant.IsCurrent {
		return domaintask.ErrCurrentActivityConflict
	}
	draft, activity := domaintask.NewLocalReadingActivity(task.Assignee, modulecore.NewTaskID())
	draft.OwnerID = r.ownerID
	_, err = r.tasks.TransitionCurrentActivity(ctx, task.Assignee, task.TaskID, current.Participant.Revision, draft, activity)
	return err
}

func (r *agentRoutineRuntime) pausePersistedRoutineRuns(
	ctx context.Context,
	intent *agentroutine.Intent,
	progress routineProgress,
	reason string,
) error {
	if intent == nil {
		return nil
	}
	allowedActors := map[string]struct{}{intent.ActorID: {}}
	if intent.Kind == agentroutine.ActivityMorningChat {
		for _, participant := range intent.Participants {
			allowedActors[participant] = struct{}{}
		}
	}
	var prepared []routinePreparedRun
	for index, actor := range progress.Actors {
		if actor.RunID == "" {
			continue
		}
		if _, allowed := allowedActors[actor.ActorID]; !allowed ||
			(actor.ActorID == intent.ActorID && intent.TaskID != "" && actor.TaskID != modulecore.TaskID(intent.TaskID)) {
			return errors.New("persisted routine Run does not belong to an actor and Task in the exact pending intent")
		}
		if r.tasks == nil || actor.TaskID == "" || actor.ActorID == "" {
			return errors.New("persisted routine Run has no exact TaskManager or actor binding")
		}
		task, err := r.tasks.Get(ctx, actor.TaskID)
		if err != nil {
			return fmt.Errorf("read persisted routine Task %s before pausing: %w", actor.TaskID, err)
		}
		if task.TaskID != actor.TaskID || task.OwnerID != r.ownerID || task.ModuleID != agentRoutineModuleID ||
			task.Assignee != actor.ActorID || task.Route != domaintask.RouteCHAT {
			return errors.New("persisted routine Task does not match its exact owner, module, actor, and route")
		}
		runs, err := r.tasks.ListRuns(ctx, domaintask.RunFilter{TaskID: actor.TaskID})
		if err != nil {
			return fmt.Errorf("list persisted routine Runs for Task %s before pausing: %w", actor.TaskID, err)
		}
		var exact *domaintask.Run
		for runIndex := range runs {
			if runs[runIndex].RunID == actor.RunID {
				exact = &runs[runIndex]
				break
			}
		}
		if exact == nil || exact.TaskID != actor.TaskID || exact.Assignee != actor.ActorID || exact.Validate() != nil {
			return errors.New("persisted routine Run does not match its exact Task and actor checkpoint")
		}
		if exact.Status != domaintask.RunStatusRunning {
			continue
		}
		if task.Status != domaintask.StatusRunning {
			return errors.New("persisted routine Run is running while its exact Task is not running")
		}
		prepared = append(prepared, routinePreparedRun{progressIndex: index, task: task, run: *exact})
	}
	return r.pauseRuns(ctx, prepared, reason)
}

func (r *agentRoutineRuntime) deferIntent(ctx context.Context, state agentroutine.State, progress routineProgress, cause error) error {
	if cause == nil {
		cause = errors.New("routine intent deferred without a cause")
	}
	if state.Pending == nil {
		return cause
	}
	prepared := make([]routinePreparedRun, 0, len(progress.Actors))
	for index, actor := range progress.Actors {
		task, err := routinePersist(ctx, func(persistCtx context.Context) (domaintask.Task, error) {
			return r.tasks.Get(persistCtx, actor.TaskID)
		})
		if err != nil {
			continue
		}
		runs, err := routinePersist(ctx, func(persistCtx context.Context) ([]domaintask.Run, error) {
			return r.tasks.ListRuns(persistCtx, domaintask.RunFilter{TaskID: actor.TaskID})
		})
		if err != nil || len(runs) == 0 {
			continue
		}
		latest := runs[len(runs)-1]
		prepared = append(prepared, routinePreparedRun{progressIndex: index, task: task, run: latest})
	}
	reason := cause.Error()
	pauseErr := r.pauseRuns(ctx, prepared, reason)
	state, err := routinePersist(ctx, func(persistCtx context.Context) (agentroutine.State, error) {
		return r.store.Load(persistCtx, state.ActorID)
	})
	if err != nil || state.Pending == nil {
		return errors.Join(cause, err, pauseErr)
	}
	retryDelay := agentRoutineRetryDelay
	if errors.Is(cause, taskmanager.ErrParallelLimit) &&
		!errors.Is(cause, taskmanager.ErrStartedRunNotClosed) &&
		!errors.Is(pauseErr, taskmanager.ErrStartedRunNotClosed) {
		retryDelay = agentheartbeat.Interval
	}
	state.Pending.RetryAfter = r.now().Add(retryDelay)
	_, saveErr := routinePersist(ctx, func(persistCtx context.Context) (agentroutine.State, error) {
		return r.store.Save(persistCtx, state, state.Revision)
	})
	if saveErr != nil {
		return errors.Join(cause, saveErr, pauseErr)
	}
	deferredErr := fmt.Errorf("routine intent deferred until its retry window: %w", cause)
	return errors.Join(deferredErr, pauseErr)
}

func (r *agentRoutineRuntime) cancelStaleIntent(ctx context.Context, state agentroutine.State) error {
	return r.cancelStaleIntentWithCooldown(ctx, state, r.now().Add(30*time.Minute))
}

func (r *agentRoutineRuntime) cancelStaleIntentWithCooldown(ctx context.Context, state agentroutine.State, cooldownUntil time.Time) error {
	if state.Pending == nil {
		return nil
	}
	progress, err := decodeRoutineProgress(state.Pending.Output)
	if err != nil {
		return err
	}
	for _, actor := range progress.Actors {
		task, getErr := routinePersist(ctx, func(persistCtx context.Context) (domaintask.Task, error) {
			return r.tasks.Get(persistCtx, actor.TaskID)
		})
		if errors.Is(getErr, domaintask.ErrNotFound) {
			continue
		}
		if getErr != nil {
			return fmt.Errorf("read stale routine Task %s: %w", actor.TaskID, getErr)
		}
		runs, listErr := routinePersist(ctx, func(persistCtx context.Context) ([]domaintask.Run, error) {
			return r.tasks.ListRuns(persistCtx, domaintask.RunFilter{TaskID: actor.TaskID})
		})
		if listErr != nil {
			return fmt.Errorf("list stale routine Runs for Task %s: %w", actor.TaskID, listErr)
		}
		if task.TaskID != actor.TaskID || task.OwnerID != r.ownerID || task.ModuleID != agentRoutineModuleID ||
			task.Assignee != actor.ActorID || task.Route != domaintask.RouteCHAT {
			return fmt.Errorf("stale routine Task %s does not match its exact owner/module/assignee/route", actor.TaskID)
		}
		if task.Status == domaintask.StatusSucceeded || domaintask.IsTerminal(task.Status) {
			continue // Preserve all terminal Task outcomes, especially successes.
		}
		if len(runs) == 0 {
			if err := routinePersistErr(ctx, func(persistCtx context.Context) error {
				_, cancelErr := r.tasks.Cancel(persistCtx, task.TaskID, "Routine activity window expired")
				return cancelErr
			}); err != nil {
				return fmt.Errorf("cancel stale routine Task without a Run: %w", err)
			}
			continue
		}
		latest := runs[len(runs)-1]
		if latest.TaskID != task.TaskID || latest.Assignee != actor.ActorID || latest.Validate() != nil {
			return fmt.Errorf("latest stale routine Run for Task %s has mismatched ownership or invalid data", actor.TaskID)
		}
		if latest.Status == domaintask.RunStatusSucceeded || latest.Status == domaintask.RunStatusFailed || latest.Status == domaintask.RunStatusCancelled {
			continue // Do not rewrite a terminal Run.
		}
		if latest.Status == domaintask.RunStatusRunning {
			if task.Status != domaintask.StatusRunning {
				return fmt.Errorf("stale routine Run %s is running while Task status is %s", latest.RunID, task.Status)
			}
			_, recovered, recoverErr := r.tasks.RecoverRunAfterProcessRestart(ctx, task.TaskID, latest.RunID, actor.ActorID,
				domaintask.StatusCancelled, "Routine activity window expired", "fresh WORLD/window confirmation is no longer available")
			if recoverErr != nil {
				return fmt.Errorf("recover expired routine Run after process restart: %w", recoverErr)
			}
			if recovered {
				continue
			}
			if err := routinePersistErr(ctx, func(persistCtx context.Context) error {
				_, completeErr := r.tasks.CompleteRun(persistCtx, task.TaskID, latest.RunID,
					actor.ActorID, domaintask.StatusCancelled, "Routine activity window expired", "fresh WORLD/window confirmation is no longer available")
				return completeErr
			}); err != nil {
				return fmt.Errorf("cancel expired routine Run: %w", err)
			}
			continue
		}
		if err := routinePersistErr(ctx, func(persistCtx context.Context) error {
			_, cancelErr := r.tasks.Cancel(persistCtx, task.TaskID, "Routine activity window expired")
			return cancelErr
		}); err != nil {
			return fmt.Errorf("cancel stale waiting routine Task: %w", err)
		}
	}
	state, err = routinePersist(ctx, func(persistCtx context.Context) (agentroutine.State, error) {
		return r.store.Load(persistCtx, state.ActorID)
	})
	if err != nil {
		return err
	}
	if state.Pending == nil {
		return nil // Another exact completion already closed this actor's intent.
	}
	actorID, intentID, revision := state.ActorID, state.Pending.ID, state.Revision
	_, err = routinePersist(ctx, func(persistCtx context.Context) (agentroutine.State, error) {
		return r.store.FinishIntent(persistCtx, actorID, intentID, revision, cooldownUntil)
	})
	return err
}

func (r *agentRoutineRuntime) boardClient(actorID string) *boardcommunication.Client {
	if r == nil || r.cfg == nil || r.deps == nil || r.deps.boardCommunicationActorBoots == nil {
		return nil
	}
	boot := r.deps.boardCommunicationActorBoots[actorID]
	if boot == nil {
		return nil
	}
	composition := boot.currentComposition()
	if composition == nil || composition.boardClient == nil {
		return nil
	}
	return composition.boardClient
}

func routineCooldown(kind agentroutine.ActivityKind) time.Duration {
	switch kind {
	case agentroutine.ActivitySleep, agentroutine.ActivityWake, agentroutine.ActivityDiary:
		return 0
	case agentroutine.ActivityMorningChat:
		return 15 * time.Minute
	case agentroutine.ActivityHobby:
		return 30 * time.Minute
	case agentroutine.ActivityRelax:
		return 45 * time.Minute
	default:
		return 45 * time.Minute
	}
}

func (r *agentRoutineRuntime) diaryAmendmentWindow(now time.Time) bool {
	hour := now.In(r.location()).Hour()
	return hour >= 9 && hour < 22
}

func (r *agentRoutineRuntime) checkDiaryAmendment(ctx context.Context, actorID, date string) (bool, error) {
	if r.boardClient(actorID) == nil {
		return false, nil
	}
	key := actorID
	now := r.now()
	r.amendmentMu.Lock()
	if r.lastAmendmentCheck == nil {
		r.lastAmendmentCheck = make(map[string]time.Time)
	}
	if last := r.lastAmendmentCheck[key]; !last.IsZero() && now.Sub(last) >= 0 && now.Sub(last) < 30*time.Minute {
		r.amendmentMu.Unlock()
		return false, nil
	}
	r.lastAmendmentCheck[key] = now
	r.amendmentMu.Unlock()
	changed, err := r.readDiaryAmendment(ctx, actorID, date)
	if err != nil {
		r.amendmentMu.Lock()
		r.lastAmendmentCheck[key] = now.Add(-29 * time.Minute)
		r.amendmentMu.Unlock()
	} else if changed {
		r.amendmentMu.Lock()
		delete(r.lastAmendmentCheck, key)
		r.amendmentMu.Unlock()
	}
	return changed, err
}

func (r *agentRoutineRuntime) readDiaryAmendment(ctx context.Context, actorID, date string) (bool, error) {
	if r.boardClient(actorID) == nil || !r.diaryAmendmentWindow(r.now()) ||
		date != r.now().In(r.location()).AddDate(0, 0, -1).Format("2006-01-02") {
		return false, nil
	}
	readCtx, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
	defer cancel()
	diary, err := r.store.GetDiary(readCtx, actorID, date)
	if errors.Is(err, agentroutine.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if diary.Receipt == "" {
		return false, nil
	}
	if diary.ReflectionVersion != agentRoutineDiaryReflectionVersion {
		return true, nil
	}
	if routineDiaryIsLegacyFormat(date, diary.Body) {
		return true, nil
	}
	latestBody, err := r.buildDiaryBody(readCtx, actorID, date)
	if err != nil {
		return false, err
	}
	return latestBody != diary.Body, nil
}

func (r *agentRoutineRuntime) withRoutineWindow(ctx context.Context, intent *agentroutine.Intent, state agentroutine.State) (context.Context, context.CancelFunc) {
	now := r.now().In(r.location())
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, r.location())
	var deadline time.Time
	if intent != nil && (intent.Kind == agentroutine.ActivityDiary || now.Hour() < 2 ||
		((intent.Kind == agentroutine.ActivityHobby || intent.Kind == agentroutine.ActivityRelax) && now.Hour() >= 22)) {
		sleepDate := day
		if now.Hour() >= 22 {
			sleepDate = day.AddDate(0, 0, 1)
		}
		sleepAt := state.PlannedSleep.In(r.location())
		if sleepAt.IsZero() || sleepAt.Format("2006-01-02") != sleepDate.Format("2006-01-02") || sleepAt.Hour() >= 2 {
			if scheduled, _, err := agentroutine.ScheduleFor(intent.ActorID, sleepDate.Format("2006-01-02")); err == nil {
				sleepAt = scheduled.In(r.location())
			}
		}
		if !sleepAt.IsZero() && sleepAt.Hour() < 2 {
			if sleepAt.After(now) {
				deadline = sleepAt
			} else if now.Hour() < 2 {
				deadline = now
			}
		}
	}
	if intent != nil {
		switch {
		case !deadline.IsZero():
			// The planned sleep entry is the earlier boundary in the 00:00-02:00 window.
		case intent.Kind == agentroutine.ActivityMorningChat:
			deadline = day.Add(9 * time.Hour)
		case intent.Kind == agentroutine.ActivityHobby:
			hour := now.Hour()
			if hour >= 22 {
				sleepDate := day.AddDate(0, 0, 1).Format("2006-01-02")
				if sleepAt, _, err := agentroutine.ScheduleFor(intent.ActorID, sleepDate); err == nil {
					deadline = sleepAt
				}
			} else if hour < 6 {
				if !state.PlannedWake.IsZero() && !state.PlannedWake.After(now) {
					deadline = day.Add(9 * time.Hour)
				} else {
					deadline = day.Add(6 * time.Hour)
				}
			} else if hour < 9 {
				deadline = day.Add(9 * time.Hour)
			}
		}
	}
	if deadline.IsZero() {
		return context.WithCancel(ctx)
	}
	return context.WithDeadline(ctx, time.Now().Add(deadline.Sub(now)))
}
