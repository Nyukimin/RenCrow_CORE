package main

import (
	"testing"

	domainmeeting "github.com/Nyukimin/RenCrow_CORE/internal/domain/taskmeeting"
	modulecore "github.com/Nyukimin/RenCrow_CORE/modules/core"
)

func TestRuntimeLivingMeetingRetryUnknownReportRequestIsOwnerBoundAndFresh(t *testing.T) {
	key := domainmeeting.OccurrenceKey{
		ScheduleID: modulecore.NewScheduleID(), LocalDate: "2026-12-06", Slot: "12:00", Timezone: domainmeeting.TimezoneJST,
		RequestID: "84c27ee6-83a0-4d2d-a01b-465a0e1f0c2a",
	}
	request := runtimeLivingMeetingManualRequest{
		Action: runtimeLivingMeetingRetryUnknownReportAction, RequestID: string(modulecore.NewRequestID()),
		OccurrenceKey: key.String(), ActorID: "kuro", ExpectedRequestID: string(modulecore.NewRequestID()),
	}
	if !validRuntimeLivingMeetingRetryUnknownReportRequest(request) {
		t.Fatalf("valid explicit Kuro retry request rejected: %+v", request)
	}
	nonKuro := request
	nonKuro.ActorID = "midori"
	if !validRuntimeLivingMeetingRetryUnknownReportRequest(nonKuro) {
		t.Fatalf("book club actor should be eligible when matched to the current failed report: %+v", nonKuro)
	}

	cases := []struct {
		name   string
		mutate func(*runtimeLivingMeetingManualRequest)
	}{
		{name: "unsupported actor", mutate: func(r *runtimeLivingMeetingManualRequest) { r.ActorID = "other" }},
		{name: "same request ID", mutate: func(r *runtimeLivingMeetingManualRequest) { r.ExpectedRequestID = r.RequestID }},
		{name: "missing manual request identity", mutate: func(r *runtimeLivingMeetingManualRequest) { r.OccurrenceKey = "" }},
		{name: "not an owner action", mutate: func(r *runtimeLivingMeetingManualRequest) { r.Action = "" }},
		{name: "mixes manual admission payload", mutate: func(r *runtimeLivingMeetingManualRequest) { r.Topic = "another meeting" }},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			invalid := request
			testCase.mutate(&invalid)
			if validRuntimeLivingMeetingRetryUnknownReportRequest(invalid) {
				t.Fatalf("invalid recovery request was accepted: %+v", invalid)
			}
		})
	}
}
