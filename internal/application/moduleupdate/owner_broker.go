package moduleupdate

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sync"
	"time"
)

// PeerIdentity is trusted transport evidence, never decoded from a request.
// The injector must obtain the actual accepted local connection's OS audit
// identity and verify live code against the enrolled exact requirement.
// A UID, claimed process name, bearer, or caller-provided PID is insufficient.
type PeerIdentity struct {
	UID                                                   uint32
	AuditSession, CodeIdentity, ConnectionID              string
	Local, AuditVerified, CodeVerified, RestrictedRuntime bool
}

// PeerVerifier is scoped to a single accepted connection. There is deliberately
// no request-supplied peer field. No production adapter is provided here.
type PeerVerifier interface {
	VerifyActualPeer(context.Context) (PeerIdentity, error)
}
type OwnerOperation string

const (
	OwnerBegin   OwnerOperation = "begin"
	OwnerRecover OwnerOperation = "recover"
)

type OwnerInvocation struct {
	Operation OwnerOperation
	Request   Request
}
type OwnerPolicyBinding struct{ Revision, ManifestSHA256 string }

// OwnerPolicy is read only and root-protected in an installed broker. It maps
// exact peer identity, operation, module and release to a revision and digest.
// Revocation/replacement must serialize on the same monitor lock as updates.
type OwnerPolicy interface {
	Permit(context.Context, PeerIdentity, OwnerInvocation) (OwnerPolicyBinding, error)
}

// OwnerIntentVerifier validates an independently authorized owner intent,
// cryptographically bound to the complete challenge. It must not use the
// ordinary same-UID agent bearer alone or expose a generic signing oracle.
type OwnerIntentVerifier interface {
	VerifyOwnerIntent(context.Context, PeerIdentity, []byte, []byte) error
}
type OwnerChallenge struct {
	Nonce, Epoch, PeerBinding string
	Invocation                OwnerInvocation
	Policy                    OwnerPolicyBinding
	ExpiresAt                 time.Time
}

func (c OwnerChallenge) Bytes() []byte {
	b, _ := json.Marshal(c)
	return append([]byte("RenCrow-module-update-owner-v1\x00"), b...)
}

type pendingOwnerChallenge struct {
	challenge OwnerChallenge
	peer      PeerIdentity
	deadline  time.Time
}
type OwnerReceipt struct {
	OperationID string
	Phase       Phase
}

// OwnerBroker contains no OS privilege grant, daemon entry, transport, signing
// key or default authority. The wrapped Controller remains the only owner of
// durable operation records and the authoritative shared monitor lock.
// OwnerInvocationExecutor is an installed platform adapter. It must acquire
// the real shared monitor lock, call recheck inside that lock, verify the
// bound policy+manifest, and run the existing durable Controller. It returns
// only terminal phase; it must not retain recheck for another invocation.
type OwnerInvocationExecutor interface {
	ExecuteOwnerInvocation(context.Context, OwnerInvocation, OwnerPolicyBinding, func(context.Context) error) (Phase, error)
}

type OwnerBroker struct {
	executor OwnerInvocationExecutor
	ctl      Controller
	policy   OwnerPolicy
	intent   OwnerIntentVerifier
	epoch    string
	mu       sync.Mutex
	pending  map[string]pendingOwnerChallenge
}

func randomID() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", ErrDenied
	}
	return hex.EncodeToString(b[:]), nil
}
func NewOwnerBroker(ctl Controller, p OwnerPolicy, i OwnerIntentVerifier) (*OwnerBroker, error) {
	if ctl.Authority == nil || ctl.Store == nil || ctl.Executor == nil || p == nil || i == nil {
		return nil, ErrDenied
	}
	epoch, err := randomID()
	if err != nil {
		return nil, err
	}
	return &OwnerBroker{ctl: ctl, policy: p, intent: i, epoch: epoch, pending: make(map[string]pendingOwnerChallenge)}, nil
}

