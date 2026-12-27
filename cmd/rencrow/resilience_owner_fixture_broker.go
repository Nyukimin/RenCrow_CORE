package main

// Strict separate scope for the initial real privileged-path acceptance.
// No production Module/Service/Release can be admitted by this policy.
import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/moduleupdate"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"time"
)

const (
	ownerFixtureDir              = "/Library/Application Support/RenCrow/owner-module-update-fixture"
	ownerFixtureBrokerLabel      = "com.rencrow.owner-module-update.fixture"
	ownerFixtureJobLabel         = "com.rencrow.owner-module-update.fixture-job"
	ownerFixtureBrokerIdentifier = "com.rencrow.owner-module-update.fixture.broker"
	ownerFixtureClientIdentifier = "com.rencrow.owner-module-update.fixture.client"
	ownerFixtureLivePath         = ownerFixtureDir + "/fixture-live"
	ownerFixtureJobPlist         = "/Library/LaunchDaemons/" + ownerFixtureJobLabel + ".plist"
	ownerFixtureBrokerPlist      = "/Library/LaunchDaemons/" + ownerFixtureBrokerLabel + ".plist"
)

type ownerFixturePolicy struct {
	Schema           string                       `json:"schema"`
	ExpiresAt        time.Time                    `json:"expires_at"`
	BrokerMode       string                       `json:"broker_mode,omitempty"`
	BrokerSHA256     string                       `json:"broker_sha256,omitempty"`
	BrokerIdentifier string                       `json:"broker_identifier"`
	BrokerTeamID     string                       `json:"broker_team_id"`
	BrokerCDHash     string                       `json:"broker_cdhash"`
	Policy           resilienceModuleBrokerPolicy `json:"policy"`
}

func (p ownerFixturePolicy) validBrokerMode() bool {
	if p.Policy.Owner == nil {
		return false
	}
	if p.BrokerMode == "adhoc-exact-fixture" {
		return p.BrokerTeamID == "" && p.Policy.Owner.Mode == p.BrokerMode && resilienceStackStateHashPattern.MatchString(p.BrokerSHA256)
	}
	return (p.BrokerMode == "" || p.BrokerMode == "apple-signed") && moduleOwnerTeam.MatchString(p.BrokerTeamID) && p.Policy.Owner.Mode != "adhoc-exact-fixture"
}
func validateOwnerFixturePolicy(p ownerFixturePolicy, now time.Time) error {
	m := p.Policy.Manifest
	if p.Schema != "rencrow.owner-fixture/v1" || !p.ExpiresAt.After(now) || p.ExpiresAt.Sub(now) > 5*time.Minute || p.BrokerIdentifier != ownerFixtureBrokerIdentifier || !p.validBrokerMode() || !moduleOwnerCDHash.MatchString(p.BrokerCDHash) || p.Policy.Schema != resilienceModuleBrokerSchema || p.Policy.BudgetSeconds <= 0 || p.Policy.BudgetSeconds > 60 || p.Policy.Owner == nil || p.Policy.Owner.Identifier != ownerFixtureClientIdentifier || !resilienceStackStateHashPattern.MatchString(p.Policy.ArtifactCatalogSHA256) || !resilienceStackStateHashPattern.MatchString(p.Policy.LaunchPlanSHA256) || m.Domain != "owner-fixture" || len(m.Modules) != 1 || len(m.Services) != 1 || len(p.Policy.Bindings) != 1 || len(p.Policy.RuntimeContinuityServices) != 0 {
		return moduleupdate.ErrDenied
	}
	if _, e := p.Policy.Owner.verificationKey(); e != nil {
		return e
	}
	mod, ok := m.Modules["fixture"]
	if !ok || mod.ID != "fixture" || mod.ProtectedOnly || !reflect.DeepEqual(mod.Services, []string{"fixture-job"}) || len(mod.Releases) != 2 {
		return moduleupdate.ErrDenied
	}
	if svc, ok := m.Services["fixture-job"]; !ok || svc.ID != "fixture-job" || svc.ModuleID != "fixture" || svc.Domain != "system" || svc.IntentionallyStopped || len(svc.DependsOn) != 0 || len(svc.ToleratesProviderRestart) != 0 {
		return moduleupdate.ErrDenied
	}
	if p.Policy.Bindings["fixture-job"] != (resilienceModuleBinding{Label: ownerFixtureJobLabel, Domain: "system"}) {
		return moduleupdate.ErrDenied
	}
	for _, rid := range []string{"fixture-v1", "fixture-v2"} {
		r, ok := mod.Releases[rid]
		if !ok || r.ID != rid || len(r.Artifacts) != 1 || r.Artifacts["fixture-job"].ServiceID != "fixture-job" || !resilienceStackStateHashPattern.MatchString(r.Artifacts["fixture-job"].Identity.Digest) {
			return moduleupdate.ErrDenied
		}
	}
	return nil
}
func allowedOwnerFixtureInvocation(i moduleupdate.OwnerInvocation) bool {
	r := i.Request
	return (i.Operation == moduleupdate.OwnerBegin || i.Operation == moduleupdate.OwnerRecover) && r.ModuleID == "fixture" && ((r.OperationID == "fixture-first-acceptance" && r.ReleaseID == "fixture-v2") || (r.OperationID == "fixture-restore" && r.ReleaseID == "fixture-v1") || (r.OperationID == "fixture-failure-acceptance" && r.ReleaseID == "fixture-v2"))
}

