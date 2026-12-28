package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Nyukimin/RenCrow_CORE/internal/application/heartbeat"
	knowledgeapp "github.com/Nyukimin/RenCrow_CORE/internal/application/knowledge"
	domainexecution "github.com/Nyukimin/RenCrow_CORE/internal/domain/execution"
	"github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/conversation/l1sqlite"
)

const (
	xBookmarkReportMaxBytes = 1024 * 1024
	xBookmarkCursorMaxBytes = 32 * 1024 * 1024
	xBookmarkCursorName     = "known_ids.json"
	xBookmarkPendingPrefix  = "pending_"
)

type xBookmarkOwnerStore interface {
	knowledgeapp.StagingStore
	FindStagingItemByNamespaceEventID(context.Context, string, string) (l1sqlite.L1StagingItem, bool, error)
}

type xBookmarkCollectionProcess interface {
	Collect(ctx context.Context, outputDir string) error
}

type xBookmarkHeartbeatRunner struct {
	process    xBookmarkCollectionProcess
	store      xBookmarkOwnerStore
	outputRoot string
	summarizer *knowledgeapp.ExternalLinkSummarizer
}

type xBookmarkCLIProcess struct {
	command    string
	maxScrolls int
}

func newXBookmarkHeartbeatRunner(process xBookmarkCollectionProcess, store xBookmarkOwnerStore, outputRoot string, summarizers ...*knowledgeapp.ExternalLinkSummarizer) heartbeat.XBookmarkCollector {
	runner := &xBookmarkHeartbeatRunner{process: process, store: store, outputRoot: outputRoot}
	if len(summarizers) > 0 {
		runner.summarizer = summarizers[0]
	}
	return runner
}

func newXBookmarkCLIProcess(command string, maxScrolls int) xBookmarkCollectionProcess {
	return &xBookmarkCLIProcess{command: strings.TrimSpace(command), maxScrolls: maxScrolls}
}

func (p *xBookmarkCLIProcess) Collect(ctx context.Context, outputDir string) error {
	cmd := exec.CommandContext(ctx, p.command, xBookmarkCLIArgs(outputDir, p.maxScrolls)...)
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("x bookmark CLI failed: %w", err)
	}
	return nil
}

type xBookmarkCLIReport struct {
	Status                 string `json:"status"`
	CollectedCount         int    `json:"collected_count"`
	ExternalFetchSucceeded int    `json:"external_fetch_succeeded"`
}

// SupportsCheckpointYield declares the completed pending export and
// readback-verified staging records as safe continuation boundaries. A browser
// export or external summary already in progress is never canceled by yield.
func (r *xBookmarkHeartbeatRunner) SupportsCheckpointYield() bool {
	return r != nil && r.process != nil && r.store != nil
}

