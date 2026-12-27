package main

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/application/agentheartbeat"
	domainconversation "github.com/Nyukimin/RenCrow_CORE/internal/domain/conversation"
)

var errBoardThreadCapacity = errors.New("verified BOARD route capacity unavailable")

// Only the named, reviewed communication-only paths. Aliases correspond to the
// same actual provider construction in llm_runtime_factory.go. Legacy Mio and
// generic worker/tool/game routes are not eligible.
func boardThreadExecutionAlias(actor string) (alias, role string, ok bool) {
	switch actor {
	case "shiro":
		return "shiro", "chatworker", true
	case "midori":
		return "midori", "wild", true
	case "kuro":
		return "kuro-board-chat", "board-chat", true
	default:
		if domainconversation.IsBoardSpeechCharacter(actor) {
			return actor + "-board-chat", "board-chat", true
		}
	}
	return "", "", false
}

type boardThreadRouteCapacity struct {
	revision                                 uint64
	alias, target, group                     string
	targetCapacity, groupCapacity, effective int
}

func boardThreadCapacityFromOwner(owner liveGatewaySnapshot, actor string) (boardThreadRouteCapacity, error) {
	alias, role, ok := boardThreadExecutionAlias(actor)
	a, found := owner.Aliases[alias]
	if !ok || !found || !owner.valid() || !owner.EnabledAliases[alias] || !owner.EnabledTargets[a.TargetID] ||
		a.AgentID != actor || a.ExecutionRole != role || a.TargetCapacity == nil || a.EffectiveCapacity == nil ||
		a.CapacityState != "last_observed_usable" || *a.TargetCapacity < 1 || *a.EffectiveCapacity < 1 {
		return boardThreadRouteCapacity{}, errBoardThreadCapacity
	}
	g := 0
	want := *a.TargetCapacity
	if a.ResourceGroup != "" {
		if a.ResourceGroupCapacity == nil || *a.ResourceGroupCapacity < 1 {
			return boardThreadRouteCapacity{}, errBoardThreadCapacity
		}
		g = *a.ResourceGroupCapacity
		if g < want {
			want = g
		}
	} else if a.ResourceGroupCapacity != nil {
		return boardThreadRouteCapacity{}, errBoardThreadCapacity
	}
	if want != *a.EffectiveCapacity {
		return boardThreadRouteCapacity{}, errBoardThreadCapacity
	}
	return boardThreadRouteCapacity{revision: *owner.Revision, alias: alias, target: a.TargetID, group: a.ResourceGroup, targetCapacity: *a.TargetCapacity, groupCapacity: g, effective: want}, nil
}

// The authenticated owner snapshot is the sole capacity inventory. A fresh
// same-revision readiness and model-catalog check establishes its current use,
// not physical parallel safety. No new generation/probe or copied quota.
func (c *liveGatewayOwnerClient) boardThreadRouteCapacity(ctx context.Context, actor, apiKey string) (boardThreadRouteCapacity, error) {
	if c == nil || ctx == nil {
		return boardThreadRouteCapacity{}, errBoardThreadCapacity
	}
	owner, _, err := c.snapshot(ctx)
	if err != nil {
		return boardThreadRouteCapacity{}, errBoardThreadCapacity
	}
	cap, err := boardThreadCapacityFromOwner(owner, actor)
	if err != nil {
		return boardThreadRouteCapacity{}, err
	}
	var ready struct {
		OK       bool              `json:"ok"`
		Status   string            `json:"status"`
		Service  string            `json:"service"`
		Revision *uint64           `json:"control_revision"`
		Targets  map[string]string `json:"targets"`
		Excluded []string          `json:"excluded_targets"`
	}
	_, err = c.jsonRequest(ctx, http.MethodGet, "/health/ready", nil, []byte(apiKey), &ready)
	if err != nil || !ready.OK || ready.Status != "ready" || ready.Service != "rencrow-llm" || ready.Revision == nil || *ready.Revision != cap.revision || ready.Targets[cap.target] != "ready" {
		return boardThreadRouteCapacity{}, errBoardThreadCapacity
	}
	for _, id := range ready.Excluded {
		if id == cap.target {
			return boardThreadRouteCapacity{}, errBoardThreadCapacity
		}
	}
	var models struct {
		Revision *uint64 `json:"control_revision"`
		Data     []struct {
			ID    string `json:"id"`
			Alive *bool  `json:"alive,omitempty"`
		} `json:"data"`
	}
	_, err = c.jsonRequest(ctx, http.MethodGet, "/v1/models", nil, []byte(apiKey), &models)
	if err != nil || models.Revision == nil || *models.Revision != cap.revision {
		return boardThreadRouteCapacity{}, errBoardThreadCapacity
	}
	count := 0
	for _, m := range models.Data {
		if m.ID == cap.alias {
			count++
			if m.Alive == nil || !*m.Alive {
				return boardThreadRouteCapacity{}, errBoardThreadCapacity
			}
		}
	}
	if count != 1 {
		return boardThreadRouteCapacity{}, errBoardThreadCapacity
	}
	return cap, nil
}
func (c *boardCommunicationComposition) boardThreadReplyOnlyEligible(actor string) bool {
	if c == nil || c.peerResponder == nil || c.deps.PeerChat != c.peerResponder || !c.deps.UsePrincipalScopedPins ||
		actor != string(c.peerResponder.Actor()) || c.peerResponder.Purpose() != domainconversation.PurposeExternalPeer ||
		actor != c.deps.Pin.PrincipalID || actor != boardInboxScopeActorID(c.deps.InboxScope) {
		return false
	}
	if _, _, ok := boardThreadExecutionAlias(actor); !ok {
		return false
	}
	// A custom callback can run actor-wide operations; exclude it. Only the
	// original reply-only composition's canonical journal/callbacks are reviewed.
	p := c.deps.Peer
	return p.FindAccepted == nil && p.Accept == nil && p.Process == nil && p.HasOutcome == nil && p.Correlate == nil && p.ValidateFollowup == nil
}

