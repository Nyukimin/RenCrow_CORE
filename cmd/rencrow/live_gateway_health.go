package main

import (
	"context"
	"net/http"
	"time"

	domainhealth "github.com/Nyukimin/RenCrow_CORE/internal/domain/health"
)

// This replaces only the old static alias/required-target checks when the owner
// explicitly enables live control. A missing control endpoint, unverified
// intent or disabled target that is not explicitly acknowledged by Gateway
// can never be treated as a healthy planned OFF.
type liveGatewayHealthCheck struct {
	client        *liveGatewayOwnerClient
	alias, apiKey string
}

func (c *liveGatewayHealthCheck) Name() string {
	if c.alias == "" {
		return "rencrow_llm_gateway_required_targets"
	}
	return "rencrow_llm_gateway_" + c.alias
}
func (c *liveGatewayHealthCheck) Run(ctx context.Context) domainhealth.CheckResult {
	start := time.Now()
	result := func(status domainhealth.Status, msg string, details map[string]any) domainhealth.CheckResult {
		return domainhealth.CheckResult{Name: c.Name(), Status: status, Message: msg, Details: details, Duration: time.Since(start)}
	}
	if c.client == nil {
		return result(domainhealth.StatusDown, "authenticated Gateway control unavailable", nil)
	}
	for attempt := 0; attempt < 2; attempt++ {
		owner, _, err := c.client.snapshot(ctx)
		if err != nil {
			return result(domainhealth.StatusDown, "authenticated Gateway intent unavailable", nil)
		}
		if c.alias != "" {
			var models struct {
				Revision *uint64 `json:"control_revision"`
				Data     []struct {
					ID    string `json:"id"`
					Alive *bool  `json:"alive,omitempty"`
				} `json:"data"`
			}
			_, err = c.client.jsonRequest(ctx, http.MethodGet, "/v1/models", nil, []byte(c.apiKey), &models)
			if err != nil || models.Revision == nil || models.Data == nil {
				return result(domainhealth.StatusDown, "Gateway model catalog unavailable", nil)
			}
			if *models.Revision != *owner.Revision {
				continue
			}
			enabled, known := owner.EnabledAliases[c.alias]
			listed := false
			alive := true
			for _, m := range models.Data {
				if m.ID == c.alias {
					if listed {
						return result(domainhealth.StatusDown, "duplicate execution alias", nil)
					}
					listed = true
					if m.Alive != nil {
						alive = *m.Alive
					}
				}
			}
			if !known || listed != enabled || (enabled && !alive) {
				return result(domainhealth.StatusDown, "execution alias contradicts current owner intent or is unavailable", nil)
			}
			if !enabled {
				return result(domainhealth.StatusOK, "execution alias intentionally OFF", map[string]any{"intentional_off": true})
			}
			return result(domainhealth.StatusOK, "execution alias ready", nil)
		}
		var ready struct {
			OK       bool              `json:"ok"`
			Status   string            `json:"status"`
			Service  string            `json:"service"`
			Revision *uint64           `json:"control_revision"`
			Targets  map[string]string `json:"targets"`
			Excluded []string          `json:"excluded_targets"`
		}
		_, err = c.client.jsonRequest(ctx, http.MethodGet, "/health/ready", nil, []byte(c.apiKey), &ready)
		if err != nil || ready.Revision == nil || !ready.OK || ready.Status != "ready" || ready.Service != "rencrow-llm" {
			return result(domainhealth.StatusDown, "Gateway mandatory target readiness unavailable", nil)
		}
		if *ready.Revision != *owner.Revision {
			continue
		}
		if len(ready.Targets) != len(owner.EnabledTargets) {
			return result(domainhealth.StatusDown, "Gateway owner target set differs", nil)
		}
		excluded := map[string]bool{}
		for _, id := range ready.Excluded {
			if excluded[id] || ready.Targets[id] == "" {
				return result(domainhealth.StatusDown, "invalid Gateway exclusion set", nil)
			}
			excluded[id] = true
		}
		disabled := 0
		mandatory := 0
		for id, on := range owner.EnabledTargets {
			bootOptional := owner.BootOptionalTargets[id]
			if !bootOptional {
				mandatory++
			}
			v, exists := ready.Targets[id]
			if !exists {
				return result(domainhealth.StatusDown, "Gateway target missing", nil)
			}
			if !on {
				if v != "disabled" || !excluded[id] {
					return result(domainhealth.StatusDown, "owner OFF not applied", nil)
				}
				disabled++
				continue
			}
			if bootOptional && v == "excluded" && excluded[id] {
				continue
			}
			if v != "ready" || excluded[id] {
				return result(domainhealth.StatusDown, "enabled Gateway target not ready", nil)
			}
		}
		if mandatory == 0 {
			return result(domainhealth.StatusDown, "Gateway required boot target set invalid", nil)
		}
		return result(domainhealth.StatusOK, "Gateway mandatory targets ready; owner OFF acknowledged", map[string]any{"intentional_off_count": disabled})
	}
	return result(domainhealth.StatusDown, "Gateway control revision changed during health verification", nil)
}
