package config

import (
	"strings"
	"testing"
)

func TestRoutineSystemJobsDefaultOff(t *testing.T) {
	var cfg Config
	if cfg.Heartbeat.Routine.SystemJobs != (RoutineSystemJobsConfig{}) {
		t.Fatalf("system jobs must default off: %+v", cfg.Heartbeat.Routine.SystemJobs)
	}
	if err := cfg.validateRoutineSystemJobsConfig(); err != nil {
		t.Fatalf("disabled default config should validate: %v", err)
	}
}

func TestRoutineSystemJobsValidateOwnership(t *testing.T) {
	tests := []struct {
		name    string
		edit    func(*Config)
		wantErr string
	}{
		{
			name: "enabled requires actor",
			edit: func(cfg *Config) {
				cfg.Heartbeat.Routine.SystemJobs.ComfyUIHousekeeping.Enabled = true
			},
			wantErr: "actor_id is required",
		},
		{
			name: "enabled requires scheduler",
			edit: func(cfg *Config) {
				cfg.Heartbeat.Routine.SystemJobs.LogRotateGuard = RoutineSystemJobConfig{Enabled: true, ActorID: "mio"}
			},
			wantErr: "heartbeat.agent_scheduler_enabled=true",
		},
		{
			name: "reject unknown actor",
			edit: func(cfg *Config) {
				cfg.Heartbeat.Routine.SystemJobs.LyricsCollector.ActorID = "not-an-agent"
			},
			wantErr: "canonical CORE actor ID",
		},
		{
			name: "disabled staged owner is valid",
			edit: func(cfg *Config) {
				cfg.Heartbeat.Routine.SystemJobs.FxEmbedDaily.ActorID = "ao"
			},
		},
		{
			name: "enabled canonical owner is valid",
			edit: func(cfg *Config) {
				cfg.Heartbeat.AgentSchedulerEnabled = true
				cfg.Heartbeat.Routine.SystemJobs.FxEmbedDaily = RoutineSystemJobConfig{Enabled: true, ActorID: "ao"}
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var cfg Config
			test.edit(&cfg)
			err := cfg.validateRoutineSystemJobsConfig()
			if test.wantErr == "" {
				if err != nil {
					t.Fatalf("valid config rejected: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), test.wantErr) {
				t.Fatalf("validation error = %v, want substring %q", err, test.wantErr)
			}
		})
	}
}
