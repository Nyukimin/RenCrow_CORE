package agentroutine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	modulecore "github.com/Nyukimin/RenCrow_CORE/modules/core"
)

type SystemJobCheckpointState string

const (
	SystemJobCheckpointBaseline  SystemJobCheckpointState = "baseline"
	SystemJobCheckpointPlanned   SystemJobCheckpointState = "planned"
	SystemJobCheckpointPrepared  SystemJobCheckpointState = "prepared"
	SystemJobCheckpointRunning   SystemJobCheckpointState = "running"
	SystemJobCheckpointSucceeded SystemJobCheckpointState = "succeeded"
	SystemJobCheckpointFailed    SystemJobCheckpointState = "failed"
	SystemJobCheckpointUnknown   SystemJobCheckpointState = "unknown"
)

// SystemJobCheckpoint is the bounded owner checkpoint for one actor and one
// allowlisted host job. Task and Run remain the canonical execution receipt.
type SystemJobCheckpoint struct {
	ActorID       string                   `json:"actor_id"`
	JobLabel      string                   `json:"job_label"`
	OccurrenceKey string                   `json:"occurrence_key"`
	State         SystemJobCheckpointState `json:"state"`
	TaskID        modulecore.TaskID        `json:"task_id,omitempty"`
	RunID         modulecore.RunID         `json:"run_id,omitempty"`
	Revision      int64                    `json:"revision"`
	UpdatedAt     time.Time                `json:"updated_at"`
}

func (s *Store) LoadSystemJobCheckpoint(ctx context.Context, actorID, jobLabel string) (SystemJobCheckpoint, bool, error) {
	if err := validateSystemJobCheckpointIdentity(actorID, jobLabel); err != nil {
		return SystemJobCheckpoint{}, false, err
	}
	if err := s.ensureOpen(); err != nil {
		return SystemJobCheckpoint{}, false, err
	}
	var revision int64
	var payload string
	err := s.db.QueryRowContext(ctx, `SELECT revision,payload FROM agent_routine_system_job WHERE actor_id=? AND job_label=?`, actorID, jobLabel).Scan(&revision, &payload)
	if errors.Is(err, sql.ErrNoRows) {
		return SystemJobCheckpoint{}, false, nil
	}
	if err != nil {
		return SystemJobCheckpoint{}, false, fmt.Errorf("load agent system job checkpoint: %w", err)
	}
	var checkpoint SystemJobCheckpoint
	if err := json.Unmarshal([]byte(payload), &checkpoint); err != nil {
		return SystemJobCheckpoint{}, false, fmt.Errorf("decode agent system job checkpoint: %w", err)
	}
	checkpoint.Revision = revision
	if checkpoint.ActorID != actorID || checkpoint.JobLabel != jobLabel || validateSystemJobCheckpoint(checkpoint) != nil {
		return SystemJobCheckpoint{}, false, fmt.Errorf("stored agent system job checkpoint is invalid: %w", ErrInvalid)
	}
	return checkpoint, true, nil
}

