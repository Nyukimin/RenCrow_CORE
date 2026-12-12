package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"time"

	knowledgememoryapp "github.com/Nyukimin/RenCrow_CORE/internal/application/knowledgememory"
	"github.com/Nyukimin/RenCrow_CORE/internal/domain/capability"
	"github.com/Nyukimin/RenCrow_CORE/internal/domain/tool"
	"github.com/Nyukimin/RenCrow_CORE/internal/domain/toolharness"
	modulewebgather "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
)

var validToolName = regexp.MustCompile(`^[a-zA-Z0-9_]+$`)

// ErrUnknownTool はツール名が登録されていない場合に返すセンチネルエラー
var ErrUnknownTool = errors.New("unknown tool")

// ToolFuncV2 は構造化レスポンスを返すツール実行関数の型
type ToolFuncV2 func(ctx context.Context, args map[string]interface{}) (*tool.ToolResponse, error)

type WebSearchCache interface {
	GetFreshWebSearchCache(ctx context.Context, query string) ([]GoogleSearchItem, bool, error)
	SaveWebSearchCache(ctx context.Context, query string, items []GoogleSearchItem, ttl time.Duration) error
}

type WebGatherFetcher interface {
	FetchURL(ctx context.Context, req modulewebgather.FetchRequest) (modulewebgather.FetchResponse, error)
}

type WebGatherSearcher interface {
	Search(ctx context.Context, req modulewebgather.SearchRequest) (modulewebgather.SearchResponse, error)
}

type WebGatherSearchAndFetcher interface {
	SearchAndFetch(ctx context.Context, req modulewebgather.SearchAndFetchRequest) (modulewebgather.SearchAndFetchResponse, error)
}

// MovieCatalogLookup is the fixed CORE application boundary used by the
// runtime Tool. It intentionally exposes no database path or SQL surface.
type MovieCatalogLookup interface {
	Lookup(ctx context.Context, kind string, name string, information string, limit int) (any, error)
}

// MusicCatalogLookup exposes exact indexed artist/song lookup without a raw
// database, path, table, or SQL surface.
type MusicCatalogLookup interface {
	LookupMusic(ctx context.Context, kind string, name string, artist string, limit int) (any, error)
}

// MusicProjectGateway is the bounded authenticated project-storage boundary
// used by Worker-only Music project Tools. Actor identity is configured by the
// operator and is never supplied by a Tool argument.
type MusicProjectGateway interface {
	ActorID() string
	ProbeCapabilities(ctx context.Context) (MusicCapabilities, error)
	CreateProject(ctx context.Context, input MusicProjectCreateInput, idempotencyKey string) (MusicProject, error)
	GetProject(ctx context.Context, projectID string) (MusicProject, error)
}

// MusicControlGateway is the authenticated, fixed-actor boundary for project
// control state and normalized generation/edit requests.
type MusicControlGateway interface {
	ActorID() string
	GetMusicControl(ctx context.Context, projectID string) (MusicControlState, error)
	UpdateMusicControl(ctx context.Context, projectID string, input MusicControlUpdate, idempotencyKey string) (MusicControlState, error)
	CreateMusicControlRequest(ctx context.Context, projectID string, input MusicControlRequestInput, idempotencyKey string) (MusicControlRequest, error)
	GetMusicControlRequest(ctx context.Context, projectID, requestID string) (MusicControlRequest, error)
}

// MusicPlanGateway is the separate authenticated production-plan storage
// boundary. Plan readiness does not imply a generation capability.
type MusicPlanGateway interface {
	ActorID() string
	CreateProductionPlan(ctx context.Context, projectID string, input MusicProductionPlanInput, idempotencyKey string) (MusicProductionPlan, error)
	GetProductionPlan(ctx context.Context, planID string) (MusicProductionPlan, error)
}

// MusicGenerationGateway is the bounded Worker boundary for submitting a
// validated immutable plan and reading its Music-owned job state.
type MusicGenerationGateway interface {
	ActorID() string
	SubmitMusicGeneration(ctx context.Context, projectID string, input MusicGenerationRequest, idempotencyKey string) (MusicGenerationAccepted, error)
	GetMusicJob(ctx context.Context, jobID string) (MusicJobStatus, error)
}

// MusicRemixGateway permits only typed, project-scoped bounded edits.
type MusicRemixGateway interface {
	ActorID() string
	CreateMusicEdit(ctx context.Context, projectID string, input MusicEditInput, idempotencyKey string) (MusicArtifact, error)
}

