package ownerxpc

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/moduleupdate"
	"strings"
	"testing"
	"time"
)

type pinTest struct{ p OwnerClientPin }

func (p pinTest) VerifyClientPin(context.Context) (OwnerClientPin, error) { return p.p, nil }

type ownerSignerTest struct {
	key      *ecdsa.PrivateKey
	approved moduleupdate.OwnerInvocation
	calls    int
}

func (s *ownerSignerTest) SignApprovedOwnerUpdate(_ context.Context, i moduleupdate.OwnerInvocation, c moduleupdate.OwnerChallenge) ([]byte, error) {
	s.calls++
	if i != s.approved || c.Invocation != i {
		return nil, errClient
	}
	h := sha256.Sum256(c.Bytes())
	return ecdsa.SignASN1(rand.Reader, s.key, h[:])
}

type proofTest struct{ key *ecdsa.PublicKey }

func (p proofTest) VerifyOwnerIntent(_ context.Context, _ moduleupdate.PeerIdentity, b, s []byte) error {
	h := sha256.Sum256(b)
	if !ecdsa.VerifyASN1(p.key, h[:], s) {
		return errClient
	}
	return nil
}

type policyTest struct {
	b        moduleupdate.OwnerPolicyBinding
	approved moduleupdate.OwnerInvocation
}

func (p policyTest) Permit(_ context.Context, _ moduleupdate.PeerIdentity, i moduleupdate.OwnerInvocation) (moduleupdate.OwnerPolicyBinding, error) {
	if i != p.approved {
		return moduleupdate.OwnerPolicyBinding{}, errClient
	}
	return p.b, nil
}

type executorTest struct{ calls int }

func (e *executorTest) ExecuteOwnerInvocation(c context.Context, _ moduleupdate.OwnerInvocation, _ moduleupdate.OwnerPolicyBinding, recheck func(context.Context) error) (moduleupdate.Phase, error) {
	if err := recheck(c); err != nil {
		return "", err
	}
	e.calls++
	return moduleupdate.Committed, nil
}

type connTest struct {
	t         *Transport
	id        string
	closed    bool
	tamper    func(*reply)
	exchanges int
}

