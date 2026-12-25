package main

import (
	"context"
	"fmt"
	"github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/resourceobserve"
	"log"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/config"
	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/viewer"
	appcharimage "github.com/Nyukimin/RenCrow_CORE/internal/application/charimage"
	moviecatalogapp "github.com/Nyukimin/RenCrow_CORE/internal/application/moviecatalog"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/orchestrator"
	domaincharimage "github.com/Nyukimin/RenCrow_CORE/internal/domain/charimage"
	domainsession "github.com/Nyukimin/RenCrow_CORE/internal/domain/session"
	domaintool "github.com/Nyukimin/RenCrow_CORE/internal/domain/tool"
	agentfeature "github.com/Nyukimin/RenCrow_CORE/internal/features/agent"
	aiworkflowfeature "github.com/Nyukimin/RenCrow_CORE/internal/features/aiworkflow"
	avatarfeature "github.com/Nyukimin/RenCrow_CORE/internal/features/avatar"
	backlogfeature "github.com/Nyukimin/RenCrow_CORE/internal/features/backlog"
	channelsfeature "github.com/Nyukimin/RenCrow_CORE/internal/features/channels"
	charimagefeature "github.com/Nyukimin/RenCrow_CORE/internal/features/charimage"
	chatfeature "github.com/Nyukimin/RenCrow_CORE/internal/features/chat"
	corefeature "github.com/Nyukimin/RenCrow_CORE/internal/features/core"
	gamesfeature "github.com/Nyukimin/RenCrow_CORE/internal/features/games"
	governancefeature "github.com/Nyukimin/RenCrow_CORE/internal/features/governance"
	idlechatfeature "github.com/Nyukimin/RenCrow_CORE/internal/features/idlechat"
	imagefeature "github.com/Nyukimin/RenCrow_CORE/internal/features/image"
	knowledgefeature "github.com/Nyukimin/RenCrow_CORE/internal/features/knowledge"
	llmopsfeature "github.com/Nyukimin/RenCrow_CORE/internal/features/llmops"
	memoryfeature "github.com/Nyukimin/RenCrow_CORE/internal/features/memory"
	opsfeature "github.com/Nyukimin/RenCrow_CORE/internal/features/ops"
	presencefeature "github.com/Nyukimin/RenCrow_CORE/internal/features/presence"
	reportsfeature "github.com/Nyukimin/RenCrow_CORE/internal/features/reports"
	revenuefeature "github.com/Nyukimin/RenCrow_CORE/internal/features/revenue"
	sandboxfeature "github.com/Nyukimin/RenCrow_CORE/internal/features/sandbox"
	sourcefeature "github.com/Nyukimin/RenCrow_CORE/internal/features/source"
	sttfeature "github.com/Nyukimin/RenCrow_CORE/internal/features/stt"
	superagentfeature "github.com/Nyukimin/RenCrow_CORE/internal/features/superagent"
	tradefeature "github.com/Nyukimin/RenCrow_CORE/internal/features/trade"
	ttsfeature "github.com/Nyukimin/RenCrow_CORE/internal/features/tts"
	viewerfeature "github.com/Nyukimin/RenCrow_CORE/internal/features/viewer"
	voicefeature "github.com/Nyukimin/RenCrow_CORE/internal/features/voice"
	webfeature "github.com/Nyukimin/RenCrow_CORE/internal/features/web"
	workstreamfeature "github.com/Nyukimin/RenCrow_CORE/internal/features/workstream"
	"github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/imagegateway"
	charimagehistory "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/charimage"
	modulestt "github.com/Nyukimin/RenCrow_CORE/modules/stt"
)

func registerChannelRoutes(mux *http.ServeMux, cfg *config.Config, dependencies *Dependencies) {
	channelsfeature.RegisterRoutes(mux, channelsfeature.Dependencies{Routes: channelsfeature.Routes{
		Webhook:                   dependencies.lineHandler,
		TelegramWebhook:           dependencies.telegramHandler,
		DiscordWebhook:            dependencies.discordHandler,
		SlackWebhook:              dependencies.slackHandler,
		Entry:                     dependencies.entryHandler,
		ChromeBridge:              dependencies.chromeBridge,
		ChromeBridgeStatus:        dependencies.chromeBridgeStatus,
		ChromeBridgeEvents:        dependencies.chromeBridgeEvents,
		AssistantLineNotification: localOnlyHandler(buildAssistantLineNotificationHandler(cfg)),
	}})
}

