package tools

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Nyukimin/RenCrow_CORE/internal/domain/tool"
)

type ndlOCRProcessCall struct {
	args        []string
	tempDir     string
	outputLimit int
	imageBytes  string
	imageMode   os.FileMode
	tempMode    os.FileMode
}

type fakeNDLOCRProcess struct {
	probeOutput []byte
	runOutput   []byte
	runErr      error
	tooLarge    bool
	calls       []ndlOCRProcessCall
}

func newNDLOCRLiteToolForTest(workspaceDir, pythonPath, helperPath string, process ndlOCRProcess) *NDLOCRLiteTool {
	instance := &NDLOCRLiteTool{
		pythonPath:     strings.TrimSpace(pythonPath),
		process:        process,
		executionLimit: imageOCRExecutionTimeout,
		unavailable:    imageOCRUnavailableReason,
	}
	instance.initialize(workspaceDir, helperPath)
	return instance
}

func (p *fakeNDLOCRProcess) run(_ context.Context, _, _ string, args []string, tempDir string, outputLimit int) ([]byte, bool, error) {
	call := ndlOCRProcessCall{
		args:        append([]string(nil), args...),
		tempDir:     tempDir,
		outputLimit: outputLimit,
	}
	if len(args) == 1 && args[0] == "--probe-offline" {
		p.calls = append(p.calls, call)
		return append([]byte(nil), p.probeOutput...), false, nil
	}
	if len(args) == 3 && args[1] == "--image" {
		imageBytes, _ := os.ReadFile(args[2])
		call.imageBytes = string(imageBytes)
		if info, err := os.Stat(args[2]); err == nil {
			call.imageMode = info.Mode().Perm()
		}
		if info, err := os.Stat(tempDir); err == nil {
			call.tempMode = info.Mode().Perm()
		}
	}
	p.calls = append(p.calls, call)
	return append([]byte(nil), p.runOutput...), p.tooLarge, p.runErr
}