// Future explicit integration only: a physical witness is required in addition
// to the owner's logical slot request and actual Gateway gate quota. No
// production source supplies such a witness yet. Synthetic integration can
// inject it for an isolated fake route; absent/failed evidence is serial safe.
type boardThreadEngineWitness func(boardThreadRouteCapacity) bool

func (c *boardCommunicationComposition) planOwnerBoardThreadWork(ctx context.Context, actor string, s *agentheartbeat.Scheduler, g *liveGatewayOwnerClient, apiKey string, verified boardThreadEngineWitness) (agentheartbeat.Work, bool, error) {
	serial := func() (agentheartbeat.Work, bool, error) { return c.PlanScheduledBoardWork(ctx, actor) }
	if s == nil || s.BoardThreadSlots(actor) != 2 || !c.boardThreadReplyOnlyEligible(actor) || g == nil || verified == nil {
		return serial()
	}
	// Discovery's existing deadline must leave time for normal BOARD fallback.
	capCtx, cancel := context.WithTimeout(ctx, 400*time.Millisecond)
	cap, err := g.boardThreadRouteCapacity(capCtx, actor, apiKey)
	cancel()
	if err != nil || cap.effective < 2 || !verified(cap) {
		return serial()
	}
	policy := boardThreadBatchPolicy{limit: 2, canContinue: func(runCtx context.Context, actor string) bool {
		if !s.CanContinueOwnerBoardBatch(runCtx, actor) {
			return false
		}
		child, cancel := context.WithTimeout(runCtx, 400*time.Millisecond)
		defer cancel()
		now, _, err := g.snapshot(child)
		if err != nil {
			return false
		}
		next, err := boardThreadCapacityFromOwner(now, actor)
		// A live route switch or last observed failure stops further lane admission.
		// Already admitted children retain the original scheduler/claim contracts;
		// Gateway itself owns and enforces physical limits at generation time.
		return err == nil && next == cap && verified(next) && s.CanContinueOwnerBoardBatch(runCtx, actor)
	}}
	return c.planThreadBatchWork(ctx, actor, policy)
}

// Startup capability inventory contains only source wiring for an explicitly
// attested engine witness. The runtime must still revalidate its actual
// composition, owner intent, fresh capacity and witness before each batch.
func reviewedBoardThreadBatchActors(boots map[string]*boardCommunicationBoot, verified boardThreadEngineWitness) map[string]bool {
	if verified == nil {
		return nil
	}
	out := map[string]bool{}
	for actor, boot := range boots {
		if _, _, ok := boardThreadExecutionAlias(actor); !ok || boot == nil || boot.peerChat == nil {
			continue
		}
		if string(boot.peerChat.Actor()) != actor || boot.peerChat.Purpose() != domainconversation.PurposeExternalPeer ||
			boot.inboxScope.ResponderActorID != actor || boot.settings.ExpectedPrincipalID != actor {
			continue
		}
		out[actor] = true
	}
	return out
}
