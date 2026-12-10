package architecture

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"
)

const internalImportPrefix = "github.com/Nyukimin/RenCrow_CORE/internal/"
const externalRepoPrefix = "github.com/Nyukimin/RenCrow_"
const coreRepoPrefix = "github.com/Nyukimin/RenCrow_CORE"

type layeringException struct {
	Rule      string
	From      string
	To        string
	Symbols   []string
	Reason    string
	RemovedBy string
}

var layeringExceptions = []layeringException{
	// L2: domain → external repository
	{
		Rule:      "L2",
		From:      "internal/domain/agent/web_research.go",
		To:        "github.com/Nyukimin/RenCrow_Tools/tools/research/research_engine/contract",
		Symbols:   []string{"ResultSchema"},
		Reason:    "external contract dependency; S-6 recommends placing such dependencies outside domain",
		RemovedBy: "C-6",
	},

	// L3: domain → non-layer package (turntiming)
	{
		Rule:      "L3",
		From:      "internal/domain/agent/conversation_memory.go",
		To:        "github.com/Nyukimin/RenCrow_CORE/internal/turntiming",
		Symbols:   []string{"Mark", "PointConversationCommitEnded", "PointConversationCommitStarted"},
		Reason:    "shared measurement infrastructure; S-8 permits if no side effects or upper-layer dependencies",
		RemovedBy: "permanent:shared-measurement-baseline",
	},
	{
		Rule: "L3",
		From: "internal/domain/agent/mio.go",
		To:   "github.com/Nyukimin/RenCrow_CORE/internal/turntiming",
		Symbols: []string{
			"Mark",
			"PointAgentInvocationStarted",
			"PointClassificationEnded",
			"PointClassificationStarted",
			"PointGenerationProviderEnd",
			"PointGenerationProviderStart",
			"PointGenerationRequestReady",
			"PointPromptPreparationEnded",
			"PointPromptPreparationStarted",
			"PointUserMemoryEnded",
			"PointUserMemoryStarted",
			"WithBodyGenerationContext",
		},
		Reason:    "shared measurement infrastructure; S-8 permits if no side effects or upper-layer dependencies",
		RemovedBy: "permanent:shared-measurement-baseline",
	},
	{
		Rule: "L3",
		From: "internal/domain/agent/mio_chat_prompt.go",
		To:   "github.com/Nyukimin/RenCrow_CORE/internal/turntiming",
		Symbols: []string{
			"Mark",
			"PointBeginTurnEnded",
			"PointBeginTurnStarted",
			"PointPromptAssemblyStarted",
			"PointRecallProjectionEnded",
			"PointRecallProjectionStarted",
		},
		Reason:    "shared measurement infrastructure; S-8 permits if no side effects or upper-layer dependencies",
		RemovedBy: "permanent:shared-measurement-baseline",
	},
	{
		Rule: "L3",
		From: "internal/domain/agent/mio_route_reply.go",
		To:   "github.com/Nyukimin/RenCrow_CORE/internal/turntiming",
		Symbols: []string{
			"Mark",
			"PointClassificationEnded",
			"PointClassificationStarted",
			"PointConversationHeadPreparationEnded",
			"PointConversationHeadPreparationStarted",
			"PointGenerationProviderEnd",
			"PointGenerationProviderStart",
			"PointPromptPreparationEnded",
			"PointPromptPreparationStarted",
			"WithBodyGenerationContext",
		},
		Reason:    "shared measurement infrastructure; S-8 permits if no side effects or upper-layer dependencies",
		RemovedBy: "permanent:shared-measurement-baseline",
	},

	// L4: application → adapter
	{
		Rule:      "L4",
		From:      "internal/application/service/worker_execution_coder_snapshot.go",
		To:        "github.com/Nyukimin/RenCrow_CORE/internal/adapter/config",
		Symbols:   []string{"DefaultWorkerCommandTimeoutSeconds"},
		Reason:    "timeout constant; R-5a will define value object in application",
		RemovedBy: "R-5a",
	},
	{
		Rule:      "L4",
		From:      "internal/application/service/worker_execution_observation.go",
		To:        "github.com/Nyukimin/RenCrow_CORE/internal/adapter/config",
		Symbols:   []string{"DefaultWorkerCommandTimeoutSeconds"},
		Reason:    "timeout constant; R-5a will define value object in application",
		RemovedBy: "R-5a",
	},
	{
		Rule:      "L4",
		From:      "internal/application/service/worker_execution_service.go",
		To:        "github.com/Nyukimin/RenCrow_CORE/internal/adapter/config",
		Symbols:   []string{"WorkerConfig"},
		Reason:    "config type; R-5a will define value object in application",
		RemovedBy: "R-5a",
	},
	{
		Rule:      "L4",
		From:      "internal/application/service/worker_execution_test_impact.go",
		To:        "github.com/Nyukimin/RenCrow_CORE/internal/adapter/config",
		Symbols:   []string{"DefaultTestImpactTimeoutSeconds"},
		Reason:    "timeout constant; R-5a will define value object in application",
		RemovedBy: "R-5a",
	},

	// L5: application → infrastructure (l1sqlite)
	{
		Rule:      "L5",
		From:      "internal/application/knowledge/core_importer.go",
		To:        "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/conversation/l1sqlite",
		Symbols:   []string{"L1StagingItem", "L1StagingKindExternalFetch", "L1StagingStatusPending"},
		Reason:    "port types written in concrete l1sqlite types; R-5d will extract business types",
		RemovedBy: "R-5d",
	},
	{
		Rule:      "L5",
		From:      "internal/application/knowledge/external_link_summary.go",
		To:        "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/conversation/l1sqlite",
		Symbols:   []string{"L1StagingItem"},
		Reason:    "port types written in concrete l1sqlite types; R-5d will extract business types",
		RemovedBy: "R-5d",
	},
	{
		Rule:      "L5",
		From:      "internal/application/knowledge/wiki_indexer.go",
		To:        "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/conversation/l1sqlite",
		Symbols:   []string{"WikiPageIndexItem"},
		Reason:    "port types written in concrete l1sqlite types; R-5d will extract business types",
		RemovedBy: "R-5d",
	},
	{
		Rule:      "L5",
		From:      "internal/application/knowledgerelation/service.go",
		To:        "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/conversation/l1sqlite",
		Symbols:   []string{"L1KnowledgeEntity", "L1KnowledgeItem", "L1KnowledgeItemEntity"},
		Reason:    "port types written in concrete l1sqlite types; R-5d will extract business types",
		RemovedBy: "R-5d",
	},
	{
		Rule:      "L5",
		From:      "internal/application/newsbrief/default_sources.go",
		To:        "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/conversation/l1sqlite",
		Symbols:   []string{"L1SourceKindAtom", "L1SourceKindRSS", "L1SourceRegistryEntry"},
		Reason:    "port types written in concrete l1sqlite types; R-5d will extract business types",
		RemovedBy: "R-5d",
	},
	{
		Rule:      "L5",
		From:      "internal/application/newsbrief/l1_reader.go",
		To:        "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/conversation/l1sqlite",
		Symbols:   []string{"L1NewsItem"},
		Reason:    "port types written in concrete l1sqlite types; R-5d will extract business types",
		RemovedBy: "R-5d",
	},
	{
		Rule: "L5",
		From: "internal/application/research/adapters.go",
		To:   "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/conversation/l1sqlite",
		Symbols: []string{
			"BuildL1Namespace",
			"CanonicalPublicAcquisitionURL",
			"L1PublicAcquisitionLease",
			"L1StagingItem",
			"L1StagingKindExternalFetch",
			"L1StagingStatusPending",
			"L1StagingStatusValidated",
			"NamespaceKindKnowledge",
			"NamespaceKindUser",
		},
		Reason:    "port types written in concrete l1sqlite types; R-5d will extract business types",
		RemovedBy: "R-5d",
	},
	{
		Rule:      "L5",
		From:      "internal/application/research/local_document_retrieval.go",
		To:        "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/conversation/l1sqlite",
		Symbols:   []string{"L1ResearchRecallMaxLimit"},
		Reason:    "port types written in concrete l1sqlite types; R-5d will extract business types",
		RemovedBy: "R-5d",
	},
	{
		Rule: "L5",
		From: "internal/application/research/local_recall.go",
		To:   "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/conversation/l1sqlite",
		Symbols: []string{
			"L1ResearchRecallMaxLimit",
			"L1ResearchStagingSearchResult",
			"L1StagingItem",
			"L1StagingKindExternalFetch",
			"L1StagingStatusPending",
		},
		Reason:    "port types written in concrete l1sqlite types; R-5d will extract business types",
		RemovedBy: "R-5d",
	},
	{
		Rule: "L5",
		From: "internal/application/research/refresh.go",
		To:   "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/conversation/l1sqlite",
		Symbols: []string{
			"L1ResearchWatch",
			"L1ResearchWatchDefaultRetry",
			"L1ResearchWatchRefresh",
			"L1SourceKindAtom",
			"L1SourceKindRSS",
			"L1SourceKindWebGather",
			"L1SourceRegistryEntry",
			"NamespaceKindUser",
		},
		Reason:    "port types written in concrete l1sqlite types; R-5d will extract business types",
		RemovedBy: "R-5d",
	},
	{
		Rule: "L5",
		From: "internal/application/research/semantic_documents.go",
		To:   "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/conversation/l1sqlite",
		Symbols: []string{
			"L1ResearchVectorCandidate",
			"L1ResearchVectorChunk",
			"L1ResearchVectorDocument",
			"L1ResearchVectorMaxDimension",
			"L1ResearchVectorReadAvailable",
			"L1ResearchVectorReadEmpty",
			"L1ResearchVectorReadMissing",
			"L1ResearchVectorReadRequest",
			"L1ResearchVectorReadResult",
			"L1ResearchVectorReadTruncated",
			"L1StagingItem",
		},
		Reason:    "port types written in concrete l1sqlite types; R-5d will extract business types",
		RemovedBy: "R-5d",
	},
	{
		Rule:      "L5",
		From:      "internal/application/research/watch.go",
		To:        "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/conversation/l1sqlite",
		Symbols:   []string{"L1ResearchWatch", "L1SourceRegistryEntry"},
		Reason:    "port types written in concrete l1sqlite types; R-5d will extract business types",
		RemovedBy: "R-5d",
	},
	{
		Rule:      "L5",
		From:      "internal/application/research/watch_management.go",
		To:        "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/conversation/l1sqlite",
		Symbols:   []string{"L1ResearchWatch"},
		Reason:    "port types written in concrete l1sqlite types; R-5d will extract business types",
		RemovedBy: "R-5d",
	},
	{
		Rule: "L5",
		From: "internal/application/sourcefetcher/api_plan.go",
		To:   "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/conversation/l1sqlite",
		Symbols: []string{
			"L1SourceKindGitHub",
			"L1SourceKindHuggingFace",
			"L1SourceKindMediaWiki",
			"L1SourceRegistryEntry",
		},
		Reason:    "port types written in concrete l1sqlite types; R-5d will extract business types",
		RemovedBy: "R-5d",
	},
	{
		Rule: "L5",
		From: "internal/application/sourcefetcher/registry_sweeper.go",
		To:   "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/conversation/l1sqlite",
		Symbols: []string{
			"L1KnowledgeItem",
			"L1NewsArticleFetch",
			"L1NewsArticleFetchCompletion",
			"L1NewsArticleFetchStatusReady",
			"L1NewsItem",
			"L1SourceFetchPayload",
			"L1SourceFetchStatusError",
			"L1SourceFetchStatusOK",
			"L1SourceKindAtom",
			"L1SourceKindPyPI",
			"L1SourceKindRSS",
			"L1SourceKindWebGather",
			"L1SourceRegistryEntry",
			"L1StagingItem",
			"L1StagingValidationPolicy",
			"L1StagingValidationResult",
			"PublicAcquisitionLeaseStore",
		},
		Reason:    "port types written in concrete l1sqlite types; R-5d will extract business types",
		RemovedBy: "R-5d",
	},
	{
		Rule:      "L5",
		From:      "internal/application/webgather/fetch_cache.go",
		To:        "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/conversation/l1sqlite",
		Symbols:   []string{"L1WebGatherFetchCacheEntry", "L1WebGatherRateState"},
		Reason:    "port types written in concrete l1sqlite types; R-5d will extract business types",
		RemovedBy: "R-5d",
	},
	{
		Rule:      "L5",
		From:      "internal/application/webgather/search_cache.go",
		To:        "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/conversation/l1sqlite",
		Symbols:   []string{"L1SearchCacheEntry"},
		Reason:    "port types written in concrete l1sqlite types; R-5d will extract business types",
		RemovedBy: "R-5d",
	},
	{
		Rule:      "L5",
		From:      "internal/application/webgather/staging_writer.go",
		To:        "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/conversation/l1sqlite",
		Symbols:   []string{"L1StagingItem", "L1StagingKindExternalFetch", "L1StagingStatusPending"},
		Reason:    "port types written in concrete l1sqlite types; R-5d will extract business types",
		RemovedBy: "R-5d",
	},

	// L5: application → infrastructure (transport)
	{
		Rule:      "L5",
		From:      "internal/application/orchestrator/distributed_orchestrator.go",
		To:        "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/transport",
		Symbols:   []string{"MessageRouter"},
		Reason:    "infrastructure port; R-5b will extract port interface",
		RemovedBy: "R-5b",
	},
	{
		Rule:      "L5",
		From:      "internal/application/orchestrator/distributed_orchestrator_coder_selection.go",
		To:        "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/transport",
		Symbols:   []string{"MessageRouter"},
		Reason:    "infrastructure port; R-5b will extract port interface",
		RemovedBy: "R-5b",
	},
	{
		Rule:      "L5",
		From:      "internal/application/orchestrator/distributed_orchestrator_constructor.go",
		To:        "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/transport",
		Symbols:   []string{"MessageRouter"},
		Reason:    "infrastructure port; R-5b will extract port interface",
		RemovedBy: "R-5b",
	},
	{
		Rule:      "L5",
		From:      "internal/application/orchestrator/distributed_orchestrator_transport.go",
		To:        "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/transport",
		Symbols:   []string{"MessageRouter"},
		Reason:    "infrastructure port; R-5b will extract port interface",
		RemovedBy: "R-5b",
	},

	// L5: application → infrastructure (other)
	{
		Rule:      "L5",
		From:      "internal/application/llmops/capability_service.go",
		To:        "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/llmfit",
		Symbols:   []string{"CapabilityProvider", "ModelFitQuery"},
		Reason:    "sole exception of application depending on concrete LLM provider; R-5c will extract port",
		RemovedBy: "R-5c",
	},
	{
		Rule:      "L5",
		From:      "internal/application/sourcefetcher/registry_sweeper.go",
		To:        "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/webgather",
		Symbols:   []string{"NewBasicExtractor", "NewHTTPFetcher"},
		Reason:    "infrastructure implementation; exception until port is extracted",
		RemovedBy: "individual",
	},
	{
		Rule:      "L5",
		From:      "internal/application/service/worker_execution_observation.go",
		To:        "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/security",
		Symbols:   []string{"NewSandboxGuard"},
		Reason:    "security infrastructure; exception until port is extracted",
		RemovedBy: "individual",
	},

	// L5: application → infrastructure (taskmanagertest - test support)
	{
		Rule:      "L5",
		From:      "internal/application/taskmanager/taskmanagertest/closure.go",
		To:        "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/action",
		Symbols:   []string{"NewJSONLStore"},
		Reason:    "test support package over small store",
		RemovedBy: "permanent:test-support",
	},
	{
		Rule:      "L5",
		From:      "internal/application/taskmanager/taskmanagertest/closure.go",
		To:        "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/task",
		Symbols:   []string{"NewJSONLStore"},
		Reason:    "test support package over small store",
		RemovedBy: "permanent:test-support",
	},
	{
		Rule:      "L5",
		From:      "internal/application/taskmanager/taskmanagertest/closure.go",
		To:        "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/transport",
		Symbols:   []string{"NewJSONLStore"},
		Reason:    "test support package over small store",
		RemovedBy: "permanent:test-support",
	},
	{
		Rule:      "L5",
		From:      "internal/application/taskmanager/taskmanagertest/saturated.go",
		To:        "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/task",
		Symbols:   []string{"NewJSONLStore"},
		Reason:    "test support package over small store",
		RemovedBy: "permanent:test-support",
	},

	// L6: infrastructure → adapter
	{
		Rule:      "L6",
		From:      "internal/infrastructure/capability/detector.go",
		To:        "github.com/Nyukimin/RenCrow_CORE/internal/adapter/config",
		Symbols:   []string{"Config"},
		Reason:    "config type; R-5e will define value object",
		RemovedBy: "R-5e",
	},
	{
		Rule:      "L6",
		From:      "internal/infrastructure/routing/classifierlab/legacy_baseline.go",
		To:        "github.com/Nyukimin/RenCrow_CORE/internal/adapter/config",
		Symbols:   []string{"Config", "LoadConfig"},
		Reason:    "config loading; R-5e will define value object",
		RemovedBy: "R-5e",
	},
	{
		Rule:      "L6",
		From:      "internal/infrastructure/transport/factory.go",
		To:        "github.com/Nyukimin/RenCrow_CORE/internal/adapter/config",
		Symbols:   []string{"DistributedConfig"},
		Reason:    "config type; R-5e will define value object",
		RemovedBy: "R-5e",
	},
}

func repositoryRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot resolve repository root")
	}
	return filepath.Dir(filepath.Dir(filepath.Dir(file)))
}

func goSourceFiles(root string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			switch entry.Name() {
			case ".git", "Tmp", "tmp", "node_modules", "data", "bin", "vendor":
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, "_test.go") {
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			files = append(files, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return files, nil
}

type violation struct {
	Rule    string
	From    string
	To      string
	Symbols []string
}

func classifyLayer(importPath string) string {
	if !strings.HasPrefix(importPath, internalImportPrefix) {
		return ""
	}
	suffix := strings.TrimPrefix(importPath, internalImportPrefix)
	parts := strings.Split(suffix, "/")
	if len(parts) == 0 {
		return ""
	}
	switch parts[0] {
	case "domain":
		return "domain"
	case "application":
		return "application"
	case "infrastructure":
		return "infrastructure"
	case "adapter":
		return "adapter"
	}
	return "other"
}

func isExternalRepo(importPath string) bool {
	if !strings.HasPrefix(importPath, externalRepoPrefix) {
		return false
	}
	return !strings.HasPrefix(importPath, coreRepoPrefix)
}

func fileLayer(relPath string) string {
	if strings.HasPrefix(relPath, "internal/domain/") {
		return "domain"
	}
	if strings.HasPrefix(relPath, "internal/application/") {
		return "application"
	}
	if strings.HasPrefix(relPath, "internal/infrastructure/") {
		return "infrastructure"
	}
	if strings.HasPrefix(relPath, "internal/adapter/") {
		return "adapter"
	}
	if strings.HasPrefix(relPath, "cmd/") {
		return "cmd"
	}
	return "other"
}

func checkViolation(fromPath, fromLayer string, importPath string) (string, bool) {
	toLayer := classifyLayer(importPath)
	switch fromLayer {
	case "domain":
		if isExternalRepo(importPath) {
			return "L2", true
		}
		if toLayer == "application" || toLayer == "adapter" || toLayer == "infrastructure" {
			return "L1", true
		}
		if strings.HasPrefix(importPath, internalImportPrefix) && toLayer == "other" {
			return "L3", true
		}
	case "application":
		if toLayer == "adapter" {
			return "L4", true
		}
		if toLayer == "infrastructure" {
			return "L5", true
		}
		if strings.HasPrefix(importPath, internalImportPrefix+"cmd/") {
			return "L4", true
		}
	case "infrastructure":
		if toLayer == "adapter" {
			return "L6", true
		}
		if strings.HasPrefix(importPath, internalImportPrefix+"cmd/") {
			return "L6", true
		}
	case "adapter":
		if strings.HasPrefix(importPath, internalImportPrefix+"cmd/") {
			return "L7", true
		}
	}
	return "", false
}

func extractSymbols(file *ast.File, importPath string) []string {
	alias := ""
	for _, spec := range file.Imports {
		path, err := strconv.Unquote(spec.Path.Value)
		if err != nil || path != importPath {
			continue
		}
		if spec.Name != nil {
			alias = spec.Name.Name
		} else {
			parts := strings.Split(path, "/")
			alias = parts[len(parts)-1]
		}
		break
	}
	if alias == "" || alias == "_" {
		return nil
	}

	var symbols []string
	seen := make(map[string]bool)
	ast.Inspect(file, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		ident, ok := sel.X.(*ast.Ident)
		if !ok || ident.Name != alias {
			return true
		}
		if ident.Obj != nil {
			return true
		}
		name := sel.Sel.Name
		if !seen[name] {
			seen[name] = true
			symbols = append(symbols, name)
		}
		return true
	})
	sort.Strings(symbols)
	return symbols
}

func TestLayeringRulesDetectViolations(t *testing.T) {
	root := repositoryRoot(t)
	exceptionsMap := make(map[string]layeringException)
	for _, e := range layeringExceptions {
		key := e.Rule + "|" + e.From + "|" + e.To
		if _, exists := exceptionsMap[key]; exists {
			t.Fatalf("duplicate exception key: %s", key)
		}
		if e.Reason == "" {
			t.Fatalf("exception %s has empty Reason", key)
		}
		if e.RemovedBy == "" {
			t.Fatalf("exception %s has empty RemovedBy", key)
		}
		exceptionsMap[key] = e
	}

	observed, err := scanLayering(root)
	if err != nil {
		t.Fatal(err)
	}
	violations, stale := diffLayering(observed, layeringExceptions)
	if len(violations) > 0 {
		sort.Strings(violations)
		t.Fatalf("new layering violations detected:\n  %s", strings.Join(violations, "\n  "))
	}
	if len(stale) > 0 {
		sort.Strings(stale)
		t.Fatalf("stale exceptions (import or symbol no longer referenced); remove them:\n  %s", strings.Join(stale, "\n  "))
	}
}

type observedDep struct {
	Rule    string
	From    string
	To      string
	Symbols []string
}

func scanLayering(root string) ([]observedDep, error) {
	var observed []observedDep
	files, err := goSourceFiles(root)
	if err != nil {
		return nil, err
	}
	for _, relPath := range files {
		fromLayer := fileLayer(relPath)
		if fromLayer == "other" || fromLayer == "cmd" {
			continue
		}
		absPath := filepath.Join(root, filepath.FromSlash(relPath))
		file, err := parser.ParseFile(token.NewFileSet(), absPath, nil, 0)
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", relPath, err)
		}
		for _, spec := range file.Imports {
			importPath, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				continue
			}
			rule, isViolation := checkViolation(relPath, fromLayer, importPath)
			if !isViolation {
				continue
			}
			observed = append(observed, observedDep{
				Rule:    rule,
				From:    relPath,
				To:      importPath,
				Symbols: extractSymbols(file, importPath),
			})
		}
	}
	return observed, nil
}

