package datacollection

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type routingFetch func(context.Context, Spec) ([]Record, error)

func (f routingFetch) Fetch(c context.Context, s Spec) ([]Record, error) { return f(c, s) }
func sourceFixture(calls *[]string, id, host string, err error) BoundSource {
	return BoundSource{ID: id, Group: id, Hosts: []string{host}, Adapter: routingFetch(func(_ context.Context, s Spec) ([]Record, error) {
		*calls = append(*calls, id)
		if len(s.Hosts) != 1 || s.Hosts[0] != host {
			return nil, errors.New("not scoped")
		}
		r := records()
		for i := range r {
			f := r[i].Fields["title"]
			f.URL = "https://" + host + "/" + r[i].ID
			r[i].Fields["title"] = f
		}
		return r, err
	})}
}
func TestDynamicRoutesOverSameOwner(t *testing.T) {
	ctx := context.Background()
	p := filepath.Join(t.TempDir(), "preview.sqlite")
	db, e := OpenPreview(p)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	s := spec()
	s.Hosts = append(s.Hosts, "mirror.example")
	var calls []string
	a := sourceFixture(&calls, "official", "catalog.example", &SourceFailure{Kind: "unavailable"})
	b := sourceFixture(&calls, "mirror", "mirror.example", nil)
	rows := []SourceRoute{{ID: "official", Enabled: true, Priority: 1}, {ID: "mirror", Enabled: true, Priority: 2}}
	got := RunRouted(ctx, s, rows, []BoundSource{a, b}, db, now)
	if got.Stage != "complete" || got.Source != "mirror" || got.Verified != 2 || strings.Join(calls, ",") != "official,mirror" {
		t.Fatalf("%+v %v", got, calls)
	}
	calls = nil
	got = RunRouted(ctx, s, rows, []BoundSource{a, b}, db, now.Add(time.Minute))
	if got.Source != "mirror" || got.Changed != 0 || strings.Join(calls, ",") != "mirror" {
		t.Fatalf("cooldown/replay: %+v %v", got, calls)
	}
	calls = nil
	rows[1].Enabled = false
	got = RunRouted(ctx, s, rows, []BoundSource{a, b}, db, now.Add(time.Minute))
	if got.Stage != "route" || len(calls) != 0 {
		t.Fatalf("disabled: %+v %v", got, calls)
	}
}
func TestDynamicRoutesFailClosed(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name, kind, stage     string
		wantCalls, wantWrites int
	}{
		{"rate", "rate_limited", "fetch", 1, 0}, {"policy", "blocked", "fetch", 1, 0}, {"unknown", "unknown", "fetch", 1, 0}, {"write", "", "save", 1, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []string
			var f error
			if tc.kind != "" {
				f = &SourceFailure{Kind: tc.kind, Until: now.Add(time.Hour)}
			}
			a := sourceFixture(&calls, "official", "catalog.example", f)
			b := sourceFixture(&calls, "mirror", "mirror.example", nil)
			s := spec()
			s.Hosts = append(s.Hosts, "mirror.example")
			db := &failureStore{err: errors.New("no commit confirmation")}
			got := RunRouted(ctx, s, []SourceRoute{{ID: a.ID, Enabled: true, Priority: 1}, {ID: b.ID, Enabled: true, Priority: 2}}, []BoundSource{a, b}, db, now)
			if got.Stage != tc.stage || len(calls) != tc.wantCalls || db.writes != tc.wantWrites {
				t.Fatalf("%+v %v %d", got, calls, db.writes)
			}
		})
	}
}
func TestLoadDynamicSourcePlan(t *testing.T) {
	for _, raw := range []string{`{"routes":[{"id":"known","enabled":true,"priority":1,"url":"https://unreviewed.example"}]}`, `{"routes":[{"id":"known","enabled":true,"priority":1},{"id":"known","enabled":true,"priority":2}]}`, `{"routes":[]}`} {
		if _, e := LoadSourcePlan(strings.NewReader(raw)); e == nil {
			t.Fatal(raw)
		}
	}
}

func TestSourcePolicyReopenAndNewPriority(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "preview.sqlite")
	s := spec()
	s.Hosts = append(s.Hosts, "mirror.example")
	var calls []string
	a := sourceFixture(&calls, "official", "catalog.example", &SourceFailure{Kind: "unavailable"})
	b := sourceFixture(&calls, "mirror", "mirror.example", nil)
	plan := []SourceRoute{{ID: a.ID, Enabled: true, Priority: 1}, {ID: b.ID, Enabled: true, Priority: 2}}
	db, e := OpenPreview(path)
	if e != nil {
		t.Fatal(e)
	}
	if r := RunRouted(ctx, s, plan, []BoundSource{a, b}, db, now); r.Stage != "complete" {
		t.Fatal(r)
	}
	if e = db.Close(); e != nil {
		t.Fatal(e)
	}
	db, e = OpenPreview(path)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	calls = nil
	if r := RunRouted(ctx, s, plan, []BoundSource{a, b}, db, now.Add(time.Minute)); r.Source != "mirror" || strings.Join(calls, ",") != "mirror" {
		t.Fatalf("%+v %v", r, calls)
	}
	calls = nil
	plan[0].Priority = 3
	if r := RunRouted(ctx, s, plan, []BoundSource{a, b}, db, now.Add(time.Hour)); r.Source != "mirror" || r.Changed != 0 || strings.Join(calls, ",") != "mirror" {
		t.Fatalf("%+v %v", r, calls)
	}
	calls = nil
	plan = append(plan, SourceRoute{ID: "new-unapproved", Enabled: true, Priority: 1})
	if r := RunRouted(ctx, s, plan, []BoundSource{a, b}, db, now.Add(time.Hour)); r.Stage != "route" || len(calls) != 0 {
		t.Fatalf("%+v %v", r, calls)
	}
}
