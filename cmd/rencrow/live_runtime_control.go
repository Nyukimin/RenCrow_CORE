package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/config"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/agentheartbeat"
)

const (
	liveAgentControlPath    = "/api/v1/runtime-control/agents"
	liveLLMControlPath      = "/api/v1/runtime-control/llm"
	gatewayOwnerControlPath = "/internal/owner/llm-control"
	liveControlClient       = "RenCrow_CMD"
	liveControlProfile      = "runtime-control"
	liveControlBodyLimit    = 64 << 10
)

type liveGatewayAlias struct {
	TargetID              string `json:"target_id"`
	RoleProfile           string `json:"role_profile"`
	AgentID               string `json:"agent_id"`
	ExecutionRole         string `json:"execution_role"`
	ModelRoute            string `json:"model_route"`
	RequestedEnabled      *bool  `json:"requested_enabled"`
	TargetCapacity        *int   `json:"target_capacity,omitempty"`
	ResourceGroup         string `json:"resource_group,omitempty"`
	ResourceGroupCapacity *int   `json:"resource_group_capacity"`
	EffectiveCapacity     *int   `json:"effective_capacity,omitempty"`
	CapacityState         string `json:"capacity_state,omitempty"`
}
type liveGatewaySnapshot struct {
	Status              string                      `json:"status"`
	Revision            *uint64                     `json:"revision"`
	EnabledTargets      map[string]bool             `json:"enabled_targets"`
	EnabledAliases      map[string]bool             `json:"enabled_aliases"`
	BootOptionalTargets map[string]bool             `json:"boot_readiness_optional_targets"`
	Aliases             map[string]liveGatewayAlias `json:"aliases"`
	ModelRoutes         map[string]bool             `json:"model_routes"`
	RollbackAvailable   bool                        `json:"rollback_available"`
}

func (s liveGatewaySnapshot) valid() bool {
	if s.Status != "ok" || s.Revision == nil || len(s.EnabledTargets) == 0 || s.Aliases == nil || s.EnabledAliases == nil || s.ModelRoutes == nil || len(s.BootOptionalTargets) != len(s.EnabledTargets) || len(s.Aliases) != len(s.EnabledAliases) {
		return false
	}
	for id := range s.EnabledTargets {
		if id == "" {
			return false
		}
		if _, ok := s.BootOptionalTargets[id]; !ok {
			return false
		}
	}
	for id, a := range s.Aliases {
		target, okT := s.EnabledTargets[a.TargetID]
		enabled, okA := s.EnabledAliases[id]
		if id == "" || a.TargetID == "" || a.RoleProfile == "" || a.RequestedEnabled == nil || !okA || !okT || enabled != (*a.RequestedEnabled && target) {
			return false
		}
	}
	return true
}

type liveGatewayAction struct {
	Kind        string `json:"kind"`
	ID          string `json:"id,omitempty"`
	Enabled     *bool  `json:"enabled,omitempty"`
	RoleProfile string `json:"role_profile,omitempty"`
	ModelRoute  string `json:"model_route,omitempty"`
}
type liveGatewayApply struct {
	ExpectedRevision *uint64             `json:"expected_revision"`
	Actions          []liveGatewayAction `json:"actions"`
}

func validControlID(v string) bool {
	return v != "" && len(v) <= 512 && strings.TrimSpace(v) == v && !strings.ContainsAny(v, "\r\n\t")
}
func (a liveGatewayApply) valid() bool {
	if a.ExpectedRevision == nil || len(a.Actions) < 1 || len(a.Actions) > 64 {
		return false
	}
	for _, x := range a.Actions {
		switch x.Kind {
		case "alias_enabled", "target_enabled":
			if !validControlID(x.ID) || x.Enabled == nil || x.RoleProfile != "" || x.ModelRoute != "" {
				return false
			}
		case "alias_switch":
			if !validControlID(x.ID) || x.Enabled != nil || !validControlID(x.RoleProfile) || !validControlID(x.ModelRoute) {
				return false
			}
		case "alias_restore":
			if !validControlID(x.ID) || x.Enabled != nil || x.RoleProfile != "" || x.ModelRoute != "" {
				return false
			}
		case "rollback":
			if len(a.Actions) != 1 || x.ID != "" || x.Enabled != nil || x.RoleProfile != "" || x.ModelRoute != "" {
				return false
			}
		default:
			return false
		}
	}
	return true
}

