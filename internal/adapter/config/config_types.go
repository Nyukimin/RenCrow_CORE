package config

import "github.com/Nyukimin/RenCrow_CORE/internal/adapter/config/agentcontrol"

// Config はアプリケーション全体の設定
type Config struct {
	Server                  ServerConfig              `yaml:"server"`
	Session                 SessionConfig             `yaml:"session"`
	Storage                 StorageConfig             `yaml:"storage"`
	DurableStore            DurableStoreConfig        `yaml:"durable_store"`
	Research                ResearchConfig            `yaml:"research"`
	TaskStore               TaskStoreConfig           `yaml:"task_store"`
	TaskParallelLimits      *TaskParallelLimitsConfig `yaml:"task_parallel_limits"`
	WorldProjection         WorldProjectionConfig     `yaml:"world_projection"`
	ActionStore             ActionStoreConfig         `yaml:"action_store"`
	Backup                  BackupConfig              `yaml:"backup"`
	Worker                  WorkerConfig              `yaml:"worker"`
	Line                    LineConfig                `yaml:"line"`
	Telegram                TelegramConfig            `yaml:"telegram"`
	Discord                 DiscordConfig             `yaml:"discord"`
	Slack                   SlackConfig               `yaml:"slack"`
	Log                     LogConfig                 `yaml:"log"`
	TaskExecutionPolicyFile string                    `yaml:"task_execution_policy_file"`

	// === v4.0 追加フィールド ===
	Distributed DistributedConfig `yaml:"distributed"`
	IdleChat    IdleChatConfig    `yaml:"idle_chat"`

	// === v5.0 追加フィールド ===
	Conversation        ConversationConfig        `yaml:"conversation"`
	ConversationRuntime ConversationRuntimeConfig `yaml:"conversation_runtime"`

	// === RenCrow_LLM Gateway client ===
	LLMGateway LLMGatewayConfig `yaml:"llm_gateway"`

	// === Mio chat generation policy ===
	Mio MioConfig `yaml:"mio"`

	// === Runtime module placement source of truth ===
	RuntimeTopology RuntimeTopologyConfig `yaml:"runtime_topology"`

	// === RenCrow_GAMES 連携 (マルチペルソナ WP6) ===
	Games GamesConfig `yaml:"games"`

	// === Optional movie catalog sidecar ===
	MovieCatalog MovieCatalogConfig `yaml:"movie_catalog"`

	// === Optional RenCrow_Music project gateway ===
	Music MusicConfig `yaml:"music"`

	// === Optional authenticated RenCrow_Movie gateway ===
	Movie MovieConfig `yaml:"movie"`

	// === RenCrow_TRADE private Owner API bridge ===
	Trade TradeConfig `yaml:"trade"`

	// === Local authenticated Agent OPS ingress ===
	LocalAgentOps LocalAgentOpsConfig `yaml:"local_agent_ops"`

	// === LLM Ops / Hardware Capability (llmfit observation) ===
	LLMCapability LLMCapabilityConfig `yaml:"llm_capability"`

	// === Optional Webwright browser-backed fetch bridge ===
	WebwrightFetch WebwrightFetchConfig `yaml:"webwright_fetch"`

	// === Web Gather public web collection tool ===
	WebGather WebGatherConfig `yaml:"web_gather"`

	// === Browser Actor user-like browser operation sidecar ===
	BrowserActor BrowserActorConfig `yaml:"browser_actor"`

	// === Codex non-interactive coding agent bridge ===
	Codex CodexConfig `yaml:"codex"`

	// === RenCrow_Harness delegation: Human relay issuer ===
	NativeHarness NativeHarnessConfig `yaml:"native_harness"`

	// === Optional private RenCrow_BOARD communication ===
	BoardCommunication BoardCommunicationConfig `yaml:"board_communication"`

	// === Advisor execution records and score snapshots ===
	Advisor AdvisorConfig `yaml:"advisor"`

	// === Deterministic Knowledge Relation build and recall ===
	KnowledgeRelation KnowledgeRelationConfig `yaml:"knowledge_relation"`

	// === Draft-only economic objective discovery ===
	EconomicObjective EconomicObjectiveConfig `yaml:"economic_objective"`

	// === v5.1 プロンプト外部ファイル ===
	PromptsDir         string                `yaml:"prompts_dir"`     // プロンプトファイルのベースディレクトリ（デフォルト）
	WorkspaceDir       string                `yaml:"workspace_dir"`   // ユーザーカスタマイズ領域（オーバーライド）
	OperationMemoryDir string                `yaml:"-"`               // storage.memoryから解決したruntime値
	SelfSourceDir      string                `yaml:"self_source_dir"` // RenCrow 自身のソースコードディレクトリ（デフォルト: cwd）
	Prompts            *LoadedPrompts        `yaml:"-"`               // 読み込み済みプロンプト（YAML非対象）
	AgentControl       *agentcontrol.Control `yaml:"-"`               // workspace/control の検証済み共通制御

	// === Heartbeat ===
	Heartbeat HeartbeatConfig `yaml:"heartbeat"`

	// === Glossary / Recent Topics ===
	Glossary GlossaryConfig `yaml:"glossary"`

	// === Google Search API ===
	GoogleSearchChat   GoogleSearchConfig `yaml:"google_search_chat"`
	GoogleSearchWorker GoogleSearchConfig `yaml:"google_search_worker"`

	// === Subagent ===
	Subagent SubagentConfig `yaml:"subagent"`

	// === Capability Detection (v4.1) ===
	Capability CapabilityConfig `yaml:"capability"`

	// === Security / Execution Audit ===
	Security SecurityConfig `yaml:"security"`

	// === Sandbox / Promotion Gate ===
	Sandbox SandboxConfig `yaml:"sandbox"`

	// === Tool Harness Contract Mediation ===
	ToolHarness ToolHarnessConfig `yaml:"tool_harness"`

	// === DCI / Direct Corpus Interaction ===
	DCI DCIConfig `yaml:"dci"`

	// === Skill Governance ===
	SkillGovernance SkillGovernanceConfig `yaml:"skill_governance"`

	// === Workstream Operating Loop ===
	Workstream WorkstreamConfig `yaml:"workstream"`

	// === Revenue Operating Workflow ===
	Revenue RevenueConfig `yaml:"revenue"`

	// === Persona Lore / Mutual Observation ===
	PersonaArchitecture PersonaArchitectureConfig `yaml:"persona_architecture"`

	// === Browser Trace to API Discovery ===
	BrowserTraceToAPI BrowserTraceToAPIConfig `yaml:"browser_trace_to_api"`

	// === Codebase Complexity Hotspot Skill ===
	ComplexityHotspot ComplexityHotspotConfig `yaml:"complexity_hotspot"`

	// === SuperAgent Harness ===
	SuperAgentHarness SuperAgentHarnessConfig `yaml:"superagent_harness"`

	// === AI Native Engineering Workflow ===
	AIWorkflow AIWorkflowConfig `yaml:"ai_workflow"`

	// === Knowledge Memory Extension ===
	KnowledgeMemory KnowledgeMemoryConfig `yaml:"knowledge_memory"`

	// === Person Related Catalog background enrichment ===
	PersonRelatedCatalog PersonRelatedCatalogConfig `yaml:"person_related_catalog"`

	// === TTS / OpenClaw parity ===
	TTS TTSConfig `yaml:"tts"`

	// === STT / HTTPS Viewer voice input ===
	STT STTConfig `yaml:"stt"`

	// === Vision / image and video recognition ===
	Vision VisionConfig `yaml:"vision"`

	// === Image generation through RenCrow_Image ===
	Image ImageConfig `yaml:"image"`

	// === VTuber / VTube Studio integration ===
	VTuber VTuberConfig `yaml:"vtuber"`

	// === Coder4 AudioRouter ===
	AudioRouter AudioRouterConfig `yaml:"audio_router"`

	// === Viewer persisted JSON operation log ===

	// === Response verification pipeline ===
	Verification VerificationConfig `yaml:"verification"`

	// === Agent Persona files (v4.2) ===
	MioPersonaFile string `yaml:"mio_persona_file"` // workspace_dir からの相対パス

	// === Coder スロット（v4.1: 4体化 + Agent Persona） ===
	Coder1 CoderConfig `yaml:"coder1"`
	Coder2 CoderConfig `yaml:"coder2"`
	Coder3 CoderConfig `yaml:"coder3"`
	Coder4 CoderConfig `yaml:"coder4"` // 新規追加
}