func (r *xBookmarkHeartbeatRunner) Collect(ctx context.Context) (heartbeat.XBookmarkCollectionReport, error) {
	if err := domainexecution.CheckpointYield(ctx); err != nil {
		return heartbeat.XBookmarkCollectionReport{}, err
	}
	if r == nil || r.process == nil {
		return heartbeat.XBookmarkCollectionReport{}, fmt.Errorf("x bookmark collection process is required")
	}
	if r.store == nil {
		return heartbeat.XBookmarkCollectionReport{}, fmt.Errorf("knowledge staging store is required")
	}
	if strings.TrimSpace(r.outputRoot) == "" || !filepath.IsAbs(r.outputRoot) {
		return heartbeat.XBookmarkCollectionReport{}, fmt.Errorf("x bookmark output root must be an absolute path")
	}
	if err := os.MkdirAll(r.outputRoot, 0o700); err != nil {
		return heartbeat.XBookmarkCollectionReport{}, fmt.Errorf("create x bookmark output root: %w", err)
	}
	// The heartbeat already serializes runs. A completed pending export is replayed
	// before launching the browser, including after a CORE process restart.
	outputDir, err := findPendingXBookmarkRun(r.outputRoot)
	if err != nil {
		return heartbeat.XBookmarkCollectionReport{}, err
	}
	if outputDir == "" {
		outputDir, err = os.MkdirTemp(r.outputRoot, xBookmarkPendingPrefix)
		if err != nil {
			return heartbeat.XBookmarkCollectionReport{}, fmt.Errorf("create x bookmark run directory: %w", err)
		}
		liveCursor := filepath.Join(r.outputRoot, xBookmarkCursorName)
		if cursor, err := readXBookmarkCursor(liveCursor); err == nil {
			if err := os.WriteFile(filepath.Join(outputDir, xBookmarkCursorName), cursor, 0o600); err != nil {
				return heartbeat.XBookmarkCollectionReport{}, fmt.Errorf("seed x bookmark run cursor: %w", err)
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return heartbeat.XBookmarkCollectionReport{}, fmt.Errorf("read committed x bookmark cursor: %w", err)
		}
		if err := r.process.Collect(ctx, outputDir); err != nil {
			return heartbeat.XBookmarkCollectionReport{}, err
		}
	}
	// A completed export stays in the pending directory, with the live cursor
	// untouched, if a higher-class request arrived during collection.
	if err := domainexecution.CheckpointYield(ctx); err != nil {
		return heartbeat.XBookmarkCollectionReport{}, err
	}
	return r.importPendingRun(ctx, outputDir)
}

func findPendingXBookmarkRun(root string) (string, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return "", fmt.Errorf("read x bookmark run directory: %w", err)
	}
	var pending string
	for _, ent := range entries {
		if !ent.IsDir() || !strings.HasPrefix(ent.Name(), xBookmarkPendingPrefix) {
			continue
		}
		dir := filepath.Join(root, ent.Name())
		if _, err := os.Lstat(filepath.Join(dir, "report.json")); errors.Is(err, os.ErrNotExist) {
			// A collector may have stopped after writing its private cursor. Without
			// its completion report the cursor is not authoritative; keep the files
			// for diagnosis and retry from the last committed cursor.
			if err := archiveXBookmarkRun(dir, "incomplete_"); err != nil {
				return "", err
			}
			continue
		} else if err != nil {
			return "", fmt.Errorf("inspect pending x bookmark report: %w", err)
		}
		if pending != "" {
			return "", fmt.Errorf("multiple completed pending x bookmark runs; expected one writer per output root")
		}
		pending = dir
	}
	return pending, nil
}

func (r *xBookmarkHeartbeatRunner) importPendingRun(ctx context.Context, outputDir string) (heartbeat.XBookmarkCollectionReport, error) {
	report, err := readXBookmarkCLIReport(filepath.Join(outputDir, "report.json"))
	if err != nil {
		return heartbeat.XBookmarkCollectionReport{}, err
	}
	if report.Status != "completed" {
		return heartbeat.XBookmarkCollectionReport{}, fmt.Errorf("x bookmark report status is not completed")
	}
	cursor, err := readXBookmarkCursor(filepath.Join(outputDir, xBookmarkCursorName))
	if err != nil {
		return heartbeat.XBookmarkCollectionReport{}, fmt.Errorf("read completed x bookmark run cursor: %w", err)
	}
	corePath := filepath.Join(outputDir, "rencrow_core.jsonl")
	coreFile, err := os.Open(corePath)
	if err != nil {
		return heartbeat.XBookmarkCollectionReport{}, fmt.Errorf("open x bookmark CORE artifact: %w", err)
	}
	result, err := knowledgeapp.ImportKnowledgeCoreJSONL(ctx, r.store, coreFile, knowledgeapp.ImportOptions{
		LinkSummarizer: r.summarizer, PreserveExisting: true, CheckpointYield: domainexecution.CheckpointYield,
	})
	closeErr := coreFile.Close()
	yielded := errors.Is(err, domainexecution.ErrCheckpointYield)
	if yielded && closeErr != nil {
		return heartbeat.XBookmarkCollectionReport{}, fmt.Errorf("close yielded x bookmark artifact: %w", closeErr)
	}
	if err == nil {
		err = closeErr
	}
	if err != nil && !yielded {
		return heartbeat.XBookmarkCollectionReport{}, fmt.Errorf("import x bookmark CORE artifact: %w", err)
	}
	if (!yielded && result.Imported != report.CollectedCount) || result.Imported > report.CollectedCount {
		return heartbeat.XBookmarkCollectionReport{}, fmt.Errorf("x bookmark report count does not match imported records")
	}
	seen := make(map[string]bool, len(result.Items))
	for _, item := range result.Items {
		key := item.Domain + ":" + item.EventID
		stored, found, err := r.store.FindStagingItemByNamespaceEventID(ctx, "kb:"+item.Domain, item.EventID)
		if err != nil {
			return heartbeat.XBookmarkCollectionReport{}, fmt.Errorf("read back imported x bookmark: %w", err)
		}
		if !found || stored.ID != item.StagingID || stored.SourceID != "x:bookmarks_browser" ||
			item.RawHash == "" || stored.RawHash != item.RawHash || stored.SourceURL != item.SourceURL || seen[key] {
			return heartbeat.XBookmarkCollectionReport{}, fmt.Errorf("imported x bookmark identity could not be verified")
		}
		seen[key] = true
	}
	if err := ctx.Err(); err != nil {
		return heartbeat.XBookmarkCollectionReport{}, err
	}
	outcome := heartbeat.XBookmarkCollectionReport{
		Collected: report.CollectedCount, Imported: result.Imported,
		ExternalFetched: report.ExternalFetchSucceeded, Summarized: result.LinkSummaries.Ready,
		SummaryBlocked: result.LinkSummaries.Blocked, SummaryFailed: result.LinkSummaries.Failed,
		SummaryReused: result.LinkSummaries.Reused,
	}
	if yielded {
		// All completed items passed exact readback above. Do NOT commit the
		// export cursor/archive or regenerate the browser export on resume.
		return outcome, domainexecution.ErrCheckpointYield
	}
	if err := commitXBookmarkCursor(r.outputRoot, cursor); err != nil {
		return heartbeat.XBookmarkCollectionReport{}, err
	}
	if err := archiveXBookmarkRun(outputDir, "run_"); err != nil {
		return heartbeat.XBookmarkCollectionReport{}, err
	}
	return outcome, nil
}