func exceptionKey(rule, from, to string) string {
	return rule + "|" + from + "|" + to
}

func diffLayering(observed []observedDep, exceptions []layeringException) (violations, stale []string) {
	exceptionsMap := map[string]layeringException{}
	for _, e := range exceptions {
		exceptionsMap[exceptionKey(e.Rule, e.From, e.To)] = e
	}
	seen := map[string]map[string]bool{}
	for _, dep := range observed {
		key := exceptionKey(dep.Rule, dep.From, dep.To)
		set := map[string]bool{}
		for _, sym := range dep.Symbols {
			set[sym] = true
		}
		seen[key] = set
		exc, ok := exceptionsMap[key]
		if !ok {
			violations = append(violations, key+" (new violation)")
			continue
		}
		for _, sym := range dep.Symbols {
			if !containsSymbol(exc.Symbols, sym) {
				violations = append(violations, key+":"+sym+" (new symbol)")
			}
		}
	}
	for _, e := range exceptions {
		key := exceptionKey(e.Rule, e.From, e.To)
		set, ok := seen[key]
		if !ok {
			stale = append(stale, key+" (import no longer referenced)")
			continue
		}
		for _, sym := range e.Symbols {
			if !set[sym] {
				stale = append(stale, key+":"+sym+" (symbol no longer referenced)")
			}
		}
	}
	return violations, stale
}

