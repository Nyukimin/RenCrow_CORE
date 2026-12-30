package scheduler

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	domainscheduler "github.com/Nyukimin/RenCrow_CORE/internal/domain/scheduler"
	"github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/jsonlutil"
)

const historicalCorrectionReason = "canonical_taskmeeting_partial"
const historicalCorrectionScanLimit = 64 << 20 // explicit single-run maintenance bound
const historicalCorrectionReceiptLimit = 16 << 10

var ErrHistoricalCorrectionConflict = errors.New("historical scheduler correction evidence conflicts")

func historicalHash(raw []byte) string { h := sha256.Sum256(raw); return hex.EncodeToString(h[:]) }
func validHistoricalHash(s string) bool {
	d, e := hex.DecodeString(s)
	return e == nil && len(d) == 32 && s == strings.ToLower(s)
}
func historicalCorrectionValid(c domainscheduler.HistoricalRunCorrection) bool {
	return c.RunID.Validate() == nil && c.ScheduleID.Validate() == nil && c.OccurrenceKey != "" &&
		validHistoricalHash(c.OriginalSHA256) && c.OriginalStatus == "completed" && c.EffectiveStatus == "failed" && c.Reason == historicalCorrectionReason &&
		c.MinutesArtifactID.Validate() == nil && validHistoricalHash(c.MinutesTranscriptSHA256) && c.PartialEvidenceID.Validate() == nil &&
		c.PartialMinutesEvidenceID.Validate() == nil && c.OwnerUserID != "" && c.OwnerUserID == strings.TrimSpace(c.OwnerUserID) &&
		!c.DeadlineAt.IsZero() && !c.TerminalAt.Before(c.DeadlineAt) && !c.RecordedAt.Before(c.TerminalAt)
}
func sourceMatchesHistoricalCorrection(log domainscheduler.RunLog, raw []byte, c domainscheduler.HistoricalRunCorrection) bool {
	canonical, err := json.Marshal(log)
	return err == nil && bytes.Equal(raw, canonical) && historicalHash(raw) == c.OriginalSHA256 && log.HistoricalCorrection == nil &&
		log.RunID == c.RunID && log.ScheduleID == c.ScheduleID && log.OccurrenceKey == c.OccurrenceKey && log.TaskID.IsZero() &&
		log.Trigger == "due" && log.Status == "completed" && log.Summary == "task meeting checkpoint processed" && log.Error == "" &&
		!log.CompletedAt.IsZero() && !log.CompletedAt.Before(c.TerminalAt) && !log.StartedAt.After(log.CompletedAt)
}
func (s *JSONLStore) correctionRoot() string {
	return filepath.Join(filepath.Dir(s.runPath), "scheduler_run_corrections")
}
func readHistoricalCorrection(dir, id string) (domainscheduler.HistoricalRunCorrection, bool, error) {
	var c domainscheduler.HistoricalRunCorrection
	path := filepath.Join(dir, id+".json")
	st, e := os.Lstat(path)
	if errors.Is(e, os.ErrNotExist) {
		return c, false, nil
	}
	if e != nil {
		return c, false, e
	}
	if !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 || st.Size() > historicalCorrectionReceiptLimit {
		return c, false, ErrHistoricalCorrectionConflict
	}
	f, e := os.Open(path)
	if e != nil {
		return c, false, e
	}
	defer f.Close()
	st2, e := f.Stat()
	if e != nil || !os.SameFile(st, st2) {
		return c, false, ErrHistoricalCorrectionConflict
	}
	b, e := io.ReadAll(io.LimitReader(f, historicalCorrectionReceiptLimit+1))
	if e != nil {
		return c, false, e
	}
	if len(b) > historicalCorrectionReceiptLimit || json.Unmarshal(b, &c) != nil || !historicalCorrectionValid(c) || string(c.RunID) != id {
		return c, false, ErrHistoricalCorrectionConflict
	}
	return c, true, nil
}
func validHistoricalCorrectionDir(dir string) (bool, error) {
	st, e := os.Lstat(dir)
	if errors.Is(e, os.ErrNotExist) {
		return false, nil
	}
	if e != nil {
		return false, e
	}
	if !st.IsDir() || st.Mode().Perm()&0077 != 0 {
		return false, ErrHistoricalCorrectionConflict
	}
	return true, nil
}
func syncHistoricalDir(dir string) error {
	f, e := os.Open(dir)
	if e != nil {
		return e
	}
	defer f.Close()
	return f.Sync()
}
func publishHistoricalCorrection(dir string, c domainscheduler.HistoricalRunCorrection) error {
	if e := os.Mkdir(dir, 0700); e != nil && !errors.Is(e, os.ErrExist) {
		return e
	}
	if ok, e := validHistoricalCorrectionDir(dir); e != nil || !ok {
		return ErrHistoricalCorrectionConflict
	}
	if e := syncHistoricalDir(filepath.Dir(dir)); e != nil {
		return e
	}
	b, e := json.Marshal(c)
	if e != nil {
		return e
	}
	if len(b) > historicalCorrectionReceiptLimit {
		return ErrHistoricalCorrectionConflict
	}
	f, e := os.CreateTemp(dir, ".pending-")
	if e != nil {
		return e
	}
	temp := f.Name()
	defer os.Remove(temp)
	if n, e := f.Write(b); e != nil || n != len(b) {
		_ = f.Close()
		if e != nil {
			return e
		}
		return io.ErrShortWrite
	}
	if e = f.Sync(); e != nil {
		_ = f.Close()
		return e
	}
	if e = f.Close(); e != nil {
		return e
	}
	// A published receipt is immutable. Link publishes the already-complete
	// inode without replacing a pre-existing receipt, then sync the directory.
	if e = os.Link(temp, filepath.Join(dir, string(c.RunID)+".json")); e != nil {
		return e
	}
	return syncHistoricalDir(dir)
}

