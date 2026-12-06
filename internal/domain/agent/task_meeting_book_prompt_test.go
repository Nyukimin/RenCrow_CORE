package agent

import (
	"errors"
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
	bookReportPrompt := buildTaskMeetingBookReportSystemPrompt("persona", discussion, "mio", audience)
	if !strings.Contains(bookReportPrompt, `{"body":string,"concerns":[{"description":string}]}`) || strings.Contains(bookReportPrompt, `"current"`) || strings.Contains(bookReportPrompt, `"next"`) {
		t.Fatalf("book report prompt retained business status fields or omitted the book schema: %s", bookReportPrompt)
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

func TestTaskMeetingBookReportParserNormalizesBusinessFieldsAndEnforcesConcernTurn(t *testing.T) {
	discussion := &domaintask.TaskMeetingBookDiscussion{BookTitle: "注文の多い料理店", FacilitatorID: "mio"}
	lastActor := domaintask.TaskMeetingBookClubAudienceFor(discussion.FacilitatorID)[3]
	ordinary := TaskMeetingGenerationIntent{Purpose: domaintask.TaskMeetingPurposeReport, ActorID: "kuro", BookDiscussion: discussion}
	got, err := parseTaskMeetingGeneratedResponseForIntent(ordinary, `{"body":"読んで考えたこと。","concerns":[]}`, nil)
	if err != nil {
		t.Fatalf("parse book report without business statuses: %v", err)
	}
	if got.Report == nil || got.Report.Current.State != "none" || got.Report.Next.State != "undecided" || got.Report.ConcernDeclaration != "none" || len(got.Report.Concerns) != 0 {
		t.Fatalf("book report was not normalized from server-owned turn semantics: %+v", got.Report)
	}
	legacyContent := `{"body":"読書会の所感。","current":{"state":"in_progress","task_ref":"sub_legacy"},"next":{"state":"none"},"concern_declaration":"none","concerns":[]}`
	legacy, err := parseTaskMeetingGeneratedResponseForIntentWithBookSchema(ordinary, legacyContent, nil, false)
	if err != nil || legacy.Report == nil || legacy.Report.Current.State != "none" || legacy.Report.Next.State != "undecided" {
		t.Fatalf("legacy frozen book report with an incomplete business status was not preserved: result=%+v err=%v", legacy.Report, err)
	}
	final := TaskMeetingGenerationIntent{Purpose: domaintask.TaskMeetingPurposeReport, ActorID: lastActor, BookDiscussion: discussion}
	finalContent := `{"body":"皆の違いを受け止めた。","concerns":[{"description":"Mioさんに、異なる解釈をまとめて閉会してほしい。"}]}`
	got, err = parseTaskMeetingGeneratedResponseForIntent(final, finalContent, nil)
	if err != nil || got.Report == nil || got.Report.ConcernDeclaration != "listed" || len(got.Report.Concerns) != 1 {
		t.Fatalf("final book report did not produce the scheduled facilitator handoff: result=%+v err=%v", got.Report, err)
	}
	for _, invalid := range []struct {
		actorID string
		content string
	}{
		{actorID: "kuro", content: `{"body":"本文","concerns":[{"description":"不要な懸念"}]}`},
		{actorID: "kuro", content: `{"body":"本文"}`},
		{actorID: lastActor, content: `{"body":"本文","concerns":[]}`},
		{actorID: lastActor, content: `{"body":"本文","current":{"state":"in_progress","task_ref":"sub_fake"},"concerns":[{"description":"Mioにまとめてほしい"}]}`},
	} {
		intent := TaskMeetingGenerationIntent{Purpose: domaintask.TaskMeetingPurposeReport, ActorID: invalid.actorID, BookDiscussion: discussion}
		if _, err := parseTaskMeetingGeneratedResponseForIntent(intent, invalid.content, nil); !errors.Is(err, ErrTaskMeetingActorOutput) {
			t.Errorf("invalid book report actor=%s content=%s err=%v", invalid.actorID, invalid.content, err)
		}
	}
}