func newReadyNDLOCRLiteForTest(t *testing.T, workspace string, process *fakeNDLOCRProcess) *NDLOCRLiteTool {
	t.Helper()
	pythonPath, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	helperPath := filepath.Join(t.TempDir(), "run_ndlocr_lite.py")
	if err := os.WriteFile(helperPath, []byte("trusted local helper fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if process.probeOutput == nil {
		process.probeOutput = []byte(`{"schema_version":1,"engine":"ndlocr-lite","helper_version":"1.1.0","engine_version":"2.0.0"}`)
	}
	if process.runOutput == nil {
		process.runOutput = []byte(`{"schema_version":1,"engine":"ndlocr-lite","text":"recognized text"}`)
	}
	toolInstance := newNDLOCRLiteToolForTest(workspace, pythonPath, helperPath, process)
	if !toolInstance.Ready() {
		t.Fatal("test OCR helper did not pass its probe")
	}
	return toolInstance
}

func testNDLOCRScope(t *testing.T) context.Context {
	t.Helper()
	scope, err := tool.NewToolExecutionScope(
		"image-ocr-test",
		tool.ActorKindAgent,
		"shiro",
		"",
		[]string{tool.DataScopePublic},
		tool.AuthenticationSourceAgentOrchestrator,
	)
	if err != nil {
		t.Fatal(err)
	}
	return tool.WithToolExecutionScope(context.Background(), scope)
}

func TestNDLOCRLiteToolStagesWorkspaceImageAndAcceptsBlankText(t *testing.T) {
	workspace := t.TempDir()
	if err := os.WriteFile(filepath.Join(workspace, "scan.PNG"), []byte("image bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	process := &fakeNDLOCRProcess{
		runOutput: []byte(`{"schema_version":1,"engine":"ndlocr-lite","text":""}`),
	}
	runner := newReadyNDLOCRLiteForTest(t, workspace, process)
	toolRunner := NewToolRunner(ToolRunnerConfig{NDLOCRLite: runner, DisableToolHarness: true})

	metadata, err := toolRunner.ListTools(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var found tool.ToolMetadata
	for _, item := range metadata {
		if item.ToolID == tool.ImageOCRToolID {
			found = item
		}
	}
	if found.ToolID == "" || found.Origin != tool.OriginRenCrowTools || found.Category != "query" || found.SourceHash == "" || found.Version != imageOCRToolVersion {
		t.Fatalf("unexpected image.ocr metadata: %#v", found)
	}
	definitions := toolRunner.ToolDefinitions()
	definitionFound := false
	for _, definition := range definitions {
		if definition.Function.Name == tool.ImageOCRToolID {
			definitionFound = true
			if definition.Function.Parameters["additionalProperties"] != false {
				t.Fatalf("image.ocr schema does not reject unknown fields: %#v", definition.Function.Parameters)
			}
		}
	}
	if !definitionFound {
		t.Fatal("Worker tool definitions omit image.ocr")
	}

	response, err := toolRunner.ExecuteV2(testNDLOCRScope(t), tool.ImageOCRToolID, map[string]any{"path": "scan.PNG"})
	if err != nil || response == nil || response.IsError() {
		t.Fatalf("image.ocr execution failed: response=%#v err=%v", response, err)
	}
	result, ok := response.Result.(map[string]any)
	if !ok || result["text"] != "" {
		t.Fatalf("blank OCR output was not preserved: %#v", response.Result)
	}
	if len(process.calls) != 2 {
		t.Fatalf("helper calls = %d, want probe and one invocation", len(process.calls))
	}
	call := process.calls[1]
	if len(call.args) != 3 || call.args[0] != "--offline" || call.args[1] != "--image" || !strings.HasSuffix(call.args[2], ".png") {
		t.Fatalf("image.ocr passed unexpected helper args: %#v", call.args)
	}
	if call.outputLimit != imageOCRMaxOutputBytes || call.tempDir == "" {
		t.Fatalf("helper execution did not use a bounded private temp directory: %#v", call)
	}
	if call.imageBytes != "image bytes" || call.imageMode != 0600 || call.tempMode != 0700 {
		t.Fatalf("staged image or temp permissions are invalid: %#v", call)
	}
}

func TestNDLOCRLiteToolRequiresScopeAndRejectsUnsafeInputBeforeCallingHelper(t *testing.T) {
	workspace := t.TempDir()
	if err := os.WriteFile(filepath.Join(workspace, "scan.png"), []byte("image"), 0600); err != nil {
		t.Fatal(err)
	}
	process := &fakeNDLOCRProcess{}
	runner := newReadyNDLOCRLiteForTest(t, workspace, process)

	missingScope, err := runner.execute(context.Background(), map[string]any{"path": "missing.png"})
	if err != nil || missingScope == nil || missingScope.Error == nil || missingScope.Error.Code != tool.ErrToolExecutionScopeMissing {
		t.Fatalf("missing trusted scope was not rejected first: response=%#v err=%v", missingScope, err)
	}
	for _, args := range []map[string]any{
		{"path": "../scan.png"},
		{"path": filepath.Join(workspace, "scan.png")},
		{"path": "folder\\scan.png"},
		{"path": "scan.txt"},
		{"path": "scan.png", "command": "echo unsafe"},
	} {
		response, err := runner.execute(testNDLOCRScope(t), args)
		if err != nil || response == nil || response.Error == nil || response.Error.Code != tool.ErrValidationFailed {
			t.Fatalf("unsafe image.ocr input was not rejected: args=%#v response=%#v err=%v", args, response, err)
		}
	}
	if len(process.calls) != 1 {
		t.Fatalf("unsafe calls reached local OCR helper: calls=%#v", process.calls)
	}
}

func TestNDLOCRLiteToolDoesNotExposeUnreadyCapabilityInListTools(t *testing.T) {
	workspace := t.TempDir()
	pythonPath, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	helperPath := filepath.Join(t.TempDir(), "run_ndlocr_lite.py")
	if err := os.WriteFile(helperPath, []byte("trusted local helper fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	process := &fakeNDLOCRProcess{probeOutput: []byte(`{"schema_version":1,"engine":"ndlocr-lite","helper_version":"1.1.0","engine_version":"1.9.0"}`)}
	instance := newNDLOCRLiteToolForTest(workspace, pythonPath, helperPath, process)
	if instance.Ready() {
		t.Fatal("wrong pinned engine version passed startup probe")
	}
	toolRunner := NewToolRunner(ToolRunnerConfig{NDLOCRLite: instance})
	metadata, err := toolRunner.ListTools(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range metadata {
		if item.ToolID == tool.ImageOCRToolID {
			t.Fatalf("unready image.ocr appeared in ListTools: %#v", item)
		}
	}
	unavailable := toolRunner.RuntimeUnavailableTools()
	if len(unavailable) != 1 || unavailable[0].ToolID != tool.ImageOCRToolID || unavailable[0].UnavailableReason == "" || unavailable[0].SourceHash == "" {
		t.Fatalf("startup failure did not preserve safe unavailable metadata: %#v", unavailable)
	}
}

func TestNDLOCRLiteToolRejectsHelperChangedAfterStartup(t *testing.T) {
	workspace := t.TempDir()
	process := &fakeNDLOCRProcess{}
	runner := newReadyNDLOCRLiteForTest(t, workspace, process)
	if err := os.WriteFile(runner.helperPath, []byte("changed helper fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	response, err := runner.execute(testNDLOCRScope(t), map[string]any{"path": "missing.png"})
	if err != nil || response == nil || response.Error == nil || response.Error.Code != tool.ErrNotFound {
		t.Fatalf("source path should be checked before the changed helper: response=%#v err=%v", response, err)
	}
	if len(process.calls) != 1 {
		t.Fatalf("execution reached helper despite missing source: %#v", process.calls)
	}
	if err := os.WriteFile(filepath.Join(workspace, "scan.png"), []byte("image"), 0600); err != nil {
		t.Fatal(err)
	}
	response, err = runner.execute(testNDLOCRScope(t), map[string]any{"path": "scan.png"})
	if err != nil || response == nil || response.Error == nil || response.Error.Code != tool.ErrPermissionDenied {
		t.Fatalf("changed helper was not rejected: response=%#v err=%v", response, err)
	}
	if len(process.calls) != 1 {
		t.Fatalf("changed helper was executed: %#v", process.calls)
	}
}

func TestNDLOCRLiteOutputValidation(t *testing.T) {
	if text, err := parseNDLOCRLiteOutput([]byte(`{"schema_version":1,"engine":"ndlocr-lite","text":""}`)); err != nil || text != "" {
		t.Fatalf("valid blank output = %q, %v", text, err)
	}
	for _, output := range []string{
		`{"schema_version":2,"engine":"ndlocr-lite","text":"x"}`,
		`{"schema_version":1,"engine":"other","text":"x"}`,
		`{"schema_version":1,"engine":"ndlocr-lite"}`,
		`{"schema_version":1,"engine":"ndlocr-lite","text":1}`,
		`{"schema_version":1,"engine":"ndlocr-lite","text":"x","path":"private"}`,
		`{"schema_version":1,"engine":"ndlocr-lite","text":"x"} {}`,
	} {
		if _, err := parseNDLOCRLiteOutput([]byte(output)); err == nil {
			t.Errorf("invalid helper output was accepted: %s", output)
		}
	}
}

func TestNDLOCRLiteProcessFailuresAreNotReturnedVerbatim(t *testing.T) {
	workspace := t.TempDir()
	if err := os.WriteFile(filepath.Join(workspace, "scan.png"), []byte("image"), 0600); err != nil {
		t.Fatal(err)
	}
	process := &fakeNDLOCRProcess{runErr: errors.New("secret stderr /private/path/token")}
	runner := newReadyNDLOCRLiteForTest(t, workspace, process)
	response, err := runner.execute(testNDLOCRScope(t), map[string]any{"path": "scan.png"})
	if err != nil || response == nil || response.Error == nil || response.Error.Code != tool.ErrInternalError {
		t.Fatalf("helper failure was not mapped to a stable error: response=%#v err=%v", response, err)
	}
	if strings.Contains(response.String(), "/private/path") || strings.Contains(response.String(), "secret stderr") {
		t.Fatalf("raw helper failure escaped: %q", response.String())
	}
}
