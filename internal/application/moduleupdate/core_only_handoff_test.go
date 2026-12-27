package moduleupdate

import (
	"strings"
	"testing"
	"time"
)

func TestCoreOnlyGatewayHandoff(t *testing.T) {
	now := time.Now()
	h := func(pid int, id string) Witness {
		return Witness{Known: true, Running: true, Healthy: true, PID: pid, Epoch: id + "-epoch", Identity: Identity{Version: "version", Digest: strings.Repeat("a", 64), ExecutableID: id}}
	}
	core, gw := h(1, "core"), h(2, "gateway")
	p := Plan{Request: Request{OperationID: "update-core", ModuleID: "core", ReleaseID: "next"}, ManifestSHA256: strings.Repeat("b", 64), Domain: "local", Services: []Service{{ID: "core-job", Domain: "system", ModuleID: "core"}}, Baseline: map[string]Witness{"core-job": core, "gateway-job": gw}, StartedAt: now.Add(-time.Second), Deadline: now.Add(time.Minute)}
	sha, e := manifestSHA(p)
	if e != nil {
		t.Fatal(e)
	}
	digest := strings.Repeat("d", 64)
	r := CoreGatewayHandoffReceipt{Scope: CoreOnlyRetainedScope, OperationID: p.Request.OperationID, ManifestSHA256: p.ManifestSHA256, PlanSHA256: sha, CoreEpoch: core.Epoch, GatewayServiceID: "gateway-job", Gateway: gw, At: now, CoreAdmissionClosed: true, GatewayCoreAdmissionClosed: true, CompleteAuthoritativeCensus: true, Accepted: 2, Records: []CoreGatewayWorkReceipt{{RequestID: "req-1", GatewayOperationID: "op-1", RequestSHA256: digest, Disposition: CoreGatewayTerminal, GatewayLedgerSHA256: digest, TerminalReceiptSHA256: digest, GatewayDurableOwner: true, TerminalAttested: true}, {RequestID: "req-2", GatewayOperationID: "op-2", RequestSHA256: digest, Disposition: CoreGatewayRetained, GatewayLedgerSHA256: digest, CoreCheckpointSHA256: digest, GatewayDurableOwner: true, CoreCheckpointDurable: true, RetainWithoutReplay: true}}}
	a, e := VerifyCoreOnlyGatewayHandoff(p, "core-job", "gateway-job", r, now, 5*time.Second)
	if e != nil || a.Terminal != 1 || a.Retained != 1 || VerifyCoreHandoffGatewayContinuity(a, gw) != nil {
		t.Fatal("valid separately retained work rejected", e)
	}
	changed := gw
	changed.PID++
	if VerifyCoreHandoffGatewayContinuity(a, changed) == nil {
		t.Fatal("gateway instance change accepted")
	}
	tests := []struct {
		name   string
		change func(*CoreGatewayHandoffReceipt)
	}{
		{"wrong plan", func(v *CoreGatewayHandoffReceipt) { v.PlanSHA256 = digest }},
		{"stale", func(v *CoreGatewayHandoffReceipt) { v.At = now.Add(-time.Minute) }},
		{"unsealed core", func(v *CoreGatewayHandoffReceipt) { v.CoreAdmissionClosed = false }},
		{"unsealed gateway scope", func(v *CoreGatewayHandoffReceipt) { v.GatewayCoreAdmissionClosed = false }},
		{"incomplete census", func(v *CoreGatewayHandoffReceipt) { v.CompleteAuthoritativeCensus = false }},
		{"unknown effects", func(v *CoreGatewayHandoffReceipt) { v.Unknown = 1 }},
		{"missing accepted", func(v *CoreGatewayHandoffReceipt) { v.Accepted++ }},
		{"wrong core epoch", func(v *CoreGatewayHandoffReceipt) { v.CoreEpoch = "other" }},
		{"gateway restarted", func(v *CoreGatewayHandoffReceipt) { v.Gateway.PID++ }},
		{"duplicate request", func(v *CoreGatewayHandoffReceipt) { v.Records[1].RequestID = v.Records[0].RequestID }},
		{"duplicate gateway operation", func(v *CoreGatewayHandoffReceipt) { v.Records[1].GatewayOperationID = v.Records[0].GatewayOperationID }},
		{"no durable custody", func(v *CoreGatewayHandoffReceipt) { v.Records[1].GatewayDurableOwner = false }},
		{"no durable core checkpoint", func(v *CoreGatewayHandoffReceipt) { v.Records[1].CoreCheckpointDurable = false }},
		{"unsafe redispatch", func(v *CoreGatewayHandoffReceipt) { v.Records[1].RetainWithoutReplay = false }},
		{"transport alone terminal", func(v *CoreGatewayHandoffReceipt) { v.Records[0].TerminalAttested = false }},
		{"unknown disposition", func(v *CoreGatewayHandoffReceipt) { v.Records[1].Disposition = "unknown" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			z := r
			z.Records = append([]CoreGatewayWorkReceipt(nil), r.Records...)
			tt.change(&z)
			if _, e := VerifyCoreOnlyGatewayHandoff(p, "core-job", "gateway-job", z, now, 5*time.Second); e == nil {
				t.Fatal("unsafe handoff accepted")
			}
		})
	}
	p.Services = append(p.Services, Service{ID: "gateway-job", Domain: "system", ModuleID: "gateway"})
	if _, e := VerifyCoreOnlyGatewayHandoff(p, "core-job", "gateway-job", r, now, 5*time.Second); e == nil {
		t.Fatal("handoff cannot authorize stopping Gateway")
	}
}
