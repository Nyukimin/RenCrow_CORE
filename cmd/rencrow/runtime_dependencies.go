package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/config"
	configpolicy "github.com/Nyukimin/RenCrow_CORE/internal/adapter/config/policybundle"
	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/modulebridge"
	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/nativeharnessclient/delegation"
	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/viewer"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/actionmanager"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/agentheartbeat"
	aiworkflowapp "github.com/Nyukimin/RenCrow_CORE/internal/application/aiworkflow"
	artifactcleanupapp "github.com/Nyukimin/RenCrow_CORE/internal/application/artifactcleanup"
	backlogapp "github.com/Nyukimin/RenCrow_CORE/internal/application/backlog"
	browsertraceapp "github.com/Nyukimin/RenCrow_CORE/internal/application/browsertrace"
	complexityapp "github.com/Nyukimin/RenCrow_CORE/internal/application/complexity"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/conversationruntime"
	dciapp "github.com/Nyukimin/RenCrow_CORE/internal/application/dci"
	durablestoreapp "github.com/Nyukimin/RenCrow_CORE/internal/application/durablestore"
	gmailapp "github.com/Nyukimin/RenCrow_CORE/internal/application/gmailintake"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/heartbeat"
	historyrepairapp "github.com/Nyukimin/RenCrow_CORE/internal/application/historyrepair"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/idlechat"
	knowledgeapp "github.com/Nyukimin/RenCrow_CORE/internal/application/knowledge"
	knowledgememoryapp "github.com/Nyukimin/RenCrow_CORE/internal/application/knowledgememory"
	newsbriefapp "github.com/Nyukimin/RenCrow_CORE/internal/application/newsbrief"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/orchestrator"
	otelexportapp "github.com/Nyukimin/RenCrow_CORE/internal/application/otelexport"
	packagevalidationapp "github.com/Nyukimin/RenCrow_CORE/internal/application/packagevalidation"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/persistencequeue"
	personrelatedcatalogapp "github.com/Nyukimin/RenCrow_CORE/internal/application/personrelatedcatalog"
	coreresearch "github.com/Nyukimin/RenCrow_CORE/internal/application/research"
	sandboxapp "github.com/Nyukimin/RenCrow_CORE/internal/application/sandbox"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/service"
	skillapp "github.com/Nyukimin/RenCrow_CORE/internal/application/skillgovernance"
	superagentapp "github.com/Nyukimin/RenCrow_CORE/internal/application/superagent"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/taskcenter"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/taskmanager"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/transportmanager"
	xbookmarkworkflowapp "github.com/Nyukimin/RenCrow_CORE/internal/application/xbookmarkworkflow"
	domainagent "github.com/Nyukimin/RenCrow_CORE/internal/domain/agent"
	domainai "github.com/Nyukimin/RenCrow_CORE/internal/domain/aiworkflow"
	capdomain "github.com/Nyukimin/RenCrow_CORE/internal/domain/capability"
	domaincontext "github.com/Nyukimin/RenCrow_CORE/internal/domain/context"
	domainconversation "github.com/Nyukimin/RenCrow_CORE/internal/domain/conversation"
	domainnews "github.com/Nyukimin/RenCrow_CORE/internal/domain/newsbrief"
	domainpersona "github.com/Nyukimin/RenCrow_CORE/internal/domain/persona"
	domainskill "github.com/Nyukimin/RenCrow_CORE/internal/domain/skillgovernance"
	domaintask "github.com/Nyukimin/RenCrow_CORE/internal/domain/task"
	domaintool "github.com/Nyukimin/RenCrow_CORE/internal/domain/tool"
	domaintransport "github.com/Nyukimin/RenCrow_CORE/internal/domain/transport"
	backlogfeature "github.com/Nyukimin/RenCrow_CORE/internal/features/backlog"
	gmailinfra "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/gmailintake"
	infrahealth "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/health"
	"github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/mcp"
	aiworkflowpersistence "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/aiworkflow"
	browsertracepersistence "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/browsertrace"
	complexitypersistence "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/complexity"
	dcipersistence "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/dci"
	executionpersistence "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/execution"
	knowledgememorypersistence "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/knowledgememory"
	personapersistence "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/persona"
	policydecisionpersistence "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/policydecision"
	revenuepersistence "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/revenue"
	sandboxpersistence "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/sandbox"
	schedulerpersistence "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/scheduler"
	skillpersistence "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/skillgovernance"
	"github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/storagehost"
	superagentpersistence "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/superagent"
	workstreampersistence "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/workstream"
	xbookmarkworkflowpersistence "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/xbookmarkworkflow"
	personainfra "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persona"
	"github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/routing"
	"github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/routing/classifierlab"
	toolsinfra "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/tools"
	"github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/transport"
	"github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/userhome"
	modulecore "github.com/Nyukimin/RenCrow_CORE/modules/core"
	modulellm "github.com/Nyukimin/RenCrow_CORE/modules/llm"
	modulestt "github.com/Nyukimin/RenCrow_CORE/modules/stt"
	moduletts "github.com/Nyukimin/RenCrow_CORE/modules/tts"
	moduleworker "github.com/Nyukimin/RenCrow_CORE/modules/worker"
)

// Dependencies はアプリケーション依存関係
type runtimeCanonicalEventStore interface {
	modulecore.EventStore
	ListByTraceID(context.Context, modulecore.TraceID, int) ([]modulecore.EventEnvelope, error)
	HasPublicConversationFinalResponse(context.Context, modulecore.TraceID, modulecore.TurnID, modulecore.SessionID) (bool, error)
	Close() error
}