type liveGatewayOwnerClient struct {
	base   string
	token  []byte
	client *http.Client
}

func newLiveGatewayOwnerClient(cfg *config.Config, token []byte, timeout time.Duration) (*liveGatewayOwnerClient, error) {
	if cfg == nil || !cfg.LLMGateway.LiveControlEnabled || !cfg.LLMGateway.Enabled || !cfg.LocalAgentOps.Enabled || len(token) == 0 {
		return nil, errors.New("Gateway owner live control not enabled")
	}
	u, err := url.Parse(strings.TrimSpace(cfg.LLMGateway.BaseURL))
	if err != nil || u == nil || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") || (u.Scheme != "http" && u.Scheme != "https") || net.ParseIP(u.Hostname()) == nil || !net.ParseIP(u.Hostname()).IsLoopback() || u.Port() == "" {
		return nil, errors.New("invalid loopback Gateway owner endpoint")
	}
	// No redirects or environment proxy: owner credentials never leave this
	// exact existing loopback Gateway endpoint.
	c := &http.Client{Timeout: timeout, Transport: &http.Transport{Proxy: nil}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return &liveGatewayOwnerClient{base: strings.TrimRight(u.String(), "/"), token: append([]byte(nil), token...), client: c}, nil
}
func (c *liveGatewayOwnerClient) jsonRequest(ctx context.Context, method, path string, body any, token []byte, out any) (int, error) {
	if c == nil {
		return 0, errors.New("Gateway owner client unavailable")
	}
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, err
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, reader)
	if err != nil {
		return 0, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if len(token) > 0 {
		req.Header.Set("Authorization", "Bearer "+string(token))
	}
	r, err := c.client.Do(req)
	if err != nil {
		return 0, errors.New("Gateway connection unavailable")
	}
	defer r.Body.Close()
	if r.StatusCode != http.StatusOK {
		return r.StatusCode, errors.New("Gateway request rejected")
	}
	d := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	if d.Decode(out) != nil || d.Decode(new(any)) != io.EOF {
		return r.StatusCode, errors.New("Gateway response contract invalid")
	}
	return r.StatusCode, nil
}
func (c *liveGatewayOwnerClient) snapshot(ctx context.Context) (liveGatewaySnapshot, int, error) {
	var s liveGatewaySnapshot
	status, err := c.jsonRequest(ctx, http.MethodGet, gatewayOwnerControlPath, nil, c.token, &s)
	if err == nil && !s.valid() {
		err = errors.New("Gateway owner intent unavailable")
	}
	return s, status, err
}
func (c *liveGatewayOwnerClient) apply(ctx context.Context, a liveGatewayApply) (liveGatewaySnapshot, int, error) {
	var s liveGatewaySnapshot
	if !a.valid() {
		return s, 400, errors.New("invalid Gateway owner action")
	}
	status, err := c.jsonRequest(ctx, http.MethodPost, gatewayOwnerControlPath, a, c.token, &s)
	if err == nil && !s.valid() {
		err = errors.New("Gateway owner action receipt invalid")
	}
	return s, status, err
}

func writeControlJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func decodeControlRequest(w http.ResponseWriter, r *http.Request, v any) bool {
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, liveControlBodyLimit))
	if err != nil {
		return false
	}
	check := json.NewDecoder(bytes.NewReader(b))
	var walk func() bool
	walk = func() bool {
		tok, err := check.Token()
		if err != nil {
			return false
		}
		switch tok {
		case json.Delim('{'):
			seen := map[string]bool{}
			for check.More() {
				k, err := check.Token()
				key, ok := k.(string)
				key = strings.ToLower(key)
				if err != nil || !ok || seen[key] {
					return false
				}
				seen[key] = true
				if !walk() {
					return false
				}
			}
			end, err := check.Token()
			return err == nil && end == json.Delim('}')
		case json.Delim('['):
			for check.More() {
				if !walk() {
					return false
				}
			}
			end, err := check.Token()
			return err == nil && end == json.Delim(']')
		default:
			return true
		}
	}
	if !walk() {
		return false
	}
	if _, err := check.Token(); err != io.EOF {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	return d.Decode(v) == nil && d.Decode(new(any)) == io.EOF
}
func newRuntimeControlHandler(s *agentheartbeat.Scheduler, g *liveGatewayOwnerClient, token []byte) http.HandlerFunc {
	return localOnlyHandler(func(w http.ResponseWriter, r *http.Request) {
		if !authorizedAgentOpsBearer(r.Header, token) {
			writeControlJSON(w, 401, map[string]string{"error": "unauthorized"})
			return
		}
		client, okC := exactlyOneAgentOpsHeader(r.Header, "X-RenCrow-Client")
		profile, okP := exactlyOneAgentOpsHeader(r.Header, "X-RenCrow-Interaction-Profile")
		if !okC || !okP || client != liveControlClient || profile != liveControlProfile {
			writeControlJSON(w, 403, map[string]string{"error": "forbidden"})
			return
		}
		if r.URL.RawQuery != "" || r.URL.ForceQuery {
			writeControlJSON(w, 400, map[string]string{"error": "invalid_query"})
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodPost {
			w.Header().Set("Allow", "GET, POST")
			writeControlJSON(w, 405, map[string]string{"error": "method_not_allowed"})
			return
		}
		switch r.URL.Path {
		case liveAgentControlPath:
			if s == nil {
				writeControlJSON(w, 503, map[string]string{"error": "agent_scheduler_unavailable"})
				return
			}
			if r.Method == http.MethodGet {
				writeControlJSON(w, 200, s.LiveControlSnapshot())
				return
			}
			var wire struct {
				ExpectedRevision *uint64 `json:"expected_revision"`
				RequestID        string  `json:"request_id"`
				AgentID          string  `json:"agent_id,omitempty"`
				Enabled          *bool   `json:"enabled,omitempty"`
				AutonomousDrain  *bool   `json:"autonomous_drain,omitempty"`
				BoardThreadSlots *int    `json:"board_thread_slots,omitempty"`
			}
			if !decodeControlRequest(w, r, &wire) || wire.ExpectedRevision == nil {
				writeControlJSON(w, 400, map[string]string{"error": "invalid_request"})
				return
			}
			v, err := s.ApplyLiveControl(r.Context(), agentheartbeat.LiveControlCommand{ExpectedRevision: *wire.ExpectedRevision, RequestID: wire.RequestID, AgentID: wire.AgentID, Enabled: wire.Enabled, AutonomousDrain: wire.AutonomousDrain, BoardThreadSlots: wire.BoardThreadSlots})
			if err != nil {
				status := 503
				if errors.Is(err, agentheartbeat.ErrLiveControlConflict) {
					status = 409
				} else if errors.Is(err, agentheartbeat.ErrLiveControlInvalid) || errors.Is(err, agentheartbeat.ErrUnknownActor) {
					status = 400
				}
				writeControlJSON(w, status, map[string]any{"error": "agent_control_not_applied", "snapshot": v})
				return
			}
			writeControlJSON(w, 200, v)
		case liveLLMControlPath:
			if g == nil {
				writeControlJSON(w, 503, map[string]string{"error": "gateway_owner_control_unavailable"})
				return
			}
			var v liveGatewaySnapshot
			var status int
			var err error
			if r.Method == http.MethodGet {
				v, status, err = g.snapshot(r.Context())
			} else {
				var a liveGatewayApply
				if !decodeControlRequest(w, r, &a) || !a.valid() {
					writeControlJSON(w, 400, map[string]string{"error": "invalid_request"})
					return
				}
				v, status, err = g.apply(r.Context(), a)
			}
			if err != nil {
				switch status {
				case 400, 409, 422:
				default:
					status = 503
				}
				writeControlJSON(w, status, map[string]string{"error": "gateway_control_unconfirmed"})
				return
			}
			writeControlJSON(w, 200, v)
		default:
			http.NotFound(w, r)
		}
	})
}
func registerRuntimeControlRoutes(mux *http.ServeMux, cfg *config.Config, deps *Dependencies) {
	if mux == nil || cfg == nil || deps == nil || !cfg.LocalAgentOps.Enabled {
		return
	}
	token, err := readAgentOpsToken(cfg.LocalAgentOps.AuthTokenFile)
	if err != nil {
		return
	}
	g, _ := newLiveGatewayOwnerClient(cfg, token, 45*time.Second)
	h := newRuntimeControlHandler(deps.agentHeartbeat, g, token)
	mux.HandleFunc(liveAgentControlPath, h)
	mux.HandleFunc(liveLLMControlPath, h)
}