func (s *Store) SaveSystemJobCheckpoint(ctx context.Context, checkpoint SystemJobCheckpoint, expectedRevision int64) (SystemJobCheckpoint, error) {
	if expectedRevision < 0 || validateSystemJobCheckpoint(checkpoint) != nil {
		return SystemJobCheckpoint{}, fmt.Errorf("agent system job checkpoint is invalid: %w", ErrInvalid)
	}
	tx, err := s.begin(ctx)
	if err != nil {
		return SystemJobCheckpoint{}, err
	}
	defer tx.Rollback()
	current, found, err := loadSystemJobCheckpointTx(ctx, tx, checkpoint.ActorID, checkpoint.JobLabel)
	if err != nil {
		return SystemJobCheckpoint{}, err
	}
	if (!found && expectedRevision != 0) || (found && current.Revision != expectedRevision) {
		return SystemJobCheckpoint{}, ErrConflict
	}
	if found {
		if err := validateSystemJobCheckpointTransition(current, checkpoint); err != nil {
			return SystemJobCheckpoint{}, err
		}
	}
	checkpoint.Revision = expectedRevision + 1
	checkpoint.UpdatedAt = time.Now().UTC()
	payload, err := json.Marshal(checkpoint)
	if err != nil {
		return SystemJobCheckpoint{}, fmt.Errorf("encode agent system job checkpoint: %w", err)
	}
	if !found {
		result, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO agent_routine_system_job(actor_id,job_label,revision,payload) VALUES(?,?,?,?)`, checkpoint.ActorID, checkpoint.JobLabel, checkpoint.Revision, string(payload))
		if err != nil {
			return SystemJobCheckpoint{}, fmt.Errorf("insert agent system job checkpoint: %w", err)
		}
		rows, err := result.RowsAffected()
		if err != nil || rows != 1 {
			return SystemJobCheckpoint{}, ErrConflict
		}
	} else {
		result, err := tx.ExecContext(ctx, `UPDATE agent_routine_system_job SET revision=?,payload=? WHERE actor_id=? AND job_label=? AND revision=?`, checkpoint.Revision, string(payload), checkpoint.ActorID, checkpoint.JobLabel, expectedRevision)
		if err != nil {
			return SystemJobCheckpoint{}, fmt.Errorf("update agent system job checkpoint: %w", err)
		}
		rows, err := result.RowsAffected()
		if err != nil || rows != 1 {
			return SystemJobCheckpoint{}, ErrConflict
		}
	}
	if err := tx.Commit(); err != nil {
		return SystemJobCheckpoint{}, fmt.Errorf("commit agent system job checkpoint: %w", err)
	}
	return checkpoint, nil
}

func loadSystemJobCheckpointTx(ctx context.Context, tx *sql.Tx, actorID, jobLabel string) (SystemJobCheckpoint, bool, error) {
	var checkpoint SystemJobCheckpoint
	var payload string
	err := tx.QueryRowContext(ctx, `SELECT revision,payload FROM agent_routine_system_job WHERE actor_id=? AND job_label=?`, actorID, jobLabel).Scan(&checkpoint.Revision, &payload)
	if errors.Is(err, sql.ErrNoRows) {
		return SystemJobCheckpoint{}, false, nil
	}
	if err != nil {
		return SystemJobCheckpoint{}, false, fmt.Errorf("read agent system job checkpoint transaction: %w", err)
	}
	if err := json.Unmarshal([]byte(payload), &checkpoint); err != nil {
		return SystemJobCheckpoint{}, false, fmt.Errorf("decode agent system job checkpoint transaction: %w", err)
	}
	if checkpoint.ActorID != actorID || checkpoint.JobLabel != jobLabel || validateSystemJobCheckpoint(checkpoint) != nil {
		return SystemJobCheckpoint{}, false, fmt.Errorf("stored agent system job checkpoint is invalid: %w", ErrInvalid)
	}
	return checkpoint, true, nil
}

func validateSystemJobCheckpoint(checkpoint SystemJobCheckpoint) error {
	if err := validateSystemJobCheckpointIdentity(checkpoint.ActorID, checkpoint.JobLabel); err != nil {
		return err
	}
	if _, err := time.Parse(time.RFC3339Nano, checkpoint.OccurrenceKey); err != nil || checkpoint.OccurrenceKey != strings.TrimSpace(checkpoint.OccurrenceKey) {
		return fmt.Errorf("system job occurrence key is invalid: %w", ErrInvalid)
	}
	switch checkpoint.State {
	case SystemJobCheckpointBaseline:
		if checkpoint.TaskID != "" || checkpoint.RunID != "" {
			return fmt.Errorf("baseline system job checkpoint has Task or Run identity: %w", ErrInvalid)
		}
	case SystemJobCheckpointPlanned:
		if checkpoint.TaskID.Validate() != nil || checkpoint.RunID != "" {
			return fmt.Errorf("planned system job checkpoint requires a preallocated Task ID only: %w", ErrInvalid)
		}
	case SystemJobCheckpointPrepared, SystemJobCheckpointRunning, SystemJobCheckpointSucceeded, SystemJobCheckpointFailed, SystemJobCheckpointUnknown:
		if checkpoint.TaskID.Validate() != nil || checkpoint.RunID.Validate() != nil {
			return fmt.Errorf("started system job checkpoint lacks canonical Task or Run identity: %w", ErrInvalid)
		}
	default:
		return fmt.Errorf("system job checkpoint state is invalid: %w", ErrInvalid)
	}
	if checkpoint.Revision < 0 {
		return fmt.Errorf("system job checkpoint revision is invalid: %w", ErrInvalid)
	}
	return nil
}

func validateSystemJobCheckpointIdentity(actorID, jobLabel string) error {
	if err := validateActorID(actorID); err != nil {
		return err
	}
	if len(jobLabel) < len("com.rencrow.x") || len(jobLabel) > 256 || !strings.HasPrefix(jobLabel, "com.rencrow.") || strings.TrimSpace(jobLabel) != jobLabel {
		return fmt.Errorf("system job label is invalid: %w", ErrInvalid)
	}
	for _, r := range jobLabel {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || strings.ContainsRune(".-_", r) {
			continue
		}
		return fmt.Errorf("system job label is invalid: %w", ErrInvalid)
	}
	return nil
}

func validateSystemJobCheckpointTransition(current, next SystemJobCheckpoint) error {
	if next.OccurrenceKey < current.OccurrenceKey {
		return ErrConflict
	}
	if next.OccurrenceKey > current.OccurrenceKey {
		if current.State == SystemJobCheckpointPrepared || current.State == SystemJobCheckpointRunning {
			return ErrConflict
		}
		return nil
	}
	if current.TaskID != "" && next.TaskID != current.TaskID {
		return ErrConflict
	}
	if current.RunID != "" && next.RunID != "" && next.RunID != current.RunID && current.State != SystemJobCheckpointPrepared {
		return ErrConflict
	}
	allowed := map[SystemJobCheckpointState]map[SystemJobCheckpointState]struct{}{
		SystemJobCheckpointBaseline:  {SystemJobCheckpointBaseline: {}, SystemJobCheckpointPlanned: {}},
		SystemJobCheckpointPlanned:   {SystemJobCheckpointPlanned: {}, SystemJobCheckpointPrepared: {}},
		SystemJobCheckpointPrepared:  {SystemJobCheckpointPrepared: {}, SystemJobCheckpointRunning: {}, SystemJobCheckpointFailed: {}, SystemJobCheckpointUnknown: {}},
		SystemJobCheckpointRunning:   {SystemJobCheckpointRunning: {}, SystemJobCheckpointSucceeded: {}, SystemJobCheckpointFailed: {}, SystemJobCheckpointUnknown: {}},
		SystemJobCheckpointSucceeded: {SystemJobCheckpointSucceeded: {}},
		SystemJobCheckpointFailed:    {SystemJobCheckpointFailed: {}},
		SystemJobCheckpointUnknown:   {SystemJobCheckpointUnknown: {}},
	}
	if _, ok := allowed[current.State][next.State]; !ok {
		return ErrConflict
	}
	return nil
}