// SessionConfig はセッション設定
type SessionConfig struct {
	StorageDir string `yaml:"-"`
}

// StorageConfig はruntimeが使用するDBファイルの物理配置を一元管理する。
type StorageConfig struct {
	Databases DatabasePathsConfig `yaml:"databases"`
	Memory    MemoryStorageConfig `yaml:"memory"`
	Host      StorageHostConfig   `yaml:"host"`
}

// DurableStoreConfig はChat起点の永続Store判定経路を明示的に有効化する。
// 実体DBの配置は storage.databases が正本であり、ここには重複して持たない。
type DurableStoreConfig struct {
	Enabled      bool   `yaml:"enabled"`
	ManifestPath string `yaml:"manifest_path"`
}

// MemoryStorageConfig はCOREが直接所有する記憶ファイルの物理配置を一元管理する。
type MemoryStorageConfig struct {
	SessionDir         string `yaml:"session_dir"`
	OperationMemoryDir string `yaml:"operation_memory_dir"`
	ColdExportDir      string `yaml:"cold_export_dir"`
	RawSourceDir       string `yaml:"raw_source_dir"`
}

type DatabasePathsConfig struct {
	ConversationL1       string `yaml:"conversation_l1"`
	ConversationArchive  string `yaml:"conversation_archive"`
	EventStore           string `yaml:"event_store"`
	ToolRegistry         string `yaml:"tool_registry"`
	Glossary             string `yaml:"glossary"`
	MovieCatalog         string `yaml:"movie_catalog"`
	HobbyGraph           string `yaml:"hobby_graph"`
	Advisor              string `yaml:"advisor"`
	Sandbox              string `yaml:"sandbox"`
	DCI                  string `yaml:"dci"`
	SkillGovernance      string `yaml:"skill_governance"`
	Workstream           string `yaml:"workstream"`
	Revenue              string `yaml:"revenue"`
	PersonaArchitecture  string `yaml:"persona_architecture"`
	BrowserTraceToAPI    string `yaml:"browser_trace_to_api"`
	ComplexityHotspot    string `yaml:"complexity_hotspot"`
	SuperAgentHarness    string `yaml:"super_agent_harness"`
	AIWorkflow           string `yaml:"ai_workflow"`
	KnowledgeMemory      string `yaml:"knowledge_memory"`
	DurableStoreWorkflow string `yaml:"durable_store_workflow"`
	CharImageHistory     string `yaml:"charimage_history"`
}

// BackupConfig は外部backup runnerが参照する物理保存先と世代数を定義する。
// credentialは含めず、mount済みのローカルpathだけを記載する。
type BackupConfig struct {
	CoreSource        string             `yaml:"core_source"`
	CoreSnapshotRoot  string             `yaml:"core_snapshot_root"`
	KnowledgeSource   string             `yaml:"knowledge_source"`
	KnowledgeMirror   string             `yaml:"knowledge_mirror"`
	KnowledgeVersions string             `yaml:"knowledge_versions"`
	RecentKeep        int                `yaml:"recent_keep"`
	DailyKeep         int                `yaml:"daily_keep"`
	WeeklyKeep        int                `yaml:"weekly_keep"`
	MonthlyKeep       int                `yaml:"monthly_keep"`
	Memory            MemoryBackupConfig `yaml:"memory"`
}

// MemoryBackupConfig は外部記憶backendから可逆snapshotを取得する契約を定義する。
type MemoryBackupConfig struct {
	RequireExports bool               `yaml:"require_exports"`
	Redis          RedisBackupConfig  `yaml:"redis"`
	Qdrant         QdrantBackupConfig `yaml:"qdrant"`
}

type RedisBackupConfig struct {
	Enabled   bool   `yaml:"enabled"`
	Container string `yaml:"container"`
}

type QdrantBackupConfig struct {
	Enabled bool   `yaml:"enabled"`
	BaseURL string `yaml:"base_url"`
}

// DefaultTestImpactTimeoutSeconds is the aggregate timeout for the owner
// test-impact resolve and run route when no explicit value is configured.
const DefaultTestImpactTimeoutSeconds = 3600

// DefaultWorkerCommandTimeoutSeconds bounds one non-test Worker action.
const DefaultWorkerCommandTimeoutSeconds = 300