func archiveXBookmarkRun(dir, prefix string) error {
	name := strings.TrimPrefix(filepath.Base(dir), xBookmarkPendingPrefix)
	if err := os.Rename(dir, filepath.Join(filepath.Dir(dir), prefix+name)); err != nil {
		return fmt.Errorf("archive x bookmark run: %w", err)
	}
	return nil
}

func readXBookmarkCursor(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > xBookmarkCursorMaxBytes {
		return nil, fmt.Errorf("x bookmark cursor is not a bounded regular file")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, xBookmarkCursorMaxBytes+1))
	if err != nil {
		return nil, err
	}
	var cursor struct {
		KnownIDs []string `json:"known_ids"`
	}
	if len(data) > xBookmarkCursorMaxBytes || json.Unmarshal(data, &cursor) != nil || cursor.KnownIDs == nil {
		return nil, fmt.Errorf("invalid x bookmark cursor")
	}
	for _, id := range cursor.KnownIDs {
		if id == "" || strings.IndexFunc(id, func(r rune) bool { return r < '0' || r > '9' }) >= 0 {
			return nil, fmt.Errorf("invalid ID in x bookmark cursor")
		}
	}
	return data, nil
}

func commitXBookmarkCursor(root string, data []byte) error {
	f, err := os.CreateTemp(root, ".known_ids_")
	if err != nil {
		return fmt.Errorf("create x bookmark cursor: %w", err)
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err = errors.Join(err, closeErr); err == nil {
		err = os.Rename(f.Name(), filepath.Join(root, xBookmarkCursorName))
	}
	if err != nil {
		return fmt.Errorf("publish x bookmark cursor: %w", err)
	}
	return nil
}

func readXBookmarkCLIReport(path string) (xBookmarkCLIReport, error) {
	f, err := os.Open(path)
	if err != nil {
		return xBookmarkCLIReport{}, fmt.Errorf("open x bookmark report: %w", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return xBookmarkCLIReport{}, fmt.Errorf("stat x bookmark report: %w", err)
	}
	if info.Size() > xBookmarkReportMaxBytes {
		return xBookmarkCLIReport{}, fmt.Errorf("x bookmark report exceeds size limit")
	}
	decoder := json.NewDecoder(io.LimitReader(f, xBookmarkReportMaxBytes))
	var report xBookmarkCLIReport
	if err := decoder.Decode(&report); err != nil {
		return xBookmarkCLIReport{}, fmt.Errorf("decode x bookmark report: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return xBookmarkCLIReport{}, fmt.Errorf("x bookmark report must contain one JSON object")
	}
	if report.CollectedCount < 0 || report.ExternalFetchSucceeded < 0 {
		return xBookmarkCLIReport{}, fmt.Errorf("x bookmark report contains negative counts")
	}
	return report, nil
}

func xBookmarkCLIArgs(outputDir string, maxScrolls int) []string {
	return []string{
		"--headless",
		"--output-dir", outputDir,
		"--state-file", filepath.Join(outputDir, xBookmarkCursorName),
		"--max-scrolls", strconv.Itoa(maxScrolls),
	}
}