func registerViewerBaseRoutes(mux *http.ServeMux, cfg *config.Config, dependencies *Dependencies, debugSystemOpts viewer.DebugSystemOptions) {
	databasePaths := viewerDatabasePaths(cfg)
	_, boardAgentWorkOwnerToken := viewerEventsCMDOwnerCredentials(cfg)
	viewerfeature.RegisterBaseRoutes(mux, viewerfeature.Dependencies{Base: viewerfeature.BaseRoutes{
		Page:                         viewer.HandlePage,
		XBookmarksPage:               viewer.HandleXBookmarksPage,
		SpeechEvaluationPage:         viewer.HandleSpeechEvaluationPage,
		Asset:                        viewer.HandleAsset,
		RuntimeConfig:                viewer.HandleRuntimeConfig(debugSystemOpts),
		Logo:                         viewer.HandleLogo,
		MioLipSyncClosed:             viewer.HandleMioLipSyncClosed,
		MioLipSyncOpen:               viewer.HandleMioLipSyncOpen,
		MioPortrait:                  viewer.HandleMioPortrait,
		ShiroPortrait:                viewer.HandleShiroPortrait,
		ShiroLipSyncClosed:           viewer.HandleShiroLipSyncClosed,
		ShiroLipSyncOpen:             viewer.HandleShiroLipSyncOpen,
		CharacterState:               viewer.HandleCharacterState,
		CharacterManifest:            viewer.HandleCharacterManifest,
		LayeredCharacterState:        viewer.HandleLayeredCharacterState,
		LayeredCharacterMouth:        viewer.HandleLayeredCharacterMouth,
		LayeredCharacterManifest:     viewer.HandleLayeredCharacterManifest,
		Live2DCharacter:              viewer.HandleLive2DCharacter,
		Live2DCharacterEmbed:         viewer.HandleLive2DCharacterEmbed,
		Live2DAsset:                  viewer.HandleLive2DAsset,
		Live2DEmotionControl:         viewer.HandleLive2DEmotionControl,
		Events:                       viewerGlobalEventsHandler(cfg, dependencies),
		ConversationEventsV2:         dependencies.viewerConversationEventsV2,
		RecipientSelection:           viewer.HandleRecipientSelection(dependencies.eventHub.OnEvent),
		DebugSystem:                  viewer.HandleDebugSystemSnapshot(debugSystemOpts),
		ResourceMonitor:              viewer.HandleResourceMonitor(resourceobserve.NewContinuousProgressReader(context.Background(), resourceobserve.ObserveOwnerConfigStream(resourceobserve.DefaultConfigPath()))),
		DocsSearch:                   viewer.HandleDocsSearch(),
		DocsDetail:                   viewer.HandleDocsDetail(),
		HistoryRepairJSONL:           dependencies.historyRepairJSONL,
		PackageValidation:            dependencies.packageValidation,
		ExtensionHealth:              dependencies.extensionHealth,
		OTELExport:                   dependencies.otelExport,
		ArtifactCleanup:              dependencies.artifactCleanup,
		AssetsGitStatus:              viewer.HandleAssetsGitStatus(defaultAssetsGitRepoPath()),
		ConversationArchiveDatabase:  viewer.HandleConversationArchiveDatabase(viewer.DatabaseViewerOptions{DBPath: databasePaths.ConversationArchive}),
		GlossaryDatabase:             runtimeGlossaryDatabaseViewerHandler(viewer.DatabaseViewerOptions{DBPath: databasePaths.Glossary}, dependencies.glossaryStore),
		ToolRegistryDatabase:         runtimeToolRegistryDatabaseViewerHandler(viewer.DatabaseViewerOptions{DBPath: databasePaths.ToolRegistry, RuntimeTools: viewerRuntimeTools(dependencies)}, dependencies.toolRegistry),
		DataCapabilityCatalog:        viewer.HandleDataCapabilityCatalog(viewerDataCapabilityProvider(dependencies)),
		RuntimeCapabilities:          viewer.HandleRuntimeCapabilities(viewerRuntimeTools(dependencies)),
		PersonRelatedCatalog:         viewer.HandlePersonRelatedCatalog(dependencies.personRelatedCatalogLookup),
		PersonRelatedCatalogPeople:   viewer.HandlePersonRelatedCatalogPeople(dependencies.personRelatedCatalogPeople),
		MovieCatalog:                 runtimeMovieCatalogViewerHandler(viewer.MovieCatalogOptions{DBPath: databasePaths.MovieCatalog}, dependencies.movieCatalogStore),
		MovieCatalogFetch:            viewer.HandleMovieCatalogFetch(viewer.MovieCatalogOptions{DBPath: databasePaths.MovieCatalog, Crawler: moviecatalogapp.NewHTTPCrawler(cfg.MovieCatalog.CrawlerURL, 90*time.Second)}),
		MovieCatalogPreference:       viewer.HandleMovieCatalogPreference(viewer.MovieCatalogOptions{DBPath: databasePaths.MovieCatalog}),
		MovieTopicCandidatesGenerate: viewer.HandleMovieTopicCandidatesGenerate(viewer.MovieCatalogOptions{DBPath: databasePaths.MovieCatalog}),
		HobbyGraph:                   runtimeHobbyGraphViewerHandler(viewer.HobbyGraphOptions{DBPath: databasePaths.HobbyGraph}, dependencies.hobbyGraphStore),
		MusicDB:                      runtimeMusicDBViewerHandler(viewer.HobbyGraphOptions{DBPath: databasePaths.HobbyGraph}, dependencies.hobbyGraphStore),
		HobbyGraphBootstrap:          viewer.HandleHobbyGraphBootstrap(viewer.HobbyGraphOptions{DBPath: databasePaths.HobbyGraph}),
		HobbyGraphInteraction:        viewer.HandleHobbyGraphInteraction(viewer.HobbyGraphOptions{DBPath: databasePaths.HobbyGraph}),
		HobbyGraphRelation:           viewer.HandleHobbyGraphRelation(viewer.HobbyGraphOptions{DBPath: databasePaths.HobbyGraph}),
		HobbyMusicImport:             viewer.HandleHobbyMusicImport(viewer.HobbyGraphOptions{DBPath: databasePaths.HobbyGraph}),
		HobbyTopicCandidatesGenerate: viewer.HandleHobbyTopicCandidatesGenerate(viewer.HobbyGraphOptions{DBPath: databasePaths.HobbyGraph}),
		LivingHeartbeat: viewer.HandleLivingHeartbeatWithActivities(
			dependencies.taskStore,
			runtimePublicTaskVisibility(dependencies.sessionVisibility),
			newRuntimeLivingTaskProjectionReader(dependencies),
		),
		BoardAgentWork: viewer.NewBoardAgentWorkHandler(newRuntimeBoardAgentWorkReader(dependencies), boardAgentWorkOwnerToken),
	}})
	avatarfeature.RegisterRoutes(mux, avatarfeature.Dependencies{Routes: avatarfeature.Routes{
		CharacterRuntime: dependencies.characterRuntime,
	}})
}

