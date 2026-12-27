//go:build darwin && cgo

package main

// Existing resident-model health/props contract for local llama backends.
// This probe is read-only, uses exact loopback addresses already present in
// the canonical launchd plan, and binds the model response to the actual
// expected listening PID. Remote Node/model continuity needs its own
// authoritative *instance* proof; a ready/model-name response is insufficient.
import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/moduleupdate"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type resilienceModelContinuityPlan struct {
	catalog resilienceModuleCatalog
	remote  resilienceExternalRuntimeEvidence
}

func (m resilienceModelContinuityPlan) ReadRuntimeContinuity(ctx context.Context, b moduleupdate.LaunchBinding) (string, error) {
	svc, e := m.catalog.inPlan(ctx, b)
	if e != nil {
		return "", e
	}
	switch b.Label {
	case "com.rencrow.mio-gemma4", "com.rencrow.qwen36-wild":
		expected := map[string]string{"com.rencrow.mio-gemma4": "127.0.0.1:18085", "com.rencrow.qwen36-wild": "127.0.0.1:18084"}[b.Label]
		if svc.Readiness.Address != expected || svc.Readiness.Kind != "http" || svc.Readiness.Path != "/health" {
			return "", moduleupdate.ErrDenied
		}
		op := m.catalog.policy.Operator
		before, e := op.Inspect(ctx, svc)
		if e != nil || !before.Running || before.PID <= 0 {
			return "", moduleupdate.ErrDeploymentUnproven
		}
		_, port, _ := net.SplitHostPort(expected)
		if e = verifyResidentModelListener(ctx, port, before.PID); e != nil {
			return "", e
		}
		id, e := readResidentModelProps(ctx, expected)
		if e != nil {
			return "", e
		}
		after, e := op.Inspect(ctx, svc)
		if e != nil || before != after {
			return "", moduleupdate.ErrDeploymentUnproven
		}
		if e = verifyResidentModelListener(ctx, port, after.PID); e != nil {
			return "", e
		}
		return id, nil
	default:
		if m.remote == nil {
			return "", moduleupdate.ErrDeploymentUnproven
		}
		return m.remote.ReadRuntimeContinuity(ctx, b)
	}
}
func verifyResidentModelListener(ctx context.Context, port string, pid int) error {
	n, e := strconv.Atoi(port)
	if e != nil || (n != 18084 && n != 18085) || pid <= 0 {
		return moduleupdate.ErrDenied
	}
	out, e := runResilienceStackCommand(ctx, 3*time.Second, "/usr/sbin/lsof", "-nP", "-iTCP:"+port, "-sTCP:LISTEN", "-Fp")
	if e != nil {
		return moduleupdate.ErrDeploymentUnproven
	}
	ids := map[int]bool{}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if strings.HasPrefix(line, "p") {
			v, e := strconv.Atoi(line[1:])
			if e != nil {
				return moduleupdate.ErrDeploymentUnproven
			}
			ids[v] = true
		}
	}
	if len(ids) != 1 || !ids[pid] {
		return moduleupdate.ErrDeploymentUnproven
	}
	return nil
}
func readResidentModelProps(ctx context.Context, address string) (string, error) {
	host, port, e := net.SplitHostPort(address)
	if e != nil || host != "127.0.0.1" || port == "" {
		return "", moduleupdate.ErrDenied
	}
	client := http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	get := func(path string) ([]byte, error) {
		u := url.URL{Scheme: "http", Host: address, Path: path}
		req, e := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
		if e != nil {
			return nil, e
		}
		resp, e := client.Do(req)
		if e != nil {
			return nil, e
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			return nil, moduleupdate.ErrDeploymentUnproven
		}
		data, e := io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
		if e != nil || len(data) > 1<<20 {
			return nil, moduleupdate.ErrDeploymentUnproven
		}
		return data, nil
	}
	if _, e = get("/health"); e != nil {
		return "", e
	}
	raw, e := get("/props")
	if e != nil {
		return "", e
	}
	var p struct {
		Sleeping *bool           `json:"is_sleeping"`
		Alias    string          `json:"model_alias"`
		Path     string          `json:"model_path"`
		FType    json.RawMessage `json:"model_ftype"`
	}
	if e = json.Unmarshal(raw, &p); e != nil || p.Sleeping == nil || *p.Sleeping || p.Alias == "" || p.Path == "" || len(p.Alias) > 512 || len(p.Path) > 4096 {
		return "", moduleupdate.ErrDeploymentUnproven
	}
	// Do not return or log model path; opaque stable identity is enough.
	data, e := json.Marshal([]any{p.Alias, p.Path, p.FType})
	if e != nil {
		return "", e
	}
	hash := sha256.Sum256(data)
	return "local-awake-" + hex.EncodeToString(hash[:]), nil
}

var _ resilienceExternalRuntimeEvidence = resilienceModelContinuityPlan{}