type ownerFixtureInvocationPolicy struct{ owner resilienceModuleOwnerPolicy }

func (p ownerFixtureInvocationPolicy) Permit(ctx context.Context, peer moduleupdate.PeerIdentity, i moduleupdate.OwnerInvocation) (moduleupdate.OwnerPolicyBinding, error) {
	if !allowedOwnerFixtureInvocation(i) {
		return moduleupdate.OwnerPolicyBinding{}, moduleupdate.ErrDenied
	}
	return p.owner.Permit(ctx, peer, i)
}
func readOwnerFixturePolicy() (ownerFixturePolicy, error) {
	var p ownerFixturePolicy
	if os.Geteuid() != 0 {
		return p, moduleupdate.ErrDenied
	}
	path := filepath.Join(ownerFixtureDir, "fixture-policy.json")
	f, e := os.Open(path)
	if e != nil {
		return p, e
	}
	defer f.Close()
	if e = verifyModuleRootPolicyDescriptor(path, f); e != nil {
		return p, e
	}
	raw, e := io.ReadAll(io.LimitReader(f, (1<<20)+1))
	if e != nil || len(raw) > 1<<20 || !uniqueModulePolicyJSON(raw) {
		return p, moduleupdate.ErrDenied
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if e = d.Decode(&p); e != nil {
		return ownerFixturePolicy{}, moduleupdate.ErrDenied
	}
	var x any
	if e = d.Decode(&x); !errors.Is(e, io.EOF) {
		return ownerFixturePolicy{}, moduleupdate.ErrDenied
	}
	return p, validateOwnerFixturePolicy(p, time.Now())
}

// Nonprivileged data-only preflight for the one-time acceptance installer.
// Input is bounded canonical JSON on stdin; no caller path, command, listener,
// signature creation, file write or root action. Outputs only policy digests.
func cmdOwnerFixturePreflight() {
	if len(os.Args) != 2 {
		os.Exit(2)
	}
	raw, e := io.ReadAll(io.LimitReader(os.Stdin, (1<<20)+1))
	if e != nil || len(raw) > 1<<20 || !uniqueModulePolicyJSON(raw) {
		os.Exit(2)
	}
	var p ownerFixturePolicy
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if e = d.Decode(&p); e != nil || validateOwnerFixturePolicy(p, time.Now()) != nil {
		os.Exit(2)
	}
	b, e := moduleOwnerPolicyBinding(p.Policy)
	if e != nil {
		os.Exit(2)
	}
	out, _ := json.Marshal(b)
	fmt.Println(string(out))
}
