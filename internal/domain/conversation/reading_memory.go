package conversation

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	modulecore "github.com/Nyukimin/RenCrow_CORE/modules/core"
)

const ReadingMemoryDomain = "reading"

// ReadingMemoryRecord is one reader's experience of a bounded unit of one
// edition. Source observations and the reader's reflection remain separate.
type ReadingMemoryRecord struct {
	ReaderAgent       Speaker   `json:"reader_agent"`
	WorkID            string    `json:"work_id"`
	Title             string    `json:"title"`
	EditionID         string    `json:"edition_id"`
	UnitID            string    `json:"unit_id"`
	SourceRef         string    `json:"source_ref,omitempty"`
	SourceKind        string    `json:"source_kind,omitempty"`
	TextObservation   string    `json:"text_observation,omitempty"`
	FigureObservation string    `json:"figure_observation,omitempty"`
	Reflection        string    `json:"reflection,omitempty"`
	RecordedAt        time.Time `json:"recorded_at"`
}

// Validate rejects records that cannot be attributed to a reader or edition.
func (r ReadingMemoryRecord) Validate() error {
	readerID := string(r.ReaderAgent)
	knownReader := false
	for _, candidate := range AgentLabelNames() {
		if readerID == candidate {
			knownReader = true
			break
		}
	}
	if !knownReader {
		return errors.New("reading memory reader must be one of the eight canonical CORE agent IDs")
	}
	for label, value := range map[string]string{
		"work_id": r.WorkID, "title": r.Title, "edition_id": r.EditionID, "unit_id": r.UnitID,
	} {
		if strings.TrimSpace(value) == "" || strings.TrimSpace(value) != value {
			return fmt.Errorf("reading memory %s is required and normalized", label)
		}
	}
	if r.RecordedAt.IsZero() {
		return errors.New("reading memory recorded_at is required for idempotent replay")
	}
	if strings.TrimSpace(r.TextObservation) == "" && strings.TrimSpace(r.FigureObservation) == "" && strings.TrimSpace(r.Reflection) == "" {
		return errors.New("reading memory requires an observation or reflection")
	}
	return nil
}

// ReadingMemoryIdentity returns stable canonical IDs for a reader's edition
// unit and its owner-scoped L1 session. The authenticated owner is part of
// both identities so records cannot collide across users.
func ReadingMemoryIdentity(ownerID string, record ReadingMemoryRecord) (modulecore.SessionID, modulecore.ThreadID, string, error) {
	normalizedOwnerID := strings.TrimSpace(ownerID)
	if normalizedOwnerID == "" || normalizedOwnerID != ownerID {
		return "", "", "", errors.New("reading memory owner is required and normalized")
	}
	ownerID = normalizedOwnerID
	if err := record.Validate(); err != nil {
		return "", "", "", err
	}
	key := strings.Join([]string{ownerID, string(record.ReaderAgent), record.WorkID, record.EditionID, record.UnitID}, "\x00")
	sessionID, err := modulecore.NewMigrationID(modulecore.CanonicalSessionID, "reading_memory", "owner_reader_unit", key)
	if err != nil {
		return "", "", "", fmt.Errorf("derive reading memory session identity: %w", err)
	}
	threadID, err := modulecore.NewMigrationID(modulecore.CanonicalThreadID, "reading_memory", "owner_reader_unit", key)
	if err != nil {
		return "", "", "", fmt.Errorf("derive reading memory thread identity: %w", err)
	}
	return modulecore.SessionID(sessionID), modulecore.ThreadID(threadID), string(threadID), nil
}

// ReadingMemoryMessage encodes source-based observations and reader reflection
// as distinct fields while preserving the reader as the message speaker.
func ReadingMemoryMessage(record ReadingMemoryRecord, identity string) (Message, error) {
	if err := record.Validate(); err != nil {
		return Message{}, err
	}
	if strings.TrimSpace(identity) == "" {
		return Message{}, errors.New("reading memory identity is required")
	}
	content := struct {
		Kind              string  `json:"kind"`
		Identity          string  `json:"identity"`
		ReaderAgent       Speaker `json:"reader_agent"`
		WorkID            string  `json:"work_id"`
		Title             string  `json:"title"`
		EditionID         string  `json:"edition_id"`
		UnitID            string  `json:"unit_id"`
		SourceRef         string  `json:"source_ref,omitempty"`
		SourceKind        string  `json:"source_kind,omitempty"`
		TextObservation   string  `json:"text_observation,omitempty"`
		FigureObservation string  `json:"figure_observation,omitempty"`
		Reflection        string  `json:"reflection,omitempty"`
	}{ReadingMemoryDomain, identity, record.ReaderAgent, record.WorkID, record.Title, record.EditionID, record.UnitID, record.SourceRef, record.SourceKind, record.TextObservation, record.FigureObservation, record.Reflection}
	encoded, err := json.Marshal(content)
	if err != nil {
		return Message{}, fmt.Errorf("encode reading memory record: %w", err)
	}
	return Message{
		Speaker:   record.ReaderAgent,
		Msg:       string(encoded),
		Timestamp: record.RecordedAt.UTC(),
		Meta: map[string]interface{}{
			"kind":              ReadingMemoryDomain,
			"reading_memory_id": identity,
			"reader_agent":      string(record.ReaderAgent),
			"work_id":           record.WorkID,
			"edition_id":        record.EditionID,
			"unit_id":           record.UnitID,
			"source_ref":        record.SourceRef,
		},
	}, nil
}
