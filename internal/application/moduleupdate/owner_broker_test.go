package moduleupdate

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"errors"
	"testing"
	"time"
)

type testPeer struct {
	p PeerIdentity
	e error
}

func (p *testPeer) VerifyActualPeer(context.Context) (PeerIdentity, error) { return p.p, p.e }

type testPolicy struct {
	p       PeerIdentity
	i       Request
	binding OwnerPolicyBinding
	deny    bool
}

func (p *testPolicy) Permit(_ context.Context, peer PeerIdentity, i OwnerInvocation) (OwnerPolicyBinding, error) {
	if p.deny || peer != p.p || i.Request != p.i {
		return OwnerPolicyBinding{}, ErrDenied
	}
	return p.binding, nil
}

type testIntent struct{}

func signFixture(b []byte) []byte {
	h := hmac.New(sha256.New, []byte("synthetic-test-only-key"))
	h.Write(b)
	return h.Sum(nil)
}
func (testIntent) VerifyOwnerIntent(_ context.Context, _ PeerIdentity, b, s []byte) error {
	if !hmac.Equal(signFixture(b), s) {
		return ErrDenied
	}
	return nil
}
func brokerFixture(t *testing.T) (*OwnerBroker, *testPeer, *testPolicy, *fake, OwnerInvocation) {
	t.Helper()
	ctl, a, _, f, r := setup()
	h, e := manifestSHA(a.m)
	if e != nil {
		t.Fatal(e)
	}
	p := &testPeer{p: PeerIdentity{UID: 501, AuditSession: "toy-session", ConnectionID: "toy-connection", CodeIdentity: "toy-codesign", Local: true, AuditVerified: true, CodeVerified: true, RestrictedRuntime: true}}
	policy := &testPolicy{p: p.p, i: r, binding: OwnerPolicyBinding{Revision: "v1", ManifestSHA256: h}}
	b, e := NewOwnerBroker(ctl, policy, testIntent{})
	if e != nil {
		t.Fatal(e)
	}
	return b, p, policy, f, OwnerInvocation{Operation: OwnerBegin, Request: r}
}
func TestOwnerBrokerValidReplayAndDurableController(t *testing.T) {
	b, p, _, f, i := brokerFixture(t)
	ctx := context.Background()
	c, e := b.Issue(ctx, p, i)
	if e != nil {
		t.Fatal(e)
	}
	r, e := b.Execute(ctx, p, c.Nonce, signFixture(c.Bytes()))
	if e != nil || r.Phase != Committed {
		t.Fatalf("first: %v %v", r, e)
	}
	count := len(f.trace)
	if count == 0 {
		t.Fatal("missing steps")
	}
	if _, e = b.Execute(ctx, p, c.Nonce, signFixture(c.Bytes())); !errors.Is(e, ErrDenied) {
		t.Fatal("nonce replay")
	}
	c, e = b.Issue(ctx, p, i)
	if e != nil {
		t.Fatal(e)
	}
	r, e = b.Execute(ctx, p, c.Nonce, signFixture(c.Bytes()))
	if e != nil || r.Phase != Committed || len(f.trace) != count {
		t.Fatal("operation replay ran again")
	}
}
func TestOwnerBrokerWrongCodeSameUID(t *testing.T) {
	b, p, _, f, i := brokerFixture(t)
	ctx := context.Background()
	wrong := *p
	wrong.p.CodeIdentity = "ordinary-agent"
	wrong.p.CodeVerified = false
	if _, e := b.Issue(ctx, &wrong, i); !errors.Is(e, ErrDenied) {
		t.Fatal("same uid accepted")
	}
	c, _ := b.Issue(ctx, p, i)
	if _, e := b.Execute(ctx, &wrong, c.Nonce, signFixture(c.Bytes())); !errors.Is(e, ErrDenied) || len(f.trace) != 0 {
		t.Fatal("wrong peer action")
	}
}
func TestOwnerBrokerNoIndependentProofAndTampering(t *testing.T) {
	b, p, _, f, i := brokerFixture(t)
	ctx := context.Background()
	c, _ := b.Issue(ctx, p, i)
	changed := c
	changed.Invocation.Request.ReleaseID = "changed"
	if _, e := b.Execute(ctx, p, c.Nonce, signFixture(changed.Bytes())); !errors.Is(e, ErrDenied) {
		t.Fatal("modified proof accepted")
	}
	if _, e := b.Execute(ctx, p, c.Nonce, signFixture(c.Bytes())); !errors.Is(e, ErrDenied) || len(f.trace) != 0 {
		t.Fatal("nonce reusable")
	}
}
func TestOwnerBrokerPolicyRevocationAndExpiry(t *testing.T) {
	for _, reason := range []string{"revoked", "changed", "expired", "manifest"} {
		b, p, policy, f, i := brokerFixture(t)
		ctx := context.Background()
		c, e := b.Issue(ctx, p, i)
		if e != nil {
			t.Fatal(e)
		}
		switch reason {
		case "revoked":
			policy.deny = true
		case "changed":
			policy.binding.Revision = "v2"
		case "expired":
			z := b.pending[c.Nonce]
			z.deadline = time.Now().Add(-time.Second)
			b.pending[c.Nonce] = z
		case "manifest":
			a := b.ctl.Authority.(*auth)
			a.m.Domain = "changed"
		}
		if _, e := b.Execute(ctx, p, c.Nonce, signFixture(c.Bytes())); e == nil || len(f.trace) != 0 {
			t.Fatal(reason, "accepted")
		}
	}
}
func TestOwnerBrokerInvalidSelection(t *testing.T) {
	b, p, _, f, i := brokerFixture(t)
	ctx := context.Background()
	for _, bad := range []OwnerInvocation{{Operation: "shell", Request: i.Request}, {Operation: OwnerBegin, Request: Request{OperationID: "fixture", ModuleID: "../path", ReleaseID: "evil"}}, {Operation: OwnerBegin, Request: Request{OperationID: "fixture", ModuleID: "other", ReleaseID: "other"}}} {
		if _, e := b.Issue(ctx, p, bad); e == nil {
			t.Fatal("bad selection")
		}
	}
	if len(f.trace) != 0 {
		t.Fatal("action")
	}
}