type Dependencies struct {
	localAgentOpsOwnerID                string
	reconcileActorGameActivity          func(context.Context, string) error
	privateTextWorkers                  map[string]privateTaskWorker
	persistenceQueue                    *persistencequeue.Queue[persistencequeue.PersistenceCommand]
	transportPersistenceQueue           *persistencequeue.Queue[persistencequeue.PersistenceCommand]
	combinedChatProcessorEligible       bool
	combinedChatAdmissionEnabled        bool
	redisHealthCheck                    func(context.Context) error
	dataCapabilityCatalog               *runtimeDataCapabilityCatalog
	mioRetrieval                        orchestrator.MioRetrievalPort
	lineHandler                         http.Handler
	telegramHandler                     http.Handler
	discordHandler                      http.Handler
	slackHandler                        http.Handler
	eventHub                            *viewer.EventHub                            // live viewer
	sessionRepository                   orchestrator.SessionRepository              // canonical Session owner used by Viewer event projections
	sessionVisibility                   *runtimeSessionVisibility                   // shared public/session-owner boundary cache
	ttsAudioAccessOwner                 *ttsAudioAccessOwner                        // canonical Session registration shared by TTS producer and reader
	monitorStore                        *viewer.MonitorStore                        // viewer monitor snapshots
	eventLogStore                       *viewer.CanonicalEventLog                   // canonical orchestrator event projection
	canonicalEventStore                 runtimeCanonicalEventStore                  // canonical append-only Event Store
	boardCommunication                  *boardCommunicationService                  // optional CORE-owned BOARD communication lifecycle
	boardCommunicationResponderServices map[string]*boardCommunicationService       // opt-in Shiro/Midori peer-only lifecycles
	boardCommunicationCancel            context.CancelFunc                          // stops the optional BOARD communication lifecycle
	boardCommunicationDone              <-chan struct{}                             // joined before persistence and EventStore shutdown
	boardCommunicationResponderCancels  []context.CancelFunc                        // stops opt-in responder lifecycles
	boardCommunicationResponderDones    []<-chan struct{}                           // joined before persistence and EventStore shutdown
	boardOwnerHTTP                      http.Handler                                // authenticated fixed-owner BOARD request API
	reportStore                         *executionpersistence.JSONLReportStore      // execution evidence store
	eventRelay                          *idleAwareEventListener                     // viewer + idlechat stop relay
	responseFirst                       *responseFirstConversationRuntime           // direct Viewer response-first v2 runtime
	viewerStatus                        http.HandlerFunc                            // viewer status API
	viewerAgents                        http.HandlerFunc                            // viewer agents API
	viewerAgentDetail                   http.HandlerFunc                            // viewer agent detail API
	tasks                               http.HandlerFunc                            // canonical Task list API
	taskDetail                          http.HandlerFunc                            // canonical Task detail API
	identityGraph                       http.HandlerFunc                            // canonical identity graph projection
	taskNotifications                   http.HandlerFunc                            // canonical Task interrupt notification API
	taskStoreIndex                      bool                                        // task_store.index.enabled: open the local Task store with its ID index
	taskStorePersist                    bool                                        // task_store.index.persist: keep the index in a sidecar file
	taskStoreRotation                   bool                                        // task_store.rotation.enabled: write the Task store to daily segments
	taskStoreSizeValve                  int64                                       // task_store.rotation.size_valve_bytes (0: default)
	taskParallelLimits                  *taskmanager.ParallelLimits                 // canonical Task admission limits, from the loaded config
	taskStore                           domaintask.Store                            // shared canonical Task persistence owner
	taskManager                         *taskmanager.Manager                        // shared canonical Task lifecycle owner
	worldProjectionCancel               context.CancelFunc                          // stops the outbound WORLD projection loop
	worldProjectionDone                 <-chan struct{}                             // closed when the projection loop exits
	worldProjectionClose                func() error                                // closes the projection outbox after the loop exits
	actionManager                       *actionmanager.Manager                      // shared canonical Action lifecycle owner
	actionStoreHealth                   infrahealth.ActionStoreReporter             // the store actionManager writes through, for /health
	nativeCoding                        *delegation.Runtime                         // shiro_native_coding_v1 admission and delegate (nil unless the profile is enabled)
	transportManager                    *transportmanager.Manager                   // shared canonical Request Response receipt owner
	playbackRecorder                    *playbackActionRecorder                     // canonical actual-playback receipt owner
	viewerLogs                          http.HandlerFunc                            // viewer logs API
	viewerPromptDebug                   http.HandlerFunc                            // LLM prompt boundary debug API
	viewerAuditSummary                  http.HandlerFunc                            // viewer audit summary API
	viewerSend                          http.HandlerFunc                            // viewer message sender
	viewerConversationEventsV2          http.HandlerFunc                            // owner/session-scoped response-first v2 public SSE
	viewerSpeechCancel                  http.HandlerFunc                            // per-turn Viewer SpeechPlan cancellation
	viewerSpeechProgress                http.HandlerFunc                            // turn-scoped Viewer playback pacing progress
	agentOps                            http.HandlerFunc                            // local authenticated Agent OPS ingress
	taskCreate                          http.HandlerFunc                            // local authenticated GAME Task creation ingress
	taskEnqueue                         http.HandlerFunc                            // local authenticated canonical Task first-run ingress
	viewerGamesStatus                   http.HandlerFunc                            // RenCrow_GAMES bridge status API
	viewerGamesResult                   http.HandlerFunc                            // RenCrow_GAMES result callback API
	viewerGamesSessions                 http.HandlerFunc                            // RenCrow_GAMES recent session observer API
	viewerGamesEvents                   http.HandlerFunc                            // RenCrow_GAMES candidate event observer API
	viewerGamesDecision                 http.HandlerFunc                            // Agent-owned game turn decision API
	viewerGamesObserverPage             http.HandlerFunc                            // RenCrow_GAMES live observer UI proxy page
	viewerGamesLaunch                   http.HandlerFunc                            // RenCrow_GAMES launch proxy (マルチペルソナ WP5)
	gameAutoplay                        *viewer.GameAutoplayService                 // ペルソナ自発プレイランナー (マルチペルソナ WP6)
	viewerGamesObserverProxy            http.HandlerFunc                            // RenCrow_GAMES live observer API proxy
	viewerTradeStatus                   http.HandlerFunc                            // RenCrow_TRADE read-only status projection
	viewerTradePolicyEvaluation         http.HandlerFunc                            // RenCrow_TRADE pure policy diagnostic evaluation
	viewerTradeRiskPreview              http.HandlerFunc                            // RenCrow_TRADE non-mutating portfolio risk preview
	viewerTradeSimulationCommit         http.HandlerFunc                            // RenCrow_TRADE simulation-only atomic portfolio commit
	viewerTradeShadowObservation        http.HandlerFunc                            // RenCrow_TRADE immutable Shadow observation record
	viewerTradeShadowOutcome            http.HandlerFunc                            // RenCrow_TRADE immutable Shadow outcome record
	viewerTradeShadowOutcomeReport      http.HandlerFunc                            // RenCrow_TRADE read-only Shadow outcome report
	viewerTradeShadowReview             http.HandlerFunc                            // RenCrow_TRADE immutable Shadow outcome review record
	viewerTradeShadowReviewReport       http.HandlerFunc                            // RenCrow_TRADE read-only Shadow review report
	historyRepairJSONL                  http.HandlerFunc                            // viewer JSONL history repair API
	packageValidation                   http.HandlerFunc                            // viewer package/update validation API
	characterRuntime                    http.HandlerFunc                            // viewer six-character conversation runtime API
	extensionHealth                     http.HandlerFunc                            // viewer plugin / extension health API
	llmOpsNodes                         http.HandlerFunc                            // LLM Ops node overview (llmfit observation)
	llmOpsNode                          http.HandlerFunc                            // LLM Ops node hardware profile
	llmOpsNodeModels                    http.HandlerFunc                            // LLM Ops node model fit listing
	llmOpsModelMatrix                   http.HandlerFunc                            // LLM Ops model x node fit matrix
	llmOpsRefresh                       http.HandlerFunc                            // LLM Ops manual refresh (re-read only)
	otelExport                          http.HandlerFunc                            // viewer OpenTelemetry export API
	artifactCleanup                     http.HandlerFunc                            // viewer stale artifact cleanup API
	repairRunner                        viewer.RepairTaskRunner                     // viewer repair Task runner
	voiceDirectHandler                  voiceDirectFinalHandler                     // VDS llm.final -> SSE
	evidenceHandler                     http.HandlerFunc                            // viewer evidence API
	evidenceDetail                      http.HandlerFunc                            // viewer evidence detail API
	evidenceSummary                     http.HandlerFunc                            // viewer evidence summary API
	glossaryRecent                      http.HandlerFunc                            // viewer glossary API
	viewerMemorySnapshot                http.HandlerFunc                            // viewer memory/news/recall API
	viewerMemoryOwner                   http.HandlerFunc                            // authenticated CMD memory owner API
	viewerMemoryChatGPTImportOwner      http.HandlerFunc                            // authenticated ChatGPT Common Raw owner API
	viewerMemoryLayers                  http.HandlerFunc                            // viewer memory layer API
	viewerMemoryEvents                  http.HandlerFunc                            // viewer L1 event/search cache API
	viewerMemoryState                   http.HandlerFunc                            // viewer memory state API
	viewerMemoryPromote                 http.HandlerFunc                            // viewer memory promote API
	viewerMemoryUser                    http.HandlerFunc                            // viewer user memory API
	viewerMemoryUserState               http.HandlerFunc                            // viewer user memory state API
	viewerMemoryUserForget              http.HandlerFunc                            // viewer user memory forget API
	viewerMemoryUserSupersede           http.HandlerFunc                            // viewer user memory supersede API
	viewerMemoryRecallPack              http.HandlerFunc                            // viewer memory recall pack API
	viewerMemoryProfilePromotions       http.HandlerFunc                            // async ProfilePromotion job API
	viewerMemoryProfileRetry            http.HandlerFunc                            // explicit ProfilePromotion retry API
	viewerRecallTraces                  http.HandlerFunc                            // viewer recall trace API
	viewerSourceRegistry                http.HandlerFunc                            // viewer source registry API
	viewerXBookmarkWorkflow             http.HandlerFunc                            // explicit X Bookmark utilization workflows
	xBookmarkLinkSummarizer             *knowledgeapp.ExternalLinkSummarizer        // external article summaries
	viewerDomainGraphAssertions         http.HandlerFunc                            // viewer domain graph assertion API
	viewerMovieDomainGraphSync          http.HandlerFunc                            // viewer movie domain graph sync API
	viewerHobbyDomainGraphSync          http.HandlerFunc                            // viewer hobby domain graph sync API
	verificationRecent                  http.HandlerFunc                            // viewer verification recent API
	verificationDetail                  http.HandlerFunc                            // viewer verification detail API
	verificationSummary                 http.HandlerFunc                            // viewer verification summary API
	toolHarnessRecent                   http.HandlerFunc                            // viewer tool harness mediation API
	globalPolicyStatus                  http.HandlerFunc                            // read-only Global Policy Bundle status API
	globalPolicyStore                   *configpolicy.Store                         // immutable active policy snapshot and reload state
	globalPolicyDecisions               http.HandlerFunc                            // read-only common policy decision evidence API
	globalPolicyDecisionStore           *policydecisionpersistence.JSONLStore       // append-only common policy decision evidence store
	dciRecent                           http.HandlerFunc                            // viewer DCI trace API
	dciSearch                           http.HandlerFunc                            // viewer DCI manual search API
	dciSearcher                         orchestrator.DCISearcher                    // message orchestrator explicit DCI trigger
	dciTraceStore                       any                                         // DCI trace store for cross-feature candidate extraction
	recallTraceStore                    orchestrator.RecallTraceStore               // DCI / recall trace API store
	sandboxStatus                       http.HandlerFunc                            // viewer sandbox promotion API
	sandboxPromotion                    http.HandlerFunc                            // viewer sandbox promotion request API
	sandboxPromotionApply               http.HandlerFunc                            // viewer sandbox promotion apply checkpoint API
	sandboxPromotionRollback            http.HandlerFunc                            // viewer sandbox promotion rollback checkpoint API
	sandboxPromotionPreview             http.HandlerFunc                            // viewer sandbox promotion diff preview API
	sandboxWorktreeCreate               http.HandlerFunc                            // viewer sandbox code worktree create API
	sandboxWorktreeClose                http.HandlerFunc                            // viewer sandbox code worktree close API
	skillGovernanceRecent               http.HandlerFunc                            // viewer skill governance API
	skillGovernanceBoot                 http.HandlerFunc                            // viewer skill governance bootstrap API
	skillContributionGate               http.HandlerFunc                            // viewer contribution gate API
	skillChangeGate                     http.HandlerFunc                            // viewer skill change gate API
	skillChangeEval                     http.HandlerFunc                            // viewer skill change eval runner API
	skillExternalPRSubmit               http.HandlerFunc                            // viewer external PR submit audit API
	skillBootstrap                      *skillapp.BootstrapService                  // runtime skill bootstrap logger
	coderProposalEvidence               orchestrator.CoderProposalEvidenceRecorder  // Coder proposal evidence files for Skill Change Eval
	workstreamStatus                    http.HandlerFunc                            // viewer workstream status API
	workstreamGoal                      http.HandlerFunc                            // viewer workstream goal API
	workstreamArtifact                  http.HandlerFunc                            // viewer workstream artifact API
	workstreamAnnotation                http.HandlerFunc                            // viewer workstream artifact annotation API
	workstreamSteering                  http.HandlerFunc                            // viewer workstream steering API
	workstreamHeartbeat                 http.HandlerFunc                            // viewer workstream heartbeat API
	workstreamVaultUpdate               http.HandlerFunc                            // viewer workstream vault update log API
	workstreamVaultReview               http.HandlerFunc                            // viewer workstream vault update review API
	workstreamVaultPreview              http.HandlerFunc                            // viewer workstream vault update preview API
	revenueStatus                       http.HandlerFunc                            // viewer revenue status API
	revenueMarket                       http.HandlerFunc                            // viewer revenue market research API
	revenueSNSPost                      http.HandlerFunc                            // viewer revenue SNS post metric API
	revenueProduct                      http.HandlerFunc                            // viewer revenue product API
	revenueCustomerVoice                http.HandlerFunc                            // viewer revenue customer voice API
	revenueEvent                        http.HandlerFunc                            // viewer revenue event API
	revenuePolicyDecision               http.HandlerFunc                            // viewer revenue policy decision API
	revenueDailyRoutine                 http.HandlerFunc                            // viewer revenue daily routine draft report API
	revenueChannelDraft                 http.HandlerFunc                            // viewer revenue channel draft API
	revenueExternalSendApply            http.HandlerFunc                            // viewer revenue external send apply audit API
	revenueOpportunities                http.HandlerFunc                            // viewer economic opportunities API
	revenueEconomicTasks                http.HandlerFunc                            // viewer economic tasks API
	revenueDeliveries                   http.HandlerFunc                            // viewer economic deliveries API
	revenueEconomicReflections          http.HandlerFunc                            // viewer economic reflections API
	revenueReflectionFromEvent          http.HandlerFunc                            // viewer reflection from revenue event API
	revenueOpportunityGoal              http.HandlerFunc                            // viewer opportunity to workstream goal API
	advisorStatus                       http.HandlerFunc                            // viewer advisor aggregate status API
	advisorRuns                         http.HandlerFunc                            // viewer advisor run records API
	advisorScores                       http.HandlerFunc                            // viewer advisor score snapshots API
	agentProfiles                       http.HandlerFunc                            // viewer agent profiles API
	agentPolicyDecisions                http.HandlerFunc                            // viewer agent policy decision traces API
	knowledgeRelations                  http.HandlerFunc                            // viewer knowledge relation expansion API
	knowledgeRelationSummary            http.HandlerFunc                            // viewer knowledge relation summary API
	personaObservation                  http.HandlerFunc                            // viewer persona observation status API
	personaDiscomfort                   http.HandlerFunc                            // viewer persona discomfort log API
	personaTrigger                      http.HandlerFunc                            // viewer persona trigger log API
	personaCanonical                    http.HandlerFunc                            // viewer persona canonical response log API
	personaObservationLog               http.HandlerFunc                            // viewer persona observation log API
	personaObservationAggregate         http.HandlerFunc                            // viewer persona daily/weekly/monthly observation aggregate API
	personaMetaUpdate                   http.HandlerFunc                            // viewer persona meta profile update API
	personaMetaUpdateReview             http.HandlerFunc                            // viewer persona meta profile update review API
	personaSession                      http.HandlerFunc                            // viewer persona interface session API
	personaRuntimeStore                 orchestrator.PersonaRuntimeRecorder         // Chat runtime persona observation recorder
	personaTriggerDefinitions           []domainpersona.TriggerDefinition           // Chat runtime trigger matcher definitions
	personaCanonicalResponses           []domainpersona.CanonicalResponseDefinition // Chat runtime canonical response definitions
	browserTraceAPIStatus               http.HandlerFunc                            // viewer browser trace to API status API
	browserTraceAPIDiscover             http.HandlerFunc                            // viewer browser trace to API discover API
	browserTraceAPIValidation           http.HandlerFunc                            // viewer browser trace API validation review API
	browserTraceAPIFetcherProposal      http.HandlerFunc                            // viewer browser trace to API fetcher proposal API
	browserTraceAPISupersede            http.HandlerFunc                            // viewer browser trace to API artifact supersede API
	complexityHotspotStatus             http.HandlerFunc                            // viewer complexity hotspot status API
	complexityHotspotScan               http.HandlerFunc                            // viewer complexity hotspot scan API
	complexityHotspotProposal           http.HandlerFunc                            // viewer complexity hotspot proposal mode API
	complexityHotspotConcreteDiff       http.HandlerFunc                            // viewer complexity concrete diff proposal API
	complexityHotspotCoderDiff          http.HandlerFunc                            // viewer complexity Coder-generated concrete diff API
	superAgentStatus                    http.HandlerFunc                            // viewer superagent harness status API
	superAgentRunPause                  http.HandlerFunc                            // viewer superagent run pause API
	superAgentRunResume                 http.HandlerFunc                            // viewer superagent run resume API
	superAgentMessageChannel            http.HandlerFunc                            // viewer message channel API
	superAgentStore                     viewer.SuperAgentStore                      // SuperAgent runtime telemetry store
	superAgentStateStore                runtimeSuperAgentStateStore                 // one canonical SuperAgent queue state owner
	superAgentStateCloser               interface{ Close() error }                  // queued SuperAgent state owner
	superAgentRunController             *superagentapp.RunController                // SuperAgent runtime pause/resume controller
	aiWorkflowStatus                    http.HandlerFunc                            // viewer AI workflow status API
	aiWorkflowProjectMemory             http.HandlerFunc                            // viewer project memory index API
	aiWorkflowWorktree                  http.HandlerFunc                            // viewer worktree registry API
	aiWorkflowCommand                   http.HandlerFunc                            // viewer command registry API
	aiWorkflowCommandRun                http.HandlerFunc                            // viewer command run API
	aiWorkflowContextUsage              http.HandlerFunc                            // viewer context usage API
	aiWorkflowContextBudget             http.HandlerFunc                            // viewer context budget check API
	aiWorkflowExternalControl           http.HandlerFunc                            // viewer external control policy check API
	aiWorkflowHeavyWorker               http.HandlerFunc                            // viewer heavy worker policy API
	aiWorkflowHeavyRuntime              http.HandlerFunc                            // viewer heavy worker runtime diagnostics API
	aiWorkflowProjectInit               http.HandlerFunc                            // viewer project init pack API
	aiWorkflowWorktreeCreate            http.HandlerFunc                            // viewer git worktree create API
	aiWorkflowWorktreeClose             http.HandlerFunc                            // viewer git worktree close API
	aiWorkflowStateStore                viewer.AIWorkflowStateStore                 // underlying state owner (separate from canonical event store)
	aiWorkflowStore                     viewer.AIWorkflowStore                      // workflow telemetry store
	schedulerStatus                     http.HandlerFunc                            // viewer in-app scheduler API
	schedulerStore                      viewer.SchedulerStore                       // in-app scheduler persistent store
	schedulerRuntimeCancel              context.CancelFunc                          // shared Scheduler due loop
	schedulerRuntimeDone                <-chan struct{}                             // joined before persistence owners close
	schedulerRuntimeWake                schedulerRuntimeWaker                       // resume a confirmed book meeting
	pronunciationCheckCancel            context.CancelFunc                          // TTS pronunciation CORE task
	taskMeetingOccurrenceExecutor       taskMeetingOccurrenceExecutor               // typed scheduler-only meeting execution
	taskMeetingBindingsReady            bool                                        // exact configured roster resolves to registered runtime actors
	taskMeetingScheduleID               modulecore.ScheduleID                       // trusted owner-issued stable scheduler identity
	knowledgeMemoryStatus               http.HandlerFunc                            // viewer knowledge memory status API
	personalArchiveCreate               http.HandlerFunc                            // viewer personal archive API
	creativeKnowledgeCreate             http.HandlerFunc                            // viewer creative knowledge API
	newsKnowledgeCreate                 http.HandlerFunc                            // viewer news knowledge API
	dailyIntakeRuleCreate               http.HandlerFunc                            // viewer daily intake rule API
	temporalMemoryCreate                http.HandlerFunc                            // viewer temporal memory marker API
	knowledgeMemoryReview               http.HandlerFunc                            // viewer knowledge memory review API
	dreamConsolidationCreate            http.HandlerFunc                            // viewer dream consolidation run API
	dreamConsolidationProposal          http.HandlerFunc                            // viewer dream consolidation proposal API
	dreamConsolidationReview            http.HandlerFunc                            // viewer dream consolidation review API
	backlogStore                        *viewer.BacklogStore                        // Backlog intake store shared by Viewer and Heartbeat
	atlasService                        *backlogapp.Service                         // Atlas lifecycle owner service
	atlasHandler                        http.HandlerFunc                            // Atlas read projection + authenticated owner API
	workstreamStore                     heartbeat.WorkstreamHeartbeatStore          // Workstream heartbeat draft runner
	revenueDailyReadStore               viewer.RevenueLister                        // Revenue owner readonly daily report projection
	taskCenter                          *taskcenter.Service                         // TaskCenter Goal owner service
	taskCenterDailySources              []taskcenter.DailySource                    // owner-colocated readonly daily sources
	taskCenterCenter                    *taskcenter.Center                          // HTTP facade over optional managed and daily owners
	taskCenterUnavailableReason         string                                      // safe startup capability state
	taskCenterUserID                    string                                      // LocalAgentOps principal copied at startup
	taskCenterUserToken                 []byte                                      // LocalAgentOps token copied at startup
	revenueStore                        heartbeat.RevenueDailyRoutineStore          // Revenue daily routine draft runner
	entryHandler                        http.HandlerFunc                            // unified entry endpoint
	chromeBridge                        http.HandlerFunc                            // chrome bridge endpoint
	chromeBridgeStatus                  http.HandlerFunc                            // chrome bridge status endpoint
	chromeBridgeEvents                  http.HandlerFunc                            // chrome bridge SSE endpoint
	distOrch                            *orchestrator.DistributedOrchestrator       // v4 distributed orchestrator
	router                              *transport.MessageRouter                    // v4 distributed mode
	localTransports                     map[string]*transport.LocalTransport        // v4 local transports
	idleChatOrch                        *idlechat.IdleChatOrchestrator              // v4 idle chat
	idleChatNightPreparationAvailable   bool                                        // safe runtime state of the native night window owner
	surfacePresence                     *surfacePresenceController                  // PORTAL Chat/IdleChat shared surface lease arbitration
	dailyNewsBriefReader                domainnews.DailyNewsBriefReader             // scheduled cache with persistent L1 fallback
	sshTransports                       map[string]domaintransport.Transport        // v4 SSH transports
	heartbeatSvc                        *heartbeat.HeartbeatService                 // heartbeat service
	gmailIntake                         *gmailapp.GmailIntake                       // scheduled Gmail source intake
	gmailDiaryWriter                    interface{ Close() error }                  // dedicated Lumina diary BOARD client
	advisorCloser                       interface{ Close() error }                  // advisor SQLite store, when configured
	researchOwner                       http.HandlerFunc                            // authenticated loopback Research business-task owner
	researchCloser                      interface{ Close() error }                  // Tools-owned Research artifact store
	durableStoreWorkflow                orchestrator.DurableStoreWorkflow           // Chat起点の永続Store判定
	durableStoreCloser                  interface{ Close() error }                  // workflow decision SQLite store
	conversationArchiveCloser           interface{ Close() error }                  // CORE-owned L2 archive and request receipts
	conversationCloser                  interface{ Close() error }                  // primary conversation manager or L1 store
	conversationBackgroundStop          func()                                      // Conversation-owned source and memory background jobs
	knowledgeMemoryToolStore            interface{ Close() error }                  // indexed Tool search store
	knowledgeMemoryViewerStore          interface{ Close() error }                  // writable Viewer store, when configured
	advisorScoreCancel                  context.CancelFunc                          // Advisor daily score job
	memoryPromotionCancel               context.CancelFunc                          // async ProfilePromotion worker
	personRelatedSummaryCancel          context.CancelFunc                          // fixed-ID related-work summary worker
	personRelatedIdentityCancel         context.CancelFunc                          // fixed-authority person identity worker
	personRelatedCollectionCancel       context.CancelFunc                          // positive movie/person D1 category collector
	toolRegistry                        capdomain.ToolRegistry                      // Phase 4: Shiro ツール共有用 ToolRegistry
	glossaryStore                       *storagehost.GlossaryStoreClient            // typed remote owner for direct database Viewer reads
	movieCatalogStore                   *storagehost.MovieCatalogClient             // typed remote owner for runtime and Viewer reads
	hobbyGraphStore                     *storagehost.HobbyGraphClient               // typed remote owner for runtime and Viewer reads
	workerToolRunner                    domaintool.RunnerV2                         // production Worker tool execution/listing boundary
	musicArtifactPlayback               toolsinfra.MusicArtifactPlaybackGateway     // authenticated Music Range playback proxy
	musicPlaybackLinkReady              bool                                        // links require the configured CMD owner proof
	movieGateway                        toolsinfra.MovieGateway                     // authenticated Movie render download proxy
	moviePlaybackLinkReady              bool                                        // links require the configured CMD owner proof
	musicGenerationReady                bool                                        // generation routing requires an observed ready Gateway capability
	musicRemixReady                     bool                                        // remix routing requires an observed ready Gateway capability
	musicControlReady                   bool                                        // control routing requires an observed ready production_control capability
	personRelatedCatalogLookup          viewer.PersonRelatedCatalogProvider         // read-only Viewer projection over the startup lookup instance
	personRelatedCatalogPeople          viewer.PersonRelatedCatalogPeopleProvider   // indexed explicitly assessed people projection
	serenaMCPClient                     serenaMCPClient                             // lifecycle owner for the connected Serena MCP process
	runtimeCapabilityRefreshCancel      context.CancelFunc                          // stops the periodic prompt capability discovery loop
	runtimeCapabilityRefreshDone        <-chan struct{}                             // joined before runtime MCP clients are stopped
	moduleChatService                   chatModuleService                           // module contract view of Chat service
	moduleLLMProviders                  map[string]modulellm.Provider               // module contract view of LLM providers
	moduleTTSProvider                   moduletts.Provider                          // module contract view of primary TTS provider
	moduleTTSPlayback                   moduletts.PlaybackStateObserver             // module contract view of Viewer playback state
	moduleSTTViewerInput                modulestt.ViewerInputObserver               // module contract view of Viewer STT input state
	moduleWorkerExecutor                moduleworker.Executor                       // module contract view of Worker executor
	moduleHealth                        http.HandlerFunc                            // module boundary health API
	sttRecorderClose                    func(context.Context) error                 // flushes the STT utterance recorder at shutdown (nil until /stt is wired)
	classifierShadow                    *classifierlab.ShadowClassifier             // observation-only classifier worker, nil in off mode
	classifierShadowCancel              context.CancelFunc                          // stops classifier shadow workers before joining them
	llmBusyTracker                      *llmBusyTracker                             // runtime LLM execution tracker for IdleChat gating
	llmGatewayProcess                   *os.Process                                 // local RenCrow_LLM process started by CORE
	webGatherDeps                       func() webGatherCLIDeps                     // web-gather diagnostics dependencies for the Public API

	boardCommunicationActorBoots map[string]*boardCommunicationBoot
	// No production source provides a physical concurrency witness yet.
	boardThreadEngineWitness   boardThreadEngineWitness
	boardThreadCapacityClient  *liveGatewayOwnerClient
	boardCommunicationRootBoot *boardCommunicationBoot
	agentHeartbeat             *agentheartbeat.Scheduler
	agentRoutine               *agentRoutineRuntime
	bookReading                *bookReadingRuntime
	gameBridgeStore            *viewer.GameBridgeStore
	gameTaskAdmission          *gameTaskRuntimeAdmission
	agentAdmission             conversationruntime.ActorAdmission
	activityReconcileSignal    chan string
	activityReconcileDone      <-chan struct{}
	agentHeartbeatStarted      bool
	agentHeartbeatCancel       context.CancelFunc
	agentHeartbeatDone         <-chan struct{}
	agentRunQueue              *superagentapp.RunQueueScheduler
}

func newConfiguredTTSAudioAccessOwner(cfg *config.Config, visibility *runtimeSessionVisibility) *ttsAudioAccessOwner {
	if cfg == nil {
		return nil
	}
	ownerID, ownerToken := viewerEventsCMDOwnerCredentials(cfg)
	return newTTSAudioAccessOwner(cfg.TTS.OutputDir, cfg.TTS.GatewayURL(), ownerID, ownerToken, visibility)
}

func configuredNativeCodingAdmission(cfg *config.Config, runtime *delegation.Runtime) (orchestrator.NativeCodingAdmission, error) {
	if cfg == nil || !cfg.NativeHarness.Profile.Enabled {
		return nil, nil
	}
	if runtime == nil {
		return nil, errors.New("shiro_native_coding_v1 runtime is unavailable for the enabled profile")
	}
	return runtime, nil
}

