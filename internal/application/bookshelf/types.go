package bookshelf

import (
	"context"
	"net/http"
	"time"
)

// Config selects the user bookshelf root and the HTTP client used for Aozora.
type Config struct {
	OwnerID      string
	BookshelfDir string
	HTTPClient   *http.Client
}
type SourceKind string

const (
	SourceAozora      SourceKind = "aozora"
	SourcePDF         SourceKind = "pdf"
	SourceEPUB        SourceKind = "epub"
	SourceUnavailable SourceKind = "body_unavailable"
)

type Work struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Author string `json:"author,omitempty"`
}
type Edition struct {
	Work         Work              `json:"work"`
	ID           string            `json:"id"`
	Kind         SourceKind        `json:"kind"`
	Digest       string            `json:"digest"`
	OriginalPath string            `json:"original_path"`
	SourceURL    string            `json:"source_url,omitempty"`
	SourceNotes  []string          `json:"source_notes,omitempty"`
	Bibliography map[string]string `json:"bibliography,omitempty"`
	Availability string            `json:"availability,omitempty"`
	Units        []ReadingUnit     `json:"units"`
}
type TextBlock struct {
	Kind string `json:"kind"`
	Text string `json:"text"`
	Ruby string `json:"ruby,omitempty"`
}
type Asset struct {
	ID       string `json:"id"`
	MIME     string `json:"mime"`
	Path     string `json:"path"`
	Location string `json:"location"`
}
type ReadingUnit struct {
	ID            string      `json:"id"`
	EditionID     string      `json:"edition_id"`
	Index         int         `json:"index"`
	Location      string      `json:"location"`
	Blocks        []TextBlock `json:"blocks"`
	Assets        []Asset     `json:"assets,omitempty"`
	ExtractedText string      `json:"extracted_text,omitempty"`
	Status        string      `json:"status,omitempty"`
}
type ReadingState struct {
	FailureReason string       `json:"failure_reason,omitempty"`
	ReaderID      string       `json:"reader_id"`
	Edition       Edition      `json:"edition"`
	Cursor        int          `json:"cursor"`
	Status        string       `json:"status"`
	Reflections   []Reflection `json:"reflections,omitempty"`
}
type CommitRequest struct {
	ReaderID       string `json:"reader_id"`
	EditionID      string `json:"edition_id"`
	UnitID         string `json:"unit_id"`
	TaskID         string `json:"task_id"`
	IdempotencyKey string `json:"idempotency_key"`
	Reflection     string `json:"reflection,omitempty"`
}
type Reflection struct {
	TaskID            string    `json:"task_id"`
	UnitID            string    `json:"unit_id"`
	Text              string    `json:"text"`
	Source            string    `json:"source"`
	CreatedAt         time.Time `json:"created_at"`
	FigureObservation string    `json:"figure_observation,omitempty"`
}
type CommitResult struct {
	State     ReadingState `json:"state"`
	Duplicate bool         `json:"duplicate"`
}
type ImportIssue struct {
	Path    string    `json:"path"`
	Message string    `json:"message"`
	At      time.Time `json:"at"`
}

type Library interface {
	ImportAozoraStandard(context.Context) (Edition, error)
	Refresh(context.Context, string) ([]Edition, error)
	ImportAozoraCard(context.Context, string) (Edition, error)
	ImportFile(context.Context, string) (Edition, error)
	ImportFolder(context.Context) ([]Edition, error)
	ImportIssues(context.Context) ([]ImportIssue, error)
	List(context.Context, string) ([]ReadingState, error)
	RegisterEdition(context.Context, string, Edition) error
	GetNext(context.Context, string, Edition) (ReadingUnit, error)
	RecordReflection(context.Context, string, string, string, string, string, ...string) (Reflection, error)
	ReadAsset(context.Context, string, string, int64) ([]byte, error)
	Commit(context.Context, CommitRequest) (CommitResult, error)
	Reflections(context.Context, string, string) ([]Reflection, error)
}
