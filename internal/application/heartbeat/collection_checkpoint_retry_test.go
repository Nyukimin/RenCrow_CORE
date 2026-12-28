package heartbeat

import (
	"context"
	"errors"
	"testing"
	"time"

	gmailapp "github.com/Nyukimin/RenCrow_CORE/internal/application/gmailintake"
	domainexecution "github.com/Nyukimin/RenCrow_CORE/internal/domain/execution"
)

func TestDeferredGmailCollectionRetryPreservesTriggerAndStopsAfterSuccess(t *testing.T) {
	for _, owner := range []bool{false, true} {
		t.Run(map[bool]string{false: "scheduled", true: "owner"}[owner], func(t *testing.T) {
			svc := withHeartbeatTestTaskOwner(t, NewHeartbeatService(nil, nil, t.TempDir(), 30))
			calls := make(chan string, 4)
			attempts := 0
			intake := gmailDailyIntake{calls: calls, diary: func(context.Context) (gmailapp.GmailRunReport, error) {
				attempts++
				if attempts == 1 {
					return gmailapp.GmailRunReport{HasMore: true}, domainexecution.ErrCheckpointYield
				}
				return gmailapp.GmailRunReport{}, nil
			}}
			svc.WithGmailIntake(intake, "owner", time.Hour, time.Minute, false)
			if svc.retryDeferredGmailCollection() {
				t.Fatal("unstarted task retried")
			}
			if !svc.startGmailCollection(owner) {
				t.Fatal("initial start refused")
			}
			svc.waitForGmailIntake()
			if got := receiveGmailCall(t, calls); got != "diary" {
				t.Fatalf("first call = %s", got)
			}
			if len(calls) != 0 {
				t.Fatal("ordinary poll started after diary yielded")
			}
			svc.retryDeferredCollections()
			svc.waitForGmailIntake()
			if got := receiveGmailCall(t, calls); got != "diary" {
				t.Fatalf("retry = %s", got)
			}
			if !owner {
				if got := receiveGmailCall(t, calls); got != "normal" {
					t.Fatalf("scheduled sequence = %s", got)
				}
			}
			if len(calls) != 0 || svc.retryDeferredGmailCollection() {
				t.Fatal("successful continuation repeated or owner trigger changed")
			}
		})
	}
}

func TestDeferredXBookmarkCollectionRetryUsesExistingTickOnly(t *testing.T) {
	release := make(chan struct{})
	close(release)
	collector := &blockingXBookmarkCollector{started: make(chan struct{}, 2), release: release, canceled: make(chan struct{}, 1), err: domainexecution.ErrCheckpointYield}
	svc := withHeartbeatTestTaskOwner(t, NewHeartbeatService(nil, nil, t.TempDir(), 30)).WithXBookmarkCollection(collector, time.Hour, time.Minute, false)
	if svc.retryDeferredXBookmarkCollection() {
		t.Fatal("unstarted collection retried")
	}
	if !svc.startXBookmarkCollection() {
		t.Fatal("initial start refused")
	}
	svc.waitForXBookmarkCollection()
	if collector.calls.Load() != 1 {
		t.Fatal("unexpected initial call count")
	}
	collector.err = nil
	svc.retryDeferredCollections()
	svc.waitForXBookmarkCollection()
	if collector.calls.Load() != 2 || svc.retryDeferredXBookmarkCollection() {
		t.Fatal("continuation not once-only")
	}
	collector.err = errors.New("ordinary provider failure")
	if !svc.startXBookmarkCollection() {
		t.Fatal("ordinary scheduled start refused")
	}
	svc.waitForXBookmarkCollection()
	if svc.retryDeferredXBookmarkCollection() {
		t.Fatal("ordinary error retried as a checkpoint")
	}
	close(svc.stopCh)
	if svc.startXBookmarkCollection() {
		t.Fatal("collection admitted during shutdown")
	}
}

func TestDeferredCheckpointRetryDoesNotDisguiseFailedFinalization(t *testing.T) {
	terminalErr := errors.New("terminal receipt unavailable")
	got := collectionWorkerResult(domainexecution.ErrCheckpointYield, terminalErr)
	if !errors.Is(got, terminalErr) || collectionCheckpointRetry(got) {
		t.Fatalf("incorrect result: %v", got)
	}
	if !collectionCheckpointRetry(collectionWorkerResult(domainexecution.ErrCheckpointYield, nil)) {
		t.Fatal("durable yield was not retryable")
	}
	if !collectionCheckpointRetry(ErrHeartbeatAdmissionDeferred) {
		t.Fatal("admission refusal was not retryable")
	}
}
