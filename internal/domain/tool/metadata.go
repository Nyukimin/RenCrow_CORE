package tool

const (
	OriginCoreRuntime     = "core_runtime"
	OriginRenCrowTools    = "rencrow_tools"
	OriginDynamicRegistry = "dynamic_registry"
	ImageOCRToolID        = "image.ocr"
)

// ToolMetadata はツールの識別情報と能力を記述する（TOOL_CONTRACT 4.1）
type ToolMetadata struct {
	ToolID            string         `json:"tool_id"`
	Version           string         `json:"version"`
	Category          string         `json:"category"` // query, mutation, admin
	DryRun            bool           `json:"dry_run"`
	Deprecated        bool           `json:"deprecated"`
	ReplacedBy        string         `json:"replaced_by,omitempty"`
	Invariants        []string       `json:"invariants,omitempty"`
	Description       string         `json:"description,omitempty"` // ツール説明（tool calling用）
	Parameters        map[string]any `json:"parameters,omitempty"`  // JSON Schema（tool calling用）
	Origin            string         `json:"origin,omitempty"`
	SourceHash        string         `json:"source_hash,omitempty"`
	UnavailableReason string         `json:"unavailable_reason,omitempty"`
}

// MCPToolDefinition is an observed remote argument contract, not a permission
// grant or a CORE Actor identity. Catalogs retain it at the observed connection.
type MCPToolDefinition struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	InputSchema map[string]any `json:"inputSchema"`
}