// Shutdown はリソースを解放
func (d *Dependencies) Shutdown() {
	queueOwnersSafeToClose := true
	if d.agentHeartbeatCancel != nil {
		d.agentHeartbeatCancel()
		if d.activityReconcileDone != nil {
			select {
			case <-d.activityReconcileDone:
			case <-time.After(5 * time.Minute):
				log.Printf("Agent activity reconciler did not stop before shutdown timeout")
				queueOwnersSafeToClose = false
			}
		}
		if d.agentHeartbeatDone != nil {
			select {
			case <-d.agentHeartbeatDone:
			case <-time.After(5 * time.Minute):
				log.Printf("Agent heartbeat scheduler did not stop before shutdown timeout")
				queueOwnersSafeToClose = false
			}
		}
	}
	if d.heartbeatSvc != nil {
		d.heartbeatSvc.Stop()
	}
	if d.gmailDiaryWriter != nil {
		if err := d.gmailDiaryWriter.Close(); err != nil {
			log.Printf("Failed to close Gmail diary BOARD client: %v", err)
		}
		d.gmailDiaryWriter = nil
	}
	if d.agentHeartbeatCancel != nil && d.agentHeartbeat != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		if err := d.agentHeartbeat.Wait(ctx); err != nil {
			log.Printf("Agent heartbeat reservations did not drain before shutdown: %v", err)
			queueOwnersSafeToClose = false
		}
		cancel()
	}
	if queueOwnersSafeToClose && d.agentRoutine != nil {
		if err := d.agentRoutine.Close(); err != nil {
			log.Printf("Failed to close agent routine store: %v", err)
		}
		d.agentRoutine = nil
	} else if d.agentRoutine != nil {
		log.Printf("Agent routine store kept open because heartbeat reservations did not fully drain")
	}
	if d.boardCommunicationCancel != nil {
		d.boardCommunicationCancel()
	}
	for _, cancel := range d.boardCommunicationResponderCancels {
		if cancel != nil {
			cancel()
		}
	}
	if d.boardCommunicationCancel != nil {
		if d.boardCommunicationDone != nil {
			<-d.boardCommunicationDone
		}
	}
	for _, done := range d.boardCommunicationResponderDones {
		if done != nil {
			<-done
		}
	}
	if d.runtimeCapabilityRefreshCancel != nil {
		d.runtimeCapabilityRefreshCancel()
		if d.runtimeCapabilityRefreshDone != nil {
			select {
			case <-d.runtimeCapabilityRefreshDone:
			case <-time.After(2 * time.Second):
				log.Printf("Runtime capability discovery did not stop before shutdown timeout")
			}
		}
	}
	if d.classifierShadow != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		closeErr := d.classifierShadow.Close(ctx)
		if closeErr != nil {
			log.Printf("Classifier shadow shutdown: %v", closeErr)
		}
		cancel()
		if summary, err := runtimeClassifierTerminationJSON(d.classifierShadow.Stats()); err != nil {
			log.Printf("Classifier shadow termination stats: %v", err)
		} else {
			log.Printf("classifier_shadow_termination=%s", summary)
		}
	}
	if d.classifierShadowCancel != nil {
		d.classifierShadowCancel()
	}
	if d.worldProjectionCancel != nil {
		d.worldProjectionCancel()
		if d.worldProjectionDone != nil {
			select {
			case <-d.worldProjectionDone:
			case <-time.After(5 * time.Second):
				log.Printf("WORLD projection loop did not stop before shutdown timeout")
			}
		}
	}
	if d.worldProjectionClose != nil {
		if err := d.worldProjectionClose(); err != nil {
			log.Printf("Failed to close WORLD projection outbox: %v", err)
		}
	}
	if d.sttRecorderClose != nil {
		// The records of utterances that were just relayed are the evidence of an
		// external effect; give them a bounded moment to reach the stores.
		ctx, cancel := context.WithTimeout(context.Background(), sttRecorderShutdownFlush)
		if err := d.sttRecorderClose(ctx); err != nil {
			log.Printf("STT utterance recorder: %v", err)
		}
		cancel()
	}
	closeNativeCodingRuntime(d.nativeCoding)
	if d.llmGatewayProcess != nil {
		if err := d.llmGatewayProcess.Kill(); err != nil && !strings.Contains(strings.ToLower(err.Error()), "already finished") {
			log.Printf("Failed to stop CORE-started RenCrow_LLM Gateway: %v", err)
		}
	}
	if d.serenaMCPClient != nil {
		d.serenaMCPClient.Stop()
	}
	if d.memoryPromotionCancel != nil {
		d.memoryPromotionCancel()
	}
	if d.personRelatedSummaryCancel != nil {
		d.personRelatedSummaryCancel()
	}
	if d.personRelatedIdentityCancel != nil {
		d.personRelatedIdentityCancel()
	}
	if d.personRelatedCollectionCancel != nil {
		d.personRelatedCollectionCancel()
	}
	if d.advisorScoreCancel != nil {
		d.advisorScoreCancel()
	}
	if d.schedulerRuntimeCancel != nil {
		d.schedulerRuntimeCancel()
	} else if d.pronunciationCheckCancel != nil {
		d.pronunciationCheckCancel()
	}
	if d.schedulerRuntimeDone != nil {
		if !waitForSchedulerWorkers(d.schedulerRuntimeDone, 30*time.Second) {
			log.Printf("Scheduler workers did not finish within the shutdown bound")
			queueOwnersSafeToClose = false
		}
	}
	if d.gameAutoplay != nil {
		d.gameAutoplay.Stop()
	}
	if d.surfacePresence != nil {
		d.surfacePresence.Close()
	}
	if d.idleChatOrch != nil {
		d.idleChatOrch.Stop()
	}
	if d.conversationBackgroundStop != nil {
		d.conversationBackgroundStop()
	}
	if d.persistenceQueue != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		if err := d.persistenceQueue.Shutdown(ctx); err != nil {
			log.Printf("Persistence queue shutdown did not fully drain: %v", err)
			queueOwnersSafeToClose = errors.Is(err, persistencequeue.ErrFailed)
		}
		cancel()
	}
	if d.advisorCloser != nil {
		if err := d.advisorCloser.Close(); err != nil {
			log.Printf("Failed to close advisor store: %v", err)
		}
	}
	if d.researchCloser != nil {
		if err := d.researchCloser.Close(); err != nil {
			log.Printf("Failed to close Research artifact store: %v", err)
		}
	}
	if d.durableStoreCloser != nil {
		if err := d.durableStoreCloser.Close(); err != nil {
			log.Printf("Failed to close durable store workflow registry: %v", err)
		}
	}
	if queueOwnersSafeToClose && d.conversationArchiveCloser != nil {
		if err := d.conversationArchiveCloser.Close(); err != nil {
			log.Printf("Failed to close Conversation Archive store: %v", err)
		}
	}
	if queueOwnersSafeToClose && d.conversationCloser != nil {
		if err := d.conversationCloser.Close(); err != nil {
			log.Printf("Failed to close Conversation runtime: %v", err)
		}
	}
	if d.knowledgeMemoryToolStore != nil {
		if err := d.knowledgeMemoryToolStore.Close(); err != nil {
			log.Printf("Failed to close Knowledge Memory Tool store: %v", err)
		}
	}
	if d.knowledgeMemoryViewerStore != nil {
		if err := d.knowledgeMemoryViewerStore.Close(); err != nil {
			log.Printf("Failed to close Knowledge Memory Viewer store: %v", err)
		}
	}
	for name, t := range d.sshTransports {
		if err := t.Close(); err != nil {
			log.Printf("Failed to close SSH transport for %s: %v", name, err)
		}
	}
	for name, t := range d.localTransports {
		if err := t.Close(); err != nil {
			log.Printf("Failed to close Local transport for %s: %v", name, err)
		}
	}
	if d.router != nil {
		d.router.Stop()
	}
	if d.toolRegistry != nil {
		if err := d.toolRegistry.Close(); err != nil {
			log.Printf("Failed to close ToolRegistry: %v", err)
		}
	}
	if queueOwnersSafeToClose {
		if closer, ok := d.superAgentStateCloser.(interface{ Close() error }); ok {
			if err := closer.Close(); err != nil {
				log.Printf("Failed to close SuperAgent Harness state store: %v", err)
			}
		}
	}
	if queueOwnersSafeToClose {
		if _, ok := d.personaRuntimeStore.(infrahealth.SQLiteCheckpointStatusReporter); ok {
			if closer, ok := d.personaRuntimeStore.(interface{ Close() error }); ok {
				if err := closer.Close(); err != nil {
					log.Printf("Failed to close Persona Architecture SQLite store: %v", err)
				}
			}
		}
		if _, ok := d.aiWorkflowStateStore.(infrahealth.SQLiteCheckpointStatusReporter); ok {
			if closer, ok := d.aiWorkflowStateStore.(interface{ Close() error }); ok {
				if err := closer.Close(); err != nil {
					log.Printf("Failed to close AI Workflow SQLite store: %v", err)
				}
			}
		}
	}
	if queueOwnersSafeToClose && d.canonicalEventStore != nil {
		if err := d.canonicalEventStore.Close(); err != nil {
			log.Printf("Failed to close Canonical Event Store: %v", err)
		}
	}
	if queueOwnersSafeToClose && d.taskManager != nil {
		if err := d.taskManager.Close(); err != nil {
			log.Printf("Failed to close Task store: %v", err)
		}
	}
	log.Println("Shutdown complete")
}

const (
	runtimeCapabilityPromptSnapshotRefreshInterval = time.Minute
	runtimeCapabilityPromptDiscoveryTimeout        = 5 * time.Second
)

type runtimeCapabilityPromptDiscovery func(context.Context) ([]domaintool.ToolMetadata, []runtimeMCPObservation, string)

type runtimeCapabilityPromptSnapshot struct {
	toolMetadata      []domaintool.ToolMetadata
	mcpObservations   []runtimeMCPObservation
	unavailableReason string
}

// runtimeCapabilityPromptSnapshotCache owns the immutable discovery projection
// used by prompts. Refreshes run on one background loop; prompt reads only load
// the last published snapshot and render it with in-memory owner observations.
type runtimeCapabilityPromptSnapshotCache struct {
	discover  runtimeCapabilityPromptDiscovery
	refreshMu sync.Mutex
	current   atomic.Pointer[runtimeCapabilityPromptSnapshot]
}

func newRuntimeCapabilityPromptSnapshotCache(discover runtimeCapabilityPromptDiscovery) *runtimeCapabilityPromptSnapshotCache {
	cache := &runtimeCapabilityPromptSnapshotCache{discover: discover}
	cache.current.Store(&runtimeCapabilityPromptSnapshot{
		unavailableReason: "Worker Tool一覧の起動時取得を待っています",
	})
	return cache
}

func runtimeCapabilityPromptDiscoveryForRunner(
	runner domaintool.RunnerV2,
	client *mcp.MCPClient,
	unavailableToolMetadata ...func() []domaintool.ToolMetadata,
) runtimeCapabilityPromptDiscovery {
	return func(ctx context.Context) ([]domaintool.ToolMetadata, []runtimeMCPObservation, string) {
		observations := observeGenericMCPClient(ctx, client)
		if runner == nil {
			return nil, observations, "Worker ToolRunnerが未接続です"
		}
		metadata, err := runner.ListTools(ctx)
		if err != nil {
			return nil, observations, "Worker Tool一覧を取得できません"
		}
		for _, loadUnavailable := range unavailableToolMetadata {
			if loadUnavailable != nil {
				metadata = append(metadata, loadUnavailable()...)
			}
		}
		return metadata, observations, ""
	}
}

func (c *runtimeCapabilityPromptSnapshotCache) refresh(ctx context.Context) {
	if c == nil {
		return
	}
	c.refreshMu.Lock()
	defer c.refreshMu.Unlock()
	if ctx == nil {
		ctx = context.Background()
	}
	refreshCtx, cancel := context.WithTimeout(ctx, runtimeCapabilityPromptDiscoveryTimeout)
	defer cancel()
	if c.discover == nil {
		c.current.Store(&runtimeCapabilityPromptSnapshot{unavailableReason: "Worker Tool一覧を取得できません"})
		return
	}
	metadata, observations, unavailableReason := c.discover(refreshCtx)
	if unavailableReason == "" && refreshCtx.Err() != nil {
		unavailableReason = "Worker Tool一覧を取得できません"
	}
	if unavailableReason != "" {
		c.current.Store(&runtimeCapabilityPromptSnapshot{
			mcpObservations:   cloneRuntimeMCPObservations(observations),
			unavailableReason: unavailableReason,
		})
		return
	}
	c.current.Store(&runtimeCapabilityPromptSnapshot{
		toolMetadata:    cloneRuntimeCapabilityToolMetadata(metadata),
		mcpObservations: cloneRuntimeMCPObservations(observations),
	})
}

func (c *runtimeCapabilityPromptSnapshotCache) start(ctx context.Context) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(runtimeCapabilityPromptSnapshotRefreshInterval)
		defer ticker.Stop()
		c.refresh(ctx)
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				c.refresh(ctx)
			}
		}
	}()
	return done
}

func (c *runtimeCapabilityPromptSnapshotCache) render(
	loadedSkills []domaincontext.SkillMetadata,
	skillManifests []domainskill.SkillManifest,
	currentObservations []runtimeMCPObservation,
) string {
	snapshot := (*runtimeCapabilityPromptSnapshot)(nil)
	if c != nil {
		snapshot = c.current.Load()
	}
	if snapshot == nil {
		snapshot = &runtimeCapabilityPromptSnapshot{unavailableReason: "Worker Tool一覧は利用できません"}
	}
	observations := make([]runtimeMCPObservation, 0, len(snapshot.mcpObservations)+len(currentObservations))
	observations = append(observations, snapshot.mcpObservations...)
	observations = append(observations, currentObservations...)
	if snapshot.unavailableReason != "" {
		return buildRuntimeCapabilityContextWithToolFailureAndSkills(
			loadedSkills,
			skillManifests,
			observations,
			snapshot.unavailableReason,
		)
	}
	available := make(map[string]struct{}, len(snapshot.toolMetadata))
	for _, metadata := range snapshot.toolMetadata {
		available[metadata.ToolID] = struct{}{}
	}
	for i := range observations {
		if exposedName := observations[i].ExposedName; exposedName != "" {
			if _, ok := available[exposedName]; !ok {
				observations[i].Available = false
				observations[i].Reason = "Observed MCP tool is unavailable in the current Worker catalog"
			}
		}
	}
	return buildRuntimeCapabilityContextWithSkills(snapshot.toolMetadata, loadedSkills, skillManifests, observations)
}

func cloneRuntimeCapabilityToolMetadata(metadata []domaintool.ToolMetadata) []domaintool.ToolMetadata {
	cloned := make([]domaintool.ToolMetadata, 0, len(metadata))
	for _, item := range metadata {
		cloned = append(cloned, domaintool.ToolMetadata{
			ToolID:            item.ToolID,
			Description:       item.Description,
			Origin:            item.Origin,
			SourceHash:        item.SourceHash,
			UnavailableReason: item.UnavailableReason,
		})
	}
	return cloned
}

func cloneRuntimeMCPObservations(observations []runtimeMCPObservation) []runtimeMCPObservation {
	return append([]runtimeMCPObservation(nil), observations...)
}

// prepareAtlasLifecycleService applies the one startup migration before
// lease recovery. Any migration or recovery failure returns no service so the
// caller cannot expose a misleading Atlas lifecycle projection.
func prepareAtlasLifecycleService(ctx context.Context, service *backlogapp.Service) (*backlogapp.Service, bool, error) {
	if service == nil {
		return nil, false, nil
	}
	migrated, err := service.MigrateLegacyAtlasLifecycle(ctx)
	if err != nil {
		return nil, false, err
	}
	if err := service.Recover(ctx); err != nil {
		return nil, migrated, err
	}
	return service, migrated, nil
}

// buildDependencies は依存関係を構築
func buildDependencies(cfg *config.Config) *Dependencies {
	classifierTestConfig, err := loadRuntimeClassifierTestConfig()
	if err != nil {
		log.Fatalf("Failed to load routing classifier test config: %v", err)
	}
	return buildDependenciesWithClassifierTestConfig(cfg, classifierTestConfig)
}