func viewerGlobalEventsHandler(cfg *config.Config, dependencies *Dependencies) http.HandlerFunc {
	if dependencies == nil || dependencies.eventHub == nil {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "Viewer event stream is unavailable", http.StatusServiceUnavailable)
		})
	}
	defaultVersionOwnerID := conversationRuntimeUserID(cfg)
	visibility := runtimeSessionVisibilityFor(dependencies)
	reader, readerOK := dependencies.canonicalEventStore.(viewerSessionRuntimeVersionReader)
	cmdOwnerID, cmdOwnerToken := viewerEventsCMDOwnerCredentials(cfg)
	stream := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		requestOwnerID, authenticated, scopeErr := viewer.AuthenticatedViewerOwnerID(r.Context())
		if scopeErr != nil {
			http.Error(w, "owner scope unavailable", http.StatusServiceUnavailable)
			return
		}
		filter := func(ctx context.Context, event orchestrator.OrchestratorEvent) (bool, error) {
			sessionID := string(event.SessionID)
			if sessionID == "" {
				return !authenticated && event.Type == "viewer.active_control", nil
			}
			if event.SessionID.Validate() != nil {
				return false, nil
			}
			privateFinal := authenticated && isAuthenticatedPrivateMioFinal(event, requestOwnerID)
			privateTerminalError := authenticated && isAuthenticatedPrivateMioTerminalError(event, requestOwnerID)
			privateResponseFirst := privateFinal || privateTerminalError
			if viewer.IsResponseFirstViewerEvent(event) && !privateResponseFirst {
				return false, nil
			}
			var binding domainsession.CanonicalSessionPublicationBinding
			var allowed bool
			var reservedErrorBinding bool
			var err error
			if privateTerminalError {
				binding, allowed, reservedErrorBinding, err = visibility.ResolvePrivateTerminalErrorEvent(ctx, event, requestOwnerID)
			} else {
				binding, allowed, err = visibility.ResolveEvent(ctx, event, requestOwnerID)
			}
			if err != nil {
				return false, fmt.Errorf("resolve canonical Viewer session visibility: %w", err)
			}
			if !allowed {
				return false, nil
			}
			versionOwnerID := requestOwnerID
			if versionOwnerID == "" {
				versionOwnerID = defaultVersionOwnerID
			}
			if !readerOK || versionOwnerID == "" {
				return false, fmt.Errorf("owner-checked Viewer session version reader is unavailable")
			}
			state, found, err := reader.ReadSessionState(ctx, event.SessionID, versionOwnerID)
			if err != nil {
				return false, fmt.Errorf("resolve owner-checked Viewer session version: %w", err)
			}
			if found {
				switch state.RuntimeVersion {
				case "v2":
					if !privateResponseFirst {
						return false, nil
					}
				case "v1", "legacy":
					if privateTerminalError && event.TaskID == "" {
						return false, nil
					}
				default:
					return false, fmt.Errorf("unknown Viewer session runtime version %q", state.RuntimeVersion)
				}
			} else if privateTerminalError && event.TaskID == "" && !reservedErrorBinding {
				return false, nil
			}
			var current bool
			if privateTerminalError {
				current, err = visibility.IsCurrentPrivateTerminalError(ctx, binding)
			} else {
				current, err = visibility.IsCurrent(ctx, binding)
			}
			if err != nil {
				return false, fmt.Errorf("confirm current canonical Viewer session visibility: %w", err)
			}
			return current, nil
		}
		if authenticated && cmdOwnerID != "" && requestOwnerID == cmdOwnerID {
			dependencies.eventHub.HandleSSEWithFilterAndPrivateMioDeltas(w, r, filter, requestOwnerID)
			return
		}
		dependencies.eventHub.HandleSSEWithFilter(w, r, filter)
	})
	return viewer.WithCMDMioOwnerAuthentication(stream, cmdOwnerID, cmdOwnerToken)
}

// isAuthenticatedPrivateMioFinal narrows the response-first exception to a
// canonical, sequenced final for the exact already-authenticated CMD owner.
// Session audience, incarnation, address, and current-binding checks still
// run through runtimeSessionVisibility below.
func isAuthenticatedPrivateMioFinal(event orchestrator.OrchestratorEvent, ownerID string) bool {
	if strings.TrimSpace(ownerID) == "" || strings.TrimSpace(ownerID) != ownerID ||
		event.Type != "agent.response" || event.From != "mio" || event.To != "user" || event.EventSeq <= 0 ||
		event.Channel != "viewer" || event.ChannelAddress != "cmd:"+ownerID ||
		event.EventID.Validate() != nil || event.TraceID.Validate() != nil || event.TaskID.Validate() != nil ||
		event.RunID.Validate() != nil || event.SessionID.Validate() != nil || event.TurnID.Validate() != nil ||
		event.MessageID.Validate() != nil || event.Content == "" {
		return false
	}
	switch event.Route {
	case "CHAT", "RESEARCH":
		return event.Visibility == "private" && event.ActorKind == "agent" && event.ActorID == "mio"
	case "OPS":
		// OPS runs under Shiro's Task/Run identity while Mio emits the final.
		// Older OPS projections omit visibility; ResolveEvent must still prove
		// the exact private owner-bound Session before this event can pass.
		return (event.Visibility == "" || event.Visibility == "private") && event.ActorKind == "agent" && event.ActorID == "shiro"
	default:
		return false
	}
}

