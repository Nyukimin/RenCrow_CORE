package main

import (
	"net/http"
	"strings"

	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/config"
	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/viewer"
)

func registerFeatureRoutes(
	mux *http.ServeMux,
	cfg *config.Config,
	dependencies *Dependencies,
	sttRuntime sttRuntime,
	voiceChatRuntime voiceChatRuntime,
	debugSystemOpts viewer.DebugSystemOptions,
) {
	registerBoardCommunicationOwnerRoutes(mux, dependencies)
	registerChannelRoutes(mux, cfg, dependencies)
	registerViewerBaseRoutes(mux, cfg, dependencies, debugSystemOpts)
	dependencies.aiWorkflowHeavyRuntime = viewer.HandleAIWorkflowHeavyWorkerRuntimeDiagnostics(viewer.HeavyWorkerRuntimeDiagnosticsOptions{
		GatewayConfigured: strings.TrimSpace(debugSystemOpts.LLMGateway.BaseURL) != "",
		GatewayBaseURL:    debugSystemOpts.LLMGateway.BaseURL,
		LogicalAlias:      "kuro",
	})
	registerOpsRoutes(mux, cfg, dependencies)
	registerLLMOpsRoutes(mux, dependencies)
	registerSTTAndAudioRoutes(mux, cfg, sttRuntime, voiceChatRuntime, dependencies)
	registerWebRoutes(mux, dependencies)
	registerKnowledgeMemorySourceRoutes(mux, dependencies)
	registerGovernanceSecurityReportRoutes(mux, dependencies)
	registerImageRoutes(mux, cfg)
	registerMusicArtifactRoutes(mux, cfg, dependencies)
	registerMovieRenderRoutes(mux, cfg, dependencies)
	registerViewerDynamicRoutes(mux, dependencies)
	registerPresenceRoutes(mux, dependencies)
	registerIdleChatRoutes(mux, dependencies)
	registerRuntimeRoutineHouseViewRoute(mux, cfg, dependencies)
	registerRuntimeLivingMeetingViewRoute(mux, cfg, dependencies)
	registerHealthRoutes(mux, dependencies, cfg)
}