func (c *connTest) actualSelf() (uint32, uint32, error) { return 501, 123, nil }
func (c *connTest) close()                              { c.closed = true }
func (c *connTest) exchange(_ context.Context, b []byte) ([]byte, error) {
	c.exchanges++
	d := &delivery{t: c.t, uid: 501, asid: 123, connectionID: c.id}
	d.valid.Store(true)
	r := c.t.handle(d, b)
	d.valid.Store(false)
	if c.tamper != nil {
		var x reply
		json.Unmarshal(r, &x)
		c.tamper(&x)
		r = replyBytes(x)
	}
	return r, nil
}
func clientFixture(t *testing.T) (*Client, *connTest, *ownerSignerTest, *executorTest, moduleupdate.OwnerInvocation) {
	t.Helper()
	key, e := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	i := moduleupdate.OwnerInvocation{Operation: moduleupdate.OwnerBegin, Request: moduleupdate.Request{OperationID: "op", ModuleID: "core", ReleaseID: "rel"}}
	enroll := fixtureEnrollment()
	p := OwnerClientPin{BrokerIdentifier: "com.example.broker", BrokerTeamID: "ABCD123456", BrokerCDHash: strings.Repeat("b", 40), OwnerCDHash: enroll.CDHash, OwnerUID: 501, Policy: moduleupdate.OwnerPolicyBinding{Revision: "v1", ManifestSHA256: strings.Repeat("c", 64)}}
	s := &ownerSignerTest{key: key, approved: i}
	ex := &executorTest{}
	broker, e := moduleupdate.NewOwnerBrokerWithExecutor(ex, policyTest{p.Policy, i}, proofTest{&key.PublicKey})
	if e != nil {
		t.Fatal(e)
	}
	transport, e := New(context.Background(), broker, &enrollmentFixture{e: enroll})
	if e != nil {
		t.Fatal(e)
	}
	c := &connTest{t: transport, id: strings.Repeat("d", 64)}
	client, e := newClient(c, p, pinTest{p}, s)
	if e != nil {
		t.Fatal(e)
	}
	return client, c, s, ex, i
}
func TestOwnerClientP256FixturePositive(t *testing.T) {
	c, conn, s, ex, i := clientFixture(t)
	r, e := c.RunApproved(context.Background(), i)
	if e != nil || r.Phase != moduleupdate.Committed || s.calls != 1 || ex.calls != 1 || conn.exchanges != 2 {
		t.Fatalf("roundtrip %v %v %d", r, e, s.calls)
	}
}
func TestOwnerClientModifiedChallengeRefusedBeforeSigner(t *testing.T) {
	for _, reason := range []string{"operation", "module", "release", "policy", "binding", "expired", "connection"} {
		c, conn, s, ex, i := clientFixture(t)
		conn.tamper = func(r *reply) {
			if r.Challenge == nil {
				return
			}
			switch reason {
			case "operation":
				r.Challenge.Invocation.Operation = moduleupdate.OwnerRecover
			case "module":
				r.Challenge.Invocation.Request.ModuleID = "other"
			case "release":
				r.Challenge.Invocation.Request.ReleaseID = "other"
			case "policy":
				r.Challenge.Policy.Revision = "other"
			case "binding":
				r.Challenge.PeerBinding = strings.Repeat("f", 64)
			case "expired":
				r.Challenge.ExpiresAt = time.Now().Add(-time.Second)
			case "connection":
				r.ConnectionID = strings.Repeat("e", 64)
			}
		}
		if _, e := c.RunApproved(context.Background(), i); e == nil || s.calls != 0 || ex.calls != 0 || !conn.closed {
			t.Fatal(reason, "accepted")
		}
	}
}
func TestOwnerClientEpochChangeAndConnectionReuseRejected(t *testing.T) {
	c, conn, s, ex, i := clientFixture(t)
	if _, e := c.RunApproved(context.Background(), i); e != nil {
		t.Fatal(e)
	}
	conn.tamper = func(r *reply) {
		if r.Challenge != nil {
			r.Challenge.Epoch = strings.Repeat("e", 64)
		}
	}
	if _, e := c.RunApproved(context.Background(), i); e == nil || s.calls != 1 || ex.calls != 1 {
		t.Fatal("epoch changed")
	}
	if _, e := c.RunApproved(context.Background(), i); e == nil {
		t.Fatal("reconnect")
	}
}
func TestOwnerClientDuplicateReplyRejected(t *testing.T) {
	if _, e := parseReply([]byte(`{"status":"challenge","status":"receipt"}`)); e == nil {
		t.Fatal("duplicate reply")
	}
}

func TestAdhocPinCannotAuthorizeProductionClient(t *testing.T) {
	p := OwnerClientPin{Mode: "adhoc-exact-fixture", OwnerSHA256: strings.Repeat("a", 64), BrokerSHA256: strings.Repeat("b", 64), BrokerIdentifier: "com.rencrow.owner-module-update.fixture.broker", BrokerCDHash: strings.Repeat("c", 40), OwnerCDHash: strings.Repeat("d", 40), OwnerUID: 501, Policy: moduleupdate.OwnerPolicyBinding{Revision: "v1", ManifestSHA256: strings.Repeat("e", 64)}}
	if validPin(p) || !validFixturePin(p) {
		t.Fatal("adhoc mode not fixture only")
	}
	p.BrokerIdentifier = "com.rencrow.owner-module-update"
	if validFixturePin(p) {
		t.Fatal("production fallback")
	}
	p.BrokerIdentifier = "com.rencrow.owner-module-update.fixture.broker"
	p.OwnerSHA256 = ""
	if validFixturePin(p) {
		t.Fatal("missing full SHA")
	}
	if fixtureInvocationAllowed(moduleupdate.OwnerInvocation{Operation: moduleupdate.OwnerBegin, Request: moduleupdate.Request{OperationID: "fixture-first-acceptance", ModuleID: "core", ReleaseID: "fixture-v2"}}) {
		t.Fatal("production scope")
	}
}