// isAuthenticatedPrivateMioTerminalError admits only the terminal failure
// envelope for the current authenticated CMD owner's Mio turn. Canonical
// Session ownership, address, incarnation, and current-binding checks still
// run through runtimeSessionVisibility below.
func isAuthenticatedPrivateMioTerminalError(event orchestrator.OrchestratorEvent, ownerID string) bool {
	taskIdentityValid := event.TaskID.Validate() == nil || event.TaskID == "" && event.RunID == ""
	runIdentityValid := event.RunID == "" || event.RunID.Validate() == nil
	return strings.TrimSpace(ownerID) != "" && strings.TrimSpace(ownerID) == ownerID &&
		event.Type == "viewer.error" && event.From == "system" && event.To == "viewer" && event.Route == "CHAT" &&
		event.Visibility == "private" && event.EventSeq > 0 && event.Channel == "viewer" &&
		event.ChannelAddress == "cmd:"+ownerID &&
		event.EventID.Validate() == nil && event.TraceID.Validate() == nil && taskIdentityValid && runIdentityValid && event.SessionID.Validate() == nil &&
		event.TurnID.Validate() == nil && event.MessageID.Validate() == nil &&
		domainsession.ValidatePublicationIncarnation(event.PublicationIncarnation) == nil && event.Content != ""
}

func viewerEventsCMDOwnerCredentials(cfg *config.Config) (string, []byte) {
	if cfg == nil || !cfg.LocalAgentOps.Enabled {
		return "", nil
	}
	ownerID := strings.TrimSpace(cfg.LocalAgentOps.UserID)
	if ownerID == "" || !agentOpsUserIDPattern.MatchString(ownerID) {
		return "", nil
	}
	token, err := readAgentOpsToken(cfg.LocalAgentOps.AuthTokenFile)
	if err != nil {
		return ownerID, nil
	}
	return ownerID, token
}

func runtimeSessionVisibilityFor(dependencies *Dependencies) *runtimeSessionVisibility {
	if dependencies == nil {
		return newRuntimeSessionVisibility(nil)
	}
	if dependencies.sessionVisibility != nil {
		return dependencies.sessionVisibility
	}
	return newRuntimeSessionVisibility(dependencies.sessionRepository)
}

func viewerDataCapabilityProvider(dependencies *Dependencies) viewer.DataCapabilityCatalogProvider {
	if dependencies == nil || dependencies.dataCapabilityCatalog == nil {
		return nil
	}
	return dependencies.dataCapabilityCatalog.Entries
}

func viewerRuntimeTools(dependencies *Dependencies) func(context.Context) ([]domaintool.ToolMetadata, error) {
	if dependencies == nil || dependencies.workerToolRunner == nil {
		return nil
	}
	return func(ctx context.Context) ([]domaintool.ToolMetadata, error) {
		return dependencies.workerToolRunner.ListTools(ctx)
	}
}

func registerOpsRoutes(mux *http.ServeMux, cfg *config.Config, dependencies *Dependencies) {
	if dependencies.researchOwner != nil {
		mux.HandleFunc("/v1/research/owner", dependencies.researchOwner)
	}
	if dependencies.backlogStore == nil {
		dependencies.backlogStore = viewer.NewBacklogStore(filepath.Join(cfg.WorkspaceDir, "logs", "backlog.jsonl"))
	}
	opsfeature.RegisterRoutes(mux, opsfeature.Dependencies{Routes: opsfeature.Routes{
		Status:            dependencies.viewerStatus,
		Agents:            dependencies.viewerAgents,
		AgentDetail:       dependencies.viewerAgentDetail,
		Tasks:             dependencies.tasks,
		TaskDetail:        dependencies.taskDetail,
		IdentityGraph:     dependencies.identityGraph,
		TaskNotifications: dependencies.taskNotifications,
		Logs:              dependencies.viewerLogs,
		PromptDebug:       dependencies.viewerPromptDebug,
		AuditSummary:      dependencies.viewerAuditSummary,
		RepairRun:         viewer.HandleRepairRunWithRunner(dependencies.eventRelay, dependencies.repairRunner),
		Backlog:           viewer.HandleBacklog(dependencies.backlogStore),
		Scheduler:         dependencies.schedulerStatus,
		// CMD が CORE Public API 経由で診断するための読み取り専用 route
		ChannelsList:    handleViewerChannelsList(buildChannelRegistry(cfg), time.Now),
		ChannelsProbe:   handleViewerChannelsProbe(buildChannelRegistry(cfg), time.Now),
		WebGatherDoctor: handleViewerWebGatherDoctor(dependencies.webGatherDeps),
		AgentOps:        dependencies.agentOps,
	}})
	if dependencies.taskEnqueue != nil {
		mux.HandleFunc("POST "+tasksEnqueuePath, dependencies.taskEnqueue)
	}
	if dependencies.taskCreate != nil {
		mux.HandleFunc("POST "+tasksCreatePath, dependencies.taskCreate)
		mux.HandleFunc("POST "+tasksCreateLookupPath, dependencies.taskCreate)
	}
	backlogfeature.RegisterRoutes(mux, backlogfeature.Dependencies{Routes: backlogfeature.Routes{Atlas: dependencies.atlasHandler}})
	workstreamfeature.RegisterRoutes(mux, workstreamfeature.Dependencies{Routes: workstreamfeature.Routes{
		Status: dependencies.workstreamStatus, Goals: dependencies.workstreamGoal,
		Artifacts: dependencies.workstreamArtifact, Annotations: dependencies.workstreamAnnotation,
		Steering: dependencies.workstreamSteering, Heartbeats: dependencies.workstreamHeartbeat,
		VaultUpdates: dependencies.workstreamVaultUpdate, VaultReview: dependencies.workstreamVaultReview,
		VaultPreview: dependencies.workstreamVaultPreview,
	}})
	revenuefeature.RegisterRoutes(mux, revenuefeature.Dependencies{Routes: revenuefeature.Routes{
		Status: dependencies.revenueStatus, MarketResearch: dependencies.revenueMarket,
		SNSPosts: dependencies.revenueSNSPost, Products: dependencies.revenueProduct,
		CustomerVoices: dependencies.revenueCustomerVoice, Events: dependencies.revenueEvent,
		PolicyDecisions: dependencies.revenuePolicyDecision,
		DailyRoutine:    dependencies.revenueDailyRoutine, ChannelDrafts: dependencies.revenueChannelDraft,
		ExternalSend: dependencies.revenueExternalSendApply, Opportunities: dependencies.revenueOpportunities,
		EconomicTasks: dependencies.revenueEconomicTasks, Deliveries: dependencies.revenueDeliveries,
		Reflections:               dependencies.revenueEconomicReflections,
		ReflectionFromEvent:       dependencies.revenueReflectionFromEvent,
		OpportunityWorkstreamGoal: dependencies.revenueOpportunityGoal,
	}})
	agentfeature.RegisterRoutes(mux, agentfeature.Dependencies{Routes: agentfeature.Routes{
		Advisors: dependencies.advisorStatus, AdvisorRuns: dependencies.advisorRuns,
		AdvisorScores: dependencies.advisorScores, Profiles: dependencies.agentProfiles,
		PolicyDecisions: dependencies.agentPolicyDecisions,
	}})
	registerTaskCenterRoutes(mux, cfg, dependencies)
	registerRuntimeTaskActivitiesRoute(mux, cfg, dependencies)
}

