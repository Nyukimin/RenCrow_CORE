package moduleupdate

// CORE-only continuation is deliberately distinct from physical engine
// drain and general module update authorization. It can only validate the
// consistency of independently obtained, durable owner evidence for a plan
// which replaces CORE while the same Gateway instance remains protected.
// Current external engines are not presumed to implement this protocol.
// This contract neither cancels a request nor grants AllProcessWorkAttested.

import (
	"time"
)

const CoreOnlyRetainedScope = "core-only-retained-gateway-work"

type RetainedWorkDisposition string

const (
	CoreGatewayTerminal RetainedWorkDisposition = "terminal"
	CoreGatewayRetained RetainedWorkDisposition = "retained-by-gateway"
)

// All fields must come from trusted, exact owner/journal readers; these
// are not request JSON, engine response text or inferred transport counters.
type CoreGatewayWorkReceipt struct {
	RequestID, GatewayOperationID, RequestSHA256                                      string
	Disposition                                                                       RetainedWorkDisposition
	GatewayLedgerSHA256, CoreCheckpointSHA256, TerminalReceiptSHA256                  string
	GatewayDurableOwner, CoreCheckpointDurable, RetainWithoutReplay, TerminalAttested bool
}

type CoreGatewayHandoffReceipt struct {
	Scope, OperationID, ManifestSHA256, PlanSHA256, CoreEpoch                    string
	GatewayServiceID                                                             string
	Gateway                                                                      Witness
	At                                                                           time.Time
	CoreAdmissionClosed, GatewayCoreAdmissionClosed, CompleteAuthoritativeCensus bool
	Accepted, Unknown                                                            int
	Records                                                                      []CoreGatewayWorkReceipt
}

type VerifiedCoreGatewayHandoff struct {
	Scope, OperationID, PlanSHA256 string
	GatewayServiceID               string
	Gateway                        Witness
	ReceiptSHA256                  string
	Terminal, Retained             int
}

// VerifyCoreOnlyGatewayHandoff admits only this scoped continuation proof.
// coreServiceID/gatewayServiceID are fixed by the trusted production owner
// adapter, never an operator-supplied route. The accepted operation list
// must cover the entire old CORE epoch under an authoritative seal.
// Other CORE owners and actual release/monitor authority remain mandatory.
func VerifyCoreOnlyGatewayHandoff(p Plan, coreServiceID, gatewayServiceID string, r CoreGatewayHandoffReceipt, now time.Time, maxAge time.Duration) (VerifiedCoreGatewayHandoff, error) {
	zero := VerifiedCoreGatewayHandoff{}
	if p.Request.ModuleID != "core" || !idPattern.MatchString(coreServiceID) || !idPattern.MatchString(gatewayServiceID) || coreServiceID == gatewayServiceID || len(p.Services) != 1 || p.Services[0].ID != coreServiceID || p.Services[0].ModuleID != "core" || maxAge <= 0 || maxAge > 30*time.Second || r.At.IsZero() || r.At.After(now) || now.Sub(r.At) > maxAge || !now.Before(p.Deadline) {
		return zero, ErrDenied
	}
	core, ok := p.Baseline[coreServiceID]
	gw, gok := p.Baseline[gatewayServiceID]
	if !ok || !healthy(core) || !gok || !healthy(gw) || r.GatewayServiceID != gatewayServiceID || r.Gateway != gw || r.CoreEpoch != core.Epoch {
		return zero, ErrDenied
	}
	sha, e := manifestSHA(p)
	if e != nil || r.Scope != CoreOnlyRetainedScope || r.OperationID != p.Request.OperationID || r.PlanSHA256 != sha || r.ManifestSHA256 != p.ManifestSHA256 || !r.CoreAdmissionClosed || !r.GatewayCoreAdmissionClosed || !r.CompleteAuthoritativeCensus || r.Accepted < 0 || r.Accepted != len(r.Records) || r.Unknown != 0 {
		return zero, ErrDenied
	}
	ids, ops := map[string]bool{}, map[string]bool{}
	terminal, retained := 0, 0
	for _, w := range r.Records {
		if !idPattern.MatchString(w.RequestID) || !idPattern.MatchString(w.GatewayOperationID) || !digestPattern.MatchString(w.RequestSHA256) || !digestPattern.MatchString(w.GatewayLedgerSHA256) || ids[w.RequestID] || ops[w.GatewayOperationID] || !w.GatewayDurableOwner {
			return zero, ErrDenied
		}
		ids[w.RequestID] = true
		ops[w.GatewayOperationID] = true
		switch w.Disposition {
		case CoreGatewayTerminal:
			if !w.TerminalAttested || !digestPattern.MatchString(w.TerminalReceiptSHA256) || w.CoreCheckpointSHA256 != "" || w.CoreCheckpointDurable || w.RetainWithoutReplay {
				return zero, ErrDenied
			}
			terminal++
		case CoreGatewayRetained:
			if !w.CoreCheckpointDurable || !w.RetainWithoutReplay || !digestPattern.MatchString(w.CoreCheckpointSHA256) || w.TerminalAttested || w.TerminalReceiptSHA256 != "" {
				return zero, ErrDenied
			}
			retained++
		default:
			return zero, ErrDenied
		}
	}
	digest, e := manifestSHA(r)
	if e != nil {
		return zero, e
	}
	return VerifiedCoreGatewayHandoff{Scope: CoreOnlyRetainedScope, OperationID: r.OperationID, PlanSHA256: sha, GatewayServiceID: gatewayServiceID, Gateway: gw, ReceiptSHA256: digest, Terminal: terminal, Retained: retained}, nil
}

// Revalidate immediately before and after a CORE-only transition. A
// Gateway restart or changed instance is not safe continuation, even if a
// new process answers health HTTP. Recovery must retain unknown work and
// reconcile the exact admitted operation instead of dispatching again.
func VerifyCoreHandoffGatewayContinuity(w VerifiedCoreGatewayHandoff, actual Witness) error {
	if w.Scope != CoreOnlyRetainedScope || !digestPattern.MatchString(w.PlanSHA256) || !digestPattern.MatchString(w.ReceiptSHA256) || !healthy(w.Gateway) || actual != w.Gateway {
		return ErrDeploymentUnproven
	}
	return nil
}
