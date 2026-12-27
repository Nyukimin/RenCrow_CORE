package ownerxpc

import (
	"bytes"
	"context"
	"crypto/elliptic"
	"crypto/sha256"
	"encoding/asn1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/moduleupdate"
	"io"
	"math/big"
	"regexp"
	"sync"
	"time"
)

var canonicalID = regexp.MustCompile("^[a-z][a-z0-9_-]{0,127}$")
var hex64 = regexp.MustCompile("^[a-f0-9]{64}$")
var errClient = errors.New("owner client proof or receipt unconfirmed")

// OwnerClientPin must be obtained from trusted local installed enrollment,
// not an untrusted server or CLI. A production reader must independently
// verify this signed hardened client and the installed fixed broker.
type OwnerClientPin struct {
	Mode, OwnerSHA256, BrokerSHA256                           string
	BrokerIdentifier, BrokerTeamID, BrokerCDHash, OwnerCDHash string
	OwnerUID                                                  uint32
	Policy                                                    moduleupdate.OwnerPolicyBinding
}
type OwnerClientPinVerifier interface {
	VerifyClientPin(context.Context) (OwnerClientPin, error)
}

// No raw-sign method. The protected client signer must independently verify
// exact approved invocation and specific validated challenge, not serve as
// an ordinary-agent signing oracle. DER ASN.1 P256/SHA256 over c.Bytes().
type ProtectedOwnerSigner interface {
	SignApprovedOwnerUpdate(context.Context, moduleupdate.OwnerInvocation, moduleupdate.OwnerChallenge) ([]byte, error)
}
type clientConnection interface {
	exchange(context.Context, []byte) ([]byte, error)
	actualSelf() (uid, asid uint32, err error)
	close()
}
type Client struct {
	mu                  sync.Mutex
	conn                clientConnection
	pin                 OwnerClientPin
	verifier            OwnerClientPinVerifier
	signer              ProtectedOwnerSigner
	epoch, connectionID string
	unusable            bool
}

func validInvocation(i moduleupdate.OwnerInvocation) bool {
	return (i.Operation == moduleupdate.OwnerBegin || i.Operation == moduleupdate.OwnerRecover) && canonicalID.MatchString(i.Request.OperationID) && canonicalID.MatchString(i.Request.ModuleID) && canonicalID.MatchString(i.Request.ReleaseID)
}
func fixtureInvocationAllowed(i moduleupdate.OwnerInvocation) bool {
	if !validInvocation(i) || i.Request.ModuleID != "fixture" {
		return false
	}
	switch i.Request.OperationID {
	case "fixture-first-acceptance", "fixture-failure-acceptance":
		return i.Request.ReleaseID == "fixture-v2"
	case "fixture-restore":
		return i.Request.ReleaseID == "fixture-v1"
	default:
		return false
	}
}
func validPin(p OwnerClientPin) bool {
	return p.Mode == "" && p.OwnerSHA256 == "" && p.BrokerSHA256 == "" && p.OwnerUID != 0 && identifier.MatchString(p.BrokerIdentifier) && team.MatchString(p.BrokerTeamID) && cdhash.MatchString(p.BrokerCDHash) && cdhash.MatchString(p.OwnerCDHash) && canonicalID.MatchString(p.Policy.Revision) && hex64.MatchString(p.Policy.ManifestSHA256)
}
func validFixturePin(p OwnerClientPin) bool {
	if validPin(p) {
		return p.BrokerIdentifier == "com.rencrow.owner-module-update.fixture.broker"
	}
	return p.Mode == "adhoc-exact-fixture" && p.OwnerUID != 0 && p.BrokerIdentifier == "com.rencrow.owner-module-update.fixture.broker" && p.BrokerTeamID == "" && hex64.MatchString(p.OwnerSHA256) && hex64.MatchString(p.BrokerSHA256) && cdhash.MatchString(p.BrokerCDHash) && cdhash.MatchString(p.OwnerCDHash) && canonicalID.MatchString(p.Policy.Revision) && hex64.MatchString(p.Policy.ManifestSHA256)
}
func newFixtureClient(c clientConnection, p OwnerClientPin, v OwnerClientPinVerifier, s ProtectedOwnerSigner) (*Client, error) {
	if c == nil || v == nil || s == nil || !validFixturePin(p) {
		return nil, errClient
	}
	return &Client{conn: c, pin: p, verifier: v, signer: s}, nil
}
func newClient(c clientConnection, p OwnerClientPin, v OwnerClientPinVerifier, s ProtectedOwnerSigner) (*Client, error) {
	if c == nil || v == nil || s == nil || !validPin(p) {
		return nil, errClient
	}
	return &Client{conn: c, pin: p, verifier: v, signer: s}, nil
}

