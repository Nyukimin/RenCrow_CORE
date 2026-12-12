package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/config"
	domainaction "github.com/Nyukimin/RenCrow_CORE/internal/domain/action"
	domainexecution "github.com/Nyukimin/RenCrow_CORE/internal/domain/execution"
	"github.com/Nyukimin/RenCrow_CORE/internal/domain/llm"
	domaintool "github.com/Nyukimin/RenCrow_CORE/internal/domain/tool"
)

func TestBuildToolRuntimeRoutesOnlyImageOCRThroughPolicyWhenSecurityIsDisabled(t *testing.T) {
	pythonPath, toolsRoot := writeRuntimeFakeNDLOCRLite(t, "2.0.0")
	t.Setenv("RENCROW_NDLOCR_PYTHON", "")
	t.Setenv("RENCROW_TOOLS_ROOT", toolsRoot)
	workspace := canonicalRuntimeTestWorkspace(t)
	if err := os.WriteFile(filepath.Join(workspace, "scan.png"), []byte("recognized from local fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace, "read.txt"), []byte("unchanged Worker path"), 0600); err != nil {
		t.Fatal(err)
	}
	owner, executionCtx := runtimeToolOwnerFixture(t, workspace, "shiro")
	cfg := &config.Config{
		WorkspaceDir: workspace,
		ToolHarness:  config.ToolHarnessConfig{Enabled: boolPointer(false), RecordEvents: boolPointer(false)},
	}
	baseline := buildToolRuntimeWithCapabilities(owner, cfg, nil, nil, nil, nil, nil, testCanonicalMediationStore(t))
	baselineMetadata := mustListImageOCRTestMetadata(t, baseline.WorkerRuntimeRunnerV2)

	t.Setenv("RENCROW_NDLOCR_PYTHON", pythonPath)
	runtime := buildToolRuntimeWithCapabilities(owner, cfg, nil, nil, nil, nil, nil, testCanonicalMediationStore(t))
	if runtime.ActionManager == nil {
		t.Fatal("ready image.ocr must initialize the ActionManager even when Security and Subagent are disabled")
	}
	workerMetadata := mustListImageOCRTestMetadata(t, runtime.WorkerRuntimeRunnerV2)
	if len(workerMetadata) != len(baselineMetadata)+1 {
		t.Fatalf("image.ocr changed the Worker catalog beyond its one reserved entry: base=%d current=%d", len(baselineMetadata), len(workerMetadata))
	}
	for _, metadata := range baselineMetadata {
		if current, ok := workerMetadata[metadata.ToolID]; !ok || !reflect.DeepEqual(current, metadata) {
			t.Fatalf("non-OCR Worker metadata changed for %q: base=%#v current=%#v", metadata.ToolID, metadata, current)
		}
	}
	ocrMetadata, ok := workerMetadata[domaintool.ImageOCRToolID]
	if !ok || ocrMetadata.Origin != domaintool.OriginRenCrowTools || ocrMetadata.SourceHash == "" {
		t.Fatalf("ready Worker image.ocr metadata is missing or lacks safe provenance: %#v", ocrMetadata)
	}
	cache := newRuntimeCapabilityPromptSnapshotCache(runtimeCapabilityPromptDiscoveryForRunner(
		runtime.WorkerRuntimeRunnerV2,
		nil,
		runtime.WorkerRunnerV2.RuntimeUnavailableTools,
	))
	cache.refresh(context.Background())
	rendered := cache.render(nil, nil, nil)
	if !strings.Contains(rendered, "利用可能: image.ocr") || !strings.Contains(rendered, ocrMetadata.SourceHash) {
		t.Fatalf("cached Runtime Capability Snapshot omitted available image.ocr or its digest:\n%s", rendered)
	}
	if _, ok := mustListImageOCRTestMetadata(t, runtime.ChatRuntimeRunnerV2)[domaintool.ImageOCRToolID]; ok {
		t.Fatal("image.ocr must remain Worker-only")
	}
	if !imageOCRTestHasDefinition(runtime.WorkerRunnerV2.ToolDefinitions(), domaintool.ImageOCRToolID) {
		t.Fatal("image.ocr is missing from canonical Worker ToolDefinitions")
	}
	if imageOCRTestHasDefinition(runtime.ChatRunnerV2.ToolDefinitions(), domaintool.ImageOCRToolID) {
		t.Fatal("image.ocr unexpectedly appears in Chat ToolDefinitions")
	}

	baseRead, err := baseline.WorkerRuntimeRunnerV2.ExecuteV2(executionCtx, "file_read", map[string]any{"path": filepath.Join(workspace, "read.txt")})
	if err != nil || baseRead == nil || baseRead.IsError() {
		t.Fatalf("baseline file_read failed: response=%#v err=%v", baseRead, err)
	}
	currentRead, err := runtime.WorkerRuntimeRunnerV2.ExecuteV2(executionCtx, "file_read", map[string]any{"path": filepath.Join(workspace, "read.txt")})
	if err != nil || currentRead == nil || currentRead.IsError() || !reflect.DeepEqual(currentRead.Result, baseRead.Result) {
		t.Fatalf("non-OCR Worker execution changed: baseline=%#v current=%#v err=%v", baseRead, currentRead, err)
	}

	response, err := runtime.WorkerRuntimeRunnerV2.ExecuteV2(executionCtx, domaintool.ImageOCRToolID, map[string]any{"path": "scan.png"})
	if err != nil || response == nil || response.IsError() {
		t.Fatalf("scoped PolicyRunner image.ocr failed: response=%#v err=%v", response, err)
	}
	result, ok := response.Result.(map[string]any)
	if !ok || result["text"] != "recognized from local fixture" {
		t.Fatalf("unexpected image.ocr result: %#v", response.Result)
	}
	identity, err := domainexecution.IdentityFromContext(executionCtx)
	if err != nil {
		t.Fatal(err)
	}
	actions, err := runtime.ActionManager.ListActions(executionCtx, domainaction.Filter{TaskID: identity.TaskID, RunID: identity.RunID})
	if err != nil {
		t.Fatal(err)
	}
	if len(actions) != 1 || actions[0].Name != domaintool.ImageOCRToolID || actions[0].Status != domainaction.StatusSucceeded || actions[0].CurrentAttemptID == "" {
		t.Fatalf("only image.ocr should be audited on the scoped path: %#v", actions)
	}
	attempts, err := runtime.ActionManager.ListAttempts(executionCtx, domainaction.AttemptFilter{ActionID: actions[0].ActionID})
	if err != nil {
		t.Fatal(err)
	}
	if len(attempts) != 1 || attempts[0].AttemptID != actions[0].CurrentAttemptID || attempts[0].Status != domainaction.AttemptStatusSucceeded {
		t.Fatalf("image.ocr Action attempt was not completed: %#v", attempts)
	}
}

func TestBuildToolRuntimeProjectsUnreadyImageOCRWithoutSecurity(t *testing.T) {
	pythonPath, toolsRoot := writeRuntimeFakeNDLOCRLite(t, "1.9.0")
	t.Setenv("RENCROW_NDLOCR_PYTHON", pythonPath)
	t.Setenv("RENCROW_TOOLS_ROOT", toolsRoot)
	workspace := canonicalRuntimeTestWorkspace(t)
	cfg := &config.Config{
		WorkspaceDir: workspace,
		ToolHarness:  config.ToolHarnessConfig{Enabled: boolPointer(false), RecordEvents: boolPointer(false)},
	}
	owner, executionCtx := runtimeToolOwnerFixture(t, workspace, "shiro")
	runtime := buildToolRuntimeWithCapabilities(owner, cfg, nil, nil, nil, nil, nil, testCanonicalMediationStore(t))
	if _, ok := mustListImageOCRTestMetadata(t, runtime.WorkerRuntimeRunnerV2)[domaintool.ImageOCRToolID]; ok {
		t.Fatal("unready image.ocr must not appear in Worker ListTools")
	}
	if response, err := runtime.WorkerRuntimeRunnerV2.ExecuteV2(executionCtx, domaintool.ImageOCRToolID, map[string]any{"path": "scan.png"}); err == nil || response != nil {
		t.Fatalf("unready image.ocr call must fail closed: response=%#v err=%v", response, err)
	}
	cache := newRuntimeCapabilityPromptSnapshotCache(runtimeCapabilityPromptDiscoveryForRunner(
		runtime.WorkerRuntimeRunnerV2,
		nil,
		runtime.WorkerRunnerV2.RuntimeUnavailableTools,
	))
	cache.refresh(context.Background())
	rendered := cache.render(nil, nil, nil)
	if !strings.Contains(rendered, "利用不可: image.ocr") || !strings.Contains(rendered, "NDLOCR-Lite offline runtime is not ready") {
		t.Fatalf("cached Runtime Capability Snapshot omitted the safe unavailable reason:\n%s", rendered)
	}
}

func TestBuildToolRuntimeImageOCRUsesGlobalSecurityPolicyWhenEnabled(t *testing.T) {
	pythonPath, toolsRoot := writeRuntimeFakeNDLOCRLite(t, "2.0.0")
	t.Setenv("RENCROW_NDLOCR_PYTHON", pythonPath)
	t.Setenv("RENCROW_TOOLS_ROOT", toolsRoot)
	workspace := canonicalRuntimeTestWorkspace(t)
	if err := os.WriteFile(filepath.Join(workspace, "scan.png"), []byte("secured OCR path"), 0600); err != nil {
		t.Fatal(err)
	}
	owner, executionCtx := runtimeToolOwnerFixture(t, workspace, "shiro")
	cfg := &config.Config{
		WorkspaceDir: workspace,
		Security:     config.SecurityConfig{Enabled: true, PolicyMode: "balanced"},
		ToolHarness:  config.ToolHarnessConfig{Enabled: boolPointer(false), RecordEvents: boolPointer(false)},
	}
	runtime := buildToolRuntimeWithCapabilities(owner, cfg, nil, nil, nil, nil, nil, testCanonicalMediationStore(t))
	response, err := runtime.WorkerRuntimeRunnerV2.ExecuteV2(executionCtx, domaintool.ImageOCRToolID, map[string]any{"path": "scan.png"})
	if err != nil || response == nil || response.IsError() {
		t.Fatalf("image.ocr failed under global Worker policy: response=%#v err=%v", response, err)
	}
	identity, err := domainexecution.IdentityFromContext(executionCtx)
	if err != nil {
		t.Fatal(err)
	}
	actions, err := runtime.ActionManager.ListActions(executionCtx, domainaction.Filter{TaskID: identity.TaskID, RunID: identity.RunID})
	if err != nil {
		t.Fatal(err)
	}
	if len(actions) != 1 || actions[0].Name != domaintool.ImageOCRToolID {
		t.Fatalf("Security.Enabled must retain its existing single policy path for image.ocr: %#v", actions)
	}
}

func writeRuntimeFakeNDLOCRLite(t *testing.T, engineVersion string) (string, string) {
	t.Helper()
	pythonPath, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 is required for the local helper protocol fixture")
	}
	pythonPath, err = filepath.Abs(pythonPath)
	if err != nil {
		t.Fatal(err)
	}
	toolsRoot := t.TempDir()
	helperDir := filepath.Join(toolsRoot, "tools", "document", "ndlocr_lite")
	if err := os.MkdirAll(helperDir, 0700); err != nil {
		t.Fatal(err)
	}
	helperPath := filepath.Join(helperDir, "run_ndlocr_lite.py")
	script := "import json, os, pathlib, sys\n" +
		"if \"--probe-offline\" in sys.argv:\n" +
		" print(json.dumps({\"schema_version\":1,\"engine\":\"ndlocr-lite\",\"helper_version\":\"1.1.0\",\"engine_version\":\"" + engineVersion + "\"}))\n" +
		"else:\n" +
		" image = pathlib.Path(sys.argv[sys.argv.index(\"--image\") + 1])\n" +
		" temp = str(image.parent)\n" +
		" if not all(os.environ.get(key) == temp for key in (\"TMPDIR\", \"TEMP\", \"TMP\")): sys.exit(7)\n" +
		" print(json.dumps({\"schema_version\":1,\"engine\":\"ndlocr-lite\",\"text\":image.read_text(encoding=\"utf-8\")}))\n"
	if err := os.WriteFile(helperPath, []byte(script), 0600); err != nil {
		t.Fatal(err)
	}
	return pythonPath, toolsRoot
}

func canonicalRuntimeTestWorkspace(t *testing.T) string {
	t.Helper()
	path, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func mustListImageOCRTestMetadata(t *testing.T, runner domaintool.RunnerV2) map[string]domaintool.ToolMetadata {
	t.Helper()
	metadata, err := runner.ListTools(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	byID := make(map[string]domaintool.ToolMetadata, len(metadata))
	for _, item := range metadata {
		byID[item.ToolID] = item
	}
	return byID
}

func imageOCRTestHasDefinition(definitions []llm.ToolDefinition, name string) bool {
	for _, definition := range definitions {
		if definition.Function.Name == name {
			return true
		}
	}
	return false
}
