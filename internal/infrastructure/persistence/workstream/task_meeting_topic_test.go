package workstream

import (
	"encoding/json"
	"strings"
	"testing"

	domainmeeting "github.com/Nyukimin/RenCrow_CORE/internal/domain/taskmeeting"
	modulecore "github.com/Nyukimin/RenCrow_CORE/modules/core"
)

func TestTaskMeetingMinutesTopicPersistsOnlyWithFixedProposer(t *testing.T) {
	_, _, config, key, dailyMeeting := meetingStoreFixture(t)
	requestID := key.String() + "|minutes-topic"
	legacy := completedMinutesRecoveryFixture(key, dailyMeeting, requestID, modulecore.NewWorkstreamID(), dailyMeeting.RegistrationEvidenceID, strings.Repeat("a", 64))
	if err := validateTaskMeetingMinutesTranscript(legacy); err != nil {
		t.Fatalf("topic-less legacy transcript: %v", err)
	}
	encoded, err := json.Marshal(legacy)
	if err != nil || strings.Contains(string(encoded), `"topic"`) || strings.Contains(string(encoded), `"proposer"`) {
		t.Fatalf("topic-less transcript JSON changed: %s err=%v", encoded, err)
	}

	config.Topic = "交代制の見直し"
	key.RequestID = "123e4567-e89b-42d3-a456-426614174000"
	manualMeeting, err := domainmeeting.NewOccurrence(config, key)
	if err != nil {
		t.Fatalf("NewOccurrence: %v", err)
	}
	transcript := completedMinutesRecoveryFixture(key, manualMeeting, key.String()+"|minutes-topic", modulecore.NewWorkstreamID(), manualMeeting.RegistrationEvidenceID, strings.Repeat("a", 64))
	transcript.Topic = config.Topic
	transcript.Proposer = domainmeeting.TopicProposer
	if err := validateTaskMeetingMinutesTranscript(transcript); err != nil {
		t.Fatalf("fixed topic attribution rejected: %v", err)
	}
	transcript.Proposer = "mio"
	if err := validateTaskMeetingMinutesTranscript(transcript); err == nil {
		t.Fatal("minutes accepted a topic attributed to someone other than れん")
	}
	transcript.Proposer = domainmeeting.TopicProposer
	transcript.Topic = strings.Repeat("界", 301)
	if err := validateTaskMeetingMinutesTranscript(transcript); err == nil {
		t.Fatal("minutes accepted a topic outside the meeting input bound")
	}
}