// WorkerConfig はWorker実行設定
type WorkerConfig struct {
	// === v3.0 既存フィールド ===
	AutoCommit               bool     `yaml:"auto_commit"`
	CommitMessagePrefix      string   `yaml:"commit_message_prefix"`
	CommandTimeout           int      `yaml:"command_timeout"`                                                // 秒
	GitTimeout               int      `yaml:"git_timeout"`                                                    // 秒
	TestImpactBinary         string   `yaml:"test_impact_binary" json:"test_impact_binary"`                   // owner test-impact CLI（空値は既定コマンド）
	TestImpactTimeoutSeconds int      `yaml:"test_impact_timeout_seconds" json:"test_impact_timeout_seconds"` // resolve+run aggregate timeout（既定3600秒）
	StopOnError              bool     `yaml:"stop_on_error"`
	Workspace                string   `yaml:"workspace"`
	ProtectedPatterns        []string `yaml:"protected_patterns"`
	ActionOnProtected        string   `yaml:"action_on_protected"` // "error", "skip", "log"
	ShowExecutionSummary     bool     `yaml:"show_execution_summary"`

	// === v4.0 追加フィールド ===
	ParallelExecution bool `yaml:"parallel_execution"` // true で並列実行（デフォルト: false）
	MaxParallelism    int  `yaml:"max_parallelism"`    // 並列度上限（デフォルト: 4）

	// === v4.2: Agent Persona ===
	PersonaFile string            `yaml:"persona_file"` // workspace_dir からの相対パス
	Tone        string            `yaml:"tone"`         // 口調ヒント（TTS 連携用）
	LightMemory LightMemoryConfig `yaml:"light_memory"` // Shiro のインメモリ短期記憶

	// === v4.1: Autonomous ===
	MaxRepair int `yaml:"max_repair"` // 自律実行のリペア上限（0以下は1とみなす、デフォルト: 1）
}

// LineConfig はLINE Messaging API設定
type LineConfig struct {
	ChannelSecret string              `yaml:"channel_secret"` // 環境変数 LINE_CHANNEL_SECRET 推奨
	AccessToken   string              `yaml:"access_token"`   // 環境変数 LINE_CHANNEL_TOKEN 推奨
	ChannelPolicy ChannelPolicyConfig `yaml:"channel_policy"`
}

type ChannelPolicyConfig struct {
	Enabled        bool     `yaml:"enabled"`
	AllowDM        *bool    `yaml:"allow_dm"`
	AllowGroups    *bool    `yaml:"allow_groups"`
	AllowedSenders []string `yaml:"allowed_senders"`
	PairedGroups   []string `yaml:"paired_groups"`
}

type TelegramConfig struct {
	BotToken      string `yaml:"bot_token"`
	WebhookSecret string `yaml:"webhook_secret"`
}

type DiscordConfig struct {
	BotToken  string `yaml:"bot_token"`
	PublicKey string `yaml:"public_key"` // Interaction署名検証用(HEX)
}

type SlackConfig struct {
	AppToken      string `yaml:"app_token"` // Socket Mode 用（将来利用）
	BotToken      string `yaml:"bot_token"` // chat.postMessage 用
	SigningSecret string `yaml:"signing_secret"`
}

// LogConfig はログ設定
type LogConfig struct {
	Level  string `yaml:"level"`
	Format string `yaml:"format"`
}

// DistributedConfig は分散実行設定
// YAML に distributed セクションがない場合、ゼロ値（Enabled=false）でv3互換動作
type DistributedConfig struct {
	Enabled         bool                       `yaml:"enabled"`
	Transports      map[string]TransportConfig `yaml:"transports"`
	CoderTimeoutSec int                        `yaml:"coder_timeout_sec"` // Coder SSH タイムアウト秒数（0以下は360とみなす）
	CoderRetryMax   int                        `yaml:"coder_retry_max"`   // Coder リトライ上限（0以下は2とみなす）
}

// TransportConfig はAgent別のTransport設定
type TransportConfig struct {
	Type             string `yaml:"type"`               // "local" or "ssh"
	RemoteHost       string `yaml:"remote_host"`        // SSH接続先（書式: "<ホスト名またはIP>:<SSHポート>"、例: "coder3.lan:22"）
	RemoteUser       string `yaml:"remote_user"`        // SSHユーザー名
	SSHKeyPath       string `yaml:"ssh_key_path"`       // SSH秘密鍵パス
	StrictHostKey    bool   `yaml:"strict_host_key"`    // true: known_hosts必須（本番用）、false: Insecureフォールバック許可
	RemoteAgentPath  string `yaml:"remote_agent_path"`  // リモートのrencrow-agentパス（例: "C:/Users/nyuki/rencrow-agent.exe"）
	RemoteConfigPath string `yaml:"remote_config_path"` // リモートのconfig.yamlパス（例: "C:/Users/nyuki/.rencrow/config.yaml"）
}

// IdleChatConfig はAgent間雑談モードの設定
type IdleChatConfig struct {
	Enabled                 bool                                  `yaml:"enabled"`                  // 雑談モードの有効化（デフォルト: false）
	Participants            []string                              `yaml:"participants"`             // 参加Agent名（デフォルト: ["mio", "shiro"]）
	IntervalMin             int                                   `yaml:"interval_min"`             // 雑談開始までのアイドル時間・分（デフォルト: 5）
	IntervalSec             int                                   `yaml:"interval_sec"`             // 雑談開始までのアイドル時間・秒（指定時は interval_min より優先）
	MaxTurns                int                                   `yaml:"max_turns"`                // 1回の雑談の最大ターン数（デフォルト: 10）
	Temperature             float64                               `yaml:"temperature"`              // 雑談時の温度（デフォルト: 0.8）
	StoryDataDir            string                                `yaml:"story_data_dir"`           // 物語データJSONディレクトリ（デフォルト: "data/story"）
	NewsSources             IdleChatNewsSourcesConfig             `yaml:"news_sources"`             // IdleChatのお題に使うニュース・SNS取得先
	TopicGeneration         IdleChatTopicGenerationConfig         `yaml:"topic_generation"`         // お題候補生成・Judge設定
	DialogueInterestingness IdleChatDialogueInterestingnessConfig `yaml:"dialogue_interestingness"` // 対話演出・品質判定設定
	SpeakerLLMOptions       map[string]IdleChatLLMOptions         `yaml:"speaker_llm_options"`      // 話者別LLMオプション
	EpisodePreparation      IdleChatEpisodePreparationConfig      `yaml:"episode_preparation"`      // CodexExe完成台本ストック
	TTSPrefetch             IdleChatTTSPrefetchConfig             `yaml:"tts_prefetch"`             // 完成台本の音声先読み
}