// NewOwnerBrokerWithExecutor connects the independent owner proof to a
// platform broker which reads its root-protected policy under the official
// monitor lock rather than freezing a mutable manifest at process startup.
func NewOwnerBrokerWithExecutor(exec OwnerInvocationExecutor, p OwnerPolicy, i OwnerIntentVerifier) (*OwnerBroker, error) {
	if exec == nil || p == nil || i == nil {
		return nil, ErrDenied
	}
	epoch, e := randomID()
	if e != nil {
		return nil, e
	}
	return &OwnerBroker{executor: exec, policy: p, intent: i, epoch: epoch, pending: make(map[string]pendingOwnerChallenge)}, nil
}
func ownerPeer(ctx context.Context, v PeerVerifier) (PeerIdentity, error) {
	if ctx == nil || ctx.Err() != nil || v == nil {
		return PeerIdentity{}, ErrDenied
	}
	p, e := v.VerifyActualPeer(ctx)
	if e != nil || !p.Local || !p.AuditVerified || !p.CodeVerified || !p.RestrictedRuntime || p.AuditSession == "" || p.CodeIdentity == "" || p.ConnectionID == "" || len(p.AuditSession) > 256 || len(p.CodeIdentity) > 256 || len(p.ConnectionID) > 256 {
		return PeerIdentity{}, ErrDenied
	}
	return p, nil
}
func ownerInvocationValid(v OwnerInvocation) bool {
	return (v.Operation == OwnerBegin || v.Operation == OwnerRecover) && requestValid(v.Request)
}
func (b *OwnerBroker) binding(ctx context.Context, p PeerIdentity, v OwnerInvocation) (OwnerPolicyBinding, error) {
	x, e := b.policy.Permit(ctx, p, v)
	if e != nil || !idPattern.MatchString(x.Revision) || !digestPattern.MatchString(x.ManifestSHA256) {
		return OwnerPolicyBinding{}, ErrDenied
	}
	return x, nil
}
func (b *OwnerBroker) Issue(ctx context.Context, v PeerVerifier, i OwnerInvocation) (OwnerChallenge, error) {
	if b == nil || !ownerInvocationValid(i) {
		return OwnerChallenge{}, ErrDenied
	}
	p, e := ownerPeer(ctx, v)
	if e != nil {
		return OwnerChallenge{}, e
	}
	x, e := b.binding(ctx, p, i)
	if e != nil {
		return OwnerChallenge{}, e
	}
	nonce, e := randomID()
	if e != nil {
		return OwnerChallenge{}, e
	}
	now := time.Now()
	deadline := now.Add(30 * time.Second)
	pb, _ := json.Marshal(p)
	ph := sha256.Sum256(pb)
	c := OwnerChallenge{Nonce: nonce, Epoch: b.epoch, PeerBinding: hex.EncodeToString(ph[:]), Invocation: i, Policy: x, ExpiresAt: deadline.UTC()}
	b.mu.Lock()
	defer b.mu.Unlock()
	for k, z := range b.pending {
		if !now.Before(z.deadline) {
			delete(b.pending, k)
		}
	}
	if len(b.pending) >= 64 {
		return OwnerChallenge{}, ErrBusy
	}
	b.pending[nonce] = pendingOwnerChallenge{challenge: c, peer: p, deadline: deadline}
	return c, nil
}