// MusicArtifactPlaybackGateway provides an opaque-ID-only Range stream. It
// exposes no Music backend URL, filesystem path, or bearer credential.
type MusicArtifactPlaybackGateway interface {
	ActorID() string
	OpenMusicArtifact(ctx context.Context, artifactID string, rangeHeader string) (*http.Response, error)
}

// MusicArtifactMetadataGateway reads immutable, actor-owned artifact metadata
// separately from the bounded byte stream used by playback and Movie import.
type MusicArtifactMetadataGateway interface {
	ActorID() string
	GetMusicArtifact(ctx context.Context, artifactID string) (MusicArtifact, error)
}

// MusicAnalysisGateway exposes only the typed, actor-bound analysis routes.
type MusicAnalysisGateway interface {
	ActorID() string
	CreateMusicAnalysis(ctx context.Context, projectID string, input MusicAnalysisRequest, idempotencyKey string) (MusicAnalysis, error)
	GetMusicAnalysis(ctx context.Context, analysisID string) (MusicAnalysis, error)
}

// MusicSourceSearchGateway exposes bounded Openverse metadata search without
// a downloadable media or provider URL surface.
type MusicSourceSearchGateway interface {
	ActorID() string
	SearchMusicSources(ctx context.Context, query string, page, pageSize int) (MusicSourceSearchResponse, error)
}

// MusicAudioImportGateway imports only bytes resolved from a trusted current
// CORE request attachment and reads the durable import job projection.
type MusicAudioImportGateway interface {
	ActorID() string
	ImportMusicAudio(ctx context.Context, projectID, sourceAttachmentID, expectedSHA256 string, audio []byte, idempotencyKey string) (MusicAudioImportJobStatus, error)
	GetMusicAudioImportJob(ctx context.Context, jobID string) (MusicAudioImportJobStatus, error)
}

// MovieGateway is the actor-bound boundary for Movie assets, deterministic
// timing conversion, render submission/status, and bounded MP4 downloads.
type MovieGateway interface {
	ActorID() string
	ProbeCapabilities(ctx context.Context) (MovieCapabilities, error)
	CreateMovieAsset(ctx context.Context, mediaType, sourceModule, sourceID, expectedSHA256 string, data []byte, idempotencyKey string) (MovieAsset, error)
	GetMovieAssetMetadata(ctx context.Context, assetID string) (MovieAsset, error)
	CreateMovieTimings(ctx context.Context, analysis MusicAnalysis, fps int) (MovieTimingReceipt, error)
	SubmitMovieRender(ctx context.Context, plan MovieRenderPlan, idempotencyKey string) (MovieRenderJob, error)
	GetMovieRenderJob(ctx context.Context, jobID string) (MovieRenderJob, error)
	OpenMovieRender(ctx context.Context, jobID, rangeHeader string) (*http.Response, error)
}

type MusicProjectCreateInput struct {
	Title       string `json:"title,omitempty"`
	Brief       string `json:"brief"`
	IntendedUse string `json:"intended_use,omitempty"`
	Mode        string `json:"mode,omitempty"`
}

type MusicProject struct {
	ID            string  `json:"id"`
	Title         string  `json:"title"`
	Brief         string  `json:"brief"`
	IntendedUse   string  `json:"intended_use"`
	Mode          string  `json:"mode"`
	HeadVersionID *string `json:"head_version_id"`
	HeadRevision  int64   `json:"head_revision"`
	State         string  `json:"state"`
}

type MusicPlanLyricsSection struct {
	Section string `json:"section"`
	Text    string `json:"text"`
}

// MusicProductionPlanInput holds only CORE-approved schema 1.0 plan fields.
// Kind, schema version, and source request ID are assigned by CORE before use.
type MusicProductionPlanInput struct {
	Kind              string                   `json:"kind"`
	SchemaVersion     string                   `json:"schema_version"`
	SourceRequestID   string                   `json:"source_request_id"`
	BriefText         string                   `json:"brief_text"`
	Language          string                   `json:"language,omitempty"`
	SongKind          string                   `json:"song_kind"`
	Mood              string                   `json:"mood,omitempty"`
	Genre             string                   `json:"genre,omitempty"`
	Era               string                   `json:"era,omitempty"`
	UseCase           string                   `json:"use_case,omitempty"`
	Lyrics            []MusicPlanLyricsSection `json:"lyrics,omitempty"`
	LyricsLock        *bool                    `json:"lyrics_lock,omitempty"`
	Structure         []string                 `json:"structure,omitempty"`
	DurationTargetS   int                      `json:"duration_target_s,omitempty"`
	Tempo             *float64                 `json:"tempo,omitempty"`
	Key               string                   `json:"key,omitempty"`
	Vocal             string                   `json:"vocal,omitempty"`
	Instruments       []string                 `json:"instruments,omitempty"`
	CandidateCount    int                      `json:"candidate_count,omitempty"`
	VariationAxes     []string                 `json:"variation_axes,omitempty"`
	Constraints       []string                 `json:"constraints,omitempty"`
	ProtectedFeatures []string                 `json:"protected_features,omitempty"`
	Assumptions       []string                 `json:"assumptions,omitempty"`
}