type IdleChatEpisodePreparationConfig struct {
	Enabled                *bool                                  `yaml:"enabled"`
	Generator              string                                 `yaml:"generator"`
	ReadyTarget            int                                    `yaml:"ready_target"`
	NoReadyBehavior        string                                 `yaml:"no_ready_behavior"`
	MaxSuffixRegenerations int                                    `yaml:"max_suffix_regenerations"`
	Schedule               IdleChatNightPreparationScheduleConfig `yaml:"schedule"`
	CodexExe               IdleChatEpisodeCodexExeConfig          `yaml:"codex_exe"`
}

type IdleChatNightPreparationScheduleConfig struct {
	Timezone             string `yaml:"timezone"`
	Start                string `yaml:"start"`
	End                  string `yaml:"end"`
	CatchUpOutsideWindow *bool  `yaml:"catch_up_outside_window"`
}

type IdleChatEpisodeCodexExeConfig struct {
	Sandbox   string `yaml:"sandbox"`
	Ephemeral *bool  `yaml:"ephemeral"`
}

type IdleChatTTSPrefetchConfig struct {
	InitialUtterances   int `yaml:"initial_utterances"`
	LookaheadUtterances int `yaml:"lookahead_utterances"`
	LowWatermarkSeconds int `yaml:"low_watermark_seconds"`
	TargetBufferSeconds int `yaml:"target_buffer_seconds"`
}

func (c IdleChatEpisodePreparationConfig) EnabledValue() bool {
	return c.Enabled == nil || *c.Enabled
}

func (c IdleChatEpisodeCodexExeConfig) EphemeralValue() bool {
	return c.Ephemeral == nil || *c.Ephemeral
}

// IdleChatNewsSourcesConfig はIdleChatのお題に使うSNS取得先を定義する。
// 一般ニュースRSSはCORE既定値を維持し、SNS固有の認証・検索条件だけを設定する。
type IdleChatNewsSourcesConfig struct {
	Reddit IdleChatRedditNewsSourceConfig `yaml:"reddit"`
	X      IdleChatXNewsSourceConfig      `yaml:"x"`
}

type IdleChatRedditNewsSourceConfig struct {
	Enabled     *bool    `yaml:"enabled"`
	Communities []string `yaml:"communities"`
	Limit       int      `yaml:"limit"`
}

type IdleChatXNewsSourceConfig struct {
	Enabled        bool                       `yaml:"enabled"`
	BearerTokenEnv string                     `yaml:"bearer_token_env"`
	Queries        []IdleChatXNewsQueryConfig `yaml:"queries"`
}

type IdleChatXNewsQueryConfig struct {
	Name     string `yaml:"name"`
	Category string `yaml:"category"`
	Query    string `yaml:"query"`
	Limit    int    `yaml:"limit"`
}

type IdleChatTopicGenerationConfig struct {
	Enabled                   bool                               `yaml:"enabled"`
	CandidatesPerAttempt      int                                `yaml:"candidates_per_attempt"`
	MaxAttempts               int                                `yaml:"max_attempts"`
	JudgeEnabled              bool                               `yaml:"judge_enabled"`
	MinJudgeTotal             int                                `yaml:"min_judge_total"`
	MinCategoryFit            int                                `yaml:"min_category_fit"`
	MinSafety                 int                                `yaml:"min_safety"`
	RecentTopicWindow         int                                `yaml:"recent_topic_window"`
	RecentSimilarityThreshold float64                            `yaml:"recent_similarity_threshold"`
	LogCandidates             bool                               `yaml:"log_candidates"`
	LogJudgeScores            bool                               `yaml:"log_judge_scores"`
	Prompts                   IdleChatTopicGenerationPromptPaths `yaml:"prompts"`
}

type IdleChatTopicGenerationPromptPaths struct {
	Common   string `yaml:"common"`
	Single   string `yaml:"single"`
	Double   string `yaml:"double"`
	External string `yaml:"external"`
	Movie    string `yaml:"movie"`
	News     string `yaml:"news"`
	Forecast string `yaml:"forecast"`
	Story    string `yaml:"story"`
	Judge    string `yaml:"judge"`
}

type IdleChatDialogueInterestingnessConfig struct {
	Enabled                   bool                                       `yaml:"enabled"`
	MaxTurnsPerTopic          int                                        `yaml:"max_turns_per_topic"`
	MinQualityScore           int                                        `yaml:"min_quality_score"`
	MaxQualityRetries         int                                        `yaml:"max_quality_retries"`
	EnforcePreviousUptake     bool                                       `yaml:"enforce_previous_uptake"`
	EnforceOneNewContribution bool                                       `yaml:"enforce_one_new_contribution"`
	EnforceCategoryAxis       bool                                       `yaml:"enforce_category_axis"`
	ForbidMetaLeak            bool                                       `yaml:"forbid_meta_leak"`
	ForbidUserQuestion        bool                                       `yaml:"forbid_user_question"`
	Utterance                 IdleChatDialogueUtteranceConfig            `yaml:"utterance"`
	Prompts                   IdleChatDialogueInterestingnessPromptPaths `yaml:"prompts"`
}

type IdleChatDialogueUtteranceConfig struct {
	MinRunes              int `yaml:"min_runes"`
	MaxRunes              int `yaml:"max_runes"`
	PreferredMaxSentences int `yaml:"preferred_max_sentences"`
}

type IdleChatDialogueInterestingnessPromptPaths struct {
	Common   string `yaml:"common"`
	Single   string `yaml:"single"`
	Double   string `yaml:"double"`
	External string `yaml:"external"`
	Movie    string `yaml:"movie"`
	News     string `yaml:"news"`
	Forecast string `yaml:"forecast"`
	Story    string `yaml:"story"`
}

type IdleChatLLMOptions struct {
	Think *bool `yaml:"think"` // true=Think, false=NoThink
}

// ConversationConfig は会話LLMの設定
type ConversationConfig struct {
	Enabled                          bool   `yaml:"enabled"`           // 会話LLM機能の有効化（デフォルト: false）
	RedisURL                         string `yaml:"redis_url"`         // Redis接続先（例: "redis://localhost:6379"）
	VectorDBURL                      string `yaml:"vectordb_url"`      // VectorDB gRPC接続先（例: "localhost:6334" for Qdrant）
	VectorCollection                 string `yaml:"vector_collection"` // 会話要約用Qdrant collection名。空の場合はrencrow_memory
	VectorDimension                  int    `yaml:"vector_dimension"`  // 会話要約用embedding次元。0の場合は768
	EmbedModel                       string `yaml:"embed_model"`       // RenCrow_LLM logical embedding alias. Empty disables embedding.
	SummaryModel                     string `yaml:"summary_model"`     // 要約・ProfilePromotion抽出を担う実行role（chat/chatworker/wild/worker）。空はworker。
	ProfilePromotionEnabled          *bool  `yaml:"profile_promotion_enabled"`
	ProfilePromotionIdleGraceSeconds int    `yaml:"profile_promotion_idle_grace_seconds"`
	ProfilePromotionTimeoutSeconds   int    `yaml:"profile_promotion_timeout_seconds"`
	ProfilePromotionBatchMessages    int    `yaml:"profile_promotion_batch_messages"`
	ProfilePromotionMaxAttempts      int    `yaml:"profile_promotion_max_attempts"`
}