func TestOwnerBrokerConnectionAndEpochBinding(t *testing.T) {
	b, p, _, f, i := brokerFixture(t)
	ctx := context.Background()
	c, _ := b.Issue(ctx, p, i)
	other := *p
	other.p.ConnectionID = "different-accepted-connection"
	if _, e := b.Execute(ctx, &other, c.Nonce, signFixture(c.Bytes())); !errors.Is(e, ErrDenied) {
		t.Fatal("other connection accepted")
	}
	epoch := b.epoch
	b.epoch = "new-broker-epoch"
	if _, e := b.Execute(ctx, p, c.Nonce, signFixture(c.Bytes())); !errors.Is(e, ErrDenied) {
		t.Fatal("old epoch accepted")
	}
	b.epoch = epoch
	if len(f.trace) != 0 {
		t.Fatal("unexpected action")
	}
}
func TestOwnerBrokerConcurrentNonceOnlyOneAction(t *testing.T) {
	b, p, _, f, i := brokerFixture(t)
	ctx := context.Background()
	c, _ := b.Issue(ctx, p, i)
	proof := signFixture(c.Bytes())
	errs := make(chan error, 2)
	for n := 0; n < 2; n++ {
		go func() { _, e := b.Execute(ctx, p, c.Nonce, proof); errs <- e }()
	}
	a, z := <-errs, <-errs
	if !((a == nil && errors.Is(z, ErrDenied)) || (z == nil && errors.Is(a, ErrDenied))) || len(f.trace) == 0 {
		t.Fatal("nonce was not exactly once", a, z)
	}
}
