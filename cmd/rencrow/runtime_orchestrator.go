package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/config"
	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/modulebridge"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/agentheartbeat"
	appnewsbrief "github.com/Nyukimin/RenCrow_CORE/internal/application/newsbrief"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/orchestrator"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/service"
	domainagent "github.com/Nyukimin/RenCrow_CORE/internal/domain/agent"
	domainai "github.com/Nyukimin/RenCrow_CORE/internal/domain/aiworkflow"
	capdomain "github.com/Nyukimin/RenCrow_CORE/internal/domain/capability"
	domainsession "github.com/Nyukimin/RenCrow_CORE/internal/domain/session"
	domainsuperagent "github.com/Nyukimin/RenCrow_CORE/internal/domain/superagent"
	domaintask "github.com/Nyukimin/RenCrow_CORE/internal/domain/task"
	logginginfra "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/logging"
	"github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/userhome"
)

func buildOrchestratorRuntime(
	cfg *config.Config,
	deps *Dependencies,
	sessionRepo orchestrator.SessionRepository,
	agents agentRuntime,
	llmRuntime llmRuntimeProviders,
	workerExecutionService service.WorkerExecutionService,
	nodeCaps capdomain.NodeCapabilities,
	centralMemory *domainsession.CentralMemory,
	ttsBridge orchestrator.TTSBridge,
	vtuberBridge orchestrator.VTuberBridge,
	bridges viewerBridgeFactories,
	verificationRuntime verificationRuntime,
	selectedChatL1Owner any,
) {
	deps.viewerSpeechCancel = bridges.SpeechCancel
	deps.viewerSpeechProgress = bridges.SpeechProgress
	deps.responseFirst = nil
	if cfg != nil && strings.EqualFold(strings.TrimSpace(cfg.ConversationRuntime.Version), "v2") {
		store, storeOK := deps.canonicalEventStore.(responseFirstJournalStore)
		_, projectionL1OK := selectedChatL1Owner.(responseFirstCanonicalProjectionL1)
		if !storeOK || !projectionL1OK || agents.Mio == nil || llmRuntime.Conversation == nil || deps.eventRelay == nil || deps.taskManager == nil {
			log.Printf("response-first Viewer v2 unavailable: canonical EventStore, selected Chat L1 projection owner, Mio, conversation provider, event relay, and TaskManager are required")
		} else {
			readbackProviders := make(map[string]domainagent.ConversationGenerationProvider, len(responseFirstReadbackAssigneeOrder))
			for _, assignee := range responseFirstReadbackAssigneeOrder {
				if provider := llmRuntime.Readback[assignee]; provider != nil {
					readbackProviders[assignee] = responseFirstConversationProvider{provider: provider, name: assignee}
				}
			}
			readbackWiring := responseFirstReadbackWiringFor(cfg, readbackProviders)
			responseFirst, runtimeErr := newResponseFirstConversationRuntimeWithProjection(
				store, agents.Mio, responseFirstConversationProvider{provider: llmRuntime.Conversation},
				deps.eventRelay, conversationRuntimeUserID(cfg), selectedChatL1Owner, readbackWiring,
			)
			if runtimeErr == nil {
				reservationReader, ok := sessionRepo.(responseFirstReservationReader)
				if !ok {
					runtimeErr = fmt.Errorf("response-first v2 session reservation owner is unavailable")
				} else {
					responseFirst.reservations = reservationReader
				}
			}
			if runtimeErr == nil {
				runtimeErr = responseFirst.configureTaskReport(
					deps.taskManager, responseFirstAssigneeIDs(readbackWiring.Assignees), agents.Shiro, agents.Wild,
				)
			}
			if runtimeErr == nil {
				responseFirst.processing, runtimeErr = newResponseFirstV2ProcessingFromEnvironment()
			}
			if runtimeErr != nil {
				log.Printf("response-first Viewer v2 unavailable: %v", runtimeErr)
			} else {
				deps.responseFirst = responseFirst
				responseFirst.heartbeatDelegation = cfg.Heartbeat.AgentSchedulerEnabled
				if responseFirst.processing != nil {
					responseFirst.processing.backgroundDrainStop = responseFirst.startResponseFirstDrainWithStatus()
				}
				previousStop := deps.conversationBackgroundStop
				deps.conversationBackgroundStop = func() {
					responseFirst.stopV2Foreground()
					if previousStop != nil {
						previousStop()
					}
				}
				log.Printf("response-first Viewer v2 enabled; delegation readback dispatcher=%t", responseFirst.dispatcher != nil)
			}
		}
	}
	newsCollector := appnewsbrief.NewToolCollectorWithProvider(agents.WorkerTools, configuredNewsSearchProvider(cfg))
	visionAnalyzer, visionOptions, err := buildVisionRuntime(cfg, deps.taskManager, deps.actionManager, deps.transportManager)
	if err != nil {
		log.Fatalf("Failed to configure RenCrow_Vision: %v", err)
	}
	if deps.bookReading != nil {
		deps.bookReading.vision = visionAnalyzer
	}
	if cfg.Distributed.Enabled {
		log.Println("=== v4 Distributed Mode ===")
		deps.buildDistributedMode(
			cfg,
			sessionRepo,
			agents.Mio,
			agents.Shiro,
			agents.Heavy,
			agents.Wild,
			llmRuntime.Coder1,
			llmRuntime.Coder2,
			llmRuntime.Coder3,
			llmRuntime.Coder4,
			workerExecutionService,
			centralMemory,
			ttsBridge,
			vtuberBridge,
			nodeCaps,
		)
		deps.distOrch.SetMusicWorkflowRouting(cfg.Music.ActorID, deps.musicGenerationReady, deps.musicRemixReady, deps.musicControlReady, agents.WorkerToolLoopReady)
		deps.distOrch.SetVisionAnalyzer(visionAnalyzer, visionOptions)
		deps.distOrch.SetDurableStoreWorkflow(deps.durableStoreWorkflow)
		deps.distOrch.SetShiroChatAgent(agents.ShiroChat)
		if deps.dailyNewsBriefReader != nil {
			deps.distOrch.SetDailyNewsBriefReader(deps.dailyNewsBriefReader)
			log.Printf("DailyNewsBrief reader integrated with DistributedOrchestrator")
		}
		if newsCollector != nil {
			deps.distOrch.SetDailyNewsBriefCollector(newsCollector)
			log.Printf("LiveNewsSearch collector integrated with DistributedOrchestrator via Worker tools")
		}
		deps.moduleChatService = modulebridge.NewRuntimeChatService(deps.distOrch, agents.Mio)
		deps.viewerSend = bridges.ViewerSendFromOrch(deps.distOrch)
		deps.viewerConversationEventsV2 = bridges.V2ConversationEvents
		deps.repairRunner = newAsyncRepairTaskRunner(deps.distOrch, deps.eventRelay)
		deps.entryHandler = bridges.EntryFromOrch(deps.distOrch)
		deps.chromeBridge, deps.chromeBridgeStatus, deps.chromeBridgeEvents = bridges.ChromeBridgeFromOrch(deps.distOrch)
		privateTaskRunner := newPrivateTaskRunQueueRunner(deps.taskManager, cfg.LocalAgentOps.UserID, agents.Mio, agents.ShiroChat, agents.Wild, deps.privateTextWorkers)
		configureAgentHeartbeatScheduler(cfg, deps, agentRoutineWorkers(agents.Mio, agents.ShiroChat, agents.Wild, deps.privateTextWorkers), agents.WorkerTools, privateTaskRunner)
		deps.agentRunQueue = startSuperAgentRunQueueScheduler(cfg, deps.superAgentStore, deps.distOrch, deps.taskManager, newBackgroundJobFailureReporter(deps.eventRelay), deps.gameTaskAdmission, privateTaskRunner)
		return
	}

	log.Println("=== v3 Local Mode ===")
	nativeCoding, err := buildNativeCodingRuntime(cfg, deps.actionManager, deps.taskManager)
	if err != nil {
		log.Fatalf("Failed to configure the shiro_native_coding_v1 profile: %v", err)
	}
	orch := orchestrator.NewMessageOrchestrator(
		sessionRepo,
		agents.Mio,
		agents.Shiro,
		llmRuntime.Coder1,
		llmRuntime.Coder2,
		llmRuntime.Coder3,
		llmRuntime.Coder4,
		workerExecutionService,
	)
	orch.SetMusicWorkflowRouting(cfg.Music.ActorID, deps.musicGenerationReady, deps.musicRemixReady, deps.musicControlReady, agents.WorkerToolLoopReady)
	orch.SetMioRetrievalPort(deps.mioRetrieval)
	orch.SetVisionAnalyzer(visionAnalyzer, visionOptions)
	orch.SetDurableStoreWorkflow(deps.durableStoreWorkflow)
	orch.SetSpeechPlanEnabled(cfg.TTS.SpeechPlanEnabled)
	if nativeCoding != nil {
		// The profile is selected by configuration only: the same runtime is the
		// admission that selects new OPS turns and the delegate Shiro hands them to.
		agents.Shiro.WithNativeCodingDelegate(nativeCoding)
		orch.SetNativeCodingAdmission(nativeCoding)
		deps.nativeCoding = nativeCoding
		warmNativeCodingRuntime(nativeCoding)
		log.Println("Execution profile shiro_native_coding_v1 enabled: new OPS turns are delegated to RenCrow_Harness")
	}
	if coderCaps := buildCoderCapabilities(nodeCaps, cfg); coderCaps != nil {
		orch.SetCoderCapabilities(coderCaps)
		log.Printf("Coder capability metadata loaded (%d coders); CODE round-robins across enabled, probe-ready, idle local candidates and explicit CODE1-CODE4 routes pin a coder", len(coderCaps))
	}
	// 自己認識コンテキストをプロンプトに注入
	if cfg.SelfSourceDir != "" {
		injectSelfContext(cfg)
		log.Printf("Self-source context injected (SelfSourceDir=%s)", cfg.SelfSourceDir)
	}

	if cfg.Prompts != nil && cfg.Prompts.CoderLoop != "" {
		orch.SetCoderLoopPrompt(cfg.Prompts.CoderLoop)
		log.Printf("CoderLoop prompt loaded (%d bytes); all coder slots use multi-turn loop", len(cfg.Prompts.CoderLoop))
	}

	// セッション会話ターンロガー: ~/.rencrow/logs/sessions/ に記録
	if sessionLogDir, err := userhome.Join(".rencrow", "logs", "sessions"); err != nil {
		log.Printf("WARN: session turn logger disabled: %v", err)
	} else {
		orch.SetSessionTurnLogger(logginginfra.NewSessionLogWriter(sessionLogDir))
		log.Printf("Session turn logger initialized: %s", sessionLogDir)
	}
	orch.SetEventListener(deps.eventRelay)
	if deps.taskManager != nil {
		orch.SetTaskLifecycleManager(deps.taskManager)
		log.Println("Canonical Task lifecycle integrated with MessageOrchestrator")
	}
	if deps.reportStore != nil {
		orch.SetReportStore(deps.reportStore)
	}
	orch.SetMaxRepair(cfg.Worker.MaxRepair)
	orch.SetWildAgent(agents.Wild)
	orch.SetHeavyAgent(agents.Heavy)
	orch.SetShiroChatAgent(agents.ShiroChat)
	orch.SetHeavyWorkerPolicy(domainai.HeavyWorkerPolicy{
		Enabled:                 cfg.AIWorkflow.HeavyWorkerEnabled,
		RequireReason:           cfg.AIWorkflow.HeavyWorkerRequireReason,
		FileCountThreshold:      cfg.AIWorkflow.HeavyWorkerFileThreshold,
		SpecCountThreshold:      cfg.AIWorkflow.HeavyWorkerSpecThreshold,
		FailedAttemptsThreshold: cfg.AIWorkflow.HeavyWorkerRetryThreshold,
	})
	if deps.dciSearcher != nil {
		orch.SetDCISearcher(deps.dciSearcher)
		log.Println("DCI explicit trigger integrated with MessageOrchestrator")
	}
	if deps.recallTraceStore != nil {
		orch.SetRecallTraceStore(deps.recallTraceStore)
		log.Println("Recall trace store integrated with MessageOrchestrator")
	}
	if deps.skillBootstrap != nil {
		orch.SetSkillBootstrapRecorder(deps.skillBootstrap)
		log.Println("Skill bootstrap integrated with MessageOrchestrator routes")
	}
	if deps.coderProposalEvidence != nil {
		orch.SetCoderProposalEvidenceRecorder(deps.coderProposalEvidence)
		log.Println("Coder proposal evidence recorder integrated with MessageOrchestrator")
	}
	if deps.aiWorkflowStore != nil {
		orch.SetCanonicalEventRecorder(deps.aiWorkflowStore)
		orch.SetCommandRegistry(deps.aiWorkflowStore)
		log.Println("AI Workflow event recorder integrated with MessageOrchestrator")
	}
	if deps.superAgentStore != nil {
		orch.SetSuperAgentRuntimeRecorder(deps.superAgentStore)
		orch.SetSuperAgentRunController(deps.superAgentRunController)
		log.Println("SuperAgent runtime recorder integrated with MessageOrchestrator")
	}
	if deps.personaRuntimeStore != nil {
		orch.SetPersonaRuntimeRecorder(deps.personaRuntimeStore, deps.personaTriggerDefinitions)
		orch.SetPersonaCanonicalResponses(deps.personaCanonicalResponses)
		log.Printf("Persona runtime recorder integrated with MessageOrchestrator (%d trigger definitions, %d canonical responses)", len(deps.personaTriggerDefinitions), len(deps.personaCanonicalResponses))
	}
	orch.SetTTSBridge(ttsBridge)
	orch.SetVTuberBridge(vtuberBridge)
	if verificationRuntime.Pipeline != nil {
		orch.SetVerificationPipeline(verificationRuntime.Pipeline)
		log.Println("Verification pipeline integrated with MessageOrchestrator")
	}
	if deps.idleChatOrch != nil {
		orch.SetIdleNotifier(deps.idleChatOrch)
		log.Printf("IdleChat integrated with MessageOrchestrator")
	}
	if deps.dailyNewsBriefReader != nil {
		orch.SetDailyNewsBriefReader(deps.dailyNewsBriefReader)
		log.Printf("DailyNewsBrief reader integrated with MessageOrchestrator")
	}
	if newsCollector != nil {
		orch.SetDailyNewsBriefCollector(newsCollector)
		log.Printf("LiveNewsSearch collector integrated with MessageOrchestrator via Worker tools")
	}
	buildChannelRuntimeHandlers(cfg, deps, orch)
	deps.moduleChatService = modulebridge.NewRuntimeChatService(orch, agents.Mio)
	deps.viewerSend = bridges.ViewerSendFromOrch(orch)
	deps.viewerConversationEventsV2 = bridges.V2ConversationEvents
	deps.repairRunner = newAsyncRepairTaskRunner(orch, deps.eventRelay)
	deps.entryHandler = bridges.EntryFromOrch(orch)
	deps.chromeBridge, deps.chromeBridgeStatus, deps.chromeBridgeEvents = bridges.ChromeBridgeFromOrch(orch)
	deps.voiceDirectHandler = orch
	privateTaskRunner := newPrivateTaskRunQueueRunner(deps.taskManager, cfg.LocalAgentOps.UserID, agents.Mio, agents.ShiroChat, agents.Wild, deps.privateTextWorkers)
	configureAgentHeartbeatScheduler(cfg, deps, agentRoutineWorkers(agents.Mio, agents.ShiroChat, agents.Wild, deps.privateTextWorkers), agents.WorkerTools, privateTaskRunner)
	deps.agentRunQueue = startSuperAgentRunQueueScheduler(cfg, deps.superAgentStore, orch, deps.taskManager, newBackgroundJobFailureReporter(deps.eventRelay), deps.gameTaskAdmission, privateTaskRunner)
}