// ConversationRuntimeConfig selects the Viewer conversation turn protocol.
// Legacy remains the default until response-first v2 is explicitly enabled.
type ConversationRuntimeConfig struct {
	Version string `yaml:"version"`
}

func (c ConversationConfig) ProfilePromotionEnabledValue() bool {
	return c.ProfilePromotionEnabled == nil || *c.ProfilePromotionEnabled
}

type KnowledgeRelationConfig struct {
	Enabled       bool    `yaml:"enabled"`
	BuildOnImport bool    `yaml:"build_on_import"`
	MaxHops       int     `yaml:"max_hops"`
	MinimumScore  float64 `yaml:"minimum_score"`
}

type EconomicObjectiveConfig struct {
	Enabled                   bool  `yaml:"enabled"`
	DraftOnly                 *bool `yaml:"draft_only"`
	HeartbeatDiscoveryEnabled bool  `yaml:"heartbeat_discovery_enabled"`
	DailyOpportunityLimit     int   `yaml:"daily_opportunity_limit"`
}

func (c EconomicObjectiveConfig) DraftOnlyEnabled() bool {
	return c.DraftOnly == nil || *c.DraftOnly
}

// HeartbeatConfig はハートビート（定期タスク）の設定
type HeartbeatConfig struct {
	Enabled               bool                     `yaml:"enabled"`                 // ハートビート（定期タスク）の有効化（デフォルト: false）
	AgentSchedulerEnabled bool                     `yaml:"agent_scheduler_enabled"` // エージェント着手ハートビートの有効化（デフォルト: false）
	PausedActors          []string                 `yaml:"paused_actors"`           // 自動heartbeat対象外にするcanonical actor IDs
	Interval              int                      `yaml:"interval"`                // チェック間隔（分）、最小5分（デフォルト: 30）
	Channel               string                   `yaml:"channel"`                 // 通知先チャネル（line, telegram, discord, slack）
	ChatID                string                   `yaml:"chat_id"`                 // 通知先ID（LINE user ID / Telegram chat ID / Discord channel ID / Slack channel ID）
	XBookmarks            XBookmarkHeartbeatConfig `yaml:"x_bookmarks"`
	Gmail                 GmailHeartbeatConfig     `yaml:"gmail"`
	Routine               RoutineHeartbeatConfig   `yaml:"routine"`
}

// RoutineHeartbeatConfig scopes autonomous routine facts and optional WORLD reads.
type RoutineHeartbeatConfig struct {
	Enabled             bool                          `yaml:"enabled"`
	Media               map[string][]RoutineMediaItem `yaml:"media"`
	DailyReportMeetings DailyReportMeetingsConfig     `yaml:"daily_report_meetings"`
	SystemJobs          RoutineSystemJobsConfig       `yaml:"system_jobs"`
	WorldReadTokenFile  string                        `yaml:"world_read_token_file"`
	WorldLifeTokenFile  string                        `yaml:"world_life_token_file"`
	WorldActors         map[string]string             `yaml:"world_actors"`
	SharedRooms         []string                      `yaml:"shared_rooms"`
	PrivateRooms        map[string]string             `yaml:"private_rooms"`
	WorldURL            string                        `yaml:"world_url"`
	WorldID             string                        `yaml:"world_id"`
	TimelineID          string                        `yaml:"timeline_id"`
	TimelineEpoch       string                        `yaml:"timeline_epoch"`
}

// RoutineSystemJobsConfig assigns the four operator-managed host jobs to
// canonical CORE actors. The runtime only admits jobs whose individual
// Enabled flag is true.
type RoutineSystemJobsConfig struct {
	ComfyUIHousekeeping RoutineSystemJobConfig `yaml:"comfyui_housekeeping"`
	LogRotateGuard      RoutineSystemJobConfig `yaml:"log_rotate_guard"`
	LyricsCollector     RoutineSystemJobConfig `yaml:"lyrics_collector"`
	FxEmbedDaily        RoutineSystemJobConfig `yaml:"fxembed_daily"`
}

type RoutineSystemJobConfig struct {
	Enabled bool   `yaml:"enabled"`
	ActorID string `yaml:"actor_id"`
}

// RoutineMediaItem is operator-owned, direct media input for one canonical CORE actor.
type RoutineMediaItem struct {
	ID     string `yaml:"id"`
	Kind   string `yaml:"kind"`
	Title  string `yaml:"title"`
	URL    string `yaml:"url"`
	Credit string `yaml:"credit"`
}

// Gmail credentials are local secret files, never configuration values or LLM input.
type GmailHeartbeatConfig struct {
	Enabled         bool   `yaml:"enabled"`
	Account         string `yaml:"account"`
	Command         string `yaml:"command"`
	CredentialsFile string `yaml:"credentials_file"`
	TokenFile       string `yaml:"token_file"`
	IntervalMinutes int    `yaml:"interval_minutes"`
	TimeoutMinutes  int    `yaml:"timeout_minutes"`
	MaxResults      int    `yaml:"max_results"`
	RunOnStart      *bool  `yaml:"run_on_start"`
}

func (c GmailHeartbeatConfig) RunOnStartEnabled() bool {
	return c.RunOnStart == nil || *c.RunOnStart
}

type XBookmarkHeartbeatConfig struct {
	Enabled         bool   `yaml:"enabled"`
	IntervalMinutes int    `yaml:"interval_minutes"`
	TimeoutMinutes  int    `yaml:"timeout_minutes"`
	RunOnStart      *bool  `yaml:"run_on_start"`
	Command         string `yaml:"command"`
	OutputRoot      string `yaml:"output_root"`
	MaxScrolls      *int   `yaml:"max_scrolls"`
}

func (c XBookmarkHeartbeatConfig) RunOnStartEnabled() bool {
	return c.RunOnStart == nil || *c.RunOnStart
}

func (c XBookmarkHeartbeatConfig) MaxScrollsValue() int {
	if c.MaxScrolls == nil {
		return 100
	}
	return *c.MaxScrolls
}