func buildDependenciesWithClassifierTestConfig(cfg *config.Config, classifierTestConfig classifierlab.Config) *Dependencies {
	deps := &Dependencies{
		taskStoreIndex: cfg.TaskStore.Index.Enabled, taskStorePersist: cfg.TaskStore.Index.Persist,
		taskStoreRotation: cfg.TaskStore.Rotation.Enabled, taskStoreSizeValve: cfg.TaskStore.Rotation.SizeValveBytes,
		taskParallelLimits: taskParallelLimitsPointer(taskParallelLimitsFromConfig(cfg)),
	}
	registerRuntimeBackupDailySource(deps, cfg)
	registerRuntimeLogMaintenanceDailySource(deps)
	registerRuntimeResilienceDailySource(deps)
	var err error
	deps.persistenceQueue, err = newRuntimePersistenceQueue()
	if err != nil {
		log.Fatalf("Failed to initialize RAM persistence queue: %v", err)
	}
	storageOwners, err := newRuntimeStorageOwnerBundle(context.Background(), cfg)
	if err != nil {
		log.Fatalf("Failed to initialize storage host owner bundle: %v", err)
	}
	expectedCriteriaRevision := ""
	if cfg.NativeHarness.Profile.Enabled {
		expectedCriteriaRevision = cfg.NativeHarness.Profile.ExpectedCriteriaRevision
	}
	if err := initializeRuntimeTaskOwnerWithCriteriaRevision(deps, cfg.WorkspaceDir, expectedCriteriaRevision, storageOwners.TaskStore); err != nil {
		log.Fatalf("Failed to initialize canonical Task lifecycle owner: %v", err)
	}
	registerRuntimeTaskStoreRotationDailySource(deps, cfg, deps.taskStore)
	if runtimeTaskStoreSupportsRAMAdmission(deps.taskStore) {
		if err := bindRuntimeOwnerPersistenceQueue(deps.taskManager, deps.persistenceQueue); err != nil {
			log.Fatalf("Failed to bind indexed Task owner to shared persistence queue: %v", err)
		}
	}
	if err := startWorldProjection(cfg, deps); err != nil {
		log.Fatalf("Failed to start WORLD projection: %v", err)
	}
	if err := runtimeStorageHostOwnerCoverageError(storageOwners); err != nil {
		log.Fatalf("Failed to initialize storage host owner coverage: %v", err)
	}
	// Open the SuperAgent queue owner before generic Action and orphan Run
	// recovery, but only after storage-owner coverage has been validated. Private
	// checkpoint Tasks are fenced into their fixed waiting state and their exact
	// receipts reconciled here; the same owner is reused for later runtime wiring.
	if cfg.SuperAgentHarness.IsEnabled() {
		var stateStore runtimeSuperAgentStateStore
		if cfg.SuperAgentHarness.Storage == "sqlite" {
			store, err := superagentpersistence.NewSQLiteStoreWithWriteQueue(cfg.SuperAgentHarness.SQLitePath, cfg.SuperAgentHarness.MaxContextPackTokens, deps.persistenceQueue)
			if err != nil {
				log.Fatalf("Failed to initialize SuperAgent Harness SQLite store: %v", err)
			}
			stateStore = store
		} else {
			store, err := superagentpersistence.NewJSONLStoreWithWriteQueue(cfg.SuperAgentHarness.LogPath, cfg.SuperAgentHarness.MaxContextPackTokens, deps.persistenceQueue)
			if err != nil {
				log.Fatalf("Failed to initialize SuperAgent Harness JSONL store: %v", err)
			}
			stateStore = store
		}
		deps.superAgentStateStore = stateStore
		if closer, ok := stateStore.(interface{ Close() error }); ok {
			deps.superAgentStateCloser = closer
		}
		recovery, err := superagentapp.RecoverPrivateTextRunQueueReceipts(context.Background(), stateStore, deps.taskManager, time.Now().UTC())
		if err != nil {
			log.Fatalf("Failed to recover private-text checkpoint Runs before generic Run recovery: %v", err)
		}
		if recovery.RecoveredRuns+recovery.QueuedResumes+recovery.ClosedReceipts+recovery.FinalReceipts+recovery.DeferredReceipts > 0 {
			log.Printf("Recovered private-text checkpoint queue state: runs=%d resumes=%d closed_receipts=%d final_receipts=%d deferred_receipts=%d", recovery.RecoveredRuns, recovery.QueuedResumes, recovery.ClosedReceipts, recovery.FinalReceipts, recovery.DeferredReceipts)
		}
	}
	runtimeActionOwner, err := newRuntimeActionOwner(cfg.WorkspaceDir, actionStoreOptions(cfg.ActionStore), deps.persistenceQueue)
	if err != nil {
		log.Fatalf("Failed to initialize canonical Action lifecycle owner: %v", err)
	}
	runtimeActionManager := runtimeActionOwner.manager
	deps.actionManager = runtimeActionManager
	deps.actionStoreHealth = runtimeActionOwner.store
	registerRuntimeActionStoreRotationDailySource(deps, cfg, runtimeActionOwner.store)
	deps.transportManager, err = newRuntimeTransportManager(cfg.WorkspaceDir, runtimeActionManager, deps.persistenceQueue)
	if err != nil {
		log.Fatalf("Failed to initialize canonical transport receipt owner: %v", err)
	}
	deps.transportPersistenceQueue = deps.persistenceQueue
	if cfg.ActionStore.VerifyRunReferencesAtStart {
		// Opt-in: every Action's Run must be owned by a Task. The restart recovery
		// below checks only the Actions it acts on.
		if err := verifyActionRunReferences(context.Background(), runtimeActionManager, deps.taskManager); err != nil {
			log.Fatalf("Failed to verify the Run reference of every Action: %v", err)
		}
		log.Printf("Verified the Run reference of every Action")
	}
	recoveredActionRuns, err := recoverActionRunsAfterRestart(context.Background(), runtimeActionManager, deps.taskManager)
	if err != nil {
		log.Fatalf("Failed to recover terminal Action runs after restart: %v", err)
	}
	if recoveredActionRuns > 0 {
		log.Printf("Recovered %d terminal Action run(s) after process restart", recoveredActionRuns)
	}
	// Action を持つ Run を終端へ回収した直後に、Action を持たないまま running で
	// 残った Run を回収する。この回収がないと再起動前に開始だけされた Task が
	// 半永久に running のままで、DestructiveTasks=1 の OPS スロットを占有し、
	// Atlas 起動リカバリと Heartbeat collection が
	// "parallel limit exceeded" で全拒否になる（Step15 本番実測）。
	recoveredOrphanRuns, err := recoverOrphanTaskRunsAfterRestart(context.Background(), runtimeActionManager, deps.taskManager)
	if err != nil {
		log.Fatalf("Failed to recover orphan task runs after restart: %v", err)
	}
	if recoveredOrphanRuns > 0 {
		log.Printf("Recovered %d orphan task run(s) after process restart", recoveredOrphanRuns)
	}
	recoveredTransportRequests, err := deps.transportManager.RecoverAfterRestart(context.Background())
	if err != nil {
		log.Fatalf("Failed to recover stale transport requests after restart: %v", err)
	}
	if recoveredTransportRequests > 0 {
		log.Printf("Recovered %d stale transport request(s) after process restart", recoveredTransportRequests)
	}
	deps.playbackRecorder, err = newPlaybackActionRecorder(runtimeActionManager, deps.taskManager, "mio")
	if err != nil {
		log.Fatalf("Failed to initialize Playback receipt owner: %v", err)
	}
	var selectedToolRegistry capdomain.ToolRegistry
	if storageOwners.ToolRegistry != nil {
		selectedToolRegistry = storageOwners.ToolRegistry
	}
	runtimeToolRegistry := buildRuntimeToolRegistry(cfg, selectedToolRegistry)
	nodeCaps := buildCapabilityRuntime(cfg, runtimeToolRegistry)
	canonicalEventStore, err := openRuntimeCanonicalEventStore(cfg.Storage.Databases.EventStore, deps.persistenceQueue)
	if err != nil {
		log.Fatalf("Failed to initialize Canonical Event Store: %v", err)
	}
	aiWorkflowStateStore := buildAIWorkflowStateStore(cfg)
	if cfg.AIWorkflow.IsEnabled() {
		if err := bindRuntimeOwnerPersistenceQueue(aiWorkflowStateStore, deps.persistenceQueue); err != nil {
			log.Printf("AI Workflow RAM persistence admission unavailable: %v", err)
		}
	}
	aiWorkflowStore := composeRuntimeAIWorkflowStore(aiWorkflowStateStore, canonicalEventStore)
	llmBusyTracker := newLLMBusyTracker()
	llmRuntime := buildLLMRuntimeProviders(cfg, aiWorkflowStore, llmBusyTracker, runtimeActionManager, deps.taskManager, deps.transportManager)
	if cfg.Prompts != nil {
		deps.privateTextWorkers = newPrivateTextWorkers(llmRuntime.Primary.PrivateTextProviders, cfg.Prompts.CharacterPrompts)
	}
	var classifier domainagent.Classifier
	classifier, deps.classifierShadow, deps.classifierShadowCancel, err = buildRuntimeClassifier(llmRuntime.Chat, cfg.Prompts.Classifier, classifierTestConfig)
	if err != nil {
		log.Fatalf("Failed to initialize routing classifier test shadow: %v", err)
	}
	ruleDictionary := routing.NewRuleDictionary()
	skillLoader := domaincontext.NewSkillsLoader("")
	runtimeSkillMetadata, skillLoadErr := skillLoader.LoadAllFromDirs(cfg.SkillGovernance.SkillRoots...)
	if skillLoadErr != nil {
		log.Printf("WARN: failed to load runtime skills: %v", skillLoadErr)
		runtimeSkillMetadata = nil
	}
	if runtimeSkillMetadata == nil {
		runtimeSkillMetadata = []domaincontext.SkillMetadata{}
	}
	runtimeSkillCatalog := toolsinfra.NewSkillCatalog(runtimeSkillMetadata)
	// Skill manifests are retained for later Skill Governance persistence.
	runtimeSkillManifests := loadSkillGovernanceManifests(cfg.SkillGovernance.SkillRoots)
	serenaWorkspace := cfg.SelfSourceDir
	if serenaWorkspace == "" {
		if abs, err := filepath.Abs(cfg.Worker.Workspace); err == nil {
			serenaWorkspace = abs
		} else {
			serenaWorkspace = cfg.Worker.Workspace
		}
	}
	serenaRuntime := newSerenaMCPRuntime(
		context.Background(),
		envBool("RENCROW_ENABLE_SERENA_MCP"),
		serenaWorkspace,
		productionSerenaMCPClientFactory,
	)
	if serenaRuntime.state == serenaMCPStateAvailable {
		log.Printf("Serena MCP ready: %d tools available", len(serenaRuntime.catalog.Entries()))
	} else {
		log.Printf("Serena MCP unavailable (%s): %s", serenaRuntime.state, serenaRuntime.reason)
	}
	toolRuntime := buildToolRuntimeWithCapabilities(
		deps.taskManager,
		cfg,
		llmRuntime.WorkerToolProvider,
		runtimeToolRegistry,
		aiWorkflowStore,
		runtimeSkillCatalog,
		serenaRuntime.catalog,
		canonicalEventStore,
		runtimeSelectedCatalogOwners{
			MovieCatalog:     storageOwners.MovieCatalog,
			HobbyGraph:       storageOwners.HobbyGraph,
			PersistenceQueue: deps.persistenceQueue,
		},
	)
	advisorRuntime, err := buildAdvisorRuntime(cfg, toolRuntime.WorkerRuntimeRunnerV2)
	if err != nil {
		log.Fatalf("Failed to initialize Advisor runtime: %v", err)
	}
	mcpClient := mcp.NewMCPClient()
	log.Printf("MCPClient initialized with %d servers", len(mcpClient.ListServers()))
	conversationRuntime := buildConversationRuntime(cfg, llmRuntime.Primary, toolRuntime.ChatRunnerV2, toolRuntime.WorkerRunnerV2, storageOwners)
	var researchDocuments coreresearch.ResearchDocumentStore
	if conversationRuntime.L1Store != nil {
		researchDocuments = conversationRuntime.L1Store
	}
	deps.researchCloser = conversationRuntime.ResearchCloser
	semanticEmbeddings, err := buildResearchSemanticEmbeddingPort(cfg)
	if err != nil {
		log.Fatalf("Research semantic index initialization failed: %v", err)
	}
	var semanticSourcePolicy coreresearch.SourcePolicy
	if cfg.Research.SemanticIndex.Enabled {
		semanticSourcePolicy = configuredResearchSourcePolicy(cfg.Research)
	}
	researchIndexBuilder, err := buildResearchDocumentIndexBuilder(cfg, researchDocuments, semanticEmbeddings, semanticSourcePolicy)
	if err != nil {
		log.Fatalf("Research semantic index initialization failed: %v", err)
	}
	if err := connectResearchRecall(conversationRuntime.ResearchEngine, toolRuntime, researchDocuments, cfg, semanticEmbeddings, semanticSourcePolicy); err != nil {
		log.Fatalf("Research recall initialization failed: %v", err)
	}
	var researchResultRecorder *coreresearch.ResultRecorder
	if conversationRuntime.ResearchEngine != nil {
		researchResultRecorder = &coreresearch.ResultRecorder{Store: conversationRuntime.ResearchEngine.Ports.Store, Tasks: deps.taskManager}
		toolRuntime.WorkerRunnerV2.WithResearchResultRecorder(researchResultRecorder)
		if toolRuntime.ChatRunnerV2 != nil {
			toolRuntime.ChatRunnerV2.WithResearchResultRecorder(researchResultRecorder)
		}
	}
	deps.researchOwner, err = newResearchOwnerHandler(cfg, conversationRuntime.ResearchEngine, deps.taskManager, researchResultRecorder, researchIndexBuilder)
	if err != nil {
		log.Fatalf("Research owner initialization failed: %v", err)
	}
	deps.combinedChatProcessorEligible = runtimeCombinedChatAdmissionEnabled(
		cfg, classifier, conversationRuntime.Engine, llmRuntime.Chat != nil, cfg.Distributed.Enabled,
	)
	deps.combinedChatAdmissionEnabled = deps.combinedChatProcessorEligible &&
		deps.transportPersistenceQueue == deps.persistenceQueue &&
		runtimeConfiguredOwnerMatchesQueue(cfg.AIWorkflow.IsEnabled(), aiWorkflowStateStore, deps.persistenceQueue)
	var selectedGlossaryOwner runtimeGlossaryRemoteOwner
	if storageOwners.GlossaryStore != nil {
		selectedGlossaryOwner = storageOwners.GlossaryStore
	}
	glossaryRuntime := buildGlossaryRuntime(cfg, selectedGlossaryOwner)
	deps.mioRetrieval = newRuntimeMioRetrieval(glossaryRuntime.IndexedLookup, conversationRuntime.CategoryRecallRegistry).
		withPreparedUserMemoryOwner(conversationRuntime.L1Store, conversationRuntime.PreparedRecallRuntime).
		withWebQueries(toolRuntime.WorkerRuntimeRunnerV2)
	// Conversation runtime may attach late-bound web_gather adapters to the
	// production Worker runner. Build the Agent snapshot only after every
	// runtime Tool has been registered so awareness and execution stay equal.
	agents := buildAgentRuntime(
		cfg,
		llmRuntime.Chat,
		llmRuntime.ChatWorker,
		llmRuntime.Worker,
		llmRuntime.Heavy,
		llmRuntime.Wild,
		classifier,
		ruleDictionary,
		toolRuntime.ChatRuntimeRunnerV2,
		toolRuntime.WorkerRuntimeRunnerV2,
		mcpClient,
		conversationRuntime.Engine,
		glossaryRuntime.RecentContext,
		conversationRuntime.Manager,
		conversationRuntime.UserMemoryStore,
		toolRuntime.SubagentMgr,
		advisorRuntime.Service,
		advisorRuntime.Policy,
	)
	applyRuntimeAgentWebResearch(agents, toolRuntime, llmRuntime.Coder1, llmRuntime.Coder2, llmRuntime.Coder3, llmRuntime.Coder4)
	sessionRuntime := buildSessionRuntime(cfg)
	if storageOwners.SessionRepository != nil {
		sessionRuntime.SessionRepo = storageOwners.SessionRepository
	}
	deps.sessionRepository = sessionRuntime.SessionRepo
	deps.sessionVisibility = newRuntimeSessionVisibility(deps.sessionRepository)
	deps.ttsAudioAccessOwner = newConfiguredTTSAudioAccessOwner(cfg, deps.sessionVisibility)
	workerExecutionService := service.NewWorkerExecutionService(cfg.Worker, deps.taskManager)
	log.Printf("WorkerExecutionService initialized (Workspace: %s, Parallel: %v)",
		cfg.Worker.Workspace, cfg.Worker.ParallelExecution)
	if serenaRuntime.client != nil {
		workerExecutionService.SetMCPToolCaller(&workerMCPObservationCaller{runner: toolRuntime.WorkerRuntimeRunnerV2, catalog: serenaRuntime.catalog})
	}

	deps.serenaMCPClient = serenaRuntime.client
	deps.canonicalEventStore = canonicalEventStore
	dataRecallRegistry := toolRuntime.DataRecallRegistry
	dataWriteRegistry := toolRuntime.DataWriteRegistry
	if err := registerRuntimeDataRecallCanonicalEvents(dataRecallRegistry, canonicalEventStore); err != nil {
		log.Fatalf("Failed to register Canonical Event data recall: %v", err)
	}
	deps.conversationArchiveCloser = conversationRuntime.ArchiveCloser
	deps.conversationCloser = conversationRuntime.Closer
	if conversationRuntime.Manager != nil {
		deps.redisHealthCheck = conversationRuntime.Manager.RedisHealth
		if cfg.Heartbeat.AgentSchedulerEnabled {
			deps.bookReading, err = newBookReadingRuntime(cfg, conversationRuntime.Manager)
			if err != nil {
				log.Fatalf("Failed to configure agent bookshelf: %v", err)
			}
		}
	}
	if toolRuntime.MovieCatalogLookup != nil {
		if err := registerRuntimeDataWriteMovieCatalog(dataWriteRegistry, toolRuntime.MovieCatalogLookup); err != nil {
			log.Fatalf("Failed to register Movie Catalog data write: %v", err)
		}
		if err := registerRuntimeDataRecallMovieCatalog(dataRecallRegistry, toolRuntime.MovieCatalogLookup); err != nil {
			log.Fatalf("Failed to register Movie Catalog data recall: %v", err)
		}
	}
	if toolRuntime.MusicCatalogLookup != nil {
		if err := registerRuntimeDataWriteHobbyGraph(dataWriteRegistry, toolRuntime.MusicCatalogLookup); err != nil {
			log.Fatalf("Failed to register Hobby Graph data write: %v", err)
		}
		if err := registerRuntimeDataRecallHobbyGraph(dataRecallRegistry, toolRuntime.MusicCatalogLookup); err != nil {
			log.Fatalf("Failed to register Hobby Graph data recall: %v", err)
		}
	}
	if runtimeToolRegistry != nil {
		if err := registerRuntimeDataRecallToolRegistry(dataRecallRegistry, runtimeToolRegistry); err != nil {
			log.Fatalf("Failed to register Tool Registry data recall: %v", err)
		}
		if err := registerRuntimeDataWriteToolRegistry(dataWriteRegistry, cfg.WorkspaceDir, runtimeToolRegistry); err != nil {
			log.Fatalf("Failed to register Tool Registry data write: %v", err)
		}
	}
	if conversationRuntime.L1Store != nil {
		if err := registerRuntimeDataRecallConversationL1(dataRecallRegistry, conversationRuntime.L1Store); err != nil {
			log.Fatalf("Failed to register Conversation L1 data recall: %v", err)
		}
		if err := registerRuntimeDataWriteConversationL1(dataWriteRegistry, conversationRuntime.L1Store); err != nil {
			log.Fatalf("Failed to register Conversation L1 data write: %v", err)
		}
	}
	if conversationRuntime.L1Store != nil && conversationRuntime.ArchiveStore != nil {
		if err := registerRuntimeDataRecallConversationArchive(dataRecallRegistry, conversationRuntime.ArchiveStore); err != nil {
			log.Fatalf("Failed to register Conversation Archive data recall: %v", err)
		}
		if err := registerRuntimeDataWriteConversationArchive(dataWriteRegistry, conversationRuntime.L1Store, conversationRuntime.ArchiveStore); err != nil {
			log.Fatalf("Failed to register Conversation Archive data write: %v", err)
		}
	}
	if glossaryRuntime.IndexedLookup != nil {
		var err error
		if glossaryRuntime.CandidateStore != nil {
			err = registerRuntimeDataRecallGlossary(dataRecallRegistry, glossaryRuntime.IndexedLookup, glossaryRuntime.CandidateStore)
		} else {
			err = registerRuntimeDataRecallGlossary(dataRecallRegistry, glossaryRuntime.IndexedLookup)
		}
		if err != nil {
			log.Fatalf("Failed to register Glossary data recall: %v", err)
		}
	}
	if glossaryRuntime.CandidateStore != nil {
		if err := registerRuntimeDataWriteGlossary(dataWriteRegistry, glossaryRuntime.CandidateStore); err != nil {
			log.Fatalf("Failed to register Glossary data write: %v", err)
		}
	}
	var selectedDurableStore durablestoreapp.Store
	if storageOwners.DurableWorkflow != nil {
		selectedDurableStore = storageOwners.DurableWorkflow
	}
	durableStoreWorkflow, durableStoreCloser, err := buildDurableStoreRuntime(cfg, selectedDurableStore)
	if err != nil {
		log.Fatalf("Failed to initialize durable store workflow: %v", err)
	}
	deps.durableStoreWorkflow = durableStoreWorkflow
	deps.durableStoreCloser = durableStoreCloser
	if durableRecallStore, ok := durableStoreCloser.(durablestoreapp.Store); ok {
		if err := registerRuntimeDataRecallDurableStoreWorkflow(dataRecallRegistry, durableRecallStore); err != nil {
			log.Fatalf("Failed to register Durable Store data recall: %v", err)
		}
		if err := registerRuntimeDataWriteDurableStoreWorkflow(dataWriteRegistry, durableStoreWorkflow); err != nil {
			log.Fatalf("Failed to register Durable Store data write: %v", err)
		}
	}
	deps.globalPolicyStore = configpolicy.NewStore(cfg.WorkspaceDir)
	globalPolicy := deps.globalPolicyStore.Status()
	deps.globalPolicyStatus = viewer.HandleGlobalPolicyStatus(deps.globalPolicyStore)
	policyDecisionStore, err := policydecisionpersistence.NewJSONLStore(filepath.Join(cfg.WorkspaceDir, "logs", "policy_decisions.jsonl"))
	if err != nil {
		log.Printf("Global policy decision store unavailable: %v", err)
	} else {
		deps.globalPolicyDecisionStore = policyDecisionStore
		deps.globalPolicyDecisions = viewer.HandlePolicyDecisions(policyDecisionStore)
	}
	if err := wireRuntimeTradeInvestmentRoutes(
		context.Background(),
		cfg,
		dataRecallRegistry,
		dataWriteRegistry,
		deps.globalPolicyStore,
		deps.globalPolicyDecisionStore,
	); err != nil {
		log.Fatalf("Failed to register TRADE investment data routes: %v", err)
	}
	deps.viewerTradeStatus = newTradeStatusHandler(cfg)
	deps.viewerTradePolicyEvaluation = newTradePolicyEvaluationHandler(cfg, deps.globalPolicyStore, deps.globalPolicyDecisionStore)
	deps.viewerTradeRiskPreview = newTradeRiskPreviewHandler(cfg, deps.globalPolicyStore, deps.globalPolicyDecisionStore)
	deps.viewerTradeSimulationCommit = newTradeSimulationCommitHandler(cfg, deps.globalPolicyStore, deps.globalPolicyDecisionStore)
	deps.viewerTradeShadowObservation = newTradeShadowObservationHandler(cfg, deps.globalPolicyStore, deps.globalPolicyDecisionStore)
	deps.viewerTradeShadowOutcome = newTradeShadowOutcomeHandler(cfg, deps.globalPolicyStore, deps.globalPolicyDecisionStore)
	deps.viewerTradeShadowOutcomeReport = newTradeShadowOutcomeReportHandler(cfg)
	deps.viewerTradeShadowReview = newTradeShadowReviewHandler(cfg, deps.globalPolicyStore, deps.globalPolicyDecisionStore)
	deps.viewerTradeShadowReviewReport = newTradeShadowReviewReportHandler(cfg)
	log.Printf(
		"Global Policy Bundle state=%s contract=%s revision=%s",
		globalPolicy.State,
		globalPolicy.ContractRevision,
		globalPolicy.BundleRevision,
	)
	deps.advisorCloser = advisorRuntime.Closer
	if err := registerRuntimeDataRecallAdvisor(dataRecallRegistry, advisorRuntime.Store); err != nil {
		log.Fatalf("Failed to register Advisor data recall: %v", err)
	}
	advisorOwnerStore, ok := advisorRuntime.Store.(runtimeAdvisorAdoptionStore)
	if !ok {
		log.Fatalf("Failed to initialize Advisor data write owner store")
	}
	if err := registerRuntimeDataWriteAdvisor(dataWriteRegistry, advisorOwnerStore); err != nil {
		log.Fatalf("Failed to register Advisor data write: %v", err)
	}
	if err := registerRuntimeDataRecallAdvisorAdoptions(dataRecallRegistry, advisorOwnerStore); err != nil {
		log.Fatalf("Failed to register Advisor adoption data recall: %v", err)
	}
	deps.advisorStatus = viewer.HandleAdvisorsStatus(viewer.AdvisorStatusOptions{
		Store: advisorRuntime.Store, AdvisorProfiles: advisorRuntime.Profiles, AgentProfiles: advisorRuntime.AgentProfiles,
	})
	deps.advisorRuns = viewer.HandleAdvisorRuns(advisorRuntime.Store)
	deps.advisorScores = viewer.HandleAdvisorScores(advisorRuntime.Store)
	deps.agentProfiles = viewer.HandleAgentProfiles(advisorRuntime.AgentProfiles)
	deps.agentPolicyDecisions = viewer.HandleAgentPolicyDecisions(advisorRuntime.Store)
	knowledgeRelationOptions := viewer.KnowledgeRelationHandlerOptions{
		Store: conversationRuntime.L1Store, Enabled: cfg.KnowledgeRelation.Enabled, MaxHops: cfg.KnowledgeRelation.MaxHops,
	}
	deps.knowledgeRelations = viewer.HandleKnowledgeRelations(knowledgeRelationOptions)
	deps.knowledgeRelationSummary = viewer.HandleKnowledgeRelationSummary(knowledgeRelationOptions)
	deps.llmBusyTracker = llmBusyTracker
	deps.moduleLLMProviders = llmRuntime.ModuleProviders
	deps.moduleWorkerExecutor = modulebridge.NewRuntimeWorkerExecutor(workerExecutionService)
	deps.moduleTTSPlayback = ttsPlaybackStateObserver{}
	if ttsSel, ok := buildPrimaryTTSProvider(cfg); ok {
		deps.moduleTTSProvider = ttsSel.Module
	}
	deps.glossaryRecent = glossaryRuntime.RecentHandler
	deps.toolRegistry = runtimeToolRegistry
	deps.glossaryStore = storageOwners.GlossaryStore
	deps.movieCatalogStore = storageOwners.MovieCatalog
	deps.hobbyGraphStore = storageOwners.HobbyGraph
	deps.knowledgeMemoryToolStore = toolRuntime.KnowledgeMemoryToolStore
	deps.workerToolRunner = toolRuntime.WorkerRuntimeRunnerV2
	deps.musicArtifactPlayback = toolRuntime.MusicArtifactPlayback
	deps.musicPlaybackLinkReady = toolRuntime.MusicPlaybackLinkReady
	deps.movieGateway = toolRuntime.MovieGateway
	deps.moviePlaybackLinkReady = toolRuntime.MoviePlaybackLinkReady
	deps.musicGenerationReady = toolRuntime.MusicGenerationReady
	deps.musicRemixReady = toolRuntime.MusicRemixReady
	deps.musicControlReady = toolRuntime.MusicControlReady
	if toolRuntime.PersonRelatedSummaryWorker != nil {
		deps.personRelatedSummaryCancel = startRuntimePersonRelatedSummaryWorker(
			toolRuntime.PersonRelatedSummaryWorker,
			newBackgroundJobFailureReporter(deps.eventRelay),
		)
	}
	if toolRuntime.PersonRelatedIdentityWorker != nil {
		deps.personRelatedIdentityCancel = startRuntimePersonRelatedIdentityWorker(
			toolRuntime.PersonRelatedIdentityWorker,
			newBackgroundJobFailureReporter(deps.eventRelay),
		)
	}
	if toolRuntime.PersonRelatedCollectionWorker != nil {
		deps.personRelatedCollectionCancel = startRuntimePersonRelatedCollectionWorker(
			toolRuntime.PersonRelatedCollectionWorker,
			newBackgroundJobFailureReporter(deps.eventRelay),
		)
	}
	registerRuntimePersonRelatedDailySource(
		deps,
		cfg,
		toolRuntime.PersonRelatedCollectionWorker,
		toolRuntime.PersonRelatedSummaryWorker,
		toolRuntime.PersonRelatedIdentityWorker,
	)
	if toolRuntime.PersonRelatedCatalogLookup != nil {
		lookup := toolRuntime.PersonRelatedCatalogLookup
		deps.personRelatedCatalogLookup = func(ctx context.Context, personID, category string, limit int) (personrelatedcatalogapp.LookupResult, error) {
			return lookup.LookupByPersonID(ctx, personID, category, limit)
		}
		deps.personRelatedCatalogPeople = lookup.EligiblePeople
	} else {
		deps.personRelatedCatalogLookup = nil
		deps.personRelatedCatalogPeople = nil
	}
	deps.dataCapabilityCatalog = toolRuntime.DataCapabilityCatalog
	deps.backlogStore = viewer.NewBacklogStore(filepath.Join(cfg.WorkspaceDir, "logs", "backlog.jsonl"))
	workflowResults := xbookmarkworkflowpersistence.NewJSONLStore(filepath.Join(cfg.WorkspaceDir, "logs", "x_bookmark_workflows.jsonl"))
	deps.xBookmarkLinkSummarizer = knowledgeapp.NewExternalLinkSummarizer(llmRuntime.Worker, "shiro")
	if conversationRuntime.L1Store == nil {
		deps.viewerXBookmarkWorkflow = viewer.HandleXBookmarkWorkflow(nil)
	} else {
		workflowService := xbookmarkworkflowapp.NewService(
			conversationRuntime.L1Store,
			workflowResults,
			llmRuntime.Worker,
			newConfiguredImageGateway(cfg),
			deps.backlogStore,
		)
		deps.viewerXBookmarkWorkflow = viewer.HandleXBookmarkWorkflow(workflowService)
	}
	deps.schedulerStore = schedulerpersistence.NewJSONLStore(filepath.Join(cfg.WorkspaceDir, "logs", "scheduler"))
	deps.schedulerStatus = viewer.HandleScheduler(deps.schedulerStore)
	deps.historyRepairJSONL = viewer.HandleHistoryRepairJSONL(historyrepairapp.NewJSONLRepairService(
		cfg.WorkspaceDir,
		filepath.Join(cfg.WorkspaceDir, "logs", "history_repair.jsonl"),
	))
	deps.packageValidation = viewer.HandlePackageValidation(packagevalidationapp.NewService(cfg.WorkspaceDir))
	deps.otelExport = viewer.HandleOTelExport(otelexportapp.NewService(os.Getenv("RENCROW_OTEL_ENDPOINT")))
	deps.artifactCleanup = viewer.HandleArtifactCleanup(artifactcleanupapp.NewService(
		cfg.WorkspaceDir,
		filepath.Join(cfg.WorkspaceDir, "logs", "artifact_cleanup.jsonl"),
	))
	reportPath := defaultExecutionReportPath(cfg.WorkspaceDir)
	gamePlayProvider := selectChatConversationProvider(llmRuntime.ChatWorker, llmRuntime.Chat)
	buildViewerRuntimeHandlers(
		cfg,
		deps,
		conversationRuntime.L1Store,
		conversationRuntime.Manager,
		reportPath,
		gamePlayProvider,
		newGameAgentDecisionService(agents, llmRuntime.Primary.GameTurnProviders, cfg.Prompts.CharacterPrompts),
	)
	projectionRestoreContext, cancelProjectionRestore := context.WithTimeout(context.Background(), canonicalEventProjectionRestoreTimeout)
	projectionRestoreErr := deps.eventRelay.RestoreCanonicalProjection(projectionRestoreContext)
	cancelProjectionRestore()
	if projectionRestoreErr != nil {
		log.Fatalf("Failed to restore canonical Viewer event projection: %v", projectionRestoreErr)
	}
	if defaultTaskStorePath(cfg.WorkspaceDir) != "" && deps.taskManager == nil {
		log.Fatal("Failed to initialize canonical Task lifecycle owner")
	}
	deps.webGatherDeps = newWebGatherDiagnosticsDeps(cfg, conversationRuntime.L1Store)
	deps.advisorScoreCancel = startAdvisorScoreJob(
		advisorRuntime.Store,
		advisorRuntime.Profiles,
		newBackgroundJobFailureReporter(deps.eventRelay),
	)
	if conversationRuntime.ProfilePromotion != nil {
		memoryPromotionRunner, err := newActionMemoryPromotionRunner(
			conversationRuntime.ProfilePromotion,
			runtimeActionManager,
			deps.taskManager,
			"midori",
		)
		if err != nil {
			log.Fatalf("Failed to connect Memory Promotion to execution owners: %v", err)
		}
		deps.memoryPromotionCancel = startMemoryPromotionWorker(
			memoryPromotionRunner,
			llmBusyTracker,
			time.Duration(cfg.Conversation.ProfilePromotionIdleGraceSeconds)*time.Second,
			time.Duration(cfg.Conversation.ProfilePromotionTimeoutSeconds)*time.Second,
			newBackgroundJobFailureReporter(deps.eventRelay),
		)
	}
	deps.conversationBackgroundStop = startConversationBackgroundJobs(cfg, conversationRuntime, deps.eventRelay, deps.canonicalEventStore)
	registerRuntimeMemoryDailySource(deps, cfg, conversationRuntime.L1Store, memoryLifecycleJobConfigFromEnv(time.Now))
	registerRuntimeArchiveParquetDailySource(deps)
	if toolRuntime.ToolMediationRecorder != nil {
		deps.toolHarnessRecent = viewer.HandleToolHarnessRecent(toolRuntime.ToolMediationRecorder)
	}
	if toolRuntime.ActionManager != nil {
		runtimeActionManager = toolRuntime.ActionManager
	}
	if cfg.SkillGovernance.IsEnabled() {
		type skillGovernanceRuntimeStore interface {
			viewer.SkillGovernanceStore
			SaveSkillManifest(context.Context, domainskill.SkillManifest) error
			ListSkillManifests(context.Context, int) ([]domainskill.SkillManifest, error)
			SaveCoderTranscriptEntry(context.Context, domainskill.CoderTranscriptEntry) error
			ListCoderTranscriptEntries(context.Context, int) ([]domainskill.CoderTranscriptEntry, error)
		}
		var skillStore skillGovernanceRuntimeStore
		if cfg.SkillGovernance.Storage == "sqlite" {
			store, err := skillpersistence.NewSQLiteStore(cfg.SkillGovernance.SQLitePath)
			if err != nil {
				log.Fatalf("Failed to initialize Skill Governance SQLite store: %v", err)
			}
			skillStore = store
		} else {
			skillStore = skillpersistence.NewJSONLStore(cfg.SkillGovernance.RegistryPath)
		}
		for _, manifest := range runtimeSkillManifests {
			if err := skillStore.SaveSkillManifest(context.Background(), manifest); err != nil {
				log.Printf("WARN: failed to record skill manifest %s: %v", manifest.SkillID, err)
			}
		}
		deps.skillBootstrap = skillapp.NewBootstrapService(skillStore)
		if err := registerRuntimeDataRecallSkillGovernance(dataRecallRegistry, skillStore); err != nil {
			log.Fatalf("Failed to register Skill Governance data recall: %v", err)
		}
		skillOwnerStore, ok := skillStore.(runtimeSkillContributionGateStore)
		if !ok {
			log.Fatalf("Failed to initialize Skill Governance data write owner store")
		}
		if err := registerRuntimeDataWriteSkillGovernance(dataWriteRegistry, skillOwnerStore); err != nil {
			log.Fatalf("Failed to register Skill Governance data write: %v", err)
		}
		if err := registerRuntimeDataRecallSkillContributionGates(dataRecallRegistry, skillOwnerStore); err != nil {
			log.Fatalf("Failed to register Skill Governance contribution gate data recall: %v", err)
		}
		deps.coderProposalEvidence = skillapp.NewCoderEvidenceService("").WithTranscriptStore(skillStore)
		deps.skillGovernanceRecent = viewer.HandleSkillGovernanceRecent(skillStore)
		deps.skillGovernanceBoot = viewer.HandleSkillGovernanceBootstrap(skillStore)
		deps.skillContributionGate = viewer.HandleSkillGovernanceContributionGate(skillStore)
		deps.skillChangeGate = viewer.HandleSkillGovernanceSkillChange(skillStore)
		deps.skillChangeEval = viewer.HandleSkillGovernanceSkillChangeEval(skillStore)
		deps.skillExternalPRSubmit = viewer.HandleSkillGovernanceExternalPRSubmit(skillStore, runtimeActionManager)
	}
	if cfg.DCI.IsEnabled() {
		dciStore, err := dcipersistence.NewSQLiteStore(cfg.DCI.SQLitePath)
		if err != nil {
			log.Fatalf("Failed to initialize DCI SQLite store: %v", err)
		}
		deps.dciTraceStore = dciStore
		if err := registerRuntimeDataRecallDCI(dataRecallRegistry, dciStore); err != nil {
			log.Fatalf("Failed to register DCI data recall: %v", err)
		}
		if canonicalEventStore != nil && conversationRuntime.L1Store != nil && conversationRuntime.ArchiveStore != nil {
			identityEvidenceVerifier := dcipersistence.NewIdentityEvidenceVerifier(dciStore, canonicalEventStore, conversationRuntime.L1Store, conversationRuntime.ArchiveStore)
			if err := registerRuntimeDataRecallDCIIdentityEvidence(dataRecallRegistry, identityEvidenceVerifier); err != nil {
				log.Fatalf("Failed to register DCI identity evidence data recall: %v", err)
			}
		} else {
			log.Printf("WARN: DCI identity evidence data recall unavailable: owner dependencies missing")
		}
		deps.dciRecent = viewer.HandleDCIRecent(dciStore)
		dciOptions := []dciapp.Option{
			dciapp.WithToolRunner(toolRuntime.WorkerRuntimeRunnerV2),
			dciapp.WithSkillBootstrap(deps.skillBootstrap),
			dciapp.WithEventAppender(canonicalEventStore),
		}
		if conversationRuntime.L1Store != nil {
			dciOptions = append(dciOptions, dciapp.WithSourceCandidateStore(dcipersistence.NewL1SourceCandidateStore(conversationRuntime.L1Store, "kb:dci")))
			dciOptions = append(dciOptions, dciapp.WithSourceMetadataRanker(dcipersistence.NewL1SourceMetadataRanker(conversationRuntime.L1Store)))
			dciOptions = append(dciOptions, dciapp.WithSourceCandidateProvider(dcipersistence.NewL1KnowledgeFTSCandidateProvider(conversationRuntime.L1Store, cfg.DCI.KnowledgeFTSDomains)))
		}
		if conversationRuntime.Manager != nil {
			dciOptions = append(dciOptions, dciapp.WithSourceCandidateProvider(dcipersistence.NewVectorKBCandidateProvider(conversationRuntime.Manager, cfg.DCI.KnowledgeFTSDomains)))
		}
		// セッションログ候補プロバイダーを構築（設定またはデフォルト）
		sessionLogSources := buildSessionLogSources(cfg)
		if len(sessionLogSources) > 0 {
			dciOptions = append(dciOptions, dciapp.WithSourceCandidateProvider(
				dcipersistence.NewSessionLogCandidateProvider(sessionLogSources),
			))
			log.Printf("DCI session log sources registered: %d source(s)", len(sessionLogSources))
		}

		// セッションログディレクトリをCorpusAllowlistに自動追加
		allowlist := cfg.DCI.CorpusAllowlist
		for _, src := range sessionLogSources {
			allowlist = append(allowlist, os.ExpandEnv(src.PathDir))
		}

		const dciExecutorID = "shiro"
		dciExplorer := dciapp.NewExplorer(dciapp.Config{
			Enabled:           cfg.DCI.IsEnabled(),
			ActorKind:         "agent",
			ActorID:           dciExecutorID,
			Allowlist:         allowlist,
			DenylistPatterns:  cfg.DCI.CorpusDenylist,
			ExplicitKeywords:  cfg.DCI.ExplicitKeywords,
			MaxSeconds:        cfg.DCI.MaxSeconds,
			MaxSteps:          cfg.DCI.MaxSteps,
			MaxCandidateFiles: cfg.DCI.MaxCandidateFiles,
			MaxFilesRead:      cfg.DCI.MaxFilesRead,
			MaxEvidence:       cfg.DCI.MaxEvidence,
			MaxSnippetChars:   cfg.DCI.MaxSnippetChars,
		}, dciStore, dciOptions...)
		dciOwnedSearcher, err := dciapp.NewOwnedSearcher(dciExplorer, runtimeActionManager)
		if err != nil {
			log.Fatalf("Failed to initialize DCI Action owner: %v", err)
		}
		if err := registerRuntimeDataWriteDCI(dataWriteRegistry, dciStore, dciOwnedSearcher); err != nil {
			log.Fatalf("Failed to register DCI data write: %v", err)
		}
		if err := registerRuntimeDataRecallDCISearchResult(dataRecallRegistry, dciStore); err != nil {
			log.Fatalf("Failed to register DCI exact search result data recall: %v", err)
		}
		deps.dciSearcher = dciOwnedSearcher
		var dciOwnerToken []byte
		if cfg.LocalAgentOps.Enabled {
			if token, err := readAgentOpsToken(cfg.LocalAgentOps.AuthTokenFile); err != nil {
				log.Printf("DCI owner API unavailable: %v", err)
			} else {
				dciOwnerToken = token
			}
		}
		deps.dciSearch = viewer.NewDCISearchHandler(dciOwnedSearcher, deps.taskManager, cfg.LocalAgentOps.UserID, dciExecutorID, dciOwnerToken)
	}
	type sandboxRuntimeStore interface {
		viewer.SandboxLister
		viewer.SandboxPromotionStore
		sandboxapp.WorktreeSandboxStore
	}
	var sandboxStore sandboxRuntimeStore
	var promotionDiffPreviewer *sandboxapp.PromotionDiffApplier
	if !cfg.Sandbox.Enabled {
		deps.sandboxStatus = viewer.HandleSandboxStatus(nil)
	}
	if cfg.Sandbox.Enabled {
		if cfg.Sandbox.Storage == "sqlite" {
			store, err := sandboxpersistence.NewSQLiteStore(cfg.Sandbox.SQLitePath)
			if err != nil {
				log.Fatalf("failed to initialize sandbox sqlite store: %v", err)
			}
			sandboxStore = store
		} else {
			sandboxStore = sandboxpersistence.NewJSONLStore(filepath.Join(cfg.WorkspaceDir, "logs", "sandbox"))
		}
		deps.sandboxStatus = viewer.HandleSandboxStatus(sandboxStore)
		if err := registerRuntimeDataRecallSandbox(dataRecallRegistry, sandboxStore); err != nil {
			log.Fatalf("Failed to register Sandbox data recall: %v", err)
		}
		sandboxOwnerStore, ok := sandboxStore.(runtimeSandboxPromotionGateStore)
		if !ok {
			log.Fatalf("Failed to initialize Sandbox data write owner store")
		}
		if err := registerRuntimeDataWriteSandbox(dataWriteRegistry, sandboxOwnerStore); err != nil {
			log.Fatalf("Failed to register Sandbox data write: %v", err)
		}
		if err := registerRuntimeDataRecallSandboxPromotionGates(dataRecallRegistry, sandboxOwnerStore); err != nil {
			log.Fatalf("Failed to register Sandbox promotion gate data recall: %v", err)
		}
		deps.sandboxPromotion = viewer.HandleSandboxPromotionRequest(sandboxStore)
		promotionDiffPreviewer = sandboxapp.NewPromotionDiffApplier(
			filepath.Join(cfg.WorkspaceDir, cfg.Sandbox.Root),
			cfg.Sandbox.Promotion.ApplyRoot,
		).WithExecutionOwners(runtimeActionManager, deps.taskManager, "shiro")
		deps.sandboxPromotionPreview = viewer.HandleSandboxPromotionDiffPreview(promotionDiffPreviewer)
		var promotionDiffApplier *sandboxapp.PromotionDiffApplier
		if cfg.Sandbox.Promotion.ApplyRoot != "" {
			promotionDiffApplier = promotionDiffPreviewer
		}
		deps.sandboxPromotionApply = viewer.HandleSandboxPromotionApplyWithVerifierAndApplier(
			sandboxStore,
			sandboxapp.NewPostApplyVerificationRunner(toolRuntime.WorkerRuntimeRunnerV2, filepath.Join(cfg.WorkspaceDir, cfg.Sandbox.Root)),
			promotionDiffApplier,
		)
		if promotionDiffApplier != nil {
			deps.sandboxPromotionRollback = viewer.HandleSandboxPromotionRollback(sandboxStore, promotionDiffApplier)
		}
	}
	var workstreamStore viewer.WorkstreamStore
	if cfg.Workstream.IsEnabled() {
		if cfg.Workstream.Storage == "sqlite" {
			store, err := workstreampersistence.NewSQLiteStoreWithVault(cfg.Workstream.SQLitePath, cfg.Workstream.VaultRoot)
			if err != nil {
				log.Fatalf("Failed to initialize Workstream SQLite store: %v", err)
			}
			workstreamStore = store
		} else {
			workstreamStore = workstreampersistence.NewJSONLStoreWithVault(cfg.Workstream.LogPath, cfg.Workstream.VaultRoot)
		}
		deps.workstreamStore = workstreamStore
		if err := registerRuntimeDataRecallWorkstream(dataRecallRegistry, workstreamStore); err != nil {
			log.Fatalf("Failed to register Workstream data recall: %v", err)
		}
		ownerStore, ok := workstreamStore.(runtimeWorkstreamGoalStore)
		if !ok {
			log.Fatalf("Failed to initialize Workstream data write owner store")
		}
		if err := registerRuntimeDataWriteWorkstream(dataWriteRegistry, ownerStore); err != nil {
			log.Fatalf("Failed to register Workstream data write: %v", err)
		}
		deps.workstreamStatus = viewer.HandleWorkstreamStatus(workstreamStore)
		deps.workstreamGoal = viewer.HandleWorkstreamGoalCreate(workstreamStore)
		deps.workstreamArtifact = viewer.HandleWorkstreamArtifactCreate(workstreamStore)
		deps.workstreamAnnotation = viewer.HandleWorkstreamAnnotationCreate(workstreamStore)
		deps.workstreamSteering = viewer.HandleWorkstreamSteeringCreate(workstreamStore)
		deps.workstreamHeartbeat = viewer.HandleWorkstreamHeartbeatCreate(workstreamStore)
		deps.workstreamVaultUpdate = viewer.HandleWorkstreamVaultUpdateCreate(workstreamStore)
		deps.workstreamVaultReview = viewer.HandleWorkstreamVaultUpdateReview(workstreamStore)
		deps.workstreamVaultPreview = viewer.HandleWorkstreamVaultUpdatePreview(workstreamStore)
		if sandboxStore != nil && promotionDiffPreviewer != nil {
		}
	}
	registerRuntimeWorkstreamDailySource(deps, cfg, workstreamStore)
	buildTaskCenterRuntime(cfg, deps, workstreamStore, agents, toolRuntime)
	attachCoderTaskPlanningPorts(cfg, deps, llmRuntime.Coder1, llmRuntime.Coder2, llmRuntime.Coder3, llmRuntime.Coder4)
	// Atlas shares the established Backlog JSONL and Workstream store. No
	// lifecycle state is initialized when either owner store is unavailable;
	// reads still expose an empty/legacy-safe projection and writes fail closed.
	deps.atlasService = backlogapp.NewService(deps.backlogStore, deps.workstreamStore).WithExecutionOwners(runtimeActionManager, deps.taskManager, atlasExecutionActorID)
	if llmRuntime.Worker != nil {
		deps.atlasService.WithRevalidationEvaluator(backlogapp.NewLLMRevalidationEvaluator(llmRuntime.Worker, "shiro"))
		log.Printf("Atlas maturation revalidation evaluator enabled via RenCrow_LLM Worker")
	} else {
		log.Printf("WARN: Atlas maturation revalidation evaluator unavailable: Worker route is not configured")
	}
	atlasBackfillReady := false
	if catalog, err := backlogfeature.LoadAtlasCatalog(); err != nil {
		log.Printf("Atlas catalog unavailable: %v", err)
	} else {
		deps.atlasService.WithCatalog([]map[string]any{{
			"schema_version": catalog.SchemaVersion,
			"bootstrap_at":   catalog.BootstrapAt,
			"source":         catalog.Source,
		}}).WithFeatures(catalog.Features).WithModules(catalog.Modules)
	}
	if pkg, err := backlogfeature.LoadBackfillPackage(); err != nil {
		log.Printf("Atlas backfill unavailable: %v", err)
	} else {
		deps.atlasService.WithFeatures(pkg.FeatureMaps())
		if report, reconcileErr := deps.atlasService.ReconcileBackfill(context.Background(), pkg); reconcileErr != nil {
			log.Printf("Atlas backfill reconcile failed: %v", reconcileErr)
		} else {
			log.Printf("Atlas backfill reconciled: imported=%d updated=%d skipped=%d", report.Imported, report.Updated, report.Skipped)
			atlasBackfillReady = true
		}
	}
	if !atlasBackfillReady {
		// Do not expose a projection backed by an alternate or partial Atlas
		// source when the canonical embedded package cannot be reconciled.
		deps.atlasService = nil
	} else {
		atlasService, migrated, startupErr := prepareAtlasLifecycleService(context.Background(), deps.atlasService)
		if startupErr != nil {
			// A failed lifecycle migration or lease recovery must not leave a
			// pre-revision-2 completion visible as current Atlas state.
			log.Printf("Atlas lifecycle startup migration/recovery failed: %v", startupErr)
			deps.atlasService = nil
		} else {
			deps.atlasService = atlasService
			if migrated {
				log.Printf("Atlas lifecycle legacy state migrated or repaired to revision 2")
			}
		}
	}
	if deps.atlasService != nil {
		if verifier, verifierErr := newAtlasEvidenceVerifier(cfg, deps.reportStore); verifierErr != nil {
			// Keep the owner service present for read-only projection, but leave
			// its verifier nil so every evidence-gated owner write fails closed.
			log.Printf("WARN: Atlas evidence verifier unavailable: %v", verifierErr)
		} else {
			deps.atlasService.WithEvidenceVerifier(verifier)
			log.Printf("Atlas evidence verifier enabled (embedded specs, execution reports, deployment receipts)")
		}
		// Every Atlas receipt stores a TransitionEventID, and that reference is
		// only honest when the canonical Event log holds the companion event
		// written under the very same EventID.  The sink has to be attached here,
		// after the service survives lifecycle migration and backfill, because
		// buildViewerRuntimeHandlers runs earlier and every later assignment to
		// deps.atlasService drops a sink attached there (Step18 production E2E:
		// receipts saved while the canonical Event log held zero companion events).
		if deps.eventLogStore != nil {
			deps.atlasService.WithDevelopmentEventSink(developmentEventLogSink{store: deps.eventLogStore, canonicalActorID: atlasExecutionActorID})
			log.Printf("Atlas development event sink enabled: receipt TransitionEventID is written to the canonical Viewer Event log")
		} else {
			log.Printf("WARN: Atlas development event sink unavailable: canonical Viewer Event log is not configured, so receipt TransitionEventID cannot resolve in the canonical Event log")
		}
	}
	var atlasToken []byte
	if cfg.LocalAgentOps.Enabled {
		if token, err := readAgentOpsToken(cfg.LocalAgentOps.AuthTokenFile); err != nil {
			log.Printf("Atlas owner API unavailable: %v", err)
		} else {
			atlasToken = token
		}
	}
	if cfg.Heartbeat.Gmail.Enabled && deps.atlasService != nil && len(atlasToken) > 0 {
		deps.gmailIntake = gmailapp.NewGmailIntake(
			cfg.Heartbeat.Gmail.Account, cfg.LocalAgentOps.UserID,
			gmailCLICollector{config: cfg.Heartbeat.Gmail},
			gmailapp.NewGmailBriefEvaluator(llmRuntime.Worker, conversationRuntime.WebGatherFetcher),
			gmailinfra.NewGmailReceiptStore(filepath.Join(cfg.WorkspaceDir, "logs", "gmail-intake")),
			deps.atlasService,
		)
	}
	if deps.gmailIntake != nil {
		deps.atlasHandler = viewer.NewAtlasHandler(deps.atlasService, cfg.LocalAgentOps.UserID, atlasToken, deps.gmailIntake)
	} else {
		deps.atlasHandler = viewer.NewAtlasHandler(deps.atlasService, cfg.LocalAgentOps.UserID, atlasToken)
	}
	registerRuntimeRevenueDailySource(deps, cfg)
	if cfg.Revenue.IsEnabled() {
		var revenueStore viewer.RevenueStore
		if cfg.Revenue.Storage == "sqlite" {
			store, err := revenuepersistence.NewSQLiteStore(cfg.Revenue.SQLitePath)
			if err != nil {
				log.Fatalf("Failed to initialize Revenue SQLite store: %v", err)
			}
			revenueStore = store
		} else {
			revenueStore = revenuepersistence.NewJSONLStore(cfg.Revenue.LogPath)
		}
		deps.revenueStore = revenueStore
		deps.revenueDailyReadStore = revenueStore
		if err := registerRuntimeDataRecallRevenue(dataRecallRegistry, revenueStore); err != nil {
			log.Fatalf("Failed to register Revenue data recall: %v", err)
		}
		ownerStore, ok := revenueStore.(runtimeRevenueOpportunityStore)
		if !ok {
			log.Fatalf("Failed to initialize Revenue data write owner store")
		}
		if err := registerRuntimeDataWriteRevenue(dataWriteRegistry, ownerStore); err != nil {
			log.Fatalf("Failed to register Revenue data write: %v", err)
		}
		deps.revenueStatus = viewer.HandleRevenueStatus(revenueStore, viewer.RevenueEconomicObjectiveSettings{
			Enabled: cfg.EconomicObjective.Enabled, DraftOnly: cfg.EconomicObjective.DraftOnlyEnabled(),
		})
		deps.revenueMarket = viewer.HandleRevenueMarketResearchCreate(revenueStore)
		deps.revenueSNSPost = viewer.HandleRevenueSNSPostMetricCreate(revenueStore)
		deps.revenueProduct = viewer.HandleRevenueProductCreate(revenueStore)
		deps.revenueCustomerVoice = viewer.HandleRevenueCustomerVoiceCreate(revenueStore)
		deps.revenueEvent = viewer.HandleRevenueEventCreate(revenueStore)
		deps.revenuePolicyDecision = viewer.HandleRevenuePolicyDecision(revenueStore)
		deps.revenueDailyRoutine = viewer.HandleRevenueDailyRoutineReportCreate(revenueStore)
		deps.revenueChannelDraft = viewer.HandleRevenueChannelDraftCreate(revenueStore)
		deps.revenueExternalSendApply = viewer.HandleRevenueExternalSendApply(revenueStore, runtimeActionManager)
		deps.revenueOpportunities = viewer.HandleRevenueOpportunities(revenueStore)
		deps.revenueEconomicTasks = viewer.HandleRevenueEconomicTasks(revenueStore)
		deps.revenueDeliveries = viewer.HandleRevenueDeliveries(revenueStore)
		deps.revenueEconomicReflections = viewer.HandleRevenueEconomicReflections(revenueStore)
		deps.revenueReflectionFromEvent = viewer.HandleRevenueReflectionFromEvent(revenueStore)
		deps.revenueOpportunityGoal = viewer.HandleRevenueOpportunityWorkstreamGoal(revenueStore, deps.workstreamStore)
	}
	if cfg.PersonaArchitecture.IsEnabled() {
		var personaStore viewer.PersonaObservationStore
		if cfg.PersonaArchitecture.Storage == "sqlite" {
			store, err := personapersistence.NewSQLiteStoreWithMetaRoot(cfg.PersonaArchitecture.SQLitePath, cfg.PersonaArchitecture.CharacterRoot)
			if err != nil {
				log.Fatalf("Failed to initialize Persona Architecture SQLite store: %v", err)
			}
			personaStore = store
		} else {
			store := personapersistence.NewJSONLStoreWithMetaRoot(cfg.PersonaArchitecture.LogPath, cfg.PersonaArchitecture.CharacterRoot)
			if err := store.CompactOperationalLogs(); err != nil {
				log.Printf("WARN: persona operational log GC failed: %v", err)
			}
			personaStore = store
		}
		characters, err := personainfra.LoadCharacters(cfg.PersonaArchitecture.CharacterRoot)
		if err != nil {
			log.Fatalf("Failed to load Persona Architecture characters: %v", err)
		}
		deps.personaRuntimeStore = personaStore
		if err := bindRuntimeOwnerPersistenceQueue(personaStore, deps.persistenceQueue); err != nil {
			log.Printf("Persona RAM persistence admission unavailable: %v", err)
		}
		if deps.combinedChatAdmissionEnabled && !runtimeConfiguredOwnerMatchesQueue(true, personaStore, deps.persistenceQueue) {
			deps.combinedChatAdmissionEnabled = false
		}
		if err := registerRuntimeDataRecallPersonaArchitecture(dataRecallRegistry, personaStore); err != nil {
			log.Fatalf("Failed to register Persona Architecture data recall: %v", err)
		}
		personaOwnerStore, ok := personaStore.(runtimePersonaObservationStore)
		if !ok {
			log.Fatalf("Failed to initialize Persona Architecture data write owner store")
		}
		if err := registerRuntimeDataRecallPersonaArchitectureObservations(dataRecallRegistry, personaOwnerStore); err != nil {
			log.Fatalf("Failed to register Persona Architecture observation data recall: %v", err)
		}
		if err := registerRuntimeDataWritePersonaArchitecture(dataWriteRegistry, personaOwnerStore); err != nil {
			log.Fatalf("Failed to register Persona Architecture data write: %v", err)
		}
		personaDefinitionOptions := personaRuntimeDefinitionOptionsFromConfig(cfg.PersonaArchitecture)
		deps.personaTriggerDefinitions = buildPersonaRuntimeTriggerDefinitionsWithOptions(characters, personaDefinitionOptions)
		deps.personaCanonicalResponses = buildPersonaRuntimeCanonicalResponsesWithOptions(characters, personaDefinitionOptions)
		deps.personaObservation = viewer.HandlePersonaObservationStatus(personaStore, characters)
		deps.personaDiscomfort = viewer.HandlePersonaDiscomfortCreate(personaStore)
		deps.personaTrigger = viewer.HandlePersonaTriggerLogCreate(personaStore)
		deps.personaCanonical = viewer.HandlePersonaCanonicalResponseLogCreate(personaStore)
		deps.personaObservationLog = viewer.HandlePersonaObservationLogCreate(personaStore)
		deps.personaObservationAggregate = viewer.HandlePersonaObservationAggregate(personaStore)
		deps.personaMetaUpdate = viewer.HandlePersonaMetaProfileUpdateCreate(personaStore)
		deps.personaMetaUpdateReview = viewer.HandlePersonaMetaProfileUpdateReview(personaStore)
		deps.personaSession = viewer.HandlePersonaInterfaceSessionCreate(personaStore)
	}
	if cfg.BrowserTraceToAPI.IsEnabled() {
		var browserTraceStore viewer.BrowserTraceAPIStore
		if cfg.BrowserTraceToAPI.Storage == "sqlite" {
			store, err := browsertracepersistence.NewSQLiteStore(cfg.BrowserTraceToAPI.SQLitePath)
			if err != nil {
				log.Fatalf("Failed to initialize Browser Trace to API SQLite store: %v", err)
			}
			browserTraceStore = store
		} else {
			store, err := browsertracepersistence.NewJSONLStore(cfg.BrowserTraceToAPI.LogPath)
			if err != nil {
				log.Fatalf("Failed to initialize Browser Trace to API JSONL store: %v", err)
			}
			browserTraceStore = store
		}
		deps.browserTraceAPIStatus = viewer.HandleBrowserTraceAPIStatus(browserTraceStore)
		// Undelivered creation facts are retried before this start advertises the route, so a
		// previous process that stored an artifact without delivering its creation fact does
		// not leave that fact waiting for a request nobody resends.
		if err := recoverBrowserTraceAPICreationFacts(context.Background(), browserTraceStore, canonicalEventStore); err != nil {
			log.Printf("WARN: browser trace api creation fact recovery: %v", err)
		}
		// Undelivered supersession facts are retried on the same start. The store is
		// asserted to the owner's fact source instead of widening the viewer store
		// interface here, because the supersede route owns that widening; a store that
		// cannot expose its facts is reported, not silently treated as delivered.
		if supersessionSource, ok := browserTraceStore.(browsertraceapp.APIArtifactSupersessionSource); ok {
			if err := recoverBrowserTraceAPISupersessionFacts(context.Background(), supersessionSource, canonicalEventStore); err != nil {
				log.Printf("WARN: browser trace api supersession fact recovery: %v", err)
			}
		} else {
			log.Printf("WARN: browser trace api supersession fact recovery: store %T exposes no supersession facts", browserTraceStore)
		}
		if err := registerRuntimeDataRecallBrowserTraceToAPI(dataRecallRegistry, browserTraceStore); err != nil {
			log.Fatalf("Failed to register Browser Trace data recall: %v", err)
		}
		browserTraceOwnerStore, ok := browserTraceStore.(runtimeBrowserTraceValidationStore)
		if !ok {
			log.Fatalf("Failed to initialize Browser Trace data write owner store")
		}
		if err := registerRuntimeDataRecallBrowserTraceValidationReviews(dataRecallRegistry, browserTraceOwnerStore); err != nil {
			log.Fatalf("Failed to register Browser Trace validation review data recall: %v", err)
		}
		if err := registerRuntimeDataWriteBrowserTraceToAPI(dataWriteRegistry, browserTraceOwnerStore); err != nil {
			log.Fatalf("Failed to register Browser Trace data write: %v", err)
		}
		var candidateSink viewer.BrowserTraceAPICandidateSink
		if conversationRuntime.L1Store != nil {
			candidateSink = browsertracepersistence.NewL1APICandidateStore(conversationRuntime.L1Store, "kb:browser_trace_api")
		}
		var workstreamArtifactSink viewer.BrowserTraceWorkstreamArtifactSink
		if ws, ok := deps.workstreamStore.(viewer.BrowserTraceWorkstreamArtifactSink); ok {
			workstreamArtifactSink = ws
		}
		validationPolicy := browsertraceapp.DefaultValidationPolicy()
		validationPolicy.ReadOnlyOnly = cfg.BrowserTraceToAPI.ReadOnlyOnly
		validationPolicy.RequireTermsReview = cfg.BrowserTraceToAPI.RequireTermsReview
		validationPolicy.DenySensitiveFlows = append([]string(nil), cfg.BrowserTraceToAPI.DenySensitiveFlows...)
		var runVerifier viewer.BrowserTraceRunVerifier
		if deps.taskManager != nil {
			runVerifier = viewer.NewBrowserTraceRunVerifier(deps.taskManager)
		}
		deps.browserTraceAPIDiscover = viewer.HandleBrowserTraceAPIDiscoverWithPolicy(browserTraceStore, browsertraceapp.NewDiscovererWithAcceptedPaths(cfg.BrowserTraceToAPI.AcceptedPaths), runVerifier, candidateSink, workstreamArtifactSink, canonicalEventStore, validationPolicy)
		deps.browserTraceAPIValidation = viewer.HandleBrowserTraceAPIValidationReview(browserTraceStore)
		deps.browserTraceAPIFetcherProposal = viewer.HandleBrowserTraceAPIFetcherProposal(browserTraceStore, runVerifier, workstreamArtifactSink, canonicalEventStore)
		// The supersede route is the only surface that may establish an edge: it drives the one
		// owner operation that writes the edge together with the durable fact naming it, and
		// delivers that fact to the canonical event store before the response claims success.
		// A store that cannot expose its facts leaves the route unregistered instead of letting
		// an edge be written by a path whose event nobody owns.
		if supersedeStore, ok := browserTraceStore.(viewer.BrowserTraceAPISupersedeStore); ok {
			deps.browserTraceAPISupersede = viewer.HandleBrowserTraceAPIArtifactSupersede(supersedeStore, runVerifier, canonicalEventStore)
		} else {
			log.Printf("WARN: browser trace api supersede route: store %T exposes no supersession facts", browserTraceStore)
		}
	}
	if cfg.ComplexityHotspot.IsEnabled() {
		var complexityStore viewer.ComplexityHotspotStore
		if cfg.ComplexityHotspot.Storage == "sqlite" {
			store, err := complexitypersistence.NewSQLiteStore(cfg.ComplexityHotspot.SQLitePath)
			if err != nil {
				log.Fatalf("Failed to initialize Complexity Hotspot SQLite store: %v", err)
			}
			complexityStore = store
		} else {
			complexityStore = complexitypersistence.NewJSONLStore(cfg.ComplexityHotspot.LogPath)
		}
		deps.complexityHotspotStatus = viewer.HandleComplexityHotspotStatus(complexityStore)
		if err := registerRuntimeDataRecallComplexityHotspot(dataRecallRegistry, complexityStore); err != nil {
			log.Fatalf("Failed to register Complexity Hotspot data recall: %v", err)
		}
		complexityOwnerStore, ok := complexityStore.(runtimeComplexityHotspotReviewStore)
		if !ok {
			log.Fatalf("Failed to initialize Complexity Hotspot data write owner store")
		}
		if err := registerRuntimeDataWriteComplexityHotspot(dataWriteRegistry, complexityOwnerStore); err != nil {
			log.Fatalf("Failed to register Complexity Hotspot data write: %v", err)
		}
		if err := registerRuntimeDataRecallComplexityReviews(dataRecallRegistry, complexityOwnerStore); err != nil {
			log.Fatalf("Failed to register Complexity Hotspot review data recall: %v", err)
		}
		var workstreamArtifactSink viewer.ComplexityWorkstreamArtifactSink
		if ws, ok := deps.workstreamStore.(viewer.ComplexityWorkstreamArtifactSink); ok {
			workstreamArtifactSink = ws
		}
		deps.complexityHotspotScan = viewer.HandleComplexityHotspotScan(complexityStore, complexityapp.NewAnalyzer(), deps.skillBootstrap, workstreamArtifactSink, deps.dciTraceStore)
		if ws, ok := deps.workstreamStore.(viewer.ComplexityProposalWorkstreamSink); ok {
			deps.complexityHotspotProposal = viewer.HandleComplexityHotspotProposalWithSandbox(complexityStore, ws, sandboxStore)
		}
		deps.complexityHotspotConcreteDiff = viewer.HandleComplexityHotspotConcreteDiffWithSandbox(complexityStore, workstreamArtifactSink, sandboxStore)
		deps.complexityHotspotCoderDiff = buildComplexityHotspotCoderDiffHandler(complexityStore, llmRuntime, workstreamArtifactSink, sandboxStore)
	}
	if cfg.SuperAgentHarness.IsEnabled() {
		superAgentStore := composeRuntimeSuperAgentStore(deps.superAgentStateStore, canonicalEventStore)
		deps.superAgentStore = superAgentStore
		if err := registerRuntimeDataRecallSuperAgentHarness(dataRecallRegistry, superAgentStore); err != nil {
			log.Fatalf("Failed to register SuperAgent Harness data recall: %v", err)
		}
		deps.superAgentRunController = superagentapp.NewRunController()
		if toolRuntime.SubagentMgr != nil {
			toolRuntime.SubagentMgr.SetSuperAgentRecorder(superAgentStore)
		}
		deps.superAgentStatus = viewer.HandleSuperAgentStatusWithRuntimeConfig(superAgentStore, viewer.SuperAgentRuntimeConfig{
			RunQueueSchedulerEnabled:     cfg.SuperAgentHarness.RunQueueSchedulerEnabled,
			RunQueueSchedulerIntervalSec: cfg.SuperAgentHarness.RunQueueSchedulerIntervalSec,
			RunQueueSchedulerClaimLimit:  cfg.SuperAgentHarness.RunQueueSchedulerClaimLimit,
		})
		deps.superAgentRunPause = viewer.HandleSuperAgentRunPauseWithTaskOwnerAndController(superAgentStore, deps.taskManager, deps.superAgentRunController)
		deps.superAgentRunResume = viewer.HandleSuperAgentRunResumeWithTaskOwnerAndController(superAgentStore, deps.taskManager, deps.superAgentRunController)
		deps.superAgentMessageChannel = viewer.HandleSuperAgentMessageChannelCreate(superAgentStore)
	}
	if aiWorkflowStore != nil {
		deps.aiWorkflowStateStore = aiWorkflowStateStore
		deps.aiWorkflowStore = aiWorkflowStore
		if err := registerRuntimeDataRecallAIWorkflow(dataRecallRegistry, aiWorkflowStore); err != nil {
			log.Fatalf("Failed to register AI Workflow data recall: %v", err)
		}
		if commands, err := aiworkflowapp.RegisterCommandFiles(context.Background(), aiWorkflowStore, aiworkflowapp.CommandRegistryScanOptions{RepoRoot: "."}); err != nil {
			log.Printf("Failed to register AI Workflow command files: %v", err)
		} else if len(commands) > 0 {
			log.Printf("AI Workflow command files registered: %d", len(commands))
		}
		deps.aiWorkflowStatus = viewer.HandleAIWorkflowStatusWithPolicy(aiWorkflowStore, domainai.ContextBudgetPolicy{
			MaxContextTokens: cfg.AIWorkflow.ContextBudgetTokens,
			WarnAtRatio:      cfg.AIWorkflow.ContextBudgetWarnRatio,
			StopAtRatio:      cfg.AIWorkflow.ContextBudgetStopRatio,
		})
		deps.aiWorkflowProjectMemory = viewer.HandleAIWorkflowProjectMemoryCreate(aiWorkflowStore)
		deps.aiWorkflowWorktree = viewer.HandleAIWorkflowWorktreeCreate(aiWorkflowStore)
		deps.aiWorkflowCommand = viewer.HandleAIWorkflowCommandCreate(aiWorkflowStore)
		deps.aiWorkflowCommandRun = viewer.HandleAIWorkflowCommandRun(aiWorkflowStore, deps.skillBootstrap)
		var aiWorkflowRunVerifier viewer.BrowserTraceRunVerifier
		if deps.taskManager != nil {
			aiWorkflowRunVerifier = viewer.NewBrowserTraceRunVerifier(deps.taskManager)
		}
		deps.aiWorkflowContextUsage = viewer.HandleAIWorkflowContextUsageCreateWithVerifier(aiWorkflowStore, aiWorkflowRunVerifier)
		deps.aiWorkflowContextBudget = viewer.HandleAIWorkflowContextBudgetCheck(aiWorkflowStore, domainai.ContextBudgetPolicy{
			MaxContextTokens: cfg.AIWorkflow.ContextBudgetTokens,
			WarnAtRatio:      cfg.AIWorkflow.ContextBudgetWarnRatio,
			StopAtRatio:      cfg.AIWorkflow.ContextBudgetStopRatio,
		})
		deps.aiWorkflowExternalControl = viewer.HandleAIWorkflowExternalControlCheck(aiWorkflowStore, domainai.ExternalControlPolicy{
			AllowedActors:   cfg.AIWorkflow.ExternalControlAllowedActors,
			AllowedChannels: cfg.AIWorkflow.ExternalControlAllowedChannels,
			AllowedActions:  cfg.AIWorkflow.ExternalControlAllowedActions,
		})
		deps.aiWorkflowHeavyWorker = viewer.HandleAIWorkflowHeavyWorkerEvaluate(aiWorkflowStore, domainai.HeavyWorkerPolicy{
			Enabled:                 cfg.AIWorkflow.HeavyWorkerEnabled,
			RequireReason:           cfg.AIWorkflow.HeavyWorkerRequireReason,
			FileCountThreshold:      cfg.AIWorkflow.HeavyWorkerFileThreshold,
			SpecCountThreshold:      cfg.AIWorkflow.HeavyWorkerSpecThreshold,
			FailedAttemptsThreshold: cfg.AIWorkflow.HeavyWorkerRetryThreshold,
		})
		deps.aiWorkflowProjectInit = viewer.HandleAIWorkflowProjectInit(aiworkflowapp.NewProjectScanner(aiWorkflowStore), cfg.AIWorkflow.ProjectMemoryRoot)
		worktreeManager := aiworkflowapp.NewWorktreeManager(aiWorkflowStore)
		deps.aiWorkflowWorktreeCreate = viewer.HandleAIWorkflowWorktreeCreateRuntime(worktreeManager, cfg.AIWorkflow.WorktreeBaseDir)
		deps.aiWorkflowWorktreeClose = viewer.HandleAIWorkflowWorktreeCloseRuntime(worktreeManager, cfg.AIWorkflow.WorktreeBaseDir)
		if sandboxStore != nil {
			worktreeSandboxManager := sandboxapp.NewWorktreeSandboxManager(worktreeManager, sandboxStore)
			deps.sandboxWorktreeCreate = viewer.HandleSandboxWorktreeCreate(worktreeSandboxManager, cfg.AIWorkflow.WorktreeBaseDir)
			deps.sandboxWorktreeClose = viewer.HandleSandboxWorktreeClose(worktreeSandboxManager, cfg.AIWorkflow.WorktreeBaseDir)
		}
	}
	dailyIntakeReadState := &runtimeDailyIntakeReadState{registry: conversationRuntime.L1Store}
	registerRuntimeDailyIntakeSource(deps, cfg, dailyIntakeReadState)
	if cfg.KnowledgeMemory.IsEnabled() {
		var knowledgeMemoryStore viewer.KnowledgeMemoryStore
		if cfg.KnowledgeMemory.Storage == "sqlite" {
			path := strings.TrimSpace(cfg.Storage.Databases.KnowledgeMemory)
			if path == "" {
				path = strings.TrimSpace(cfg.KnowledgeMemory.SQLitePath)
			}
			// Viewer writes use a separate existing-file read/write handle. It
			// never creates or migrates a missing/partial database; Agent Tool
			// queries use the read-only handle owned by toolRuntime.
			store, err := knowledgememorypersistence.OpenSQLiteStoreWritable(path)
			if err != nil {
				log.Printf("Knowledge Memory SQLite Viewer unavailable: %v", err)
			} else if err := store.EnsureOwnerRouteSchema(context.Background()); err != nil {
				_ = store.Close()
				log.Printf("Knowledge Memory Owner route schema unavailable: %v", err)
			} else {
				knowledgeMemoryStore = store
				deps.knowledgeMemoryViewerStore = store
				if searcher, ok := toolRuntime.KnowledgeMemoryToolStore.(runtimeKnowledgeMemoryIndexedSearcher); ok {
					if err := registerRuntimeDataWriteKnowledgeMemory(dataWriteRegistry, store); err != nil {
						log.Fatalf("Failed to register Knowledge Memory data write: %v", err)
					}
					if err := registerRuntimeDataRecallKnowledgeMemory(dataRecallRegistry, store, searcher); err != nil {
						log.Fatalf("Failed to register Knowledge Memory data recall: %v", err)
					}
				} else {
					if err := registerRuntimeDataRecallKnowledgeMemoryCandidate(dataRecallRegistry, store); err != nil {
						log.Fatalf("Failed to register Knowledge Memory candidate recall: %v", err)
					}
					if err := registerRuntimeDataRecallKnowledgeMemoryRequests(dataRecallRegistry, store); err != nil {
						log.Fatalf("Failed to register Knowledge Memory request recall: %v", err)
					}
				}
			}
		} else {
			knowledgeMemoryStore = knowledgememorypersistence.NewJSONLStore(cfg.KnowledgeMemory.LogPath)
		}
		if knowledgeMemoryStore != nil {
			knowledgeMemoryStore = knowledgememorypersistence.WithL1Connection(knowledgeMemoryStore, conversationRuntime.L1Store)
			if deps.gmailIntake != nil {
				if writer, ok := knowledgeMemoryStore.(gmailapp.GmailKnowledgeWriter); ok {
					deps.gmailIntake.WithKnowledgeWriter(writer)
				}
				if writer, ok := knowledgeMemoryStore.(gmailapp.GmailPersonalArchiveWriter); ok {
					deps.gmailIntake.WithPersonalArchiveWriter(writer)
				}
			}
			if dailyRules, ok := knowledgeMemoryStore.(knowledgememoryapp.DailyIntakeRuleStore); ok {
				dailyIntakeReadState.rules = dailyRules
				if conversationRuntime.L1Store != nil {
					startDailyIntakeSweeper(dailyRules, knowledgememorypersistence.NewDailyIntakeRegistryAdapter(conversationRuntime.L1Store), newBackgroundJobFailureReporter(deps.eventRelay))
				}
			}
			deps.knowledgeMemoryStatus = viewer.WithKnowledgeMemoryNewsOwnerAccess(viewer.HandleKnowledgeMemoryStatus(knowledgeMemoryStore), cfg.LocalAgentOps.UserID, atlasToken)
			deps.personalArchiveCreate = viewer.HandlePersonalArchiveCreate(knowledgeMemoryStore)
			deps.creativeKnowledgeCreate = viewer.HandleCreativeKnowledgeCreate(knowledgeMemoryStore)
			deps.newsKnowledgeCreate = viewer.WithKnowledgeMemoryNewsOwnerAccess(viewer.HandleNewsKnowledgeCreate(knowledgeMemoryStore), cfg.LocalAgentOps.UserID, atlasToken)
			deps.dailyIntakeRuleCreate = viewer.HandleDailyIntakeRuleCreate(knowledgeMemoryStore)
			deps.temporalMemoryCreate = viewer.HandleTemporalMemoryMarkerCreate(knowledgeMemoryStore)
			deps.knowledgeMemoryReview = viewer.WithKnowledgeMemoryNewsOwnerAccess(viewer.HandleKnowledgeMemoryReview(knowledgeMemoryStore), cfg.LocalAgentOps.UserID, atlasToken)
			var dreamRunVerifier viewer.BrowserTraceRunVerifier
			if deps.taskManager != nil {
				dreamRunVerifier = viewer.NewBrowserTraceRunVerifier(deps.taskManager)
			}
			deps.dreamConsolidationCreate = viewer.HandleDreamConsolidationRunCreate(knowledgeMemoryStore, dreamRunVerifier)
			deps.dreamConsolidationProposal = viewer.HandleDreamConsolidationProposalCreate(knowledgeMemoryStore, dreamRunVerifier)
			deps.dreamConsolidationReview = viewer.HandleDreamConsolidationReview(knowledgeMemoryStore)
		}
	}
	runtimeCapabilitySnapshot := newRuntimeCapabilityPromptSnapshotCache(
		runtimeCapabilityPromptDiscoveryForRunner(toolRuntime.WorkerRuntimeRunnerV2, mcpClient, toolRuntime.WorkerRunnerV2.RuntimeUnavailableTools),
	)
	runtimeCapabilityRefreshCtx, runtimeCapabilityRefreshCancel := context.WithCancel(context.Background())
	deps.runtimeCapabilityRefreshCancel = runtimeCapabilityRefreshCancel
	deps.runtimeCapabilityRefreshDone = runtimeCapabilitySnapshot.start(runtimeCapabilityRefreshCtx)
	runtimeCapabilityContext := func(context.Context) string {
		return combineRuntimeCapabilityContexts(
			runtimeCapabilitySnapshot.render(runtimeSkillMetadata, runtimeSkillManifests, serenaRuntime.currentObservations()),
			renderRuntimeDataRouteContext(dataRecallRegistry, dataWriteRegistry),
			renderNativeTaskPlanningCapability(cfg, deps, agents,
				llmRuntime.Coder1, llmRuntime.Coder2, llmRuntime.Coder3, llmRuntime.Coder4),
		)
	}
	applyRuntimeAgentCapabilityContext(
		cfg,
		agents,
		runtimeCapabilityContext,
		llmRuntime.Coder1,
		llmRuntime.Coder2,
		llmRuntime.Coder3,
		llmRuntime.Coder4,
	)
	deps.recallTraceStore = conversationRuntime.L1Store
	var selectedVerificationReportStore storagehost.VerificationReportGroupOwner
	if storageOwners.Verification != nil {
		selectedVerificationReportStore = storageOwners.Verification
	}
	verificationRuntime := buildVerificationRuntime(cfg, deps, conversationRuntime.L1Store, selectedVerificationReportStore)

	ttsRuntime := buildTTSEntryRuntime(cfg)
	vtuberBridge := buildVTuberBridge(cfg)
	lipSync := newTTSVTuberLipSync(vtuberBridge)
	ttsBridge := buildTTSClientBridge(
		cfg,
		deps.ttsAudioAccessOwner,
		func(ev orchestrator.OrchestratorEvent) {
			if deps.eventRelay != nil {
				if err := deps.eventRelay.OnEvent(ev); err != nil {
					log.Printf("[TTS] event publication failed type=%s session_id=%s: %v", ev.Type, ev.SessionID, err)
				}
			}
		},
		func(sessionID, characterID, text string) {
			if lipSync != nil {
				lipSync.OnChunkReady(sessionID, characterID, text)
			}
		},
		func(sessionID, characterID string) {
			if lipSync != nil {
				lipSync.OnSessionCompleted(sessionID, characterID)
			}
		},
	)
	ttsBridge, err = newActionTTSBridge(ttsBridge, runtimeActionManager, deps.taskManager, deps.transportManager, "mio")
	if err != nil {
		log.Fatalf("Failed to connect TTS bridge to execution owners: %v", err)
	}

	// NI-003: ToolRegistry エラーを SSE でユーザーに通知する
	if toolRuntime.SubagentMgr != nil && deps.eventRelay != nil {
		toolRuntime.SubagentMgr.SetRegistryErrorHandler(func(err error) {
			if publishErr := deps.eventRelay.OnEvent(orchestrator.NewEvent(
				"registry.error", "system", "subagent", err.Error(),
				"", "", "", "system", "system",
			)); publishErr != nil {
				log.Printf("[ToolRegistry] event publication failed: %v", publishErr)
			}
		})
	}

	bridges := buildViewerBridgeHandlers(cfg, deps, reportPath, ttsRuntime, sessionRuntime.SessionRepo)
	buildIdleChatRuntime(
		cfg,
		deps,
		llmRuntime.Chat,
		llmRuntime.Worker,
		llmRuntime.ChatWorker,
		llmRuntime.Heavy,
		llmRuntime.Wild,
		sessionRuntime.CentralMemory,
		llmRuntime.Coder2,
		glossaryRuntime.RecentTopics,
		newRuntimeDailySourceBriefResearch(conversationRuntime.WebGatherFetcher, toolRuntime.WorkerRuntimeRunnerV2),
		ttsBridge,
	)
	buildSurfacePresenceController(deps)
	var idleChatWorkerNotifier agentOpsWorkerBusyNotifier
	if deps.idleChatOrch != nil {
		idleChatWorkerNotifier = deps.idleChatOrch
	}
	var persistentNewsReader domainnews.DailyNewsBriefReader
	if conversationRuntime.L1Store != nil {
		persistentNewsReader = newsbriefapp.NewL1Reader(conversationRuntime.L1Store)
	}
	registerRuntimeDailyNewsBriefSource(deps, persistentNewsReader)
	deps.dailyNewsBriefReader = newsbriefapp.NewFallbackReader(deps.idleChatOrch, persistentNewsReader)
	backfillStarted := startMovieCatalogBackfillJob(cfg, newBackgroundJobFailureReporter(deps.eventRelay))
	registerRuntimeMovieCatalogBackfillDailySource(deps, cfg, backfillStarted)
	buildOrchestratorRuntime(
		cfg,
		deps,
		sessionRuntime.SessionRepo,
		agents,
		llmRuntime,
		workerExecutionService,
		nodeCaps,
		sessionRuntime.CentralMemory,
		ttsBridge,
		vtuberBridge,
		bridges,
		verificationRuntime,
		conversationRuntime.ChatL1Store,
	)
	nativeCodingAdmission, err := configuredNativeCodingAdmission(cfg, deps.nativeCoding)
	if err != nil {
		log.Fatalf("Failed to initialize local Agent OPS native profile: %v", err)
	}
	agentOpsHandler, err := newConfiguredAgentOpsHandler(cfg, agents.Shiro, idleChatWorkerNotifier, deps.taskManager, nativeCodingAdmission, conversationRuntime.AcceptedOPSInputStore, withAgentOpsLeadRunRecorder(deps.superAgentStore))
	if err != nil {
		log.Fatalf("Failed to initialize local Agent OPS ingress: %v", err)
	}
	deps.agentOps = agentOpsHandler
	taskEnqueueHandler, err := newConfiguredTaskEnqueueHandler(cfg, deps.taskManager, deps.superAgentStore, deps.agentHeartbeat)
	if err != nil {
		log.Fatalf("Failed to initialize local Task enqueue ingress: %v", err)
	}
	deps.taskEnqueue = taskEnqueueHandler
	taskCreateHandler, err := newConfiguredTaskCreateHandler(cfg, deps.taskManager)
	if err != nil {
		log.Fatalf("Failed to initialize local Task create ingress: %v", err)
	}
	deps.taskCreate = taskCreateHandler
	buildHeartbeatRuntime(cfg, deps, agents.Shiro, sessionRuntime.MemoryStore, conversationRuntime.L1Store)
	if deps.gmailIntake != nil && deps.heartbeatSvc != nil {
		deps.gmailIntake.WithDiaryBackfillStarter(deps.heartbeatSvc.StartGmailDiaryBackfill)
		deps.atlasHandler = viewer.NewAtlasHandler(deps.atlasService, cfg.LocalAgentOps.UserID, atlasToken, deps.gmailIntake)
	}
	buildPronunciationCheckRuntime(cfg, deps, agents, llmRuntime.Coder1, llmRuntime.Coder2, llmRuntime.Coder3, llmRuntime.Coder4)
	deps.extensionHealth = buildExtensionHealthHandler(cfg, deps)
	buildLLMOpsHandlers(cfg, deps)
	finalizeTaskCenterDaily(deps)
	boardPeerChatProviders := make(map[string]domainagent.ConversationGenerationProvider, len(responseFirstReadbackAssigneeOrder))
	for _, actorID := range responseFirstReadbackAssigneeOrder {
		provider := llmRuntime.Readback[actorID]
		if provider != nil {
			boardPeerChatProviders[actorID] = responseFirstConversationProvider{provider: provider, name: actorID}
		}
	}
	boardChatProviders := make(map[string]domainagent.ConversationGenerationProvider, len(llmRuntime.Primary.BoardChats))
	for actorID, provider := range llmRuntime.Primary.BoardChats {
		if provider != nil {
			boardChatProviders[actorID] = responseFirstConversationProvider{provider: provider, name: actorID + "-board-chat"}
		}
	}
	responderWiring := boardCommunicationResponderWiring{
		Readback: responseFirstReadbackWiringFor(cfg, boardPeerChatProviders),
		PeerChat: boardPeerChatWiringFor(cfg, boardChatProviders),
	}
	buildBoardCommunicationRuntime(
		cfg, deps, canonicalEventStore, sessionRuntime.SessionRepo, agents.Mio, llmRuntime.Conversation,
		responderWiring,
	)
	// BOARD responder boots are created after configureAgentHeartbeatScheduler.
	// At this point the scheduler has not been started. Install the explicit
	// reviewed capability once; a failure retains serial behavior.
	if deps.agentHeartbeat != nil && deps.boardThreadCapacityClient != nil {
		capability := reviewedBoardThreadBatchActors(deps.boardCommunicationActorBoots, deps.boardThreadEngineWitness)
		if err := deps.agentHeartbeat.InstallBoardBatchCapabilities(capability); err != nil {
			log.Printf("BOARD thread batch capability unavailable; retain serial admission")
		}
	}

	if err := connectResearchBoardOwner(cfg, deps, conversationRuntime.ResearchEngine); err != nil {
		log.Fatalf("Research BOARD destination configuration failed: %v", err)
	}
	startAgentHeartbeatScheduler(cfg, deps)

	log.Println("Dependency injection complete")
	return deps
}

