package tools

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Nyukimin/RenCrow_CORE/internal/domain/tool"
)

const (
	imageOCRToolVersion               = "1.0.0"
	imageOCRMaxSourceBytes      int64 = 20 << 20
	imageOCRMaxOutputBytes            = 1 << 20
	imageOCRProbeOutputBytes          = 16 << 10
	imageOCRHelperMaxBytes      int64 = 1 << 20
	imageOCRProbeTimeout              = 4 * time.Second
	imageOCRExecutionTimeout          = 185 * time.Second
	imageOCRHelperEngineVersion       = "2.0.0"
	imageOCRUnavailableReason         = "NDLOCR-Lite offline runtime is not ready"
)

var errImageOCROutputTooLarge = errors.New("image.ocr output exceeded its limit")

type ndlOCRProcess interface {
	run(context.Context, string, string, []string, string, int) ([]byte, bool, error)
}

type ndlOCRExecProcess struct{}

// NDLOCRLiteTool is an immutable startup-probed Worker capability. An opted-in
// but unready instance remains available to capability discovery only; it is
// never returned by ListTools and never executes.
type NDLOCRLiteTool struct {
	workspaceDir   string
	pythonPath     string
	helperPath     string
	sourceHash     string
	ready          bool
	unavailable    string
	process        ndlOCRProcess
	executionLimit time.Duration
}

type ndlOCRProbeResponse struct {
	SchemaVersion int    `json:"schema_version"`
	Engine        string `json:"engine"`
	HelperVersion string `json:"helper_version"`
	EngineVersion string `json:"engine_version"`
}

type ndlOCRResponse struct {
	SchemaVersion int     `json:"schema_version"`
	Engine        string  `json:"engine"`
	Text          *string `json:"text"`
}

// NewNDLOCRLiteTool hashes and probes the fixed local helper at startup. The
// caller controls opt-in and trusted paths; probe failures stay fail-closed
// and are reported to Runtime Capability Snapshot without exposing paths.
func NewNDLOCRLiteTool(workspaceDir, pythonPath, helperPath string) *NDLOCRLiteTool {
	instance := &NDLOCRLiteTool{
		pythonPath:     strings.TrimSpace(pythonPath),
		process:        ndlOCRExecProcess{},
		executionLimit: imageOCRExecutionTimeout,
		unavailable:    imageOCRUnavailableReason,
	}
	instance.initialize(workspaceDir, helperPath)
	return instance
}

func (r *NDLOCRLiteTool) initialize(workspaceDir, helperPath string) {
	if r == nil || r.process == nil {
		return
	}
	workspaceAbs, err := filepath.Abs(strings.TrimSpace(workspaceDir))
	if err != nil || strings.TrimSpace(workspaceDir) == "" {
		return
	}
	workspaceInfo, err := os.Stat(workspaceAbs)
	if err != nil || !workspaceInfo.IsDir() {
		return
	}
	helperAbs, err := filepath.Abs(strings.TrimSpace(helperPath))
	if err != nil || strings.TrimSpace(helperPath) == "" {
		return
	}
	sourceHash, err := hashNDLOCRLiteHelper(helperAbs)
	if err != nil {
		return
	}
	r.workspaceDir = workspaceAbs
	r.helperPath = helperAbs
	r.sourceHash = sourceHash
	if !filepath.IsAbs(r.pythonPath) {
		return
	}
	pythonInfo, err := os.Stat(r.pythonPath)
	if err != nil || !pythonInfo.Mode().IsRegular() {
		return
	}

	probeCtx, cancel := context.WithTimeout(context.Background(), imageOCRProbeTimeout)
	defer cancel()
	output, tooLarge, err := r.process.run(
		probeCtx,
		r.pythonPath,
		r.helperPath,
		[]string{"--probe-offline"},
		"",
		imageOCRProbeOutputBytes,
	)
	if err != nil || tooLarge {
		return
	}
	if _, err := parseNDLOCRLiteProbe(output); err != nil {
		return
	}
	r.ready = true
	r.unavailable = ""
}

func (r *NDLOCRLiteTool) Ready() bool {
	return r != nil && r.ready
}