type MusicProductionPlan struct {
	PlanID    string `json:"plan_id"`
	ProjectID string `json:"project_id"`
	MusicProductionPlanInput
	IntendedUse     string `json:"intended_use"`
	BudgetPolicyID  string `json:"budget_policy_id,omitempty"`
	PlanHash        string `json:"plan_hash"`
	Executable      bool   `json:"executable"`
	ExecutionReason string `json:"execution_reason"`
}

// MusicFrameRange uses the Music API's half-open 48 kHz frame convention.
type MusicFrameRange struct {
	StartFrame int64 `json:"start_frame"`
	EndFrame   int64 `json:"end_frame"`
}

type MusicLock struct {
	ID                 string           `json:"id,omitempty"`
	Type               string           `json:"type"`
	Stage              string           `json:"stage,omitempty"`
	ReferenceVersionID string           `json:"reference_version_id"`
	Scope              *MusicFrameRange `json:"scope,omitempty"`
	Properties         []string         `json:"properties,omitempty"`
}

type MusicConstraint struct {
	Property string `json:"property"`
	Value    string `json:"value"`
}

type MusicControlState struct {
	ProjectID            string            `json:"project_id"`
	Revision             int64             `json:"revision"`
	Mode                 string            `json:"mode"`
	ModeSource           string            `json:"mode_source"`
	Locks                []MusicLock       `json:"locks"`
	HardConstraints      []MusicConstraint `json:"hard_constraints"`
	AdoptedVersionID     *string           `json:"adopted_version_id,omitempty"`
	RecommendedVersionID *string           `json:"recommended_version_id,omitempty"`
	UpdatedAt            time.Time         `json:"updated_at"`
}

type MusicControlUpdate struct {
	ExpectedRevision           int64             `json:"expected_revision"`
	Mode                       *string           `json:"mode,omitempty"`
	AddLocks                   []MusicLock       `json:"add_locks,omitempty"`
	RemoveLockIDs              []string          `json:"remove_lock_ids,omitempty"`
	SetHardConstraints         []MusicConstraint `json:"set_hard_constraints,omitempty"`
	RemoveConstraintProperties []string          `json:"remove_constraint_properties,omitempty"`
	SelectVersionID            *string           `json:"select_version_id,omitempty"`
}

type MusicControlRequestInput struct {
	RawText         string            `json:"raw_text"`
	ExplicitMode    *string           `json:"explicit_mode,omitempty"`
	InferredMode    *string           `json:"inferred_mode,omitempty"`
	Layers          []string          `json:"layers"`
	Operation       string            `json:"operation"`
	BaseVersionID   *string           `json:"base_version_id,omitempty"`
	EditScope       *MusicFrameRange  `json:"edit_scope,omitempty"`
	HardConstraints []MusicConstraint `json:"hard_constraints,omitempty"`
	SoftPreferences []MusicConstraint `json:"soft_preferences,omitempty"`
	PreserveLocks   []MusicLock       `json:"preserve_locks,omitempty"`
	AutoScope       []string          `json:"auto_scope,omitempty"`
}

type MusicControlRequest struct {
	MusicControlRequestInput
	RequestID                string            `json:"request_id"`
	ProjectID                string            `json:"project_id"`
	RequestRevision          int64             `json:"request_revision"`
	ControlRevision          int64             `json:"control_revision"`
	Mode                     string            `json:"mode"`
	ModeSource               string            `json:"mode_source"`
	EffectiveLocks           []MusicLock       `json:"effective_locks"`
	EffectiveHardConstraints []MusicConstraint `json:"effective_hard_constraints"`
	CreatedAt                time.Time         `json:"created_at"`
}

