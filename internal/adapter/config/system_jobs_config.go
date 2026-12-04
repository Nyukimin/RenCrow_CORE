package config

import "fmt"

func (jobs RoutineSystemJobsConfig) AnyEnabled() bool {
	return jobs.ComfyUIHousekeeping.Enabled || jobs.LogRotateGuard.Enabled ||
		jobs.LyricsCollector.Enabled || jobs.FxEmbedDaily.Enabled
}

func (c *Config) validateRoutineSystemJobsConfig() error {
	jobs := c.Heartbeat.Routine.SystemJobs
	configured := []struct {
		name string
		job  RoutineSystemJobConfig
	}{
		{name: "comfyui_housekeeping", job: jobs.ComfyUIHousekeeping},
		{name: "log_rotate_guard", job: jobs.LogRotateGuard},
		{name: "lyrics_collector", job: jobs.LyricsCollector},
		{name: "fxembed_daily", job: jobs.FxEmbedDaily},
	}
	for _, entry := range configured {
		path := "heartbeat.routine.system_jobs." + entry.name
		if entry.job.ActorID != "" && !routineActorID(entry.job.ActorID) {
			return fmt.Errorf("%s.actor_id must be a canonical CORE actor ID", path)
		}
		if !entry.job.Enabled {
			continue
		}
		if entry.job.ActorID == "" {
			return fmt.Errorf("%s.actor_id is required when enabled=true", path)
		}
		if !c.Heartbeat.AgentSchedulerEnabled {
			return fmt.Errorf("%s.enabled requires heartbeat.agent_scheduler_enabled=true", path)
		}
	}
	return nil
}