// Reject duplicate keys recursively before typed decoding; ambiguous signed
// challenge fields never reach the protected signer.
func uniqueJSON(d *json.Decoder, depth int) bool {
	if depth > 16 {
		return false
	}
	tok, e := d.Token()
	if e != nil {
		return false
	}
	v, ok := tok.(json.Delim)
	if !ok {
		return true
	}
	switch v {
	case '{':
		seen := map[string]bool{}
		for d.More() {
			k, e := d.Token()
			name, ok := k.(string)
			if e != nil || !ok || seen[name] {
				return false
			}
			seen[name] = true
			if !uniqueJSON(d, depth+1) {
				return false
			}
		}
		tok, e = d.Token()
		return e == nil && tok == json.Delim('}')
	case '[':
		for d.More() {
			if !uniqueJSON(d, depth+1) {
				return false
			}
		}
		tok, e = d.Token()
		return e == nil && tok == json.Delim(']')
	}
	return false
}
func parseReply(b []byte) (reply, error) {
	var r reply
	if len(b) == 0 || len(b) > 8192 {
		return r, errClient
	}
	scan := json.NewDecoder(bytes.NewReader(b))
	if !uniqueJSON(scan, 0) {
		return r, errClient
	}
	if _, e := scan.Token(); e != io.EOF {
		return r, errClient
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if d.Decode(&r) != nil {
		return r, errClient
	}
	var extra any
	if d.Decode(&extra) != io.EOF {
		return r, errClient
	}
	return r, nil
}
func (c *Client) refreshPin(ctx context.Context) error {
	p, e := c.verifier.VerifyClientPin(ctx)
	if e != nil || p != c.pin {
		return errClient
	}
	return nil
}
func (c *Client) verifyChallenge(ctx context.Context, i moduleupdate.OwnerInvocation, r reply) (moduleupdate.OwnerChallenge, error) {
	if r.Status != "challenge" || r.Challenge == nil || r.Receipt != nil || !hex64.MatchString(r.ConnectionID) {
		return moduleupdate.OwnerChallenge{}, errClient
	}
	x := *r.Challenge
	now := time.Now()
	if x.Invocation != i || x.Policy != c.pin.Policy || !hex64.MatchString(x.Nonce) || !hex64.MatchString(x.Epoch) || !hex64.MatchString(x.PeerBinding) || !x.ExpiresAt.After(now) || x.ExpiresAt.Sub(now) > 30*time.Second {
		return x, errClient
	}
	if c.epoch != "" && (c.epoch != x.Epoch || c.connectionID != r.ConnectionID) {
		return x, errClient
	}
	uid, asid, e := c.conn.actualSelf()
	if e != nil || uid != c.pin.OwnerUID || asid == 0 || asid == ^uint32(0) {
		return x, errClient
	}
	peer := moduleupdate.PeerIdentity{UID: uid, AuditSession: fmt.Sprintf("xpc-asid-%d", asid), CodeIdentity: c.pin.OwnerCDHash, ConnectionID: r.ConnectionID, Local: true, AuditVerified: true, CodeVerified: true, RestrictedRuntime: true}
	b, _ := json.Marshal(peer)
	h := sha256.Sum256(b)
	if hex.EncodeToString(h[:]) != x.PeerBinding {
		return x, errClient
	}
	if c.refreshPin(ctx) != nil {
		return x, errClient
	}
	c.epoch = x.Epoch
	c.connectionID = r.ConnectionID
	return x, nil
}
func canonicalP256DER(sig []byte) bool {
	if len(sig) == 0 || len(sig) > 128 {
		return false
	}
	var v struct{ R, S *big.Int }
	rest, e := asn1.Unmarshal(sig, &v)
	if e != nil || len(rest) != 0 || v.R == nil || v.S == nil || v.R.Sign() <= 0 || v.S.Sign() <= 0 || v.R.Cmp(elliptic.P256().Params().N) >= 0 || v.S.Cmp(elliptic.P256().Params().N) >= 0 {
		return false
	}
	b, e := asn1.Marshal(v)
	return e == nil && bytes.Equal(b, sig)
}
func (c *Client) RunApproved(ctx context.Context, i moduleupdate.OwnerInvocation) (moduleupdate.OwnerReceipt, error) {
	if c == nil || ctx == nil || ctx.Err() != nil || !validInvocation(i) {
		return moduleupdate.OwnerReceipt{}, errClient
	}
	if c.pin.BrokerIdentifier == "com.rencrow.owner-module-update.fixture.broker" && !fixtureInvocationAllowed(i) {
		return moduleupdate.OwnerReceipt{}, errClient
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.unusable || c.refreshPin(ctx) != nil {
		return moduleupdate.OwnerReceipt{}, errClient
	}
	fail := func() (moduleupdate.OwnerReceipt, error) {
		c.unusable = true
		c.conn.close()
		return moduleupdate.OwnerReceipt{}, errClient
	}
	request, _ := json.Marshal(map[string]string{"kind": "issue", "operation": string(i.Operation), "operation_id": i.Request.OperationID, "module_id": i.Request.ModuleID, "release_id": i.Request.ReleaseID})
	issueCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	b, e := c.conn.exchange(issueCtx, request)
	cancel()
	if e != nil {
		return fail()
	}
	r, e := parseReply(b)
	if e != nil {
		return fail()
	}
	x, e := c.verifyChallenge(ctx, i, r)
	if e != nil {
		return fail()
	}
	signCtx, cancel := context.WithDeadline(ctx, x.ExpiresAt)
	sig, e := c.signer.SignApprovedOwnerUpdate(signCtx, i, x)
	cancel()
	if e != nil || !canonicalP256DER(sig) || !time.Now().Before(x.ExpiresAt) || c.refreshPin(ctx) != nil {
		return fail()
	}
	request, _ = json.Marshal(map[string]string{"kind": "execute", "nonce": x.Nonce, "proof": hex.EncodeToString(sig)})
	// No reconnect, replay, or alternate operation on timeout. Existing root
	// durable operation receipt must be reconciled through explicit recovery.
	b, e = c.conn.exchange(ctx, request)
	if e != nil {
		return fail()
	}
	r, e = parseReply(b)
	if e != nil || r.Status != "receipt" || r.Receipt == nil || r.Challenge != nil || r.ConnectionID != "" || r.Receipt.OperationID != i.Request.OperationID || (r.Receipt.Phase != moduleupdate.Committed && r.Receipt.Phase != moduleupdate.RolledBack) {
		return fail()
	}
	return *r.Receipt, nil
}
func (c *Client) Close() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.unusable {
		c.unusable = true
		c.conn.close()
	}
}
