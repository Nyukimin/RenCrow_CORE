//go:build darwin

package main

import (
	"context"
	"errors"
	"testing"

	"github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/systemjobcli"
)

func TestSystemJobTimerRequiresReleasedNativeTimers(t *testing.T) {
	job := systemjobcli.JobLyricsCollector
	for _, tc := range []struct {
		name                      string
		system, user              string
		loaded                    string
		guiError, hasLogin, allow bool
	}{
		{"native timer still schedules", "enabled", "disabled", "", false, false, false},
		{"disabled timer still loaded", "disabled", "disabled", "system", false, false, false},
		{"user duplicate active", "disabled", "enabled", "", false, false, false},
		{"GUI duplicate loaded", "disabled", "disabled", "gui/501", false, true, false},
		{"GUI session cannot be inspected", "disabled", "disabled", "", true, true, false},
		{"headless SSH session", "disabled", "disabled", "", true, false, true},
		{"all verified unloaded", "disabled", "disabled", "", false, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stub := &systemJobsObserverStub{
				disabled:     map[string]map[string]string{"system": {job: tc.system}, "user/501": {job: tc.user}},
				inspectCalls: map[string]int{}, disabledCalls: map[string]int{}, loaded: map[string]systemJobsRuntimeObservation{},
				errs: map[string]error{},
			}
			if tc.loaded != "" {
				stub.loaded[systemJobsObservationKey(tc.loaded, job)] = systemJobsRuntimeObservation{known: true, loaded: true}
			}
			if tc.guiError {
				stub.errs["gui/501"] = errors.New("GUI unavailable")
			}
			got, err := checkSystemJobTimers(context.Background(), job, "501", stub, func(context.Context, string) (bool, error) { return tc.hasLogin, nil })
			if got != tc.allow || (got && err != nil) {
				t.Fatalf("released=%v err=%v", got, err)
			}
		})
	}
}

func TestSystemJobSessionUIDs(t *testing.T) {
	const loginWindow = "<dictionary> {\n SessionInfo : <array> {\n 0 : <dictionary> {\n kCGSSessionUserIDKey : 88\n }\n"
	for _, tc := range []struct {
		out              string
		present, invalid bool
	}{
		{"", false, true},
		{loginWindow + " }\n}", false, false},
		{loginWindow + " 1 : <dictionary> {\n }\n }\n}", false, true},
		{loginWindow + " 1 : <dictionary> {\n kCGSSessionUserIDKey : 501\n }\n }\n}", true, false},
	} {
		got, err := parseSystemJobSessionUIDs(tc.out, "501")
		if got != tc.present || (err != nil) != tc.invalid {
			t.Fatalf("got=%v err=%v input=%q", got, err, tc.out)
		}
	}
}