func buildExtensionHealthHandler(cfg *config.Config, deps *Dependencies) http.HandlerFunc {
	item := func(id string, kind string, name string, source string, configured bool, loaded bool, message string) viewer.ExtensionHealthItem {
		status := ""
		if loaded {
			status = "ok"
		}
		return viewer.ExtensionHealthItem{
			ID:         id,
			Kind:       kind,
			Name:       name,
			Source:     source,
			Status:     status,
			Configured: configured,
			Loaded:     loaded,
			Message:    message,
		}
	}
	heartbeatMessage := "disabled"
	if cfg.Heartbeat.AgentSchedulerEnabled {
		heartbeatMessage = "10s scheduler configured"
		if deps.agentHeartbeatStarted {
			heartbeatMessage = "10s scheduler started; actors=" + strings.Join(agentHeartbeatActorIDs, ",")
		}
	}
	items := []viewer.ExtensionHealthItem{
		item("tool-registry", "tool", "Tool Registry", "runtime", true, deps.toolRegistry != nil, ""),
		item("module-llm", "module", "RenCrow LLM Module", "runtime", true, len(deps.moduleLLMProviders) > 0, ""),
		item("module-worker", "module", "RenCrow Worker Module", "runtime", true, deps.moduleWorkerExecutor != nil, ""),
		item("module-stt", "module", "RenCrow STT Module", "runtime", true, deps.moduleSTTViewerInput != nil, ""),
		item("module-tts", "module", "RenCrow TTS Module", "runtime", true, deps.moduleTTSProvider != nil, ""),
		item("character-runtime", "module", "Six Character Runtime", "runtime", true, deps.characterRuntime != nil, ""),
		item("scheduler", "extension", "In-App Scheduler", "runtime", true, deps.schedulerStatus != nil, ""),
		item("agent-heartbeat", "extension", "CORE Agent Scheduler", "config", cfg.Heartbeat.AgentSchedulerEnabled, deps.agentHeartbeatStarted, heartbeatMessage),
		item("history-repair", "extension", "JSONL History Repair", "runtime", true, deps.historyRepairJSONL != nil, ""),
		item("package-validation", "extension", "Package Update Validation", "runtime", true, deps.packageValidation != nil, ""),
		item("skill-governance", "skill", "Skill Governance", "config", cfg.SkillGovernance.IsEnabled(), deps.skillGovernanceRecent != nil, ""),
		item("sandbox", "extension", "Sandbox Promotion Gate", "config", cfg.Sandbox.Enabled, deps.sandboxStatus != nil, ""),
		item("browser-trace-api", "extension", "Browser Trace API Discovery", "config", cfg.BrowserTraceToAPI.IsEnabled(), deps.browserTraceAPIStatus != nil, ""),
		item("superagent-harness", "extension", "SuperAgent Harness", "config", cfg.SuperAgentHarness.IsEnabled(), deps.superAgentStatus != nil, ""),
		item("ai-workflow", "extension", "AI Workflow", "config", cfg.AIWorkflow.IsEnabled(), deps.aiWorkflowStatus != nil, ""),
		item("knowledge-memory", "extension", "Knowledge Memory", "config", cfg.KnowledgeMemory.IsEnabled(), deps.knowledgeMemoryStatus != nil, ""),
	}
	return func(w http.ResponseWriter, r *http.Request) {
		current := append([]viewer.ExtensionHealthItem(nil), items...)
		for index := range current {
			if current[index].ID != "agent-heartbeat" {
				continue
			}
			status, message, loaded := agentHeartbeatHealth(cfg, deps)
			current[index].Status = status
			current[index].Message = message
			current[index].Loaded = loaded
			break
		}
		viewer.HandleExtensionHealth(viewer.ExtensionHealthOptions{Items: current}).ServeHTTP(w, r)
	}
}

