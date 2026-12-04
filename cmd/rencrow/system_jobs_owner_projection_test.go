package main

import (
	"context"
	"testing"

	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/config"
	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/viewer"
)

type configuredSystemJobsReaderStub struct {
	snapshot viewer.SystemJobsSnapshot
	err      error
}

func (s configuredSystemJobsReaderStub) ReadSystemJobs(context.Context) (viewer.SystemJobsSnapshot, error) {
	return s.snapshot, s.err
}

func TestConfiguredSystemJobsReaderMarksOnlyCanonicalConfiguredRows(t *testing.T) {
	snapshot := configuredSystemJobsTestSnapshot()
	jobs := config.RoutineSystemJobsConfig{
		ComfyUIHousekeeping: config.RoutineSystemJobConfig{Enabled: true, ActorID: "mio"},
		LogRotateGuard:      config.RoutineSystemJobConfig{Enabled: true, ActorID: "shiro"},
		LyricsCollector:     config.RoutineSystemJobConfig{Enabled: false, ActorID: "midori"},
		FxEmbedDaily:        config.RoutineSystemJobConfig{Enabled: true, ActorID: "ao"},
	}
	reader := newConfiguredSystemJobsReader(configuredSystemJobsReaderStub{snapshot: snapshot}, jobs)
	got, err := reader.ReadSystemJobs(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"system|system_launch_daemons|com.rencrow.comfyui.housekeeping": "mio",
		"system|system_launch_daemons|com.rencrow.log-rotate-guard":     "shiro",
		"user/501|user_launch_agents|com.rencrow.fxembed-daily":         "ao",
	}
	for _, record := range got.Records {
		key := record.Domain + "|" + record.SourceID + "|" + record.Label
		if actor, expected := want[key]; expected {
			if record.ConfiguredActorID != actor {
				t.Errorf("canonical row %s owner = %q, want %q", key, record.ConfiguredActorID, actor)
			}
			delete(want, key)
			continue
		}
		if record.ConfiguredActorID != "" {
			t.Errorf("noncanonical or disabled row %s received owner %q", key, record.ConfiguredActorID)
		}
	}
	if len(want) != 0 {
		t.Errorf("canonical rows missing configured owners: %v", want)
	}
	if got.Records[0].LoadedState != "unloaded" || got.Records[0].DisabledState != "disabled" {
		t.Fatalf("fixture must represent a disabled native timer, got %+v", got.Records[0])
	}
}

func TestConfiguredSystemJobsReaderSuppressesAmbiguousCanonicalDuplicates(t *testing.T) {
	snapshot := configuredSystemJobsTestSnapshot()
	var userRecord viewer.SystemJobRecord
	for _, record := range snapshot.Records {
		if record.SourceID == "user_launch_agents" && record.Label == "com.rencrow.fxembed-daily" {
			userRecord = record
			break
		}
	}
	if userRecord.Label == "" {
		t.Fatal("test snapshot is missing its canonical fxembed record")
	}
	snapshot.Records = append(snapshot.Records, userRecord)
	reader := newConfiguredSystemJobsReader(configuredSystemJobsReaderStub{snapshot: snapshot}, config.RoutineSystemJobsConfig{
		FxEmbedDaily: config.RoutineSystemJobConfig{Enabled: true, ActorID: "ao"},
	})
	got, err := reader.ReadSystemJobs(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, record := range got.Records {
		if record.Label == "com.rencrow.fxembed-daily" && record.ConfiguredActorID != "" {
			t.Fatalf("ambiguous canonical definition received an owner: %+v", record)
		}
	}
}

func TestConfiguredSystemJobsReaderPreservesDisabledStagedOwnerWithoutAttribution(t *testing.T) {
	reader := newConfiguredSystemJobsReader(configuredSystemJobsReaderStub{snapshot: configuredSystemJobsTestSnapshot()}, config.RoutineSystemJobsConfig{
		ComfyUIHousekeeping: config.RoutineSystemJobConfig{ActorID: "mio"},
		FxEmbedDaily:        config.RoutineSystemJobConfig{ActorID: "ao"},
	})
	got, err := reader.ReadSystemJobs(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, record := range got.Records {
		if record.ConfiguredActorID != "" {
			t.Fatalf("disabled staged config attributed %s to %q", record.Label, record.ConfiguredActorID)
		}
	}
}

func configuredSystemJobsTestSnapshot() viewer.SystemJobsSnapshot {
	sources := []viewer.SystemJobsSource{
		{ID: "system_launch_daemons", Domain: "system"},
		{ID: "user_launch_agents", Domain: "user/501"},
		{ID: "shared_launch_agents", Domain: "user/501"},
		{ID: "user_rencrow_launchd", Domain: "user/501"},
	}
	rows := []struct{ domain, sourceID, label string }{
		{"system", "system_launch_daemons", "com.rencrow.comfyui.housekeeping"},
		{"system", "system_launch_daemons", "com.rencrow.log-rotate-guard"},
		{"system", "system_launch_daemons", "com.rencrow.lyrics-collector"},
		{"user/501", "user_launch_agents", "com.rencrow.fxembed-daily"},
		{"user/501", "user_launch_agents", "com.rencrow.comfyui.housekeeping"},
		{"user/501", "shared_launch_agents", "com.rencrow.fxembed-daily"},
	}
	records := make([]viewer.SystemJobRecord, 0, len(rows))
	for _, row := range rows {
		records = append(records, viewer.SystemJobRecord{
			Domain: row.domain, Source: "launchd_plist", SourceID: row.sourceID, Label: row.label,
			DefinitionState: "observed", Schedule: viewer.SystemJobSchedule{Kind: "interval"},
			DisabledState: "disabled", LoadedState: "unloaded", RuntimeState: "not_running",
		})
	}
	return viewer.SystemJobsSnapshot{Sources: sources, Records: records}
}
