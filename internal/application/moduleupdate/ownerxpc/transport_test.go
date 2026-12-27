package ownerxpc

import (
	"context"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/moduleupdate"
	"strings"
	"testing"
)

type enrollmentFixture struct {
	e    Enrollment
	deny bool
}

func (f *enrollmentFixture) VerifyInstalledOwnerEnrollment(context.Context) (Enrollment, error) {
	if f.deny {
		return Enrollment{}, moduleupdate.ErrDenied
	}
	return f.e, nil
}
func fixtureEnrollment() Enrollment {
	return Enrollment{UID: 501, Identifier: "com.example.fixture", TeamID: "ABCD123456", CDHash: strings.Repeat("a", 40), Revision: "fixture-v1"}
}
func TestExactRequirement(t *testing.T) {
	e := fixtureEnrollment()
	r, err := e.requirement()
	if err != nil || !strings.Contains(r, "anchor apple generic and identifier") || !strings.Contains(r, "certificate leaf[subject.OU]") || !strings.Contains(r, "cdhash H\""+e.CDHash+"\"") {
		t.Fatal("missing exact binding")
	}
	for _, bad := range []string{"foo\" or true", "../bad", "", "com.owner\n"} {
		x := e
		x.Identifier = bad
		if _, err = x.requirement(); err == nil {
			t.Fatal("bad identity")
		}
	}
	x := e
	x.CDHash = "*"
	if _, err = x.requirement(); err == nil {
		t.Fatal("wildcard")
	}
	x = e
	x.TeamID = "bad"
	if _, err = x.requirement(); err == nil {
		t.Fatal("team")
	}
}
func TestStrictWire(t *testing.T) {
	for _, p := range []string{`{"kind":"issue","kind":"execute"}`, `{"kind":5}`, `{"kind":null}`, `{"kind":"issue"} {}`, `[]`} {
		if _, e := strictObject([]byte(p)); e == nil {
			t.Fatal("unsafe accepted")
		}
	}
	if _, e := strictObject([]byte(`{"kind":"issue","operation":"begin","operation_id":"op","module_id":"core","release_id":"v1"}`)); e != nil {
		t.Fatal(e)
	}
}
func TestVerifiedDeliveryMustBeLiveAndPinnedEnrollment(t *testing.T) {
	e := fixtureEnrollment()
	f := &enrollmentFixture{e: e}
	transport := &Transport{initial: e, verifier: f}
	d := &delivery{t: transport, uid: 501, asid: 123, connectionID: "fixture-connection"}
	if _, err := d.VerifyActualPeer(context.Background()); err == nil {
		t.Fatal("inactive delivery")
	}
	d.valid.Store(true)
	if _, err := d.VerifyActualPeer(context.Background()); err != nil {
		t.Fatal(err)
	}
	d.uid = 502
	if _, err := d.VerifyActualPeer(context.Background()); err == nil {
		t.Fatal("wrong uid")
	}
	d.uid = 501
	d.asid = 0
	if _, err := d.VerifyActualPeer(context.Background()); err == nil {
		t.Fatal("missing asid")
	}
	d.asid = 123
	f.e.Revision = "revoked"
	if _, err := d.VerifyActualPeer(context.Background()); err == nil {
		t.Fatal("changed enrollment")
	}
}

func TestFixtureAdHocRequirementOnlyExactPinnedFixtureIdentifier(t *testing.T) {
	e := fixtureEnrollment()
	e.Mode = "adhoc-exact-fixture"
	e.Identifier = "com.rencrow.owner-module-update.fixture.client"
	e.TeamID = ""
	e.ArtifactSHA256 = strings.Repeat("a", 64)
	req, err := e.requirement()
	if err != nil || strings.Contains(req, "anchor apple") || !strings.Contains(req, "cdhash") {
		t.Fatal("fixture exact code gate not established")
	}
	e.Identifier = "com.rencrow.owner-module-update"
	if _, err = e.requirement(); err == nil {
		t.Fatal("adhoc production identity accepted")
	}
	e.Identifier = "com.rencrow.owner-module-update.fixture.client"
	e.ArtifactSHA256 = ""
	if _, err = e.requirement(); err == nil {
		t.Fatal("missing artifact digest accepted")
	}
}
