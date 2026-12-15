package datacollection

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	wg "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
)

// SourceRoute is operator policy. It carries no URL, credentials or rights.
type SourceRoute struct {
	ID       string `json:"id"`
	Enabled  bool   `json:"enabled"`
	Priority int    `json:"priority"`
}

// BoundSource is the composition root's capability for this exact Spec.
// Construct only after checking identity, provenance, reuse rights,
// destination, field semantics and coverage. Discovery hits are not bindings.
type BoundSource struct {
	ID, Group string
	Hosts     []string
	Adapter   Adapter
}
type SourceFailure struct {
	Kind  string
	Until time.Time
}

func (e *SourceFailure) Error() string { return e.Kind }

type SourceAttempt struct{ Source, Result string }
type RoutedReport struct {
	Report
	Source   string
	Attempts []SourceAttempt
}
type routeHealth interface {
	sourceHold(context.Context, Spec, string) (time.Time, error)
	putSourceHold(context.Context, Spec, string, time.Time) error
}

func checkPlan(in []SourceRoute) error {
	if len(in) == 0 || len(in) > 16 {
		return fmt.Errorf("expected 1–16 source routes")
	}
	seen := map[string]bool{}
	for _, s := range in {
		if !key.MatchString(s.ID) || seen[s.ID] || s.Priority < 1 || s.Priority > 1000 {
			return fmt.Errorf("invalid or duplicate route")
		}
		seen[s.ID] = true
	}
	return nil
}

func LoadSourcePlan(r io.Reader) ([]SourceRoute, error) {
	const cap = 16 << 10
	data, err := io.ReadAll(io.LimitReader(r, cap+1))
	if err != nil || len(data) > cap {
		return nil, fmt.Errorf("source policy is unreadable or too large")
	}
	var p struct {
		Routes []SourceRoute `json:"routes"`
	}
	d := json.NewDecoder(strings.NewReader(string(data)))
	d.DisallowUnknownFields()
	if d.Decode(&p) != nil || d.Decode(new(any)) != io.EOF {
		return nil, fmt.Errorf("invalid source policy JSON")
	}
	if err := checkPlan(p.Routes); err != nil {
		return nil, err
	}
	return p.Routes, nil
}

func sourceError(ctx context.Context, err error, at time.Time) (string, time.Time) {
	if ctx.Err() != nil {
		return "cancelled", time.Time{}
	}
	var typed *SourceFailure
	var kind string
	var until time.Time
	if errors.As(err, &typed) {
		kind, until = typed.Kind, typed.Until
	}
	var w *wg.Error
	if kind == "" && errors.As(err, &w) {
		switch w.Code {
		case wg.ErrRateLimited:
			kind = "rate_limited"
		case wg.ErrBlockedByPolicy, wg.ErrRobotsDisallowed, wg.ErrSecurityWarning:
			kind = "blocked"
		case wg.ErrFetchTimeout:
			kind = "unavailable"
		}
	}
	switch kind {
	case "unavailable":
		until = at.Add(15 * time.Minute)
	case "rate_limited":
		if !until.After(at) {
			until = at.Add(time.Hour)
		}
	case "blocked":
		until = time.Date(9999, 12, 31, 0, 0, 0, 0, time.UTC)
	default:
		kind = "unknown"
	}
	return kind, until
}