// Both stores supply assigned work. Their order within that rank follows the
// same priority and age policy as the actor's ordinary queue.
func delegatedWorkPrecedes(work agentheartbeat.Work, task domaintask.Task) bool {
	queued := agentheartbeat.Work{ID: string(task.TaskID), Priority: task.Priority, CreatedAt: task.CreatedAt}
	selected, _ := agentheartbeat.Select([]agentheartbeat.Work{work, queued})
	return selected.ID == work.ID
}

func configureAgentHeartbeatScheduler(cfg *config.Config, deps *Dependencies, routineWorkers map[string]privateTaskWorker, routineTools domainagent.ToolRunner, privateRunner ...*privateTaskRunQueueRunner) {
	if cfg == nil || deps == nil {
		return
	}
	deps.localAgentOpsOwnerID = strings.TrimSpace(cfg.LocalAgentOps.UserID)
	if cfg.Heartbeat.AgentSchedulerEnabled && deps.gameTaskAdmission == nil {
		sessions, err := newGameObserverSessionsHTTPClient(cfg.Games.ObserverURL)
		if err != nil {
			log.Printf("WARN: active GAMES session checks unavailable for GAME Tasks: %v", err)
		}
		deps.gameTaskAdmission = newGameTaskRuntimeAdmission(sessions, deps.taskManager)
	}
	var dailyActivities *agentRoutineRuntime
	if cfg.Heartbeat.AgentSchedulerEnabled && (cfg.Heartbeat.Routine.Enabled || cfg.Heartbeat.Routine.SystemJobs.AnyEnabled()) {
		runtime, err := newAgentRoutineRuntime(cfg, deps, routineWorkers, routineTools)
		if err != nil {
			log.Printf("WARN: agent routine runtime unavailable: %v", err)
		} else {
			deps.agentRoutine = runtime
			if cfg.Heartbeat.Routine.Enabled {
				dailyActivities = runtime
			}
		}
		log.Printf("agent routine configured daily=%t system_jobs=%t runtime_ready=%t", cfg.Heartbeat.Routine.Enabled, cfg.Heartbeat.Routine.SystemJobs.AnyEnabled(), deps.agentRoutine != nil)
	}
	if deps.taskManager != nil {
		var gameSessions gameObserverActiveSessionsReader
		if deps.gameTaskAdmission != nil {
			gameSessions = deps.gameTaskAdmission.sessions
		}
		if err := initializeAgentCurrentActivities(context.Background(), deps.taskManager, cfg.LocalAgentOps.UserID, dailyActivities, gameSessions); err != nil {
			log.Printf("WARN: canonical current activities unavailable: %v", err)
			return
		}
	}
	if deps.taskManager != nil && deps.gameTaskAdmission != nil {
		deps.activityReconcileSignal = make(chan string, len(agentHeartbeatActorIDs))
		deps.reconcileActorGameActivity = func(ctx context.Context, actorID string) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if !isAgentHeartbeatActor(actorID) {
				return fmt.Errorf("activity reconciliation actor %q is not registered", actorID)
			}
			select {
			case deps.activityReconcileSignal <- actorID:
			default:
				// A full bounded queue coalesces with the periodic all-actor pass.
			}
			return nil
		}
	}
	if deps.responseFirst != nil {
		deps.responseFirst.reconcileActorActivity = deps.reconcileActorGameActivity
	}
	if !cfg.Heartbeat.AgentSchedulerEnabled {
		return
	}
	var autonomous *autonomousTaskRuntime
	if len(privateRunner) > 0 && privateRunner[0] != nil {
		autonomous = newAutonomousTaskRuntime(cfg, deps, deps.agentRoutine)
		privateRunner[0].autonomous = autonomous
	}
	var reportMu sync.Mutex
	lastReported := make(map[string]string)
	report := func(actor, stage string, err error) {
		if err == nil {
			return
		}
		key := actor + "\x00" + stage
		message := err.Error()
		reportMu.Lock()
		if lastReported[key] == message {
			reportMu.Unlock()
			return
		}
		lastReported[key] = message
		reportMu.Unlock()
		log.Printf("agent heartbeat actor=%s stage=%s error=%v", actor, stage, err)
	}

	boardBatchActors := reviewedBoardThreadBatchActors(deps.boardCommunicationActorBoots, deps.boardThreadEngineWitness)
	var boardCapacityClient *liveGatewayOwnerClient
	boardCapacityApiKey := ""
	// Keep the existing serial source and avoid any new Gateway requests or
	// credentials access unless an explicitly reviewed engine witness exists.
	if len(boardBatchActors) > 0 && cfg.LLMGateway.LiveControlEnabled {
		if token, err := readAgentOpsToken(cfg.LocalAgentOps.AuthTokenFile); err == nil {
			boardCapacityClient, _ = newLiveGatewayOwnerClient(cfg, token, 400*time.Millisecond)
		}
		if cfg.LLMGateway.APIKeyEnv != "" {
			boardCapacityApiKey = strings.TrimSpace(os.Getenv(cfg.LLMGateway.APIKeyEnv))
		}
	}
	if boardCapacityClient == nil {
		boardBatchActors = nil
	}
	boardSource := func(ctx context.Context, actor string) (agentheartbeat.Work, bool, error) {
		boot := deps.boardCommunicationActorBoots[actor]
		if boot == nil {
			if cfg.Heartbeat.Routine.Enabled && cfg.BoardCommunication.Enabled {
				return agentheartbeat.Work{}, false, ErrBoardCommunicationCompositionUnavailable
			}
			return agentheartbeat.Work{}, false, nil
		}
		composition, err := boot.ensureComposition(ctx)
		if err != nil {
			return agentheartbeat.Work{}, false, err
		}
		if boardBatchActors[actor] && boardCapacityClient != nil {
			return composition.planOwnerBoardThreadWork(ctx, actor, deps.agentHeartbeat, boardCapacityClient, boardCapacityApiKey, deps.boardThreadEngineWitness)
		}
		return composition.PlanScheduledBoardWork(ctx, actor)
	}
	privateSource := func(ctx context.Context, actor string) (agentheartbeat.Work, bool, error) {
		var delegated agentheartbeat.Work
		var hasDelegation bool
		var delegationErr error
		if deps.responseFirst != nil && deps.responseFirst.heartbeatDelegation {
			delegated, hasDelegation, delegationErr = deps.responseFirst.scheduledDelegatedWork(ctx, actor)
			report(actor, "delegated task discovery", delegationErr)
		}
		scheduler := deps.agentRunQueue
		if scheduler == nil {
			if hasDelegation || delegationErr != nil {
				return delegated, hasDelegation, delegationErr
			}
			if cfg.Heartbeat.Routine.Enabled {
				return agentheartbeat.Work{}, false, fmt.Errorf("private task queue is unavailable; idle no-work status is unproven")
			}
			return agentheartbeat.Work{}, false, nil
		}
		item, task, err := scheduler.PlanForActorMatching(ctx, actor, func(task domaintask.Task) bool {
			return task.Autonomous == nil
		})
		if hasDelegation && (item == nil || (gameTaskControllerID(item) == "" && delegatedWorkPrecedes(delegated, task))) {
			report(actor, "private task discovery", err)
			return delegated, true, nil
		}
		if item == nil && delegationErr != nil && err == nil {
			return agentheartbeat.Work{}, false, delegationErr
		}
		if err == nil && item == nil && autonomous != nil && autonomous.autonomousWindow(ctx, actor, autonomous.now()) {
			item, task, err = scheduler.PlanForActorMatching(ctx, actor, func(task domaintask.Task) bool {
				return task.Autonomous != nil && autonomous != nil && task.OwnerID == autonomous.ownerID
			})
		}
		if err != nil || item == nil {
			return agentheartbeat.Work{}, false, err
		}
		return agentheartbeat.Work{
			ID: string(item.QueueItemID), Priority: task.Priority, CreatedAt: task.CreatedAt.UTC(), VisibilityTaskID: task.TaskID,
			GameTaskControllerID: gameTaskControllerID(item),
			Run: func(runCtx context.Context, stop <-chan struct{}) error {
				if boardWorkStopRequested(stop) {
					return nil
				}
				if task.Autonomous != nil && (autonomous == nil || !autonomous.autonomousWindow(runCtx, actor, autonomous.now())) {
					return nil
				}
				gameController := domainsuperagent.IsGameTaskQueueItem(*item)
				if gameController {
					if deps.taskManager == nil || deps.gameTaskAdmission == nil {
						return fmt.Errorf("GAME Task admission is unavailable")
					}
					state, stateErr := deps.taskManager.GetGameTaskState(runCtx, item.TaskID)
					if stateErr != nil {
						return fmt.Errorf("load GAME Task before actor-group claim: %w", stateErr)
					}
					if state.Progress.Status == domaintask.GameExecutionPrepared {
						reserved, reserveErr := deps.gameTaskAdmission.TryReserveTaskGroup(runCtx, state.Progress.LaunchKey, state.Spec)
						if reserveErr != nil {
							return reserveErr
						}
						if !reserved {
							return nil
						}
					}
				}
				log.Printf("agent heartbeat work started actor=%s source=private work_id=%s", actor, item.QueueItemID)
				ran, runErr := scheduler.RunPlannedWithStop(runCtx, item.QueueItemID, actor, stop)
				if gameController && deps.taskManager != nil && deps.gameTaskAdmission != nil {
					if latest, stateErr := deps.taskManager.GetGameTaskState(runCtx, item.TaskID); stateErr == nil && latest.Progress.Status == domaintask.GameExecutionPrepared {
						_ = deps.gameTaskAdmission.ReleaseGameGroup(latest.Progress.LaunchKey)
					}
				}
				outcome := "stale"
				if ran {
					outcome = "executed"
				}
				log.Printf("agent heartbeat work finished actor=%s source=private work_id=%s outcome=%s error=%v", actor, item.QueueItemID, outcome, runErr)
				return runErr
			},
		}, true, nil
	}
	boardSource = func(source agentheartbeat.Source) agentheartbeat.Source {
		return func(ctx context.Context, actor string) (agentheartbeat.Work, bool, error) {
			work, found, err := source(ctx, actor)
			if err != nil || !found || work.Run == nil {
				return work, found, err
			}
			run := work.Run
			work.Run = func(runCtx context.Context, stop <-chan struct{}) error {
				log.Printf("agent heartbeat work started actor=%s source=BOARD work_id=%s", actor, work.ID)
				runErr := run(runCtx, stop)
				log.Printf("agent heartbeat work finished actor=%s source=BOARD work_id=%s error=%v", actor, work.ID, runErr)
				return runErr
			}
			return work, found, err
		}
	}(boardSource)
	daytimeIdle := gameAutoplayIdleSource(deps.gameAutoplay)
	if autonomous != nil {
		daytimeIdle = autonomous.idleSource(daytimeIdle)
	}
	idleSource := daytimeIdle
	if cfg.Heartbeat.Routine.Enabled {
		idleSource = nil
		if deps.agentRoutine != nil {
			idleSource = deps.agentRoutine.idleSource(daytimeIdle)
		}
	} else if deps.taskManager != nil {
		// Local texts and named workers are available independently of WORLD
		// routines. Keep games and other optional work ahead of this fallback.
		reader := &agentRoutineRuntime{tasks: deps.taskManager, workers: cloneRoutineWorkers(routineWorkers),
			ownerID: deps.localAgentOpsOwnerID, bookReading: deps.bookReading, now: time.Now}
		idleSource = func(ctx context.Context, actor string) (agentheartbeat.Work, bool, error) {
			if daytimeIdle != nil {
				if work, found, err := daytimeIdle(ctx, actor); found || err != nil {
					return work, found, err
				}
			}
			return reader.localReadingActivityWork(ctx, actor, reader.now())
		}
	}
	var dueRoutineSource agentheartbeat.Source
	if deps.agentRoutine != nil {
		dueRoutineSource = deps.agentRoutine.dueRoutineSource()
	}
	sources := agentheartbeat.Sources{
		DueRoutine: dueRoutineSource, Board: boardSource, Private: privateSource, Idle: idleSource,
		IdleRequiresBoard: cfg.Heartbeat.Routine.Enabled && cfg.BoardCommunication.Enabled,
		PausedActors:      pausedHeartbeatActors(cfg.Heartbeat.PausedActors),
		BoardBatchActors:  boardBatchActors,
	}
	sources.Idle = externalGameResumeIdleSource(sources.Idle, deps)
	sources.DueRoutine = wrapWorkSourceWithGameResume(sources.DueRoutine, deps)
	sources.Board = wrapWorkSourceWithGameResume(sources.Board, deps)
	sources.Private = wrapWorkSourceWithGameResume(sources.Private, deps)
	sources.Idle = wrapWorkSourceWithGameResume(sources.Idle, deps)
	deps.agentHeartbeat = agentheartbeat.New(append([]string(nil), agentHeartbeatActorIDs...), sources, report)
	configureLiveAgentControl(cfg, deps.agentHeartbeat)
	if deps.gameTaskAdmission != nil {
		deps.gameTaskAdmission.setScheduler(func() gameTaskGroupScheduler { return deps.agentHeartbeat })
		if deps.taskManager != nil {
			states, err := deps.taskManager.ListGameTaskStates(context.Background())
			if err != nil {
				log.Printf("WARN: GAME Task scheduler groups could not be restored; actor admission remains closed: %v", err)
				deps.agentHeartbeat = nil
				deps.agentAdmission = nil
				return
			}
			groups := make([]agentheartbeat.GameGroupReservation, 0, len(states))
			for _, state := range states {
				switch state.Progress.Status {
				case domaintask.GameExecutionLaunching, domaintask.GameExecutionRunning, domaintask.GameExecutionUnknown:
					groups = append(groups, agentheartbeat.GameGroupReservation{
						LaunchKey: state.Progress.LaunchKey, GameID: state.Spec.GameID,
						SessionID: state.Progress.SessionID, Actors: append([]string(nil), state.Spec.Personas...),
					})
				}
			}
			if err := deps.gameTaskAdmission.RestoreGameGroups(groups); err != nil {
				log.Printf("WARN: GAME Task scheduler group restore failed; actor admission remains closed: %v", err)
				deps.agentHeartbeat = nil
				deps.agentAdmission = nil
				return
			}
		}
	}
	if autonomous != nil {
		autonomous.setWaker(deps.agentHeartbeat)
	}
	if deps.agentRoutine != nil {
		deps.agentRoutine.canStartIdle = deps.agentHeartbeat.CanStartIdle
	}
	deps.agentAdmission = deps.agentHeartbeat
	if deps.responseFirst != nil && deps.responseFirst.runtime != nil {
		deps.responseFirst.runtime.SetActorAdmission(deps.agentAdmission)
	}
}