type MusicGenerationRequest struct {
	PlanID           string `json:"plan_id"`
	ExpectedPlanHash string `json:"expected_plan_hash"`
	RequestID        string `json:"request_id,omitempty"`
}

type MusicJobStatus struct {
	JobID           string  `json:"job_id"`
	ProjectID       string  `json:"project_id"`
	PlanID          string  `json:"plan_id"`
	PlanHash        string  `json:"plan_hash"`
	RequestID       string  `json:"request_id,omitempty"`
	ControlRevision int64   `json:"control_revision,omitempty"`
	State           string  `json:"state"`
	ArtifactID      string  `json:"artifact_id,omitempty"`
	DurationFrames  int64   `json:"duration_frames,omitempty"`
	DurationActualS float64 `json:"duration_actual_s,omitempty"`
	FailureCode     string  `json:"failure_code,omitempty"`
	CreatedAt       string  `json:"created_at"`
	UpdatedAt       string  `json:"updated_at"`
}

// Submission and status return the same safe GenerationJob projection.
type MusicGenerationAccepted = MusicJobStatus

type MusicEditInput struct {
	SourceArtifactID string  `json:"source_artifact_id"`
	StartFrame       int64   `json:"start_frame"`
	EndFrame         int64   `json:"end_frame"`
	GainDB           float64 `json:"gain_db"`
	FadeFrames       int64   `json:"fade_frames"`
	RequestID        string  `json:"request_id,omitempty"`
}

type MusicArtifact struct {
	ID               string  `json:"id"`
	ProjectID        string  `json:"project_id"`
	Kind             string  `json:"kind"`
	SHA256           string  `json:"sha256"`
	SizeBytes        int64   `json:"size_bytes"`
	MediaType        string  `json:"media_type"`
	Format           string  `json:"format"`
	SourceModule     string  `json:"source_module,omitempty"`
	SourceID         string  `json:"source_id,omitempty"`
	Stale            bool    `json:"stale,omitempty"`
	StaleReason      string  `json:"stale_reason,omitempty"`
	DurationFrames   int64   `json:"duration_frames"`
	SampleRate       int     `json:"sample_rate"`
	Channels         int     `json:"channels"`
	CreatedAt        string  `json:"created_at"`
	SourceArtifactID string  `json:"source_artifact_id,omitempty"`
	StartFrame       int64   `json:"start_frame,omitempty"`
	EndFrame         int64   `json:"end_frame,omitempty"`
	GainDB           float64 `json:"gain_db,omitempty"`
	FadeFrames       int64   `json:"fade_frames,omitempty"`
}

type MusicGenerationJobResult struct {
	MusicJobStatus
	PlaybackURL string `json:"playback_url,omitempty"`
}

type MusicArtifactResult struct {
	MusicArtifact
	PlaybackURL string `json:"playback_url,omitempty"`
}

type MusicCapabilityStatus struct {
	RequirementIDs    []string `json:"requirement_ids"`
	SupportState      string   `json:"support_state"`
	VerificationState string   `json:"verification_state"`
	Availability      string   `json:"availability"`
	Reason            string   `json:"reason,omitempty"`
	EvidenceScope     string   `json:"evidence_scope,omitempty"`
}

type MusicCapabilities struct {
	ActorID      string                           `json:"actor_id"`
	Profile      string                           `json:"profile"`
	Capabilities map[string]MusicCapabilityStatus `json:"capabilities"`
}

type MusicAnalysisRequest struct {
	SourceArtifactID string `json:"source_artifact_id"`
	Operation        string `json:"operation"`
}

type MusicAnalysis struct {
	AnalysisID       string          `json:"analysis_id"`
	ProjectID        string          `json:"project_id"`
	SourceArtifactID string          `json:"source_artifact_id"`
	SourceSHA256     string          `json:"source_sha256"`
	Operation        string          `json:"operation"`
	State            string          `json:"state"`
	Result           json.RawMessage `json:"result,omitempty"`
	ResultSHA256     string          `json:"result_sha256,omitempty"`
	FailureCode      string          `json:"failure_code,omitempty"`
	CreatedAt        time.Time       `json:"created_at"`
	UpdatedAt        time.Time       `json:"updated_at"`
}