// CorrectHistoricalDailyRun changes only the effective read projection. The
// application supplies a revalidated owner/terminal-artifact authorization
// callback; there is deliberately no generic scheduler mutation operation.
func (s *JSONLStore) CorrectHistoricalDailyRun(ctx context.Context, c domainscheduler.HistoricalRunCorrection, authorize func(context.Context, domainscheduler.HistoricalRunCorrection) error) (domainscheduler.HistoricalRunCorrection, error) {
	var result domainscheduler.HistoricalRunCorrection
	if s == nil || ctx == nil || authorize == nil || !historicalCorrectionValid(c) {
		return result, ErrHistoricalCorrectionConflict
	}
	if e := authorize(ctx, c); e != nil {
		return result, e
	}
	e := jsonlutil.WithPathAppendFence(s.runPath, func(path string) error {
		if e := ctx.Err(); e != nil {
			return e
		}
		st, e := os.Lstat(path)
		if e != nil {
			return e
		}
		if !st.Mode().IsRegular() || st.Size() > historicalCorrectionScanLimit {
			return ErrHistoricalCorrectionConflict
		}
		count := 0
		e = jsonlutil.Read(path, func(raw []byte) error {
			if e := ctx.Err(); e != nil {
				return e
			}
			var log domainscheduler.RunLog
			if e := json.Unmarshal(raw, &log); e != nil {
				return e
			}
			if log.RunID == c.RunID {
				count++
				if !sourceMatchesHistoricalCorrection(log, raw, c) {
					return ErrHistoricalCorrectionConflict
				}
			}
			return nil
		})
		if e != nil {
			return e
		}
		if count != 1 {
			return ErrHistoricalCorrectionConflict
		}
		if e = authorize(ctx, c); e != nil {
			return e
		}
		if ok, e := validHistoricalCorrectionDir(s.correctionRoot()); e != nil {
			return e
		} else if ok {
			existing, found, e := readHistoricalCorrection(s.correctionRoot(), string(c.RunID))
			if e != nil {
				return e
			}
			if found {
				expected := c
				expected.RecordedAt = existing.RecordedAt
				a, _ := json.Marshal(expected)
				b, _ := json.Marshal(existing)
				if !bytes.Equal(a, b) {
					return ErrHistoricalCorrectionConflict
				}
				if e := syncHistoricalDir(s.correctionRoot()); e != nil {
					return e
				}
				result = existing
				return nil
			}
		}
		if e := publishHistoricalCorrection(s.correctionRoot(), c); e != nil {
			return e
		}
		result = c
		return nil
	})
	return result, e
}
func (s *JSONLStore) projectHistoricalCorrections(ctx context.Context, logs []domainscheduler.RunLog) ([]domainscheduler.RunLog, error) {
	if ctx == nil {
		return nil, ErrHistoricalCorrectionConflict
	}
	ok, e := validHistoricalCorrectionDir(s.correctionRoot())
	if e != nil {
		return nil, e
	}
	if !ok {
		return logs, nil
	}
	for i, log := range logs {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		if log.RunID.Validate() != nil {
			return nil, ErrHistoricalCorrectionConflict
		}
		c, found, e := readHistoricalCorrection(s.correctionRoot(), string(log.RunID))
		if e != nil {
			return nil, e
		}
		if !found {
			continue
		}
		b, e := json.Marshal(log)
		if e != nil || !sourceMatchesHistoricalCorrection(log, b, c) {
			return nil, ErrHistoricalCorrectionConflict
		}
		log.Status = "failed"
		log.Error = "canonical task meeting outcome partial (historical correction)"
		log.HistoricalCorrection = &c
		logs[i] = log
	}
	return logs, nil
}