// Metadata describes only the helper identity and safe digest, never its path.
func (r *NDLOCRLiteTool) Metadata() tool.ToolMetadata {
	return tool.ToolMetadata{
		ToolID:      tool.ImageOCRToolID,
		Version:     imageOCRToolVersion,
		Category:    "query",
		DryRun:      true,
		Description: "ワークスペース内のローカル画像から、準備済みNDLOCR-Liteモデルで文字を読み取る。",
		Invariants: []string{
			"path is workspace-relative and names one supported regular raster image",
			"requires a trusted ToolExecutionScope",
			"uses the prewarmed NDLOCR-Lite 2.0.0 runtime offline",
			"accepts no command, interpreter, helper, or free-form arguments",
		},
		Parameters: imageOCRParameters(),
		Origin:     tool.OriginRenCrowTools,
		SourceHash: r.sourceHash,
	}
}

// UnavailableMetadata is reserved for runtime capability discovery. It is
// intentionally not merged into ListTools or model-call definitions.
func (r *NDLOCRLiteTool) UnavailableMetadata() (tool.ToolMetadata, bool) {
	if r == nil || r.ready || r.unavailable == "" {
		return tool.ToolMetadata{}, false
	}
	metadata := r.Metadata()
	metadata.UnavailableReason = r.unavailable
	return metadata, true
}

func (r *NDLOCRLiteTool) execute(ctx context.Context, args map[string]any) (*tool.ToolResponse, error) {
	scope, found := tool.ToolExecutionScopeFromContext(ctx)
	if !found {
		return tool.NewError(tool.ErrToolExecutionScopeMissing, "trusted Tool execution scope is missing", nil), nil
	}
	if err := scope.Validate(); err != nil {
		return tool.NewError(tool.ErrToolExecutionScopeInvalid, "trusted Tool execution scope is invalid", nil), nil
	}
	if r == nil || !r.ready {
		return tool.NewError(tool.ErrNotFound, "image.ocr is unavailable", nil), nil
	}
	path, ok := args["path"].(string)
	if !ok {
		return tool.NewError(tool.ErrValidationFailed, "image.ocr requires a workspace-relative image path", map[string]any{"field": "path"}), nil
	}
	for key := range args {
		if key != "path" {
			return tool.NewError(tool.ErrValidationFailed, "image.ocr accepts only the path field", map[string]any{"field": "arguments"}), nil
		}
	}
	relativePath, extension, valid := validateImageOCRPath(path)
	if !valid {
		return tool.NewError(tool.ErrValidationFailed, "image.ocr path must be a workspace-relative supported raster image", map[string]any{"field": "path"}), nil
	}
	imageBytes, err := readImageOCRSource(r.workspaceDir, relativePath)
	if err != nil {
		return imageOCRInputError(err), nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := verifyNDLOCRLiteHelper(r.helperPath, r.sourceHash); err != nil {
		return tool.NewError(tool.ErrPermissionDenied, "configured image.ocr helper changed after startup", nil), nil
	}
	text, err := r.recognize(ctx, imageBytes, extension)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return tool.NewError(tool.ErrTimeout, "image.ocr timed out", nil), nil
		}
		if errors.Is(err, context.Canceled) {
			return nil, err
		}
		return tool.NewError(tool.ErrInternalError, "image.ocr local OCR execution failed", nil), nil
	}
	return tool.NewSuccess(map[string]any{"text": text}), nil
}