func registerSTTAndAudioRoutes(mux *http.ServeMux, cfg *config.Config, sttRuntime sttRuntime, voiceChatRuntime voiceChatRuntime, dependencies *Dependencies) {
	sttRoutes := sttRuntimeRoutes(sttRuntime)
	sttRoutes.ClientLog = viewer.HandleSTTClientLogSave(modulestt.DefaultViewerClientLogPath)
	sttRoutes.WAV = viewer.HandleSTTInputWAVSave(modulestt.DefaultViewerLatestWAVPath, modulestt.DefaultViewerArchiveDir)
	sttRoutes.RawWAV = viewer.HandleSTTInputRawWAVSave(modulestt.DefaultViewerLatestRawWAVPath, modulestt.DefaultViewerArchiveDir)
	sttRoutes.AutoTest = viewer.HandleSTTAutoTest(modulestt.DefaultViewerAutoTestScriptPath, modulestt.DefaultViewerLatestWAVPath, modulestt.DefaultViewerAutoTestOutputPath)
	sttRoutes.AdminRestart = viewer.HandleSTTRestart(viewer.STTAdminOptions{BaseURL: sttRuntime.DebugOptions.STTBaseURL})
	dependencies.moduleSTTViewerInput = newSTTViewerInputObserver(sttRuntime)
	sessionVisibility := runtimeSessionVisibilityFor(dependencies)
	voicefeature.RegisterRoutes(mux, voicefeature.Dependencies{
		Routes: voicefeature.Routes{
			VoiceChat: voiceChatRuntime.WSHandler,
			AudioRouterEvents: viewer.HandleAudioRouterSSEWithFilter(dependencies.eventHub, func(ctx context.Context, event orchestrator.OrchestratorEvent) (bool, error) {
				binding, allowed, err := sessionVisibility.ResolveEvent(ctx, event, "")
				if err != nil || !allowed {
					return false, err
				}
				return sessionVisibility.IsCurrent(ctx, binding)
			}),
			ActiveControl: handleViewerActiveClaim(dependencies.eventHub.OnEvent),
		},
		STT: sttfeature.Dependencies{Routes: sttRoutes},
		TTS: ttsfeature.Dependencies{Routes: ttsfeature.Routes{
			Audio:       handleTTSAudio(cfg.TTS.OutputDir, cfg.TTS.GatewayURL(), dependencies.ttsAudioAccessOwner),
			PlaybackAck: handleTTSPlaybackAck(dependencies.playbackRecorder),
		}},
	})
	registerModuleRoutes(mux, dependencies, sttRuntime)
}

func registerWebRoutes(mux *http.ServeMux, dependencies *Dependencies) {
	webfeature.RegisterRoutes(mux, webfeature.Dependencies{Routes: webfeature.Routes{
		BrowserTraceAPIStatus:          dependencies.browserTraceAPIStatus,
		BrowserTraceAPIDiscover:        dependencies.browserTraceAPIDiscover,
		BrowserTraceAPIValidation:      dependencies.browserTraceAPIValidation,
		BrowserTraceAPIFetcherProposal: dependencies.browserTraceAPIFetcherProposal,
		BrowserTraceAPISupersede:       dependencies.browserTraceAPISupersede,
		ComplexityHotspotStatus:        dependencies.complexityHotspotStatus,
		ComplexityHotspotScan:          dependencies.complexityHotspotScan,
		ComplexityHotspotProposal:      dependencies.complexityHotspotProposal,
		ComplexityHotspotConcreteDiff:  dependencies.complexityHotspotConcreteDiff,
		ComplexityHotspotCoderDiff:     dependencies.complexityHotspotCoderDiff,
	}})
}