func startAgentHeartbeatScheduler(cfg *config.Config, deps *Dependencies) {
	if cfg == nil || deps == nil || !cfg.Heartbeat.AgentSchedulerEnabled {
		return
	}
	if deps.agentHeartbeat == nil {
		log.Printf("WARN: agent heartbeat scheduler requested but was not configured")
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	deps.agentHeartbeatCancel = cancel
	deps.agentHeartbeatDone = done
	deps.agentHeartbeatStarted = true
	if deps.activityReconcileSignal != nil {
		reconcileDone := make(chan struct{})
		deps.activityReconcileDone = reconcileDone
		go func() {
			defer close(reconcileDone)
			runAgentActivityReconciler(ctx, deps)
		}()
	}
	if deps.agentRoutine != nil {
		go deps.agentRoutine.runLivingSeats(ctx)
	}
	go func() {
		defer close(done)
		if err := deps.agentHeartbeat.Start(ctx); err != nil && !errors.Is(err, context.Canceled) {
			log.Printf("WARN: agent heartbeat scheduler stopped: %v", err)
		}
	}()
	log.Printf("agent heartbeat scheduler started interval=%s actors=%s", agentheartbeat.Interval, strings.Join(agentHeartbeatActorIDs, ","))
}

func agentHeartbeatHealth(cfg *config.Config, deps *Dependencies) (string, string, bool) {
	if cfg == nil || deps == nil || !cfg.Heartbeat.AgentSchedulerEnabled {
		return "", "disabled", false
	}
	if !deps.agentHeartbeatStarted || deps.agentHeartbeat == nil {
		return "degraded", "10s scheduler configured but not started", false
	}
	message := "10s scheduler ready; actors=" + strings.Join(agentHeartbeatActorIDs, ",")
	degraded := deps.agentRunQueue == nil
	if degraded {
		message += "; private queue unavailable"
	} else {
		message += "; private queue ready"
	}
	if cfg.Games.AutoPlay.Enabled {
		if deps.gameAutoplay == nil {
			degraded = true
			message += "; idle game activity unavailable"
		} else {
			message += "; idle game activity ready"
		}
	} else {
		message += "; idle game activity not configured"
	}
	if cfg.Heartbeat.Routine.Enabled {
		if deps.agentRoutine == nil {
			degraded = true
			message += "; routine runtime unavailable"
		} else {
			message += "; agent routine ready (logical sleep gates only)"
			if deps.agentRoutine.world == nil {
				message += "; WORLD room activities unknown"
			}
			if !deps.agentRoutine.webReady {
				message += "; WebGather hobby work unavailable"
			}
		}
	}
	if cfg.BoardCommunication.Enabled {
		expected := make(map[string]struct{})
		if actor, ok := domainconversation.BoardCommunicationMeetingInternalActorID(cfg.BoardCommunication.PrincipalID); ok && isAgentHeartbeatActor(actor) {
			expected[actor] = struct{}{}
		}
		for _, responder := range cfg.BoardCommunication.Responders {
			if isAgentHeartbeatActor(responder.ActorID) {
				expected[responder.ActorID] = struct{}{}
			}
		}
		ready, total := 0, len(expected)
		for actor := range expected {
			boot := deps.boardCommunicationActorBoots[actor]
			if boot == nil || boot.service == nil {
				continue
			}
			if boot.service.Status().Ready {
				ready++
			}
		}
		if total == 0 {
			message += "; BOARD enabled; no scheduled CORE actors"
		} else if ready != total {
			degraded = true
			message += fmt.Sprintf("; BOARD degraded (%d/%d operative actors ready)", ready, total)
		} else {
			message += fmt.Sprintf("; BOARD ready (%d operative actors)", ready)
		}
	} else {
		message += "; BOARD disabled"
	}
	if degraded {
		return "degraded", message, true
	}
	return "ok", message, true
}

func selectComplexityCoder(runtime llmRuntimeProviders) *coderAdapter {
	if runtime.Coder3 != nil {
		return runtime.Coder3
	}
	if runtime.Coder2 != nil {
		return runtime.Coder2
	}
	if runtime.Coder1 != nil {
		return runtime.Coder1
	}
	return runtime.Coder4
}

func buildComplexityHotspotCoderDiffHandler(store viewer.ComplexityHotspotStore, runtime llmRuntimeProviders, workstreamSink viewer.ComplexityWorkstreamArtifactSink, sandboxStore viewer.SandboxPromotionStore) http.HandlerFunc {
	coder := selectComplexityCoder(runtime)
	if coder == nil {
		return viewer.HandleComplexityHotspotCoderDiffWithSandbox(store, nil, workstreamSink, sandboxStore)
	}
	return viewer.HandleComplexityHotspotCoderDiffWithSandbox(store, complexityapp.NewCoderDiffService(coder), workstreamSink, sandboxStore)
}

func buildAIWorkflowStateStore(cfg *config.Config) viewer.AIWorkflowStateStore {
	if cfg == nil || !cfg.AIWorkflow.IsEnabled() {
		return nil
	}
	if cfg.AIWorkflow.Storage == "sqlite" {
		store, err := aiworkflowpersistence.NewSQLiteStore(cfg.AIWorkflow.SQLitePath)
		if err != nil {
			log.Fatalf("Failed to initialize AI Workflow SQLite store: %v", err)
		}
		return store
	}
	store := aiworkflowpersistence.NewJSONLStore(cfg.AIWorkflow.LogPath)
	if err := store.CompactOperationalLogs(); err != nil {
		log.Printf("WARN: AI Workflow operational log GC failed: %v", err)
	}
	return store
}

func loadSkillGovernanceManifests(skillRoots []string) []domainskill.SkillManifest {
	manifests, err := domainskill.LoadManifestsFromDirs(skillRoots...)
	if err != nil {
		log.Printf("WARN: failed to load skill governance manifests: %v", err)
		return nil
	}
	return manifests
}

type personaRuntimeDefinitionOptions struct {
	triggerCategoryPath            string
	canonicalResponsePath          string
	canonicalResponseCooldownTurns int
	canonicalResponseMaxPerSession int
}

func defaultPersonaRuntimeDefinitionOptions() personaRuntimeDefinitionOptions {
	return personaRuntimeDefinitionOptions{
		triggerCategoryPath:            "triggers",
		canonicalResponsePath:          "canonical_responses",
		canonicalResponseCooldownTurns: 5,
		canonicalResponseMaxPerSession: 3,
	}
}

func personaRuntimeDefinitionOptionsFromConfig(cfg config.PersonaArchitectureConfig) personaRuntimeDefinitionOptions {
	opts := defaultPersonaRuntimeDefinitionOptions()
	if strings.TrimSpace(cfg.TriggerCategoryPath) != "" {
		opts.triggerCategoryPath = strings.Trim(strings.TrimSpace(cfg.TriggerCategoryPath), "/")
	}
	if strings.TrimSpace(cfg.CanonicalResponsePath) != "" {
		opts.canonicalResponsePath = strings.Trim(strings.TrimSpace(cfg.CanonicalResponsePath), "/")
	}
	if cfg.CanonicalResponseCooldownTurns > 0 {
		opts.canonicalResponseCooldownTurns = cfg.CanonicalResponseCooldownTurns
	}
	if cfg.CanonicalResponseMaxPerSession > 0 {
		opts.canonicalResponseMaxPerSession = cfg.CanonicalResponseMaxPerSession
	}
	return opts
}

func buildPersonaRuntimeTriggerDefinitions(characters map[string]domainpersona.CharacterProfile) []domainpersona.TriggerDefinition {
	return buildPersonaRuntimeTriggerDefinitionsWithOptions(characters, defaultPersonaRuntimeDefinitionOptions())
}

func buildPersonaRuntimeTriggerDefinitionsWithOptions(characters map[string]domainpersona.CharacterProfile, opts personaRuntimeDefinitionOptions) []domainpersona.TriggerDefinition {
	definitions := make([]domainpersona.TriggerDefinition, 0)
	for characterID, profile := range characters {
		for key, content := range profile.Persona {
			if !isPersonaKeyUnder(key, opts.triggerCategoryPath) {
				continue
			}
			category := personaCategoryFromKey(key, opts.triggerCategoryPath)
			keywords := triggerKeywordsFromMarkdown(content)
			if len(keywords) == 0 {
				continue
			}
			definitions = append(definitions, domainpersona.TriggerDefinition{
				TriggerID:   characterID + ":" + key,
				CharacterID: characterID,
				Category:    category,
				Keywords:    keywords,
				Priority:    len(keywords),
			})
		}
	}
	return definitions
}

func buildPersonaRuntimeCanonicalResponses(characters map[string]domainpersona.CharacterProfile) []domainpersona.CanonicalResponseDefinition {
	return buildPersonaRuntimeCanonicalResponsesWithOptions(characters, defaultPersonaRuntimeDefinitionOptions())
}

func buildPersonaRuntimeCanonicalResponsesWithOptions(characters map[string]domainpersona.CharacterProfile, opts personaRuntimeDefinitionOptions) []domainpersona.CanonicalResponseDefinition {
	definitions := make([]domainpersona.CanonicalResponseDefinition, 0)
	for characterID, profile := range characters {
		for key, content := range profile.Persona {
			if !isPersonaKeyUnder(key, opts.canonicalResponsePath) {
				continue
			}
			response := canonicalResponseTextFromMarkdown(content)
			if response == "" {
				continue
			}
			category := personaCategoryFromKey(key, opts.canonicalResponsePath)
			definitions = append(definitions, domainpersona.CanonicalResponseDefinition{
				ResponseKey:      characterID + ":" + key,
				CharacterID:      characterID,
				Category:         category,
				Response:         response,
				RequiredContexts: []string{category},
				CooldownTurns:    opts.canonicalResponseCooldownTurns,
				MaxPerSession:    opts.canonicalResponseMaxPerSession,
				Priority:         1,
			})
		}
	}
	return definitions
}

func isPersonaKeyUnder(key string, root string) bool {
	key = strings.ToLower(strings.TrimSpace(key))
	root = strings.ToLower(strings.Trim(strings.TrimSpace(root), "/"))
	if root == "" {
		return false
	}
	return key == root || strings.HasPrefix(key, root+"/")
}

func personaCategoryFromKey(key string, root string) string {
	key = strings.Trim(strings.TrimSpace(key), "/")
	root = strings.Trim(strings.TrimSpace(root), "/")
	if root != "" && strings.HasPrefix(key, root+"/") {
		key = strings.TrimPrefix(key, root+"/")
	}
	if strings.Contains(key, "/") {
		key = strings.Split(key, "/")[0]
	}
	if strings.TrimSpace(key) != "" && key != root {
		return strings.TrimSpace(key)
	}
	return "general"
}

func canonicalResponseTextFromMarkdown(content string) string {
	var lines []string
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			if len(lines) > 0 {
				break
			}
			continue
		}
		line = strings.TrimLeft(line, "-* ")
		if strings.TrimSpace(line) == "" {
			continue
		}
		lines = append(lines, line)
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

func triggerKeywordsFromMarkdown(content string) []string {
	seen := map[string]struct{}{}
	var keywords []string
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		line = strings.TrimLeft(line, "-*0123456789. ")
		line = strings.Trim(line, "` ")
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		for _, part := range strings.FieldsFunc(line, func(r rune) bool {
			return r == ',' || r == '、' || r == '/' || r == '|' || r == '・'
		}) {
			keyword := strings.TrimSpace(part)
			if keyword == "" {
				continue
			}
			if _, ok := seen[keyword]; ok {
				continue
			}
			seen[keyword] = struct{}{}
			keywords = append(keywords, keyword)
		}
	}
	return keywords
}

