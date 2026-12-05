package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/config"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/bookshelf"
)

func cmdBookshelf() {
	if len(os.Args) != 4 || os.Args[2] != "list" || !slices.Contains(agentHeartbeatActorIDs, os.Args[3]) {
		fmt.Fprintln(os.Stderr, "usage: rencrow bookshelf list <reader>")
		os.Exit(2)
	}
	cfg, err := config.LoadConfig(getConfigPath())
	if err == nil {
		err = listReaderBooks(filepath.Join(cfg.WorkspaceDir, "bookshelf"), conversationRuntimeUserID(cfg), os.Args[3])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func listReaderBooks(root, owner, actor string) error {
	library, err := bookshelf.NewService(bookshelf.Config{BookshelfDir: root, OwnerID: owner})
	if err != nil {
		return err
	}
	states, err := library.List(context.Background(), actor)
	if err != nil {
		return err
	}
	type entry struct {
		Title   string `json:"title"`
		Edition string `json:"edition"`
		Status  string `json:"status"`
		Read    int    `json:"units_read"`
		Total   int    `json:"units_total"`
		Next    string `json:"next_location,omitempty"`
		Reason  string `json:"reason,omitempty"`
	}
	rows := make([]entry, 0, len(states))
	for _, state := range states {
		row := entry{Title: state.Edition.Work.Title, Edition: state.Edition.ID, Status: state.Status, Read: state.Cursor, Total: len(state.Edition.Units), Reason: state.FailureReason}
		if state.Edition.Availability != "" {
			row.Status = state.Edition.Availability
		}
		if state.Cursor >= 0 && state.Cursor < len(state.Edition.Units) {
			row.Next = state.Edition.Units[state.Cursor].Location
		}
		rows = append(rows, row)
	}
	issues, err := library.ImportIssues(context.Background())
	if err != nil {
		return err
	}
	for _, issue := range issues {
		rows = append(rows, entry{Title: issue.Path, Status: "import_failed", Reason: issue.Message})
	}
	return json.NewEncoder(os.Stdout).Encode(rows)
}