func containsSymbol(symbols []string, want string) bool {
	for _, sym := range symbols {
		if sym == want {
			return true
		}
	}
	return false
}

func TestLayeringExceptionsHaveValidMetadata(t *testing.T) {
	root := repositoryRoot(t)
	for _, e := range layeringExceptions {
		absPath := filepath.Join(root, filepath.FromSlash(e.From))
		if _, err := os.Stat(absPath); os.IsNotExist(err) {
			t.Errorf("exception From file does not exist: %s", e.From)
		}
		if e.Reason == "" {
			t.Errorf("exception %s|%s has empty Reason", e.From, e.To)
		}
		if e.RemovedBy == "" {
			t.Errorf("exception %s|%s has empty RemovedBy", e.From, e.To)
		}
		if len(e.Symbols) == 0 {
			t.Errorf("exception %s|%s has no Symbols", e.From, e.To)
		}
	}
}

func TestLayeringDetectorSelfTest(t *testing.T) {
	cases := []struct {
		name       string
		fromPath   string
		fromLayer  string
		importPath string
		wantRule   string
		wantViol   bool
	}{
		{"domain to application", "internal/domain/x/y.go", "domain", internalImportPrefix + "application/z", "L1", true},
		{"domain to adapter", "internal/domain/x/y.go", "domain", internalImportPrefix + "adapter/z", "L1", true},
		{"domain to infrastructure", "internal/domain/x/y.go", "domain", internalImportPrefix + "infrastructure/z", "L1", true},
		{"domain to external repo", "internal/domain/x/y.go", "domain", "github.com/Nyukimin/RenCrow_Tools/pkg", "L2", true},
		{"domain to turntiming", "internal/domain/x/y.go", "domain", "github.com/Nyukimin/RenCrow_CORE/internal/turntiming", "L3", true},
		{"domain to domain", "internal/domain/x/y.go", "domain", internalImportPrefix + "domain/other", "", false},
		{"application to adapter", "internal/application/x/y.go", "application", internalImportPrefix + "adapter/z", "L4", true},
		{"application to infrastructure", "internal/application/x/y.go", "application", internalImportPrefix + "infrastructure/z", "L5", true},
		{"application to domain", "internal/application/x/y.go", "application", internalImportPrefix + "domain/z", "", false},
		{"infrastructure to adapter", "internal/infrastructure/x/y.go", "infrastructure", internalImportPrefix + "adapter/z", "L6", true},
		{"infrastructure to domain", "internal/infrastructure/x/y.go", "infrastructure", internalImportPrefix + "domain/z", "", false},
		{"adapter to cmd", "internal/adapter/x/y.go", "adapter", internalImportPrefix + "cmd/z", "L7", true},
		{"adapter to domain", "internal/adapter/x/y.go", "adapter", internalImportPrefix + "domain/z", "", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rule, isViol := checkViolation(tc.fromPath, tc.fromLayer, tc.importPath)
			if isViol != tc.wantViol {
				t.Errorf("got violation=%v, want %v", isViol, tc.wantViol)
			}
			if rule != tc.wantRule {
				t.Errorf("got rule=%q, want %q", rule, tc.wantRule)
			}
		})
	}
}