type MusicAnalysisDocument struct {
	SchemaVersion  string                `json:"schema_version"`
	Operation      string                `json:"operation"`
	SourceSHA256   string                `json:"source_sha256"`
	SampleRate     int                   `json:"sample_rate"`
	DurationFrames int64                 `json:"duration_frames"`
	BPM            *float64              `json:"bpm"`
	Beats          []MusicAnalysisBeat   `json:"beats"`
	Words          []MusicAnalysisWord   `json:"words"`
	Versions       MusicAnalysisVersions `json:"versions"`
}

type MusicAnalysisBeat struct {
	Frame       int64   `json:"frame"`
	TimeSeconds float64 `json:"time_seconds"`
}

type MusicAnalysisWord struct {
	Text       string `json:"text"`
	StartFrame int64  `json:"start_frame"`
	EndFrame   int64  `json:"end_frame"`
}

type MusicAnalysisVersions struct {
	Worker   string `json:"worker"`
	Python   string `json:"python"`
	Librosa  string `json:"librosa"`
	WhisperX string `json:"whisperx,omitempty"`
}

type MusicSourceSearchResponse struct {
	Page     int                       `json:"page"`
	PageSize int                       `json:"page_size"`
	Total    int                       `json:"total"`
	Results  []MusicSourceSearchResult `json:"results"`
}

type MusicSourceSearchResult struct {
	ID                string   `json:"id"`
	Title             string   `json:"title"`
	Provider          string   `json:"provider"`
	Source            string   `json:"source"`
	ForeignLandingURL string   `json:"foreign_landing_url"`
	License           string   `json:"license"`
	LicenseVersion    string   `json:"license_version"`
	LicenseURL        string   `json:"license_url"`
	Attribution       string   `json:"attribution"`
	Duration          *float64 `json:"duration,omitempty"`
}

