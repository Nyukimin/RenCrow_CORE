package main

import (
	"context"
	"errors"
	"strings"

	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/config"
	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/viewer"
)

type configuredSystemJobsReader struct {
	reader viewer.SystemJobsReader
	jobs   config.RoutineSystemJobsConfig
}

func newConfiguredSystemJobsReader(reader viewer.SystemJobsReader, jobs config.RoutineSystemJobsConfig) viewer.SystemJobsReader {
	return configuredSystemJobsReader{reader: reader, jobs: jobs}
}

func (r configuredSystemJobsReader) ReadSystemJobs(ctx context.Context) (viewer.SystemJobsSnapshot, error) {
	if r.reader == nil {
		return viewer.SystemJobsSnapshot{}, errors.New("system jobs reader is unavailable")
	}
	snapshot, err := r.reader.ReadSystemJobs(ctx)
	if err != nil {
		return viewer.SystemJobsSnapshot{}, err
	}
	projected := []configuredSystemJobOwner{
		{label: "com.rencrow.comfyui.housekeeping", sourceID: "system_launch_daemons", domain: "system", job: r.jobs.ComfyUIHousekeeping},
		{label: "com.rencrow.log-rotate-guard", sourceID: "system_launch_daemons", domain: "system", job: r.jobs.LogRotateGuard},
		{label: "com.rencrow.lyrics-collector", sourceID: "system_launch_daemons", domain: "system", job: r.jobs.LyricsCollector},
		{label: "com.rencrow.fxembed-daily", sourceID: "user_launch_agents", job: r.jobs.FxEmbedDaily},
	}
	for _, owner := range projected {
		if !owner.job.Enabled || owner.job.ActorID == "" {
			continue
		}
		domain := owner.domain
		if domain == "" {
			for _, source := range snapshot.Sources {
				if source.ID == owner.sourceID && strings.HasPrefix(source.Domain, "user/") {
					domain = source.Domain
					break
				}
			}
		}
		if domain == "" {
			continue
		}
		matchIndex, matches := -1, 0
		for index := range snapshot.Records {
			record := &snapshot.Records[index]
			if record.Label != owner.label || record.SourceID != owner.sourceID || record.Domain != domain {
				continue
			}
			matchIndex = index
			matches++
		}
		if matches == 1 && snapshot.Records[matchIndex].DefinitionState == "observed" {
			snapshot.Records[matchIndex].ConfiguredActorID = owner.job.ActorID
		}
	}
	return snapshot, nil
}

type configuredSystemJobOwner struct {
	label    string
	sourceID string
	domain   string
	job      config.RoutineSystemJobConfig
}