func (r *NDLOCRLiteTool) recognize(ctx context.Context, imageBytes []byte, extension string) (string, error) {
	tempDir, err := os.MkdirTemp("", "rencrow-image-ocr-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tempDir)
	imagePath, err := stageNDLOCRLiteInput(tempDir, extension, imageBytes)
	if err != nil {
		return "", err
	}
	callCtx, cancel := context.WithTimeout(ctx, r.executionLimit)
	defer cancel()
	output, tooLarge, err := r.process.run(
		callCtx,
		r.pythonPath,
		r.helperPath,
		[]string{"--offline", "--image", imagePath},
		tempDir,
		imageOCRMaxOutputBytes,
	)
	if err != nil {
		if callCtx.Err() != nil {
			return "", callCtx.Err()
		}
		return "", err
	}
	if tooLarge {
		return "", errImageOCROutputTooLarge
	}
	return parseNDLOCRLiteOutput(output)
}

func (r *ToolRunner) executeNDLOCRLiteV2(ctx context.Context, args map[string]any) (*tool.ToolResponse, error) {
	return r.config.NDLOCRLite.execute(ctx, args)
}

// RuntimeUnavailableTools returns only startup-configured opt-ins that failed
// their offline probe. The caller uses this solely for snapshot discovery.
func (r *ToolRunner) RuntimeUnavailableTools() []tool.ToolMetadata {
	if r == nil || r.config.NDLOCRLite == nil {
		return nil
	}
	metadata, available := r.config.NDLOCRLite.UnavailableMetadata()
	if !available {
		return nil
	}
	return []tool.ToolMetadata{metadata}
}

func imageOCRParameters() map[string]any {
	return map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"properties": map[string]any{
			"path": map[string]any{
				"type":        "string",
				"minLength":   1,
				"maxLength":   4096,
				"description": "ワークスペース相対のJPEG、PNG、TIFF、JP2、BMPまたはWebP画像パス",
			},
		},
		"required": []any{"path"},
	}
}