type GlossaryConfig struct {
	Enabled           bool     `yaml:"enabled"`
	DBPath            string   `yaml:"-"`
	RefreshIntervalHr int      `yaml:"refresh_interval_hr"`
	MaxEntries        int      `yaml:"max_entries"`
	FeedURLs          []string `yaml:"feed_urls"`
}

// SubagentConfig はサブエージェントシステムの設定
type SubagentConfig struct {
	Enabled       bool `yaml:"enabled"`        // サブエージェント有効化（デフォルト: false）
	MaxIterations int  `yaml:"max_iterations"` // ReActループ最大反復回数（デフォルト: 10）
}

// CapabilityConfig はケイパビリティ適応システムの設定（v4.1）
type CapabilityConfig struct {
	// ProbeLLMs: true の場合、起動時に各 LLM に疎通確認を実施する
	// false の場合は config に記載された情報だけでケイパビリティを決定する
	ProbeLLMs bool `yaml:"probe_llms"`

	// ToolRegistryDB: ToolRegistry のSQLiteファイルパス（空の場合は ToolRegistry 無効）
	ToolRegistryDB string `yaml:"-"`

	// LLMQualityOverrides: モデル名 → 品質ランク（1〜5）の上書き設定
	LLMQualityOverrides map[string]int `yaml:"llm_quality_overrides"`
}

// SecurityConfig は実行ポリシーと監査設定
type SecurityConfig struct {
	Enabled           bool                `yaml:"enabled"`
	PolicyMode        string              `yaml:"policy_mode"`       // strict|balanced|dev
	NetworkScope      string              `yaml:"network_scope"`     // blocked|allowlist|full (optional: fallback to profile)
	NetworkAllowlist  []string            `yaml:"network_allowlist"` // host allowlist when network_scope=allowlist
	DenyCommands      []string            `yaml:"deny_commands"`
	WorkspaceEnforced bool                `yaml:"workspace_enforced"`
	Audit             SecurityAuditConfig `yaml:"audit"`
}

// SecurityAuditConfig は監査ログ出力設定
type SecurityAuditConfig struct {
	Enabled bool   `yaml:"enabled"`
	Backend string `yaml:"backend"` // jsonl|sqlite
	Path    string `yaml:"path"`
}

type SandboxConfig struct {
	Enabled                 bool                   `yaml:"enabled"`
	Storage                 string                 `yaml:"storage"`
	Root                    string                 `yaml:"root"`
	SQLitePath              string                 `yaml:"-"`
	DenyOutsideSandboxWrite bool                   `yaml:"deny_outside_sandbox_write"`
	Promotion               SandboxPromotionConfig `yaml:"promotion"`
}

type SandboxPromotionConfig struct {
	RequireDiff                  bool   `yaml:"require_diff"`
	RequireReason                bool   `yaml:"require_reason"`
	RequireTestResult            bool   `yaml:"require_test_result"`
	RequireRollbackPlan          bool   `yaml:"require_rollback_plan"`
	RequirePostApplyVerification bool   `yaml:"require_post_apply_verification"`
	ApplyRoot                    string `yaml:"apply_root"`
}

// ToolHarnessConfig は tool call 入力契約調停の runtime 設定。
// enabled / record_events は未指定時に true とみなし、現行 runtime 互換を保つ。
type ToolHarnessConfig struct {
	Enabled      *bool  `yaml:"enabled"`
	Mode         string `yaml:"mode"` // validate_then_repair|log_only|strict
	RecordEvents *bool  `yaml:"record_events"`
	LogPath      string `yaml:"log_path"` // Legacy artifact location only; live mediation uses Canonical Event Store.
}

func (c ToolHarnessConfig) IsEnabled() bool {
	return c.Enabled == nil || *c.Enabled
}

func (c ToolHarnessConfig) ShouldRecordEvents() bool {
	return c.RecordEvents == nil || *c.RecordEvents
}

// DCISessionLogSource はDCIが参照するセッションログソースの設定
type DCISessionLogSource struct {
	Name    string `yaml:"name"`     // 表示名 ("rencrow", "codex", "claude")
	PathDir string `yaml:"path_dir"` // ベースディレクトリ（$HOME等の環境変数展開あり）
	Format  string `yaml:"format"`   // "rencrow" | "codex" | "claude"
}

type DCIConfig struct {
	Enabled             *bool                 `yaml:"enabled"`
	SQLitePath          string                `yaml:"-"`
	CorpusAllowlist     []string              `yaml:"corpus_allowlist"`
	CorpusDenylist      []string              `yaml:"corpus_denylist"`
	KnowledgeFTSDomains []string              `yaml:"knowledge_fts_domains"`
	ExplicitKeywords    []string              `yaml:"explicit_keywords"`
	SessionLogSources   []DCISessionLogSource `yaml:"session_log_sources"`
	MaxSeconds          int                   `yaml:"max_seconds"`
	MaxSteps            int                   `yaml:"max_steps"`
	MaxCandidateFiles   int                   `yaml:"max_candidate_files"`
	MaxFilesRead        int                   `yaml:"max_files_read"`
	MaxEvidence         int                   `yaml:"max_evidence"`
	MaxSnippetChars     int                   `yaml:"max_snippet_chars"`
}

func (c DCIConfig) IsEnabled() bool {
	return c.Enabled == nil || *c.Enabled
}

type SkillGovernanceConfig struct {
	Enabled            *bool                       `yaml:"enabled"`
	Storage            string                      `yaml:"storage"`
	RegistryPath       string                      `yaml:"registry_path"`
	SQLitePath         string                      `yaml:"-"`
	SkillRoots         []string                    `yaml:"skill_roots"`
	RequiredForCoder   bool                        `yaml:"required_for_coder"`
	RequiredForWorker  bool                        `yaml:"required_for_worker"`
	WarnIfSkillNotUsed bool                        `yaml:"warn_if_skill_not_used"`
	ContributionGate   SkillContributionGateConfig `yaml:"contribution_gate"`
}

type SkillContributionGateConfig struct {
	Enabled                   bool `yaml:"enabled"`
	RequireOpenClosedPRSearch bool `yaml:"require_open_closed_pr_search"`
	RequireRealProblem        bool `yaml:"require_real_problem"`
	RequireCompleteDiffReview bool `yaml:"require_complete_diff_review"`
	OneProblemPerPR           bool `yaml:"one_problem_per_pr"`
}

func (c SkillGovernanceConfig) IsEnabled() bool {
	return c.Enabled == nil || *c.Enabled
}