func pausedHeartbeatActors(actorIDs []string) map[string]struct{} {
	paused := make(map[string]struct{}, len(actorIDs))
	for _, actorID := range actorIDs {
		paused[actorID] = struct{}{}
	}
	return paused
}

func configuredNewsSearchProvider(cfg *config.Config) string {
	if cfg == nil {
		return "bing_news_rss"
	}
	if strings.TrimSpace(cfg.WebGather.SearXNGBaseURL) != "" {
		return "searxng"
	}
	if strings.TrimSpace(cfg.WebGather.YaCyBaseURL) != "" {
		return "yacy"
	}
	return "bing_news_rss"
}

// injectSelfContext は RenCrow 自身のソースディレクトリに関する自己認識コンテキストを
// 各エージェントのプロンプト先頭に付加する。
func injectSelfContext(cfg *config.Config) {
	if cfg.Prompts == nil || cfg.SelfSourceDir == "" {
		return
	}
	ctx := buildSelfContextBlock(cfg.SelfSourceDir)
	cfg.Prompts.SelfContext = ctx

	// CoderLoop: 既存の Project Context を上書きせず先頭に追記
	if cfg.Prompts.CoderLoop != "" {
		cfg.Prompts.CoderLoop = ctx + "\n\n" + cfg.Prompts.CoderLoop
	}
	// CoderProposal
	if cfg.Prompts.CoderProposal != "" {
		cfg.Prompts.CoderProposal = ctx + "\n\n" + cfg.Prompts.CoderProposal
	}
	// Worker
	if cfg.Prompts.Worker != "" {
		cfg.Prompts.Worker = ctx + "\n\n" + cfg.Prompts.Worker
	}
	// Mio（Chat）
	if cfg.Prompts.MioPersona != "" {
		cfg.Prompts.MioPersona = cfg.Prompts.MioPersona + "\n\n" + ctx
	}
}

// buildSelfContextBlock は自己認識コンテキストブロック文字列を生成する。
func buildSelfContextBlock(selfSourceDir string) string {
	return fmt.Sprintf(`## Self-Knowledge: RenCrow Source

You are running as part of the RenCrow system.
Your own source code is located at: %s

Key facts:
- This directory IS the RenCrow Go codebase (github.com/Nyukimin/RenCrow_CORE)
- You can read, search, and modify this codebase via Worker actions
- Use mcp_tool (Serena LSP) or shell_command (git grep / cat) to explore it
- Changes to this directory affect RenCrow itself — apply caution and always run go build ./... before final_report
- The binary you are running from was compiled from this source`, selfSourceDir)
}