func TestLayeringSymbolDiffDetectsNewAndStaleSymbols(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "internal", "domain", "x")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	source := `package x
import app "github.com/Nyukimin/RenCrow_CORE/internal/application/z"
func f() { _ = app.Foo }
`
	if err := os.WriteFile(filepath.Join(dir, "a.go"), []byte(source), 0o644); err != nil {
		t.Fatal(err)
	}
	observed, err := scanLayering(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(observed) != 1 || observed[0].Rule != "L1" || len(observed[0].Symbols) != 1 || observed[0].Symbols[0] != "Foo" {
		t.Fatalf("scan = %+v", observed)
	}
	base := []layeringException{{
		Rule:      "L1",
		From:      "internal/domain/x/a.go",
		To:        "github.com/Nyukimin/RenCrow_CORE/internal/application/z",
		Symbols:   []string{"Foo"},
		Reason:    "fixture",
		RemovedBy: "test",
	}}
	violations, stale := diffLayering(observed, base)
	if len(violations) != 0 || len(stale) != 0 {
		t.Fatalf("exact exception should pass, violations=%v stale=%v", violations, stale)
	}

	withExtra := append([]layeringException(nil), base...)
	withExtra[0].Symbols = []string{"Bar"}
	violations, stale = diffLayering(observed, withExtra)
	if !containsSymbol(violations, exceptionKey("L1", "internal/domain/x/a.go", "github.com/Nyukimin/RenCrow_CORE/internal/application/z")+":Foo (new symbol)") {
		t.Fatalf("new symbol not detected: %v", violations)
	}
	if !containsSymbol(stale, exceptionKey("L1", "internal/domain/x/a.go", "github.com/Nyukimin/RenCrow_CORE/internal/application/z")+":Bar (symbol no longer referenced)") {
		t.Fatalf("stale symbol not detected: %v", stale)
	}

	violations, stale = diffLayering(observed, nil)
	if len(violations) != 1 || !strings.Contains(violations[0], "(new violation)") {
		t.Fatalf("missing exception should be a new violation, got %v", violations)
	}
	violations, stale = diffLayering(nil, base)
	if len(stale) != 1 || !strings.Contains(stale[0], "(import no longer referenced)") {
		t.Fatalf("unused exception should be stale, got %v", stale)
	}
}
