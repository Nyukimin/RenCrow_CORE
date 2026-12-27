// Package moduleupdate is the pure, owner-authorized single-module upgrade
// controller. Nothing in this package grants OS privileges or executes commands.
package moduleupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"time"
)

var (
	ErrBusy       = errors.New("module update busy")
	ErrDenied     = errors.New("module update denied")
	ErrInvalid    = errors.New("invalid module update contract")
	ErrRecovery   = errors.New("module update recovery required")
	ErrConflict   = errors.New("module update journal conflict")
	idPattern     = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,127}$`)
	digestPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)
)

// Request only selects canonical IDs. It cannot carry executable paths,
// commands, arbitrary service IDs, environment, or artifact locations.
type Request struct{ OperationID, ModuleID, ReleaseID string }
type Identity struct{ Version, Digest, ExecutableID string }
type Service struct {
	ID, Domain, ModuleID     string
	DependsOn                []string
	ToleratesProviderRestart []string
	IntentionallyStopped     bool
}
type Artifact struct {
	ServiceID string
	Identity  Identity
}
type Release struct {
	ID        string
	Artifacts map[string]Artifact
}
type Module struct {
	ID            string
	ProtectedOnly bool `json:",omitempty"`
	Services      []string
	Releases      map[string]Release
}
type Manifest struct {
	Modules  map[string]Module
	Services map[string]Service
	// Domain is the exact root-owned deployment namespace of this manifest.
	Domain string
}

// Witness is an independently observed exact service instance. Epoch must
// distinguish PID reuse. Identity verifies the executable bytes, not only
// a version string. A known stopped service has Running false, PID zero.
type Witness struct {
	Known, Running, Healthy bool
	PID                     int
	Epoch                   string
	Identity                Identity
}
type Plan struct {
	Request             Request
	ManifestSHA256      string
	Domain              string
	Services            []Service // topological start/install order
	TransientDependents []string  // exact protected running non-target IDs, health-only tolerance
	Artifacts           map[string]Artifact
	Baseline            map[string]Witness
	StartedAt, Deadline time.Time
}
type Action string

const (
	Backup    Action = "backup"
	Stop      Action = "stop"
	Install   Action = "install"
	Start     Action = "start"
	CommitNew Action = "commit-new-baseline"
	Restore   Action = "restore"
	CommitOld Action = "commit-old-baseline"
)

type Step struct {
	Action    Action
	ServiceID string
	Rollback  bool
}
type Phase string

const (
	Prepared         Phase = "prepared"
	Applying         Phase = "applying"
	RecoveryRequired Phase = "recovery-required"
	RollingBack      Phase = "rolling-back"
	Committed        Phase = "committed"
	RolledBack       Phase = "rolled-back"
)

type Outcome string

const (
	Unknown    Outcome = "unknown"
	Applied    Outcome = "applied"
	NotApplied Outcome = "not-applied"
)

type Record struct {
	Plan             Plan
	PlanSHA256       string
	LastWitness      map[string]Witness
	RecoveryDeadline time.Time
	Phase            Phase
	Next             int
	Pending          *Step
	// Undo is retained separately from Phase so a failed rollback resumes the
	// exact pending rollback step rather than replaying previously applied work.
	Undo            bool
	MutationStarted bool
	Reason          string
	Result          map[string]Witness
}
type Journal struct {
	Revision  uint64
	Active    *Record
	Completed map[string]Record
}

// Store is a trusted root-owned, durable CAS journal. Successful CompareSwap
// means bytes and directory were fsynced. Load returns an independent copy.
// The controller never falls back to an in-memory journal on error.
type Store interface {
	Load(context.Context) (Journal, error)
	CompareSwap(context.Context, uint64, Journal) error
}

// Authority authenticates the actual caller, supplies the root-owned
// canonical plan and serializes operations across processes with the SAME
// protected lock used by monitor lifecycle work. TryLock is non-blocking.
// Never derive authority from Request fields or transport metadata.
type Authority interface {
	Authorize(context.Context) error
	TryLock(context.Context) (func(), error)
	TrustedManifest(context.Context) (Manifest, error)
}

// Executor is an explicitly installed trusted adapter. It receives only a
// validated Plan/Step, not caller-supplied executables. It must check the
// protected plan/lease before each mutation, fence new work and drain accepted
// work before Stop, use digest-verified backups, and honor the context deadline. For forward work this is Plan.Deadline;
// recovery has its own recorded, bounded owner-authorized deadline.
// ResolvePending must use independent authoritative, terminal evidence, NOT
// HTTP success alone or absence of a PID. Unknown forbids any further action.
type Executor interface {
	Observe(context.Context, Manifest) (map[string]Witness, error)
	Apply(context.Context, Plan, Step) error
	ResolvePending(context.Context, Plan, Step) (Outcome, error)
}

func validIdentity(v Identity) bool {
	return v.Version != "" && digestPattern.MatchString(v.Digest) && idPattern.MatchString(v.ExecutableID)
}
func (m Manifest) validate() error {
	if !idPattern.MatchString(m.Domain) || len(m.Modules) == 0 || len(m.Services) == 0 {
		return ErrInvalid
	}
	assigned := map[string]bool{}
	for id, mod := range m.Modules {
		if !idPattern.MatchString(id) || mod.ID != id || len(mod.Services) == 0 || (!mod.ProtectedOnly && len(mod.Releases) == 0) || (mod.ProtectedOnly && len(mod.Releases) != 0) {
			return ErrInvalid
		}
		member := map[string]bool{}
		for _, sid := range mod.Services {
			s, ok := m.Services[sid]
			if !ok || !idPattern.MatchString(sid) || s.ID != sid || s.ModuleID != id || !idPattern.MatchString(s.Domain) || assigned[sid] {
				return ErrInvalid
			}
			member[sid] = true
			assigned[sid] = true
		}
		for rid, release := range mod.Releases {
			if !idPattern.MatchString(rid) || release.ID != rid || len(release.Artifacts) != len(member) {
				return ErrInvalid
			}
			for sid, a := range release.Artifacts {
				if !member[sid] || a.ServiceID != sid || !validIdentity(a.Identity) {
					return ErrInvalid
				}
			}
		}
	}
	if len(assigned) != len(m.Services) {
		return ErrInvalid
	}
	for _, s := range m.Services {
		seen := map[string]bool{}
		for _, d := range s.DependsOn {
			if !assigned[d] || d == s.ID || seen[d] {
				return ErrInvalid
			}
			seen[d] = true
		}
		tolerances := map[string]bool{}
		for _, d := range s.ToleratesProviderRestart {
			if !seen[d] || tolerances[d] {
				return ErrInvalid
			}
			tolerances[d] = true
		}
	}
	_, err := m.order()
	return err
}
func (m Manifest) order() ([]Service, error) {
	var out []Service
	seen := map[string]int{}
	var visit func(string) error
	visit = func(id string) error {
		if seen[id] == 2 {
			return nil
		}
		if seen[id] == 1 {
			return ErrInvalid
		}
		seen[id] = 1
		s, ok := m.Services[id]
		if !ok {
			return ErrInvalid
		}
		for _, d := range s.DependsOn {
			if err := visit(d); err != nil {
				return err
			}
		}
		seen[id] = 2
		out = append(out, s)
		return nil
	}
	ids := make([]string, 0, len(m.Services))
	for id := range m.Services {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		if err := visit(id); err != nil {
			return nil, err
		}
	}
	return out, nil
}
func manifestSHA(m any) (string, error) {
	b, err := json.Marshal(m)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}
func healthy(w Witness) bool {
	return w.Known && w.Running && w.Healthy && w.PID > 0 && w.Epoch != "" && validIdentity(w.Identity)
}
func same(w, v Witness) bool { return w == v }
func requestValid(r Request) bool {
	return idPattern.MatchString(r.OperationID) && idPattern.MatchString(r.ModuleID) && idPattern.MatchString(r.ReleaseID)
}
func makePlan(m Manifest, r Request, baseline map[string]Witness, now time.Time, budget time.Duration) (Plan, error) {
	if !requestValid(r) || m.validate() != nil || budget <= 0 {
		return Plan{}, ErrInvalid
	}
	module, ok := m.Modules[r.ModuleID]
	if !ok || module.ProtectedOnly {
		return Plan{}, ErrDenied
	}
	release, ok := module.Releases[r.ReleaseID]
	if !ok {
		return Plan{}, ErrDenied
	}
	if len(baseline) != len(m.Services) {
		return Plan{}, ErrInvalid
	}
	ordered, err := m.order()
	if err != nil {
		return Plan{}, err
	}
	members := map[string]bool{}
	for _, s := range module.Services {
		members[s] = true
	}
	// Starting with the explicit targets, walk providers before dependents.
	// Every running external dependency edge reached by the restart needs
	// explicit protected permission. A stopped external service is unchanged.
	affected := map[string]bool{}
	for id := range members {
		affected[id] = true
	}
	var transient []string
	for _, service := range ordered {
		if members[service.ID] || service.IntentionallyStopped {
			continue
		}
		for _, provider := range service.DependsOn {
			if !affected[provider] {
				continue
			}
			approved := false
			for _, d := range service.ToleratesProviderRestart {
				if d == provider {
					approved = true
					break
				}
			}
			if !approved {
				return Plan{}, fmt.Errorf("%w: external dependent edge lacks restart tolerance", ErrDenied)
			}
			affected[service.ID] = true
		}
		if affected[service.ID] {
			transient = append(transient, service.ID)
		}
	}
	sort.Strings(transient)
	sha, err := manifestSHA(m)
	if err != nil {
		return Plan{}, err
	}
	p := Plan{Request: r, Domain: m.Domain, ManifestSHA256: sha, Artifacts: release.Artifacts, TransientDependents: transient, Baseline: baseline, StartedAt: now, Deadline: now.Add(budget)}
	for _, s := range ordered {
		w, ok := baseline[s.ID]
		if !ok || (members[s.ID] && (s.IntentionallyStopped || !healthy(w))) || (!members[s.ID] && ((!s.IntentionallyStopped && !healthy(w)) || (s.IntentionallyStopped && !stopped(w)))) {
			return Plan{}, fmt.Errorf("%w: baseline is not fully healthy", ErrDenied)
		}
		if members[s.ID] {
			p.Services = append(p.Services, s)
		}
	}
	return p, nil
}
func steps(p Plan, undo bool) []Step {
	var out []Step
	add := func(a Action, s Service) { out = append(out, Step{Action: a, ServiceID: s.ID, Rollback: undo}) }
	if !undo {
		for _, s := range p.Services {
			add(Backup, s)
		}
	}
	for i := len(p.Services) - 1; i >= 0; i-- {
		add(Stop, p.Services[i])
	}
	for _, s := range p.Services {
		if undo {
			add(Restore, s)
		} else {
			add(Install, s)
		}
	}
	for _, s := range p.Services {
		add(Start, s)
	}
	if undo {
		out = append(out, Step{Action: CommitOld, Rollback: true})
	} else {
		out = append(out, Step{Action: CommitNew})
	}
	return out
}
