package orchestrator

import (
	"context"
	"errors"
	"testing"

	"github.com/Nyukimin/RenCrow_CORE/internal/domain/agent"
	"github.com/Nyukimin/RenCrow_CORE/internal/domain/conversation"
	"github.com/Nyukimin/RenCrow_CORE/internal/domain/routing"
	modulecore "github.com/Nyukimin/RenCrow_CORE/modules/core"
)

func TestResearchRouteDoesNotRepairAnOwnerRun(t *testing.T) {
	for _, mode := range []string{"local", "distributed"} {
		t.Run(mode, func(t *testing.T) {
			input := newOrchestratorTestTurnInput(t, "Consult the authority's published records", "viewer", "research-chat")
			terminal := &agent.WebResearchIncompleteError{Result: agent.WebResearchRunResult{
				RunID: string(modulecore.NewRunID()), Status: "failed",
			}}
			var inputs []string
			execute := func(_ context.Context, turn conversation.TurnInput, _ routing.Route, _ modulecore.TaskID, _ string) (string, error) {
				inputs = append(inputs, turn.MessageText())
				if len(inputs) == 1 {
					return "", terminal
				}
				return "", errors.New("research.run failed: run_conflict")
			}
			maxRepair := func() int { return 1 }
			emit := func(_, _, _, _, _, _, _, _, _ string) {}
			run := newAutonomousExecutionCoordinator(nil, maxRepair, emit, execute).Execute
			if mode == "distributed" {
				run = newDistributedAutonomousCoordinator(nil, maxRepair, emit, execute).Execute
			}
			_, err := run(context.Background(), input, routing.RouteRESEARCH, modulecore.NewTaskID(), "")
			if len(inputs) != 1 || inputs[0] != input.MessageText() || !errors.Is(err, terminal) {
				t.Fatalf("Research attempts=%q, error=%v; want the original request once and its typed owner outcome", inputs, err)
			}
		})
	}
}