// buildSessionLogSources は設定からSessionLogSourcesを構築する。
// 設定が空の場合はデフォルト（RenCrow/Codex/Claude）を返す。
func buildSessionLogSources(cfg *config.Config) []dcipersistence.SessionLogSource {
	if len(cfg.DCI.SessionLogSources) > 0 {
		sources := make([]dcipersistence.SessionLogSource, 0, len(cfg.DCI.SessionLogSources))
		for _, s := range cfg.DCI.SessionLogSources {
			sources = append(sources, dcipersistence.SessionLogSource{
				Name:    s.Name,
				PathDir: os.ExpandEnv(s.PathDir),
				Format:  dcipersistence.SessionLogFormat(s.Format),
			})
		}
		return sources
	}
	// デフォルト: RenCrow/Codex/Claude の既知パス
	home, err := userhome.Dir()
	if err != nil {
		log.Printf("WARN: session log sources disabled: %v", err)
		return nil
	}
	return []dcipersistence.SessionLogSource{
		{
			Name:    "rencrow",
			PathDir: filepath.Join(home, ".rencrow", "logs", "sessions"),
			Format:  dcipersistence.SessionLogFormatRenCrow,
		},
		{
			Name:    "codex",
			PathDir: filepath.Join(home, ".codex", "sessions"),
			Format:  dcipersistence.SessionLogFormatCodex,
		},
		{
			Name:    "claude",
			PathDir: filepath.Join(home, ".claude", "projects", "-home-nyukimi-rencrow-multiLLM"),
			Format:  dcipersistence.SessionLogFormatClaude,
		},
	}
}