func validateImageOCRPath(path string) (string, string, bool) {
	if path == "" || strings.TrimSpace(path) != path || len(path) > 4096 || strings.Contains(path, `\`) {
		return "", "", false
	}
	if tool.ValidateNotEmpty(path, "path") != nil || tool.ValidateLength(path, 4096) != nil ||
		tool.ValidatePath(path) != nil || tool.ValidateNoDoubleEncoding(path) != nil || !filepath.IsLocal(filepath.FromSlash(path)) {
		return "", "", false
	}
	for _, character := range path {
		if unicode.IsControl(character) {
			return "", "", false
		}
	}
	for _, component := range strings.Split(path, "/") {
		if component == "" || component == "." || component == ".." {
			return "", "", false
		}
	}
	relativePath := filepath.Clean(filepath.FromSlash(path))
	if relativePath == "." || !filepath.IsLocal(relativePath) {
		return "", "", false
	}
	extension := strings.ToLower(filepath.Ext(relativePath))
	switch extension {
	case ".bmp", ".jp2", ".jpeg", ".jpg", ".png", ".tif", ".tiff", ".webp":
		return relativePath, extension, true
	default:
		return "", "", false
	}
}

func readImageOCRSource(workspaceDir, relativePath string) ([]byte, error) {
	root, err := os.OpenRoot(workspaceDir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	before, err := root.Lstat(relativePath)
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() {
		return nil, errImageOCRNonRegular
	}
	if before.Size() <= 0 || before.Size() > imageOCRMaxSourceBytes {
		return nil, errImageOCRSize
	}
	file, err := openImageOCRSource(root, relativePath)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	after, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !after.Mode().IsRegular() {
		return nil, errImageOCRNonRegular
	}
	if after.Size() <= 0 || after.Size() > imageOCRMaxSourceBytes {
		return nil, errImageOCRSize
	}
	data, err := io.ReadAll(io.LimitReader(file, imageOCRMaxSourceBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) == 0 || int64(len(data)) > imageOCRMaxSourceBytes {
		return nil, errImageOCRSize
	}
	return data, nil
}

var (
	errImageOCRNonRegular = errors.New("image.ocr source is not a regular file")
	errImageOCRSize       = errors.New("image.ocr source size is invalid")
)

func imageOCRInputError(err error) *tool.ToolResponse {
	switch {
	case errors.Is(err, os.ErrNotExist):
		return tool.NewError(tool.ErrNotFound, "image.ocr source image was not found", map[string]any{"field": "path"})
	case errors.Is(err, errImageOCRNonRegular):
		return tool.NewError(tool.ErrValidationFailed, "image.ocr requires a regular image file", map[string]any{"field": "path"})
	case errors.Is(err, errImageOCRSize):
		return tool.NewError(tool.ErrValidationFailed, "image.ocr source image must be between 1 byte and 20 MiB", map[string]any{"field": "path"})
	default:
		return tool.NewError(tool.ErrInternalError, "image.ocr could not access its workspace source", nil)
	}
}

func stageNDLOCRLiteInput(tempDir, extension string, imageBytes []byte) (string, error) {
	imagePath := filepath.Join(tempDir, "image"+extension)
	file, err := os.OpenFile(imagePath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", err
	}
	if _, err := file.Write(imageBytes); err != nil {
		_ = file.Close()
		return "", err
	}
	if err := file.Close(); err != nil {
		return "", err
	}
	return imagePath, nil
}

func parseNDLOCRLiteProbe(output []byte) (ndlOCRProbeResponse, error) {
	var probe ndlOCRProbeResponse
	if err := decodeSingleNDLOCRJSON(output, &probe); err != nil {
		return ndlOCRProbeResponse{}, err
	}
	probe.HelperVersion = strings.TrimSpace(probe.HelperVersion)
	if probe.SchemaVersion != 1 || probe.Engine != "ndlocr-lite" || probe.HelperVersion == "" ||
		len(probe.HelperVersion) > 128 || hasControlCharacter(probe.HelperVersion) || probe.EngineVersion != imageOCRHelperEngineVersion {
		return ndlOCRProbeResponse{}, errors.New("image.ocr offline probe contract is invalid")
	}
	return probe, nil
}

func parseNDLOCRLiteOutput(output []byte) (string, error) {
	var response ndlOCRResponse
	if err := decodeSingleNDLOCRJSON(output, &response); err != nil {
		return "", err
	}
	if response.SchemaVersion != 1 || response.Engine != "ndlocr-lite" || response.Text == nil || !utf8.ValidString(*response.Text) || len(*response.Text) > imageOCRMaxOutputBytes {
		return "", errors.New("image.ocr output contract is invalid")
	}
	return *response.Text, nil
}

func decodeSingleNDLOCRJSON(data []byte, destination any) error {
	if len(data) == 0 || !utf8.Valid(data) {
		return errors.New("image.ocr output is not valid UTF-8 JSON")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(destination); err != nil {
		return err
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("image.ocr output has trailing JSON")
		}
		return err
	}
	return nil
}

func hashNDLOCRLiteHelper(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > imageOCRHelperMaxBytes {
		return "", errors.New("image.ocr helper file is invalid")
	}
	data, err := io.ReadAll(io.LimitReader(file, imageOCRHelperMaxBytes+1))
	if err != nil || int64(len(data)) > imageOCRHelperMaxBytes {
		return "", errors.New("image.ocr helper file is invalid")
	}
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:]), nil
}

func verifyNDLOCRLiteHelper(path, expectedHash string) error {
	if expectedHash == "" {
		return errors.New("image.ocr helper digest is unavailable")
	}
	actualHash, err := hashNDLOCRLiteHelper(path)
	if err != nil || actualHash != expectedHash {
		return errors.New("image.ocr helper digest changed")
	}
	return nil
}

func hasControlCharacter(value string) bool {
	for _, character := range value {
		if unicode.IsControl(character) {
			return true
		}
	}
	return false
}

func (ndlOCRExecProcess) run(ctx context.Context, pythonPath, helperPath string, args []string, tempDir string, outputLimit int) ([]byte, bool, error) {
	commandArgs := make([]string, 0, len(args)+2)
	commandArgs = append(commandArgs, "-I", helperPath)
	commandArgs = append(commandArgs, args...)
	cmd := exec.CommandContext(ctx, pythonPath, commandArgs...)
	configureCodexCommandCancellation(cmd)
	stdout := &imageOCROutputBuffer{limit: outputLimit}
	cmd.Stdout = stdout
	cmd.Stderr = io.Discard
	if tempDir != "" {
		cmd.Env = append(os.Environ(), "TMPDIR="+tempDir, "TEMP="+tempDir, "TMP="+tempDir)
	}
	err := cmd.Run()
	return stdout.Bytes(), stdout.tooLarge, err
}

type imageOCROutputBuffer struct {
	buffer   bytes.Buffer
	limit    int
	tooLarge bool
}

func (b *imageOCROutputBuffer) Write(data []byte) (int, error) {
	if b.limit <= 0 {
		b.tooLarge = len(data) > 0
		return len(data), nil
	}
	remaining := b.limit - b.buffer.Len()
	if len(data) > remaining {
		if remaining > 0 {
			_, _ = b.buffer.Write(data[:remaining])
		}
		b.tooLarge = true
		return len(data), nil
	}
	return b.buffer.Write(data)
}

func (b *imageOCROutputBuffer) Bytes() []byte {
	return b.buffer.Bytes()
}