func registerKnowledgeMemorySourceRoutes(mux *http.ServeMux, dependencies *Dependencies) {
	knowledgefeature.RegisterRoutes(mux, knowledgefeature.Dependencies{Routes: knowledgefeature.Routes{
		GlossaryRecent:             dependencies.glossaryRecent,
		KnowledgeMemoryStatus:      dependencies.knowledgeMemoryStatus,
		PersonalArchiveCreate:      dependencies.personalArchiveCreate,
		CreativeKnowledgeCreate:    dependencies.creativeKnowledgeCreate,
		NewsKnowledgeCreate:        dependencies.newsKnowledgeCreate,
		DailyIntakeRuleCreate:      dependencies.dailyIntakeRuleCreate,
		TemporalMemoryCreate:       dependencies.temporalMemoryCreate,
		KnowledgeMemoryReview:      dependencies.knowledgeMemoryReview,
		DreamConsolidationCreate:   dependencies.dreamConsolidationCreate,
		DreamConsolidationProposal: dependencies.dreamConsolidationProposal,
		DreamConsolidationReview:   dependencies.dreamConsolidationReview,
		KnowledgeRelations:         dependencies.knowledgeRelations,
		KnowledgeRelationSummary:   dependencies.knowledgeRelationSummary,
	}})
	memoryfeature.RegisterRoutes(mux, memoryfeature.Dependencies{Routes: memoryfeature.Routes{
		Owner:              dependencies.viewerMemoryOwner,
		ChatGPTImportOwner: dependencies.viewerMemoryChatGPTImportOwner,
		Snapshot:           dependencies.viewerMemorySnapshot,
		Layers:             dependencies.viewerMemoryLayers,
		Events:             dependencies.viewerMemoryEvents,
		State:              dependencies.viewerMemoryState,
		Promote:            dependencies.viewerMemoryPromote,
		User:               dependencies.viewerMemoryUser,
		UserState:          dependencies.viewerMemoryUserState,
		UserForget:         dependencies.viewerMemoryUserForget,
		UserSupersede:      dependencies.viewerMemoryUserSupersede,
		RecallPack:         dependencies.viewerMemoryRecallPack,
		RecallTraces:       dependencies.viewerRecallTraces,
		ProfilePromotions:  dependencies.viewerMemoryProfilePromotions,
		ProfileRetry:       dependencies.viewerMemoryProfileRetry,
	}})
	sourcefeature.RegisterRoutes(mux, sourcefeature.Dependencies{Routes: sourcefeature.Routes{
		Registry:              dependencies.viewerSourceRegistry,
		XBookmarkWorkflows:    dependencies.viewerXBookmarkWorkflow,
		DomainGraphAssertions: dependencies.viewerDomainGraphAssertions,
		MovieDomainGraphSync:  dependencies.viewerMovieDomainGraphSync,
		HobbyDomainGraphSync:  dependencies.viewerHobbyDomainGraphSync,
	}})
}

func registerGovernanceSecurityReportRoutes(mux *http.ServeMux, dependencies *Dependencies) {
	reportsfeature.RegisterRoutes(mux, reportsfeature.Dependencies{Routes: reportsfeature.Routes{
		EvidenceRecent:      dependencies.evidenceHandler,
		EvidenceDetail:      dependencies.evidenceDetail,
		EvidenceSummary:     dependencies.evidenceSummary,
		VerificationRecent:  dependencies.verificationRecent,
		VerificationDetail:  dependencies.verificationDetail,
		VerificationSummary: dependencies.verificationSummary,
	}})
	governancefeature.RegisterRoutes(mux, governancefeature.Dependencies{Routes: governancefeature.Routes{
		GlobalPolicyStatus:          dependencies.globalPolicyStatus,
		GlobalPolicyDecisions:       dependencies.globalPolicyDecisions,
		ToolHarnessRecent:           dependencies.toolHarnessRecent,
		DCIRecent:                   dependencies.dciRecent,
		DCISearch:                   dependencies.dciSearch,
		SkillGovernanceRecent:       dependencies.skillGovernanceRecent,
		SkillGovernanceBoot:         dependencies.skillGovernanceBoot,
		SkillContributionGate:       dependencies.skillContributionGate,
		SkillChangeGate:             dependencies.skillChangeGate,
		SkillChangeEval:             dependencies.skillChangeEval,
		SkillExternalPRSubmit:       dependencies.skillExternalPRSubmit,
		PersonaObservation:          dependencies.personaObservation,
		PersonaDiscomfort:           dependencies.personaDiscomfort,
		PersonaTrigger:              dependencies.personaTrigger,
		PersonaCanonical:            dependencies.personaCanonical,
		PersonaObservationLog:       dependencies.personaObservationLog,
		PersonaObservationAggregate: dependencies.personaObservationAggregate,
		PersonaMetaUpdate:           dependencies.personaMetaUpdate,
		PersonaMetaUpdateReview:     dependencies.personaMetaUpdateReview,
		PersonaSession:              dependencies.personaSession,
	}})
	sandboxfeature.RegisterRoutes(mux, sandboxfeature.Dependencies{Routes: sandboxfeature.Routes{
		Status:            dependencies.sandboxStatus,
		Promotion:         dependencies.sandboxPromotion,
		PromotionApply:    dependencies.sandboxPromotionApply,
		PromotionRollback: dependencies.sandboxPromotionRollback,
		PromotionPreview:  dependencies.sandboxPromotionPreview,
		WorktreeCreate:    dependencies.sandboxWorktreeCreate,
		WorktreeClose:     dependencies.sandboxWorktreeClose,
	}})
	superagentfeature.RegisterRoutes(mux, superagentfeature.Dependencies{Routes: superagentfeature.Routes{
		Status:         dependencies.superAgentStatus,
		RunPause:       dependencies.superAgentRunPause,
		RunResume:      dependencies.superAgentRunResume,
		MessageChannel: dependencies.superAgentMessageChannel,
	}})
	aiworkflowfeature.RegisterRoutes(mux, aiworkflowfeature.Dependencies{Routes: aiworkflowfeature.Routes{
		Status:                  dependencies.aiWorkflowStatus,
		ProjectMemory:           dependencies.aiWorkflowProjectMemory,
		Worktree:                dependencies.aiWorkflowWorktree,
		Command:                 dependencies.aiWorkflowCommand,
		CommandRun:              dependencies.aiWorkflowCommandRun,
		ContextUsage:            dependencies.aiWorkflowContextUsage,
		ContextBudget:           dependencies.aiWorkflowContextBudget,
		ExternalControl:         dependencies.aiWorkflowExternalControl,
		HeavyWorker:             dependencies.aiWorkflowHeavyWorker,
		HeavyRuntimeDiagnostics: dependencies.aiWorkflowHeavyRuntime,
		ProjectInit:             dependencies.aiWorkflowProjectInit,
		WorktreeCreate:          dependencies.aiWorkflowWorktreeCreate,
		WorktreeClose:           dependencies.aiWorkflowWorktreeClose,
	}})
}

