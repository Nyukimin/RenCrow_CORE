//go:build darwin && cgo

package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
)

func TestResilienceStackModuleResidentModelIdentityOnlyAwake(t *testing.T) {
	var asleep atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("non-read-only operation %s", r.Method)
			w.WriteHeader(400)
			return
		}
		switch r.URL.Path {
		case "/health":
			w.Write([]byte("{}"))
		case "/props":
			if asleep.Load() {
				w.Write([]byte(`{"is_sleeping":true,"model_alias":"fixture","model_path":"fixture"}`))
			} else {
				w.Write([]byte(`{"is_sleeping":false,"model_alias":"fixture","model_path":"fixture","model_ftype":4}`))
			}
		default:
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	addr := strings.TrimPrefix(server.URL, "http://")
	a, e := readResidentModelProps(context.Background(), addr)
	if e != nil || !strings.HasPrefix(a, "local-awake-") {
		t.Fatal(e)
	}
	asleep.Store(true)
	if _, e = readResidentModelProps(context.Background(), addr); e == nil {
		t.Fatal("sleeping weight accepted as resident")
	}
}

// Explicit operator-opt-in read-only smoke. No inference, no model changes,
// no HTTP POST. Default automated tests never inspect services on the host.
func TestResilienceStackModuleLiveResidentModelReadOnlyWitness(t *testing.T) {
	if os.Getenv("RENCROW_TEST_LIVE_READONLY_MODEL") != "1" {
		t.Skip("explicit local diagnostic opt-in required")
	}
	plan, e := readResilienceStackPlan()
	if e != nil {
		t.Fatal(e)
	}
	op := newResilienceStackOperator()
	seen := 0
	for _, s := range plan.Services {
		if s.Label != "com.rencrow.mio-gemma4" && s.Label != "com.rencrow.qwen36-wild" {
			continue
		}
		b, e := op.Inspect(context.Background(), s)
		if e != nil || !b.Running || b.PID <= 0 {
			t.Fatal("resident model PID not known")
		}
		port := strings.Split(s.Readiness.Address, ":")[1]
		if e = verifyResidentModelListener(context.Background(), port, b.PID); e != nil {
			t.Fatal(e)
		}
		id, e := readResidentModelProps(context.Background(), s.Readiness.Address)
		if e != nil || id == "" {
			t.Fatal("resident model unavailable")
		}
		a, e := op.Inspect(context.Background(), s)
		if e != nil || a != b {
			t.Fatal("model process changed during read-only identity probe")
		}
		seen++
	}
	if seen != 2 {
		t.Fatalf("expected two existing local resident models, verified %d", seen)
	}
}