type MusicAudioImportJobStatus struct {
	JobID           string    `json:"job_id"`
	Kind            string    `json:"kind"`
	ProjectID       string    `json:"project_id"`
	State           string    `json:"state"`
	ArtifactID      string    `json:"artifact_id"`
	InputSHA256     string    `json:"input_sha256"`
	SourceModule    string    `json:"source_module"`
	SourceID        string    `json:"source_id"`
	SizeBytes       int64     `json:"size_bytes"`
	MediaType       string    `json:"media_type"`
	Format          string    `json:"format"`
	DurationFrames  int64     `json:"duration_frames"`
	DurationActualS float64   `json:"duration_actual_s"`
	SampleRate      int       `json:"sample_rate"`
	Channels        int       `json:"channels"`
	FailureCode     string    `json:"failure_code,omitempty"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

type MusicAudioImportResult struct {
	MusicAudioImportJobStatus
	PlaybackURL string `json:"playback_url,omitempty"`
}

type MovieCapabilities struct {
	ActorID      string                    `json:"actor_id"`
	Capabilities MovieCapabilityProjection `json:"capabilities"`
}

type MovieCapabilityProjection struct {
	AssetStorage      string                 `json:"asset_storage"`
	Rendering         string                 `json:"rendering"`
	Backend           MovieBackendCapability `json:"backend"`
	RenderQueue       string                 `json:"render_queue"`
	MusicTiming       string                 `json:"music_timing"`
	ProductAcceptance bool                   `json:"product_acceptance"`
}

type MovieBackendCapability struct {
	Configured   bool                           `json:"configured"`
	Probed       bool                           `json:"probed"`
	Available    bool                           `json:"available"`
	Reason       string                         `json:"reason,omitempty"`
	Capabilities []MovieBackendCapabilityStatus `json:"capabilities"`
}

type MovieBackendCapabilityStatus struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
}

type MovieAsset struct {
	ID           string `json:"id"`
	SHA256       string `json:"sha256"`
	SizeBytes    int64  `json:"size_bytes"`
	MediaType    string `json:"media_type"`
	CreatedAt    string `json:"created_at"`
	SourceModule string `json:"source_module"`
	SourceID     string `json:"source_id,omitempty"`
}

type MovieTimingReceipt struct {
	Status               string         `json:"status"`
	FPS                  int            `json:"fps"`
	SourceSampleRate     int            `json:"source_sample_rate"`
	SourceDurationFrames int64          `json:"source_duration_frames"`
	VideoDurationFrames  int64          `json:"video_duration_frames"`
	BeatFrames           []int64        `json:"beat_frames"`
	Captions             []MovieCaption `json:"captions"`
}

type MovieCaption struct {
	StartFrame int64  `json:"start_frame"`
	EndFrame   int64  `json:"end_frame"`
	Text       string `json:"text"`
}

type MovieRenderPlan struct {
	SchemaVersion  int            `json:"schema_version"`
	Width          int            `json:"width"`
	Height         int            `json:"height"`
	FPS            int            `json:"fps"`
	DurationFrames *int           `json:"duration_frames,omitempty"`
	Title          string         `json:"title"`
	Scenes         []MovieScene   `json:"scenes"`
	BeatFrames     []int64        `json:"beat_frames,omitempty"`
	Captions       []MovieCaption `json:"captions,omitempty"`
	AudioAssetID   string         `json:"audio_asset_id,omitempty"`
}

type MovieScene struct {
	Kind           string `json:"kind"`
	StartFrame     int    `json:"start_frame"`
	DurationFrames *int   `json:"duration_frames,omitempty"`
	AssetID        string `json:"asset_id,omitempty"`
	Text           string `json:"text,omitempty"`
}

type MovieRenderJob struct {
	ID          string `json:"id"`
	State       string `json:"state"`
	CreatedAt   string `json:"created_at"`
	UpdatedAt   string `json:"updated_at"`
	ArtifactID  string `json:"artifact_id,omitempty"`
	SHA256      string `json:"sha256,omitempty"`
	SizeBytes   int64  `json:"size_bytes,omitempty"`
	FailureCode string `json:"failure_code,omitempty"`
}

// LyricsCatalogLookup keeps rights-aware lyrics and non-reconstructable
// syntax lookup separate from general music metadata lookup.
type LyricsCatalogLookup interface {
	LookupLyrics(ctx context.Context, song string, artist string, language string, information string, limit int) (any, error)
}

// PersonRelatedCatalogLookup is the fixed CORE application boundary used by
// the indexed person-related catalog Tool. It intentionally exposes no
// database path or SQL surface.
type PersonRelatedCatalogLookup interface {
	Lookup(ctx context.Context, personName string, category string, limit int) (any, error)
}

// PersonRelatedCatalogCollector is the Worker-only CORE application boundary
// for one explicitly requested, provider-backed collection category.
type PersonRelatedCatalogCollector interface {
	Collect(ctx context.Context, personName string, category string) (any, error)
}

type PersonRelatedCatalogCandidate struct {
	PersonID string `json:"person_id"`
	Name     string `json:"name"`
	URL      string `json:"url"`
}

type PersonRelatedCatalogNotFoundError struct {
	PersonName string
}

func (e *PersonRelatedCatalogNotFoundError) Error() string {
	if e == nil || e.PersonName == "" {
		return "person related catalog person was not found"
	}
	return fmt.Sprintf("person related catalog person %q was not found", e.PersonName)
}

type PersonRelatedCatalogAmbiguousError struct {
	Candidates []PersonRelatedCatalogCandidate
}

func (e *PersonRelatedCatalogAmbiguousError) Error() string {
	return "person related catalog person name is ambiguous"
}

type DataCapabilityCatalog interface {
	Execute(operation string, name string) (any, error)
}

// OperationalDataRecall is the Worker-owned boundary for named, read-only
// operational data recall. The provider owns per-store scope and operation
// policy; CORE only validates the trusted execution scope and tool request.
type OperationalDataRecall interface {
	Recall(ctx context.Context, request DataRecallRequest) (any, error)
}

// OperationalDataWrite is the Worker-owned boundary for named operational
// data writes. The provider owns the store's schema, migration, validation,
// audit, idempotency and operation policy; CORE exposes no database or SQL
// surface to the model.
type OperationalDataWrite interface {
	Write(ctx context.Context, request DataWriteRequest) (any, error)
}

type GlossaryLookup interface {
	Lookup(ctx context.Context, operation string, term string, category string, limit int) (any, error)
}

// KnowledgeMemorySearcher is the named-indexed Knowledge Memory boundary.
// It intentionally exposes no database path, SQL, or raw payload surface.
type KnowledgeMemorySearcher interface {
	Search(ctx context.Context, request knowledgememoryapp.SearchRequest) ([]knowledgememoryapp.SearchResult, error)
}

// ToolRunner はツール実行の実装（V1 + V2 対応）
type ToolRunner struct {
	tools                  map[string]ToolFunc
	toolsV2                map[string]ToolFuncV2
	metadata               map[string]tool.ToolMetadata
	config                 ToolRunnerConfig
	harness                *toolharness.Harness
	researchResultRecorder ResearchResultRecorder
}

// ToolRunnerConfig はToolRunnerの設定
type ToolRunnerConfig struct {
	GoogleAPIKey         string
	GoogleSearchEngineID string
	HTTPClient           *http.Client            // テスト用注入（nilの場合はデフォルトを使用）
	Subagents            map[string]SubagentFunc // サブエージェントマップ（nil許容）
	AllowedShellCommands []string                // 許可コマンドプレフィックス（空=全許可）
	AllowedWritePaths    []string                // file_write 許可パス（空=全許可）
	DisableWebSearch     bool                    // web_search を登録しない（会話モード安全ポリシー）
	WebSearchCache       WebSearchCache          // nil = web_search cache 無効
	WebGatherFetcher     WebGatherFetcher        // nil = web_gather.fetch 無効
	WebGatherSearcher    WebGatherSearcher       // nil = web_gather.search 無効
	WebGatherSearchFetch WebGatherSearchAndFetcher
	BrowserActorRunner   BrowserActorRunner
	CodexRunner          CodexRunner
	ToolHarnessRecorder  toolharness.Recorder // nil = mediation event 永続化なし
	DisableToolHarness   bool                 // true = ToolRunner内の入力調停を無効化する

	// Phase 4: Shiro ツール共有
	ToolRegistry                  capability.ToolRegistry       // nil = register_tool 無効
	WorkspaceDir                  string                        // workspace/tools/<name>.sh のベースディレクトリ
	SkillCatalog                  *SkillCatalog                 // nil/empty = skill.read 無効（Worker専用）
	MCPToolCatalog                *MCPToolCatalog               // nil/empty = observed MCP tools 無効（Worker専用）
	MovieCatalogLookup            MovieCatalogLookup            // nil = movie_catalog.lookup 無効
	MusicCatalogLookup            MusicCatalogLookup            // nil = music_catalog.lookup 無効
	MusicProjects                 MusicProjectGateway           // nil = RenCrow_Music project Tools 無効
	MusicControl                  MusicControlGateway           // nil = RenCrow_Music production-control Tools 無効
	MusicPlans                    MusicPlanGateway              // nil = RenCrow_Music production-plan Tools 無効
	MusicGeneration               MusicGenerationGateway        // nil = RenCrow_Music generation Tools 無効
	MusicRemix                    MusicRemixGateway             // nil = RenCrow_Music bounded remix Tool 無効
	MusicArtifactPlayback         MusicArtifactPlaybackGateway  // nil = RenCrow_Music artifact Range playback 無効
	MusicArtifactMetadata         MusicArtifactMetadataGateway  // nil = RenCrow_Music artifact metadata unavailable
	MusicAnalysisBeats            MusicAnalysisGateway          // nil = beats analysis capability unavailable
	MusicAnalysisCaptions         MusicAnalysisGateway          // nil = captions analysis capability unavailable
	MusicAnalysisReader           MusicAnalysisGateway          // actor-bound analysis reads remain available when creation is blocked
	MusicSourceSearch             MusicSourceSearchGateway      // nil = Openverse metadata search unavailable
	MusicAudioImport              MusicAudioImportGateway       // nil = native audio import unavailable
	MusicAudioImportReady         bool                          // exact audio_import capability is implemented and ready for new imports
	Movie                         MovieGateway                  // nil = authenticated RenCrow_Movie gateway unavailable
	MovieAssetStorageReady        bool                          // exact Movie asset_storage capability was observed available
	MovieRenderReady              bool                          // Movie rendering and render_queue are both available
	MovieTimingReady              bool                          // Movie music_timing capability was observed available
	MusicPlaybackLinkReady        bool                          // CMD owner-authenticated same-origin proxy is registered
	MoviePlaybackLinkReady        bool                          // CMD owner-authenticated Movie proxy is registered
	LyricsCatalogLookup           LyricsCatalogLookup           // nil = lyrics_catalog.lookup 無効
	PersonRelatedCatalogLookup    PersonRelatedCatalogLookup    // nil = person_related_catalog.lookup 無効
	PersonRelatedCatalogCollector PersonRelatedCatalogCollector // nil = person_related_catalog.collect 無効
	DataCapabilityCatalog         DataCapabilityCatalog         // nil = data_capability.describe 無効
	OperationalDataRecall         OperationalDataRecall         // nil = data.recall 無効（Worker専用）
	OperationalDataWrite          OperationalDataWrite          // nil = data.write 無効（Worker専用）
	GlossaryLookup                GlossaryLookup                // nil = glossary.lookup 無効
	KnowledgeMemorySearcher       KnowledgeMemorySearcher       // nil = knowledge.search 無効
	KnowledgeMemorySearchReady    bool                          // schema/index/coverage/trusted wiring gate
	NDLOCRLite                    *NDLOCRLiteTool               // nil = image.ocr が未opt-in（Worker専用）
}

// ToolFunc はツール実行関数の型
type ToolFunc func(ctx context.Context, args map[string]interface{}) (string, error)

// NewToolRunner は新しいToolRunnerを作成
func NewToolRunner(config ToolRunnerConfig) *ToolRunner {
	runner := &ToolRunner{
		tools:    make(map[string]ToolFunc),
		toolsV2:  make(map[string]ToolFuncV2),
		metadata: make(map[string]tool.ToolMetadata),
		config:   config,
		harness:  toolharness.New(),
	}

	// ツール登録
	runner.registerTools()

	return runner
}

func (r *ToolRunner) WithWebSearchCache(cache WebSearchCache) *ToolRunner {
	r.config.WebSearchCache = cache
	return r
}

func (r *ToolRunner) WithWebGatherFetcher(fetcher WebGatherFetcher) *ToolRunner {
	r.config.WebGatherFetcher = fetcher
	r.registerTools()
	return r
}

func (r *ToolRunner) WithWebGatherSearcher(searcher WebGatherSearcher) *ToolRunner {
	r.config.WebGatherSearcher = searcher
	r.registerTools()
	return r
}

func (r *ToolRunner) WithWebGatherSearchAndFetcher(searchAndFetcher WebGatherSearchAndFetcher) *ToolRunner {
	r.config.WebGatherSearchFetch = searchAndFetcher
	r.registerTools()
	return r
}

// Execute はツールを実行
func (r *ToolRunner) Execute(ctx context.Context, toolName string, args map[string]interface{}) (string, error) {
	toolFunc, exists := r.tools[toolName]
	if !exists {
		return "", fmt.Errorf("unknown tool: %s: %w", toolName, ErrUnknownTool)
	}

	mediated, mediationErr := r.mediateToolInput(ctx, toolName, args)
	if mediationErr != nil {
		return "", mediationErr
	}
	return toolFunc(ctx, mediated.Input)
}

// List は利用可能なツール一覧を返す
func (r *ToolRunner) List(ctx context.Context) ([]string, error) {
	tools := make([]string, 0, len(r.tools))
	for name := range r.tools {
		tools = append(tools, name)
	}
	return tools, nil
}

// ExecuteV2 はツールを実行して構造化レスポンスを返す
func (r *ToolRunner) ExecuteV2(ctx context.Context, toolName string, args map[string]any) (*tool.ToolResponse, error) {
	v2Func, exists := r.toolsV2[toolName]
	if !exists {
		return nil, fmt.Errorf("unknown tool: %s: %w", toolName, ErrUnknownTool)
	}
	mediated, mediationErr := r.mediateToolInput(ctx, toolName, args)
	if mediationErr != nil {
		return classifyV1Error(mediationErr), nil
	}
	resp, err := v2Func(ctx, mediated.Input)
	if err != nil || resp == nil || !mediated.Repaired() {
		return resp, err
	}
	if resp.Metadata == nil {
		resp.Metadata = map[string]any{}
	}
	for k, v := range mediated.Metadata() {
		resp.Metadata[k] = v
	}
	return resp, nil
}

// ListTools はツールのメタデータ一覧を返す
func (r *ToolRunner) ListTools(ctx context.Context) ([]tool.ToolMetadata, error) {
	metas := make([]tool.ToolMetadata, 0, len(r.metadata))
	for _, m := range r.metadata {
		if r.unavailableMCPTool(m.ToolID) {
			continue
		}
		metas = append(metas, m)
	}
	return metas, nil
}

// shellMetachars はコマンドチェーニングや注入に使われるシェルメタ文字列
var shellMetachars = []string{";", "&&", "||", "|", "`", "$(", "\n"}

func (r *ToolRunner) mediateToolInput(ctx context.Context, toolName string, args map[string]any) (toolharness.Result, error) {
	if r.harness == nil || r.config.DisableToolHarness {
		return toolharness.Result{Input: args}, nil
	}
	result := r.harness.Mediate(toolName, args)
	return result, recordToolMediation(ctx, r.config.ToolHarnessRecorder, toolName, args, result)
}