func registerViewerDynamicRoutes(mux *http.ServeMux, dependencies *Dependencies) {
	chatfeature.RegisterRoutes(mux, chatfeature.Dependencies{Routes: chatfeature.Routes{
		Send:           dependencies.viewerSend,
		SpeechCancel:   dependencies.viewerSpeechCancel,
		SpeechProgress: dependencies.viewerSpeechProgress,
	}})
	gamesfeature.RegisterRoutes(mux, gamesfeature.Dependencies{Routes: gamesfeature.Routes{
		Status:        dependencies.viewerGamesStatus,
		Result:        dependencies.viewerGamesResult,
		Sessions:      dependencies.viewerGamesSessions,
		Events:        dependencies.viewerGamesEvents,
		Decision:      dependencies.viewerGamesDecision,
		Launch:        dependencies.viewerGamesLaunch,
		ObserverPage:  dependencies.viewerGamesObserverPage,
		ObserverProxy: dependencies.viewerGamesObserverProxy,
	}})
	tradefeature.RegisterRoutes(mux, tradefeature.Routes{
		Status:              dependencies.viewerTradeStatus,
		PolicyEvaluate:      dependencies.viewerTradePolicyEvaluation,
		RiskPreview:         dependencies.viewerTradeRiskPreview,
		SimulationCommit:    dependencies.viewerTradeSimulationCommit,
		ShadowObservation:   dependencies.viewerTradeShadowObservation,
		ShadowOutcome:       dependencies.viewerTradeShadowOutcome,
		ShadowOutcomeReport: dependencies.viewerTradeShadowOutcomeReport,
		ShadowReview:        dependencies.viewerTradeShadowReview,
		ShadowReviewReport:  dependencies.viewerTradeShadowReviewReport,
	})
}

func registerImageRoutes(mux *http.ServeMux, cfg *config.Config) {
	client := newConfiguredImageClient(cfg)
	var imageGateway viewer.ImageGateway
	var imageEditGateway viewer.ImageEditGateway
	var imageEditOptionsGateway viewer.ImageEditOptionsGateway
	var videoGateway viewer.VideoGateway
	var videoOptionsGateway viewer.VideoOptionsGateway
	if client != nil {
		log.Printf("RenCrow_Image Gateway -> %s", strings.TrimRight(cfg.Image.BaseURL, "/"))
		imageGateway = client
		imageEditGateway = client
		imageEditOptionsGateway = client
		videoGateway = client
		videoOptionsGateway = client
	}
	videoAccess := viewer.VideoBrowserAccessConfig{}
	if cfg != nil {
		videoAccess = viewer.VideoBrowserAccessConfig{
			Enabled:           cfg.Image.VideoBrowser.Enabled,
			AllowGeneration:   cfg.Image.VideoBrowser.AllowGeneration,
			Host:              cfg.Image.VideoBrowser.Host,
			Origin:            cfg.Image.VideoBrowser.Origin,
			AllowedClientIPv4: cfg.Image.VideoBrowser.AllowedClientIPv4,
			ActorID:           cfg.Image.VideoBrowser.ActorID,
		}
	}
	imagefeature.RegisterRoutes(mux, imagefeature.Routes{
		Options:       viewer.HandleImageOptions(imageGateway),
		Generate:      viewer.HandleImageGenerate(imageGateway),
		EditOptions:   viewer.HandleImageEditOptions(imageEditOptionsGateway),
		Edit:          viewer.HandleImageEdit(imageEditGateway),
		Result:        viewer.HandleImageResult(imageGateway),
		VideoOptions:  viewer.HandleVideoOptions(videoOptionsGateway, videoAccess),
		VideoGenerate: viewer.HandleVideoGenerate(videoGateway, videoAccess),
		VideoStatus:   viewer.HandleVideoStatus(videoGateway, videoAccess),
		VideoResult:   viewer.HandleVideoResult(videoGateway, videoAccess),
	})
	registerCharImageRoutes(mux, cfg, imageGateway)
}

func registerMusicArtifactRoutes(mux *http.ServeMux, cfg *config.Config, dependencies *Dependencies) {
	if mux == nil || cfg == nil || dependencies == nil || !dependencies.musicPlaybackLinkReady || dependencies.musicArtifactPlayback == nil {
		return
	}
	ownerID, ownerToken := viewerEventsCMDOwnerCredentials(cfg)
	if ownerID == "" || ownerID != dependencies.musicArtifactPlayback.ActorID() || len(ownerToken) == 0 {
		return
	}
	handler := viewer.HandleMusicArtifactDownload(dependencies.musicArtifactPlayback)
	mux.HandleFunc("/viewer/music/artifacts/", viewer.WithCMDMioOwnerAuthentication(handler, ownerID, ownerToken))
}

func registerMovieRenderRoutes(mux *http.ServeMux, cfg *config.Config, dependencies *Dependencies) {
	if mux == nil || cfg == nil || dependencies == nil || !dependencies.moviePlaybackLinkReady || dependencies.movieGateway == nil {
		return
	}
	ownerID, ownerToken := viewerEventsCMDOwnerCredentials(cfg)
	if ownerID == "" || ownerID != dependencies.movieGateway.ActorID() || len(ownerToken) == 0 {
		return
	}
	handler := viewer.HandleMovieRenderDownload(dependencies.movieGateway)
	mux.HandleFunc("/viewer/movie/jobs/", viewer.WithCMDMioOwnerAuthentication(handler, ownerID, ownerToken))
}

