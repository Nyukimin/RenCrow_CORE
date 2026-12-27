// Package ownerxpc is an isolated native transport boundary. No listener or
// privileged service is created by importing it.
package ownerxpc

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/moduleupdate"
	"io"
	"regexp"
	"sync/atomic"
	"time"
)

const maxPayload = 8192
const serviceName = "com.rencrow.owner-module-update"

var identifier = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9.-]{0,127}$")
var team = regexp.MustCompile("^[A-Z0-9]{10}$")
var cdhash = regexp.MustCompile("^[a-f0-9]{40}$")

// Enrollment is returned only by the separately installed protected policy
// validator. Its validator must independently re-read and verify the exact
// root-approved signed artifact, CDHash, Team, identifier, hardened runtime,
// and reject forbidden debugging/unsigned-library/disable-library-validation
// entitlements. No client metadata is accepted here.
type Enrollment struct {
	UID                                  uint32
	Mode, ArtifactSHA256                 string
	Identifier, TeamID, CDHash, Revision string
}
type EnrollmentVerifier interface {
	VerifyInstalledOwnerEnrollment(context.Context) (Enrollment, error)
}

func (e Enrollment) requirement() (string, error) {
	if e.UID == 0 || e.Revision == "" || len(e.Revision) > 128 || !identifier.MatchString(e.Identifier) || !cdhash.MatchString(e.CDHash) {
		return "", moduleupdate.ErrDenied
	}
	if e.Mode == "adhoc-exact-fixture" {
		if e.Identifier != "com.rencrow.owner-module-update.fixture.client" || e.TeamID != "" || !hex64.MatchString(e.ArtifactSHA256) {
			return "", moduleupdate.ErrDenied
		}
		return fmt.Sprintf("identifier \"%s\" and cdhash H\"%s\"", e.Identifier, e.CDHash), nil
	}
	if (e.Mode != "" && e.Mode != "apple-signed") || !team.MatchString(e.TeamID) {
		return "", moduleupdate.ErrDenied
	}
	return fmt.Sprintf("anchor apple generic and identifier \"%s\" and certificate leaf[subject.OU] = \"%s\" and cdhash H\"%s\"", e.Identifier, e.TeamID, e.CDHash), nil
}

type Transport struct {
	broker      *moduleupdate.OwnerBroker
	verifier    EnrollmentVerifier
	initial     Enrollment
	requirement string
	active      atomic.Int32
}

func New(ctx context.Context, b *moduleupdate.OwnerBroker, v EnrollmentVerifier) (*Transport, error) {
	if b == nil || v == nil || ctx == nil || ctx.Err() != nil {
		return nil, moduleupdate.ErrDenied
	}
	e, err := v.VerifyInstalledOwnerEnrollment(ctx)
	if err != nil {
		return nil, moduleupdate.ErrDenied
	}
	req, err := e.requirement()
	if err != nil {
		return nil, err
	}
	return &Transport{broker: b, verifier: v, initial: e, requirement: req}, nil
}

// delivery is constructed ONLY in the native callback, after XPC has delivered
// a dictionary on an accepted connection with a successfully installed gate.
// The verifier lives only for the synchronous callback. Peer flags are never
// accepted from JSON, arbitrary process IDs, or user-provided metadata.
type delivery struct {
	t            *Transport
	uid, asid    uint32
	connectionID string
	valid        atomic.Bool
}

func (d *delivery) VerifyActualPeer(ctx context.Context) (moduleupdate.PeerIdentity, error) {
	if d == nil || !d.valid.Load() || ctx == nil || ctx.Err() != nil || d.uid != d.t.initial.UID || d.asid == 0 || d.asid == ^uint32(0) || d.connectionID == "" {
		return moduleupdate.PeerIdentity{}, moduleupdate.ErrDenied
	}
	e, err := d.t.verifier.VerifyInstalledOwnerEnrollment(ctx)
	if err != nil || e != d.t.initial {
		return moduleupdate.PeerIdentity{}, moduleupdate.ErrDenied
	}
	// This combines native delivered-message code enforcement with verified
	// pinned enrollment and OS-supplied EUID/audit session. It is not PID proof.
	return moduleupdate.PeerIdentity{UID: d.uid, AuditSession: fmt.Sprintf("xpc-asid-%d", d.asid), CodeIdentity: e.CDHash, ConnectionID: d.connectionID, Local: true, AuditVerified: true, CodeVerified: true, RestrictedRuntime: true}, nil
}
func strictObject(payload []byte) (map[string]string, error) {
	if len(payload) == 0 || len(payload) > maxPayload {
		return nil, moduleupdate.ErrInvalid
	}
	d := json.NewDecoder(bytes.NewReader(payload))
	tok, e := d.Token()
	if e != nil || tok != json.Delim('{') {
		return nil, moduleupdate.ErrInvalid
	}
	out := map[string]string{}
	for d.More() {
		k, e := d.Token()
		name, ok := k.(string)
		if e != nil || !ok {
			return nil, moduleupdate.ErrInvalid
		}
		if _, exists := out[name]; exists {
			return nil, moduleupdate.ErrInvalid
		}
		var value string
		if d.Decode(&value) != nil || value == "" {
			return nil, moduleupdate.ErrInvalid
		}
		out[name] = value
	}
	if tok, e = d.Token(); e != nil || tok != json.Delim('}') {
		return nil, moduleupdate.ErrInvalid
	}
	var tail any
	if d.Decode(&tail) != io.EOF {
		return nil, moduleupdate.ErrInvalid
	}
	return out, nil
}

type reply struct {
	ConnectionID string                       `json:"connection_id,omitempty"`
	Status       string                       `json:"status"`
	Challenge    *moduleupdate.OwnerChallenge `json:"challenge,omitempty"`
	Receipt      *moduleupdate.OwnerReceipt   `json:"receipt,omitempty"`
}

func replyBytes(r reply) []byte { b, _ := json.Marshal(r); return b }
func (t *Transport) handle(d *delivery, payload []byte) []byte {
	denied := reply{Status: "denied"}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Minute)
	defer cancel()
	m, e := strictObject(payload)
	if e != nil {
		return replyBytes(denied)
	}
	switch m["kind"] {
	case "issue":
		if len(m) != 5 || m["operation"] == "" || m["operation_id"] == "" || m["module_id"] == "" || m["release_id"] == "" {
			return replyBytes(denied)
		}
		c, e := t.broker.Issue(ctx, d, moduleupdate.OwnerInvocation{Operation: moduleupdate.OwnerOperation(m["operation"]), Request: moduleupdate.Request{OperationID: m["operation_id"], ModuleID: m["module_id"], ReleaseID: m["release_id"]}})
		if e != nil {
			return replyBytes(denied)
		}
		return replyBytes(reply{Status: "challenge", Challenge: &c, ConnectionID: d.connectionID})
	case "execute":
		if len(m) != 3 || m["nonce"] == "" || m["proof"] == "" || len(m["proof"]) > 4096 {
			return replyBytes(denied)
		}
		proof, e := hex.DecodeString(m["proof"])
		if e != nil {
			return replyBytes(denied)
		}
		r, e := t.broker.Execute(ctx, d, m["nonce"], proof)
		if e != nil {
			return replyBytes(reply{Status: "unconfirmed"})
		}
		return replyBytes(reply{Status: "receipt", Receipt: &r})
	default:
		return replyBytes(denied)
	}
}
