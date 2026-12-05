package main

import (
	"strings"
	"testing"

	domaintask "github.com/Nyukimin/RenCrow_CORE/internal/domain/task"
	domainmeeting "github.com/Nyukimin/RenCrow_CORE/internal/domain/taskmeeting"
)

func TestRuntimeTaskMeetingOpeningTopicUsesConfiguredCoordinatorReport(t *testing.T) {
	meeting := domainmeeting.Meeting{Topic: "交代制の見直し", CurrentReportIndex: 3,
		CurrentTurn: &domainmeeting.Turn{Kind: domainmeeting.TurnReport}}
	task := domaintask.Task{Assignee: "facilitator", TaskMeetingInvocation: &domaintask.TaskMeetingInvocation{CoordinatorActorID: "facilitator"}}
	body := runtimeTaskMeetingOpeningTopic(meeting, task, "今の状況を共有します。")
	if !strings.HasPrefix(body, "れんからのお題: 交代制の見直し\n") || !strings.HasSuffix(body, "今の状況を共有します。") {
		t.Fatalf("coordinator topic announcement = %q", body)
	}

	meeting.CurrentTurn.Kind = domainmeeting.TurnAnswer
	if got := runtimeTaskMeetingOpeningTopic(meeting, task, "回答です。 "); got != "回答です。 " {
		t.Fatalf("answer turn was rewritten: %q", got)
	}
	meeting.CurrentTurn.Kind = domainmeeting.TurnReport
	task.Assignee = "participant"
	if got := runtimeTaskMeetingOpeningTopic(meeting, task, "参加者の報告"); got != "参加者の報告" {
		t.Fatalf("non-coordinator report was rewritten: %q", got)
	}
	meeting.Topic = ""
	task.Assignee = "facilitator"
	if got := runtimeTaskMeetingOpeningTopic(meeting, task, "通常の報告"); got != "通常の報告" {
		t.Fatalf("topic-less report was rewritten: %q", got)
	}
}

func TestRuntimeTaskMeetingBoardRecordsFixedTopicProposer(t *testing.T) {
	transcript := meetingBoardTranscript()
	transcript.OccurrenceKey.RequestID = "123e4567-e89b-42d3-a456-426614174000"
	transcript.Topic = "交代制の見直し"
	transcript.Proposer = domainmeeting.TopicProposer
	title, chunks, err := renderTaskMeetingBoardMinutes(transcript)
	if err != nil {
		t.Fatalf("render topical transcript: %v", err)
	}
	if title != "報告会 2026-11-19 08:00" || len(chunks) < 2 {
		t.Fatalf("topic changed stable BOARD identity or omitted transcript chunks: title=%q chunks=%d", title, len(chunks))
	}
	if !strings.Contains(chunks[0], "れんからのお題: "+transcript.Topic) || !strings.Contains(strings.Join(chunks[1:], ""), "れんからのお題: "+transcript.Topic) {
		t.Fatal("BOARD summary or full minutes omitted the fixed topic attribution")
	}

	transcript.Proposer = "someone else"
	if _, _, err := renderTaskMeetingBoardMinutes(transcript); err == nil {
		t.Fatal("BOARD accepted a topical transcript with a non-canonical proposer")
	}
}