type WorkstreamConfig struct {
	Enabled                  *bool  `yaml:"enabled"`
	Storage                  string `yaml:"storage"`
	LogPath                  string `yaml:"log_path"`
	SQLitePath               string `yaml:"-"`
	VaultRoot                string `yaml:"vault_root"`
	RequireSuccessCriteria   bool   `yaml:"require_success_criteria"`
	RequireVerification      bool   `yaml:"require_verification"`
	DraftReportOnlyHeartbeat bool   `yaml:"draft_report_only_heartbeat"`
}

func (c WorkstreamConfig) IsEnabled() bool {
	return c.Enabled == nil || *c.Enabled
}

type RevenueConfig struct {
	Enabled                        *bool  `yaml:"enabled"`
	Storage                        string `yaml:"storage"`
	LogPath                        string `yaml:"log_path"`
	SQLitePath                     string `yaml:"-"`
	ProhibitSuccessGuarantee       bool   `yaml:"prohibit_success_guarantee"`
	RequireCustomerVoicePermission bool   `yaml:"require_customer_voice_permission"`
}

func (c RevenueConfig) IsEnabled() bool {
	return c.Enabled == nil || *c.Enabled
}

type PersonaArchitectureConfig struct {
	Enabled                        *bool  `yaml:"enabled"`
	Storage                        string `yaml:"storage"`
	LogPath                        string `yaml:"log_path"`
	SQLitePath                     string `yaml:"-"`
	CharacterRoot                  string `yaml:"character_root"`
	TriggerCategoryPath            string `yaml:"trigger_category_path"`
	CanonicalResponsePath          string `yaml:"canonical_response_path"`
	CanonicalResponseCooldownTurns int    `yaml:"canonical_response_cooldown_turns"`
	CanonicalResponseMaxPerSession int    `yaml:"canonical_response_max_per_session"`
	RequireLorePersonaSplit        bool   `yaml:"require_lore_persona_split"`
	RequireTriggerCategories       bool   `yaml:"require_trigger_categories"`
	ReviewRequiredForMeta          bool   `yaml:"review_required_for_meta"`
	RequireSessionKeying           bool   `yaml:"require_session_keying"`
	MaxTriggerCandidates           int    `yaml:"max_trigger_candidates"`
}

func (c PersonaArchitectureConfig) IsEnabled() bool {
	return c.Enabled == nil || *c.Enabled
}

type BrowserTraceToAPIConfig struct {
	Enabled                *bool    `yaml:"enabled"`
	Storage                string   `yaml:"storage"`
	LogPath                string   `yaml:"log_path"`
	SQLitePath             string   `yaml:"-"`
	ReadOnlyOnly           bool     `yaml:"read_only_only"`
	RequireTermsReview     bool     `yaml:"require_terms_review"`
	GenerateOpenAPI        bool     `yaml:"generate_openapi"`
	GenerateCoverageReport bool     `yaml:"generate_coverage_report"`
	AcceptedPaths          []string `yaml:"accepted_paths"`
	DenyMethods            []string `yaml:"deny_methods"`
	DenySensitiveFlows     []string `yaml:"deny_sensitive_flows"`
}

func (c BrowserTraceToAPIConfig) IsEnabled() bool {
	return c.Enabled == nil || *c.Enabled
}

type ComplexityHotspotConfig struct {
	Enabled         *bool    `yaml:"enabled"`
	Storage         string   `yaml:"storage"`
	LogPath         string   `yaml:"log_path"`
	SQLitePath      string   `yaml:"-"`
	DefaultMode     string   `yaml:"default_mode"`
	MaxHotspots     int      `yaml:"max_hotspots"`
	ExcludeDirs     []string `yaml:"exclude_dirs"`
	AutoApply       bool     `yaml:"auto_apply"`
	OneHotspotPerPR bool     `yaml:"one_hotspot_per_pr"`
}

func (c ComplexityHotspotConfig) IsEnabled() bool {
	return c.Enabled == nil || *c.Enabled
}

type SuperAgentHarnessConfig struct {
	Enabled                      *bool  `yaml:"enabled"`
	Storage                      string `yaml:"storage"`
	LogPath                      string `yaml:"log_path"`
	SQLitePath                   string `yaml:"-"`
	MaxParallelSubagents         int    `yaml:"max_parallel_subagents"`
	MaxContextPackTokens         int    `yaml:"max_context_pack_tokens"`
	RunQueueSchedulerEnabled     bool   `yaml:"run_queue_scheduler_enabled"`
	RunQueueSchedulerIntervalSec int    `yaml:"run_queue_scheduler_interval_sec"`
	RunQueueSchedulerClaimLimit  int    `yaml:"run_queue_scheduler_claim_limit"`
	RequireScope                 bool   `yaml:"require_scope"`
	RequireTerminationCondition  bool   `yaml:"require_termination_condition"`
	ReturnSummaryOnly            bool   `yaml:"return_summary_only"`
	PromotionGateRequired        bool   `yaml:"promotion_gate_required"`
	TraceAgentRun                bool   `yaml:"trace_agent_run"`
}

func (c SuperAgentHarnessConfig) IsEnabled() bool {
	return c.Enabled == nil || *c.Enabled
}

type AIWorkflowConfig struct {
	Enabled                        *bool    `yaml:"enabled"`
	Storage                        string   `yaml:"storage"`
	LogPath                        string   `yaml:"log_path"`
	SQLitePath                     string   `yaml:"-"`
	ProjectMemoryRoot              string   `yaml:"project_memory_root"`
	WorktreeBaseDir                string   `yaml:"worktree_base_dir"`
	RequiredBeforeModify           bool     `yaml:"required_before_modify"`
	WorktreeRequiredForWrite       bool     `yaml:"worktree_required_for_write"`
	RequiredCLITools               []string `yaml:"required_cli_tools"`
	ContextTrackingEnabled         bool     `yaml:"context_tracking_enabled"`
	ContextBudgetTokens            int      `yaml:"context_budget_tokens"`
	ContextBudgetWarnRatio         float64  `yaml:"context_budget_warn_ratio"`
	ContextBudgetStopRatio         float64  `yaml:"context_budget_stop_ratio"`
	HeavyWorkerEnabled             bool     `yaml:"heavy_worker_enabled"`
	HeavyWorkerRequireReason       bool     `yaml:"heavy_worker_require_reason"`
	HeavyWorkerFileThreshold       int      `yaml:"heavy_worker_file_threshold"`
	HeavyWorkerSpecThreshold       int      `yaml:"heavy_worker_spec_threshold"`
	HeavyWorkerRetryThreshold      int      `yaml:"heavy_worker_retry_threshold"`
	ExternalControlAllowedActors   []string `yaml:"external_control_allowed_actors"`
	ExternalControlAllowedChannels []string `yaml:"external_control_allowed_channels"`
	ExternalControlAllowedActions  []string `yaml:"external_control_allowed_actions"`
}

