package datacollection

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

type Spec struct {
	Dataset                  string
	Owner                    string
	Targets, Required, Hosts []string
}
type Fact struct{ Value, URL, Locator, Method string }
type Record struct {
	ID     string
	At     time.Time
	Fields map[string]Fact
}
type Report struct {
	Stage             string
	Verified, Changed int
	Reason            string
}
type Adapter interface {
	Fetch(context.Context, Spec) ([]Record, error)
}
type Store interface {
	Save(context.Context, Spec, []Record) (int, error)
	Read(context.Context, string, string) ([]Record, error)
}

var key = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9_.:/-]{0,159}$")

func setOf(s []string, limit int) (map[string]bool, error) {
	if len(s) == 0 || len(s) > limit {
		return nil, fmt.Errorf("invalid list size")
	}
	m := make(map[string]bool, len(s))
	for _, v := range s {
		if !key.MatchString(v) || m[v] {
			return nil, fmt.Errorf("invalid or duplicate identifier")
		}
		m[v] = true
	}
	return m, nil
}
func hostOK(h string) bool {
	return h == strings.ToLower(h) && strings.Contains(h, ".") && !strings.HasSuffix(h, ".") && !strings.ContainsAny(h, ":/?#@%") && net.ParseIP(h) == nil && key.MatchString(h) && !strings.HasSuffix(h, ".localhost") && !strings.HasSuffix(h, ".local") && !strings.HasSuffix(h, ".internal")
}
func ValidateSpec(s Spec) error {
	if !key.MatchString(s.Dataset) || !key.MatchString(s.Owner) {
		return fmt.Errorf("invalid dataset or owner")
	}
	if _, e := setOf(s.Targets, 1000); e != nil {
		return fmt.Errorf("target list must be nonempty, bounded and unique")
	}
	if _, e := setOf(s.Required, 32); e != nil {
		return fmt.Errorf("must declare unique required fields")
	}
	if _, e := setOf(s.Hosts, 16); e != nil {
		return fmt.Errorf("must declare approved source hosts")
	}
	for _, h := range s.Hosts {
		if !hostOK(h) {
			return fmt.Errorf("invalid source host")
		}
	}
	return nil
}
func validateBatch(s Spec, r []Record) error {
	if len(r) != len(s.Targets) {
		return fmt.Errorf("coverage mismatch: wanted %d records, got %d", len(s.Targets), len(r))
	}
	ids, _ := setOf(s.Targets, 1000)
	for _, v := range r {
		if !ids[v.ID] || v.At.IsZero() || len(v.Fields) > 32 {
			return fmt.Errorf("unexpected/duplicate ID, timestamp or field count")
		}
		delete(ids, v.ID)
		if strings.HasPrefix(s.Dataset, arxivDatasetPrefix) {
			if e := validateVersionedArxivRecord(s, v); e != nil {
				return e
			}
		}
		for _, k := range s.Required {
			if _, ok := v.Fields[k]; !ok {
				return fmt.Errorf("required field absent: %s", k)
			}
		}
		for k, f := range v.Fields {
			if !key.MatchString(k) || strings.TrimSpace(f.Value) == "" || strings.TrimSpace(f.Locator) == "" || len(f.Value) > 8192 || len(f.Locator) > 512 || len(f.URL) > 2048 {
				return fmt.Errorf("invalid field evidence")
			}
			switch f.Method {
			case "direct", "official_api", "browser", "owner_record":
			default:
				return fmt.Errorf("not original-source evidence")
			}
			u, e := url.Parse(f.URL)
			if e != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" || !slices.Contains(s.Hosts, strings.ToLower(u.Hostname())) {
				return fmt.Errorf("source host is not approved")
			}
		}
	}
	return nil
}
func wrap(stage, reason string) Report { return Report{Stage: stage, Reason: reason} }
func encode(r Record) []byte           { r.At = r.At.UTC(); b, _ := json.Marshal(r); return b }
func Run(ctx context.Context, s Spec, a Adapter, db Store) Report {
	if e := ValidateSpec(s); e != nil {
		return wrap("validation", e.Error())
	}
	if a == nil || db == nil {
		return wrap("validation", "adapter and owner store required")
	}
	r, e := a.Fetch(ctx, s)
	if e != nil {
		return wrap("fetch", "source unavailable")
	}
	if e = validateBatch(s, r); e != nil {
		return wrap("validation", e.Error())
	}
	return commitVerifiedBatch(ctx, s, db, r)
}

func commitVerifiedBatch(ctx context.Context, s Spec, db Store, r []Record) Report {
	n, e := db.Save(ctx, s, r)
	if e != nil {
		return wrap("save", "write not confirmed; reconcile before retry")
	}
	got, e := db.Read(ctx, s.Owner, s.Dataset)
	if e != nil || len(got) != len(r) {
		return wrap("readback", "record set not independently read back")
	}
	expected := make(map[string]string, len(r))
	for _, v := range r {
		expected[v.ID] = string(encode(v))
	}
	for _, v := range got {
		want, ok := expected[v.ID]
		if !ok || want != string(encode(v)) {
			return wrap("readback", "readback key or payload mismatch")
		}
		delete(expected, v.ID)
	}
	if len(expected) != 0 || n < 0 || n > len(r) {
		return wrap("readback", "incomplete proof")
	}
	return Report{Stage: "complete", Verified: len(r), Changed: n}
}