// Execute consumes a challenge once, then re-verifies actual peer and policy.
// No privileged action occurs if owner proof, current policy or journal fail.
// A completed OperationID is handled idempotently by Controller; recovery
// remains a distinct fresh owner-authorized operation.
func (b *OwnerBroker) Execute(ctx context.Context, v PeerVerifier, nonce string, proof []byte) (OwnerReceipt, error) {
	if b == nil || !digestPattern.MatchString(nonce) || len(proof) == 0 || len(proof) > 4096 {
		return OwnerReceipt{}, ErrDenied
	}
	p, e := ownerPeer(ctx, v)
	if e != nil {
		return OwnerReceipt{}, e
	}
	b.mu.Lock()
	z, ok := b.pending[nonce]
	if ok && z.peer == p {
		delete(b.pending, nonce)
	}
	b.mu.Unlock()
	if !ok || z.peer != p || !time.Now().Before(z.deadline) || z.challenge.Epoch != b.epoch {
		return OwnerReceipt{}, ErrDenied
	}
	proofCtx, cancel := context.WithDeadline(ctx, z.deadline)
	defer cancel()
	if b.intent.VerifyOwnerIntent(proofCtx, p, z.challenge.Bytes(), proof) != nil {
		return OwnerReceipt{}, ErrDenied
	}
	if b.executor != nil {
		// Scope revalidation to this synchronous, consumed challenge; it is
		// never a transport credential or an assertion accepted from JSON.
		authority := &boundOwnerAuthority{b: b, v: v, z: z}
		phase, e := b.executor.ExecuteOwnerInvocation(ctx, z.challenge.Invocation, z.challenge.Policy, authority.current)
		if e != nil {
			switch e {
			case ErrDenied, ErrBusy, ErrRecovery, ErrConflict, ErrInvalid:
				return OwnerReceipt{}, e
			default:
				return OwnerReceipt{}, ErrRecovery
			}
		}
		if phase != Committed && phase != RolledBack {
			return OwnerReceipt{}, ErrRecovery
		}
		return OwnerReceipt{OperationID: z.challenge.Invocation.Request.OperationID, Phase: phase}, nil
	}
	ctl := b.ctl
	ctl.Authority = &boundOwnerAuthority{Authority: ctl.Authority, b: b, v: v, z: z}
	var r Record
	if z.challenge.Invocation.Operation == OwnerBegin {
		r, e = ctl.Begin(ctx, z.challenge.Invocation.Request)
	} else {
		r, e = ctl.Recover(ctx, z.challenge.Invocation.Request)
	}
	// Only restricted receipt metadata crosses the trust boundary; never return
	// arbitrary executor text, protected plans, paths or credentials.
	if e != nil {
		switch e {
		case ErrDenied, ErrBusy, ErrRecovery, ErrConflict, ErrInvalid:
			return OwnerReceipt{}, e
		default:
			return OwnerReceipt{}, ErrRecovery
		}
	}
	return OwnerReceipt{OperationID: z.challenge.Invocation.Request.OperationID, Phase: r.Phase}, nil
}

type boundOwnerAuthority struct {
	Authority
	b *OwnerBroker
	v PeerVerifier
	z pendingOwnerChallenge
}

func (a *boundOwnerAuthority) current(ctx context.Context) error {
	p, e := ownerPeer(ctx, a.v)
	if e != nil || p != a.z.peer || !time.Now().Before(a.z.deadline) {
		return ErrDenied
	}
	x, e := a.b.binding(ctx, p, a.z.challenge.Invocation)
	if e != nil || x != a.z.challenge.Policy {
		return ErrDenied
	}
	return nil
}
func (a *boundOwnerAuthority) Authorize(ctx context.Context) error {
	if a.current(ctx) != nil {
		return ErrDenied
	}
	return a.Authority.Authorize(ctx)
}

// Controller has acquired the official shared lock before TrustedManifest.
// Recheck policy and actual peer here, and bind protected manifest bytes.
// An installation must make policy changes acquire this same lock.
func (a *boundOwnerAuthority) TrustedManifest(ctx context.Context) (Manifest, error) {
	if a.current(ctx) != nil {
		return Manifest{}, ErrDenied
	}
	m, e := a.Authority.TrustedManifest(ctx)
	if e != nil {
		return Manifest{}, ErrDenied
	}
	h, e := manifestSHA(m)
	if e != nil || h != a.z.challenge.Policy.ManifestSHA256 {
		return Manifest{}, ErrDenied
	}
	return m, nil
}