func registerCharImageRoutes(mux *http.ServeMux, cfg *config.Config, gateway appcharimage.ImageGateway) {
	catalog, err := domaincharimage.LoadEmbeddedCatalog()
	var service *appcharimage.Service
	if err != nil {
		log.Printf("CharImage catalog unavailable: %v", err)
	} else {
		var history appcharimage.HistoryStore
		if cfg != nil && strings.TrimSpace(cfg.Storage.Databases.CharImageHistory) != "" {
			store, err := charimagehistory.NewSQLiteStore(cfg.Storage.Databases.CharImageHistory)
			if err != nil {
				log.Printf("CharImage history unavailable: %v", err)
			} else {
				history = store
			}
		}
		service = appcharimage.NewService(catalog, gateway, history)
	}
	charimagefeature.RegisterRoutes(mux, charimagefeature.Routes{
		Characters: viewer.HandleCharImageCharacters(service),
		Compose:    viewer.HandleCharImageCompose(service),
		Generate:   viewer.HandleCharImageGenerate(service),
		History:    viewer.HandleCharImageHistory(service),
	})
}

func newConfiguredImageGateway(cfg *config.Config) viewer.ImageGateway {
	client := newConfiguredImageClient(cfg)
	if client == nil {
		return nil
	}
	return client
}

func newConfiguredImageClient(cfg *config.Config) *imagegateway.Client {
	if cfg == nil || !cfg.Image.Enabled {
		return nil
	}
	client, err := imagegateway.NewClient(cfg.Image.BaseURL, time.Duration(cfg.Image.TimeoutMS)*time.Millisecond)
	if err != nil {
		log.Printf("RenCrow_Image client unavailable: %v", err)
		return nil
	}
	return client
}

type configuredViewerDatabasePaths struct {
	ConversationArchive string
	Glossary            string
	ToolRegistry        string
	MovieCatalog        string
	HobbyGraph          string
}

func viewerDatabasePaths(cfg *config.Config) configuredViewerDatabasePaths {
	var paths configuredViewerDatabasePaths
	if cfg != nil {
		paths = configuredViewerDatabasePaths{
			ConversationArchive: strings.TrimSpace(cfg.Storage.Databases.ConversationArchive),
			Glossary:            strings.TrimSpace(cfg.Storage.Databases.Glossary),
			ToolRegistry:        strings.TrimSpace(cfg.Storage.Databases.ToolRegistry),
			MovieCatalog:        strings.TrimSpace(cfg.Storage.Databases.MovieCatalog),
			HobbyGraph:          strings.TrimSpace(cfg.Storage.Databases.HobbyGraph),
		}
	}
	return paths
}

// registerPresenceRoutes registers the shared PORTAL surface-presence endpoint.
// Chat and IdleChat are sibling surfaces that share this endpoint, so the
// handler is registered independently of IdleChat feature enablement.
func registerPresenceRoutes(mux *http.ServeMux, dependencies *Dependencies) {
	if dependencies == nil || dependencies.surfacePresence == nil {
		return
	}
	presencefeature.RegisterRoutes(mux, presencefeature.Dependencies{Routes: presencefeature.Routes{
		SurfacePresence: dependencies.handleSurfacePresence(),
	}})
}

func registerIdleChatRoutes(mux *http.ServeMux, dependencies *Dependencies) {
	if dependencies.idleChatOrch == nil {
		return
	}
	idlechatfeature.RegisterRoutes(mux, idlechatfeature.Dependencies{Routes: idlechatfeature.Routes{
		Start:            dependencies.handleIdleChatStart(),
		Stop:             dependencies.handleIdleChatStop(),
		Interrupt:        dependencies.handleIdleChatInterrupt(),
		Playback:         dependencies.handleIdleChatPlayback(),
		Status:           dependencies.handleIdleChatStatus(),
		Collection:       dependencies.handleIdleChatCollection(),
		Logs:             dependencies.handleIdleChatLogs(),
		Forecast:         dependencies.handleIdleChatForecast(),
		Story:            dependencies.handleIdleChatStory(),
		StorySimple:      dependencies.handleIdleChatStorySimple(),
		Episodes:         dependencies.handleIdleChatEpisodes(),
		EpisodesPrepare:  dependencies.handleIdleChatEpisodesPrepare(),
		EpisodesValidate: dependencies.handleIdleChatEpisodesValidate(),
	}})
}

func registerHealthRoutes(mux *http.ServeMux, dependencies *Dependencies, cfg *config.Config) {
	healthHandler := dependencies.buildHealthHandler(cfg)
	corefeature.RegisterRoutes(mux, corefeature.Dependencies{Routes: corefeature.Routes{
		Live: healthHandler.HandleLive, Health: healthHandler.HandleHealth, Ready: healthHandler.HandleReady,
	}})
}

// registerLLMOpsRoutes registers the LLM Ops (llmfit observation) viewer read
// APIs. Handlers are built by buildLLMOpsHandlers; nil handlers are skipped.
func registerLLMOpsRoutes(mux *http.ServeMux, dependencies *Dependencies) {
	if dependencies == nil {
		return
	}
	llmopsfeature.RegisterRoutes(mux, llmopsfeature.Dependencies{Routes: llmopsfeature.Routes{
		Nodes:       dependencies.llmOpsNodes,
		Node:        dependencies.llmOpsNode,
		NodeModels:  dependencies.llmOpsNodeModels,
		ModelMatrix: dependencies.llmOpsModelMatrix,
		Refresh:     dependencies.llmOpsRefresh,
	}})
}