func (c AIWorkflowConfig) IsEnabled() bool {
	return c.Enabled == nil || *c.Enabled
}

type KnowledgeMemoryConfig struct {
	Enabled                     *bool  `yaml:"enabled"`
	Storage                     string `yaml:"storage"`
	LogPath                     string `yaml:"log_path"`
	SQLitePath                  string `yaml:"-"`
	ProtectPersonalArchive      bool   `yaml:"protect_personal_archive"`
	DreamRequiresReview         bool   `yaml:"dream_requires_review"`
	DailyIntakePromoteToStaging bool   `yaml:"daily_intake_promote_to_staging"`
}

type PersonRelatedCatalogConfig struct {
	ProviderURL     string                                    `yaml:"provider_url"`
	SummaryWorker   PersonRelatedCatalogSummaryWorkerConfig   `yaml:"summary_worker"`
	IdentityMapping PersonRelatedCatalogIdentityMappingConfig `yaml:"identity_mapping"`
}

type PersonRelatedCatalogSummaryWorkerConfig struct {
	Enabled     *bool  `yaml:"enabled"`
	Interval    string `yaml:"interval"`
	BatchSize   int    `yaml:"batch_size"`
	Lease       string `yaml:"lease"`
	MaxAttempts int    `yaml:"max_attempts"`
}

func (c PersonRelatedCatalogSummaryWorkerConfig) IsEnabled() bool {
	return c.Enabled == nil || *c.Enabled
}

type PersonRelatedCatalogIdentityMappingConfig struct {
	Enabled         *bool  `yaml:"enabled"`
	Interval        string `yaml:"interval"`
	BatchSize       int    `yaml:"batch_size"`
	Lease           string `yaml:"lease"`
	MaxAttempts     int    `yaml:"max_attempts"`
	BatchCategories int    `yaml:"batch_categories"`
}

func (c PersonRelatedCatalogIdentityMappingConfig) IsEnabled() bool {
	return c.Enabled == nil || *c.Enabled
}

func (c KnowledgeMemoryConfig) IsEnabled() bool {
	return c.Enabled == nil || *c.Enabled
}

// LLMCapabilityConfig groups LLM Ops / Hardware Capability observation settings.
type LLMCapabilityConfig struct {
	LLMFit LLMFitConfig `yaml:"llmfit"`
}

// LLMFitConfig configures the llmfit observation source (feature spec
// "LLM Ops / Hardware Capability"). TTL and timeout values are Go duration
// strings ("5m", "30s"). Nodes may be empty: the Ops screen then lists no
// nodes without raising an error.
type LLMFitConfig struct {
	Enabled        *bool              `yaml:"enabled"`         // default true
	SystemTTL      string             `yaml:"system_ttl"`      // hardware profile cache TTL (default 5m)
	ModelsTTL      string             `yaml:"models_ttl"`      // model fit cache TTL (default 15m)
	HealthTTL      string             `yaml:"health_ttl"`      // health check cache TTL (default 30s)
	RequestTimeout string             `yaml:"request_timeout"` // per llmfit request / command timeout (default 5s)
	TopLimit       int                `yaml:"top_limit"`       // default number of models per node (default 20)
	Nodes          []LLMFitNodeConfig `yaml:"nodes"`
}

// IsEnabled reports whether llmfit observation is enabled (default true).
func (c LLMFitConfig) IsEnabled() bool {
	return c.Enabled == nil || *c.Enabled
}

// LLMFitNodeConfig identifies one observed LLM node.
type LLMFitNodeConfig struct {
	ID       string `yaml:"id"`       // unique node id shown in the viewer
	Mode     string `yaml:"mode"`     // http | cli
	Endpoint string `yaml:"endpoint"` // llmfit serve base URL; required for http, must be empty for cli
}

// WorldProjectionConfig configures CORE's outbound WORLD v1.4 projection loop.
// It is disabled by default. The credential is read from TokenEnv at startup
// and is never stored in YAML.
type WorldProjectionConfig struct {
	Enabled           bool   `yaml:"enabled"`
	LifePolicyEnabled *bool  `yaml:"life_policy_enabled"`
	BaseURL           string `yaml:"base_url"`
	TokenEnv          string `yaml:"token_env"`
	// ReconcileEnabled authorizes CORE to switch the projection source epoch
	// (D-06). It is closed by default and needs ReconcileTokenEnv, which must
	// name a different environment variable than TokenEnv.
	ReconcileEnabled     bool                         `yaml:"reconcile_enabled"`
	ReconcileTokenEnv    string                       `yaml:"reconcile_token_env"`
	OutboxPath           string                       `yaml:"outbox_path"`
	WorldID              string                       `yaml:"world_id"`
	TimelineID           string                       `yaml:"timeline_id"`
	TimelineEpoch        string                       `yaml:"timeline_epoch"`
	SourceEpoch          string                       `yaml:"source_epoch"`
	IntervalSeconds      int                          `yaml:"interval_seconds"`
	ValidForSeconds      int                          `yaml:"valid_for_seconds"`
	RefreshBeforeSeconds int                          `yaml:"refresh_before_seconds"`
	TimeoutSeconds       int                          `yaml:"timeout_seconds"`
	Actors               []WorldProjectionActorConfig `yaml:"actors"`
}

// IsLifePolicyEnabled reports whether CORE also projects LifePolicy. The
// default is enabled so an enabled world_projection cannot silently omit the
// life-permission half of the contract. A deployment that intentionally wants
// WorkSet-only behaviour must set life_policy_enabled: false.
func (c WorldProjectionConfig) IsLifePolicyEnabled() bool {
	return c.LifePolicyEnabled == nil || *c.LifePolicyEnabled
}

// IsReconcileEnabled reports whether CORE may re-baseline the projection
// source epoch. The default is disabled because an epoch switch discards the
// revision history of the retired epoch on the destination.
func (c WorldProjectionConfig) IsReconcileEnabled() bool {
	return c.ReconcileEnabled
}

// WorldProjectionActorConfig maps one WORLD Actor to CORE's Task.assignee.
type WorldProjectionActorConfig struct {
	ActorID          string `yaml:"actor_id"`
	ActorInstanceID  string `yaml:"actor_instance_id"`
	ActorTransportID string `yaml:"actor_transport_id"`
	CoreAssignee     string `yaml:"core_assignee"`
}
