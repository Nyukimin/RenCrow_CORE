package agent

import (
	"strings"
	"testing"

	domaintask "github.com/Nyukimin/RenCrow_CORE/internal/domain/task"
)

func TestTaskMeetingBookPromptAssignsFacilitatorOpeningAndClosingTurns(t *testing.T) {
	discussion := &domaintask.TaskMeetingBookDiscussion{BookTitle: "注文の多い料理店", FacilitatorID: "mio"}
	audience := []string{"mio", "shiro", "kuro", "midori"}
	base := "persona\n\nreport schema"
	opening := appendTaskMeetingBookDiscussionPrompt(base, discussion, "mio", audience, domaintask.TaskMeetingPurposeReport)
	for _, expected := range []string{"welcome the others", "ask one clear open question", "注文の多い料理店"} {
		if !strings.Contains(opening, expected) {
			t.Errorf("facilitator opening prompt omitted %q", expected)
		}
	}
	for _, actorID := range []string{"shiro", "kuro"} {
		contribution := appendTaskMeetingBookDiscussionPrompt(base, discussion, actorID, audience, domaintask.TaskMeetingPurposeReport)
		if !strings.Contains(contribution, "Respond to the opening question") || strings.Contains(contribution, "exactly one concern") {
			t.Errorf("%s received the wrong discussion instruction: %s", actorID, contribution)
		}
	}
	closingRequest := appendTaskMeetingBookDiscussionPrompt(base, discussion, "midori", audience, domaintask.TaskMeetingPurposeReport)
	if !strings.Contains(closingRequest, "exactly one concern") || !strings.Contains(closingRequest, "asking them to synthesize") {
		t.Fatalf("final participant did not request a facilitator close: %s", closingRequest)
	}
	closing := appendTaskMeetingBookDiscussionPrompt(base, discussion, "mio", audience, domaintask.TaskMeetingPurposeAnswer)
	for _, expected := range []string{"facilitator's closing turn", "synthesizing the different interpretations", "clearly close the discussion"} {
		if !strings.Contains(closing, expected) {
			t.Errorf("facilitator closing prompt omitted %q", expected)
		}
	}
	if got := appendTaskMeetingBookDiscussionPrompt(base, nil, "mio", audience, domaintask.TaskMeetingPurposeReport); got != base {
		t.Fatalf("daily report prompt changed without book metadata: %q", got)
	}
}