// RunRouted selects from a trusted, single-dataset binding set. A valid batch
// is written once using the unchanged owner contract; never try another source
// after either a save failure or a failed readback.
func RunRouted(ctx context.Context, s Spec, plan []SourceRoute, bindings []BoundSource, db Store, at time.Time) RoutedReport {
	out := RoutedReport{Attempts: []SourceAttempt{}}
	ret := func(stage, reason string) RoutedReport { out.Report = wrap(stage, reason); return out }
	if db == nil || at.IsZero() || ValidateSpec(s) != nil || checkPlan(plan) != nil {
		return ret("route", "invalid routing contract")
	}
	byID := map[string]BoundSource{}
	for _, b := range bindings {
		if !key.MatchString(b.ID) || !key.MatchString(b.Group) || b.Adapter == nil || byID[b.ID].Adapter != nil || len(b.Hosts) == 0 {
			return ret("route", "invalid trusted binding")
		}
		for _, h := range b.Hosts {
			if !slices.Contains(s.Hosts, h) {
				return ret("route", "source not approved for dataset")
			}
		}
		byID[b.ID] = b
	}
	for _, p := range plan {
		if byID[p.ID].Adapter == nil {
			return ret("route", "unreviewed source ID; no requests sent")
		}
	}
	plan = slices.Clone(plan)
	slices.SortFunc(plan, func(a, b SourceRoute) int {
		if a.Priority != b.Priority {
			return a.Priority - b.Priority
		}
		return strings.Compare(a.ID, b.ID)
	})
	h, _ := db.(routeHealth)
	used := map[string]bool{}
	for _, p := range plan {
		if !p.Enabled {
			continue
		}
		b := byID[p.ID]
		if ctx.Err() != nil {
			return ret("fetch", "collection cancelled")
		}
		if used[b.Group] {
			continue
		}
		if h != nil {
			until, e := h.sourceHold(ctx, s, b.Group)
			if e != nil {
				return ret("route", "cannot confirm source health")
			}
			if until.After(at) {
				out.Attempts = append(out.Attempts, SourceAttempt{p.ID, "cooldown"})
				continue
			}
		}
		used[b.Group] = true
		one := s
		one.Hosts = slices.Clone(b.Hosts)
		one.Targets = slices.Clone(s.Targets)
		one.Required = slices.Clone(s.Required)
		rows, e := b.Adapter.Fetch(ctx, one)
		if e != nil {
			kind, until := sourceError(ctx, e, at)
			out.Attempts = append(out.Attempts, SourceAttempt{p.ID, kind})
			if h != nil && !until.IsZero() {
				if h.putSourceHold(ctx, s, b.Group, until) != nil {
					return ret("route", "cannot persist source hold")
				}
			}
			if kind == "unavailable" {
				continue
			}
			return ret("fetch", kind)
		}
		if validateBatch(one, rows) != nil {
			out.Attempts = append(out.Attempts, SourceAttempt{p.ID, "unverified_batch"})
			return ret("validation", "required facts, identity or source evidence failed validation")
		}
		out.Source = p.ID
		out.Attempts = append(out.Attempts, SourceAttempt{p.ID, "verified_batch"})
		out.Report = commitVerifiedBatch(ctx, s, db, rows)
		return out
	}
	return ret("route", "no approved healthy source available")
}

// Preview policy state is written solely to the opt-in preview database. An
// expired entry leaves the route eligible; no health probe is sent separately.
func (p *Preview) sourceHold(ctx context.Context, s Spec, group string) (time.Time, error) {
	if _, e := p.db.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS routing_hold(owner TEXT NOT NULL, dataset TEXT NOT NULL, route_group TEXT NOT NULL, until_unix INTEGER NOT NULL, PRIMARY KEY(owner,dataset,route_group))"); e != nil {
		return time.Time{}, e
	}
	var sec int64
	e := p.db.QueryRowContext(ctx, "SELECT COALESCE((SELECT until_unix FROM routing_hold WHERE owner=? AND dataset=? AND route_group=?),0)", s.Owner, s.Dataset, group).Scan(&sec)
	if e != nil || sec == 0 {
		return time.Time{}, e
	}
	return time.Unix(sec, 0), nil
}
func (p *Preview) putSourceHold(ctx context.Context, s Spec, group string, until time.Time) error {
	_, e := p.db.ExecContext(ctx, "INSERT INTO routing_hold VALUES(?,?,?,?) ON CONFLICT(owner,dataset,route_group) DO UPDATE SET until_unix=MAX(routing_hold.until_unix,excluded.until_unix)", s.Owner, s.Dataset, group, until.Unix())
	return e
}

// RoutedHTTP classifies transport status before a dataset parser interprets
// its payload. Redirect/TLS/link policy remains with the existing fetcher.
func RoutedHTTP(base wg.FetchProvider) wg.FetchProvider { return routedHTTP{base} }

type routedHTTP struct{ base wg.FetchProvider }

func (f routedHTTP) Fetch(ctx context.Context, u string, p wg.FetchPolicy) (wg.FetchArtifact, error) {
	a, e := f.base.Fetch(ctx, u, p)
	switch {
	case a.StatusCode == 429:
		return a, &SourceFailure{Kind: "rate_limited"}
	case a.StatusCode == 401 || a.StatusCode == 403 || a.StatusCode == 451:
		return a, &SourceFailure{Kind: "blocked"}
	case a.StatusCode == 408 || a.StatusCode == 500 || a.StatusCode == 502 || a.StatusCode == 503 || a.StatusCode == 504:
		return a, &SourceFailure{Kind: "unavailable"}
	default:
		return a, e
	}
}
