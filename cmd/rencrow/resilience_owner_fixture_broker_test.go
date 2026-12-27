package main

import (
	"github.com/Nyukimin/RenCrow_CORE/internal/application/moduleupdate"
	"strings"
	"testing"
	"time"
)

func newFixturePolicyForTest(t *testing.T) ownerFixturePolicy {
	p, _, _, _ := fixtureEnrolledOwner(t)
	p.Owner.Identifier = ownerFixtureClientIdentifier
	old := moduleupdate.Identity{Version: strings.Repeat("a", 40), Digest: strings.Repeat("a", 64), ExecutableID: "old"}
	newID := moduleupdate.Identity{Version: strings.Repeat("b", 40), Digest: strings.Repeat("b", 64), ExecutableID: "new"}
	m := moduleupdate.Manifest{Domain: "owner-fixture", Modules: map[string]moduleupdate.Module{"fixture": {ID: "fixture", Services: []string{"fixture-job"}, Releases: map[string]moduleupdate.Release{"fixture-v1": {ID: "fixture-v1", Artifacts: map[string]moduleupdate.Artifact{"fixture-job": {ServiceID: "fixture-job", Identity: old}}}, "fixture-v2": {ID: "fixture-v2", Artifacts: map[string]moduleupdate.Artifact{"fixture-job": {ServiceID: "fixture-job", Identity: newID}}}}}}, Services: map[string]moduleupdate.Service{"fixture-job": {ID: "fixture-job", ModuleID: "fixture", Domain: "system"}}}
	p.Schema = resilienceModuleBrokerSchema
	p.BudgetSeconds = 60
	p.LaunchPlanSHA256 = strings.Repeat("c", 64)
	p.ArtifactCatalogSHA256 = strings.Repeat("d", 64)
	p.Manifest = m
	p.Bindings = map[string]resilienceModuleBinding{"fixture-job": {Label: ownerFixtureJobLabel, Domain: "system"}}
	return ownerFixturePolicy{Schema: "rencrow.owner-fixture/v1", ExpiresAt: time.Now().Add(time.Minute), BrokerIdentifier: ownerFixtureBrokerIdentifier, BrokerTeamID: "ABCDEFGHIJ", BrokerCDHash: strings.Repeat("e", 40), Policy: p}
}
func TestResilienceStackFixturePolicyNeverGrantsProductionScope(t *testing.T) {
	ok := newFixturePolicyForTest(t)
	if e := validateOwnerFixturePolicy(ok, time.Now()); e != nil {
		t.Fatal(e)
	}
	for _, name := range []string{"expired", "long-ttl", "wrong-broker", "production-label", "extra-module", "production-dependency", "unexpected-release"} {
		t.Run(name, func(t *testing.T) {
			p := newFixturePolicyForTest(t)
			switch name {
			case "expired":
				p.ExpiresAt = time.Now().Add(-time.Second)
			case "long-ttl":
				p.ExpiresAt = time.Now().Add(6 * time.Minute)
			case "wrong-broker":
				p.BrokerIdentifier = "com.rencrow.owner-module-update"
			case "production-label":
				p.Policy.Bindings["fixture-job"] = resilienceModuleBinding{Label: "com.rencrow.core", Domain: "system"}
			case "extra-module":
				p.Policy.Manifest.Modules["core"] = moduleupdate.Module{ID: "core"}
			case "production-dependency":
				v := p.Policy.Manifest.Services["fixture-job"]
				v.DependsOn = []string{"core"}
				p.Policy.Manifest.Services["fixture-job"] = v
			case "unexpected-release":
				m := p.Policy.Manifest.Modules["fixture"]
				m.Releases["anything"] = moduleupdate.Release{ID: "anything"}
				p.Policy.Manifest.Modules["fixture"] = m
			}
			if e := validateOwnerFixturePolicy(p, time.Now()); e == nil {
				t.Fatal("unexpected scope admitted")
			}
		})
	}
	for _, i := range []moduleupdate.OwnerInvocation{{Operation: moduleupdate.OwnerBegin, Request: moduleupdate.Request{OperationID: "fixture-first-acceptance", ModuleID: "fixture", ReleaseID: "fixture-v2"}}, {Operation: moduleupdate.OwnerBegin, Request: moduleupdate.Request{OperationID: "fixture-restore", ModuleID: "fixture", ReleaseID: "fixture-v1"}}, {Operation: moduleupdate.OwnerRecover, Request: moduleupdate.Request{OperationID: "fixture-failure-acceptance", ModuleID: "fixture", ReleaseID: "fixture-v2"}}} {
		if !allowedOwnerFixtureInvocation(i) {
			t.Fatal("exact approved fixture operation refused")
		}
		i.Request.ModuleID = "core"
		if allowedOwnerFixtureInvocation(i) {
			t.Fatal("production target admitted")
		}
	}
}

func TestResilienceStackFixtureAdHocModePinsExactArtifactWithoutProductionGrant(t *testing.T) {
	p := newFixturePolicyForTest(t)
	p.BrokerMode = "adhoc-exact-fixture"
	p.BrokerTeamID = ""
	p.BrokerSHA256 = strings.Repeat("b", 64)
	p.Policy.Owner.Mode = p.BrokerMode
	p.Policy.Owner.TeamID = ""
	p.Policy.Owner.ArtifactSHA256 = strings.Repeat("c", 64)
	if e := validateOwnerFixturePolicy(p, time.Now()); e != nil {
		t.Fatal(e)
	}
	p.Policy.Owner.ArtifactSHA256 = ""
	if e := validateOwnerFixturePolicy(p, time.Now()); e == nil {
		t.Fatal("missing full SHA allowed")
	}
	p.Policy.Owner.ArtifactSHA256 = strings.Repeat("c", 64)
	p.Policy.Owner.Identifier = "com.rencrow.owner-module-update"
	if _, e := p.Policy.Owner.verificationKey(); e == nil {
		t.Fatal("fixture adhoc identity admitted as production owner")
	}
	p.Policy.Owner.Identifier = ownerFixtureClientIdentifier
	p.BrokerTeamID = "ABCDEFGHIJ"
	if e := validateOwnerFixturePolicy(p, time.Now()); e == nil {
		t.Fatal("mixed signature modes admitted")
	}
}
