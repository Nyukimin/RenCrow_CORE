// Package resourceobserve reads allowlisted, owner-configured node metrics.
// It does not allocate compute jobs or install node software.
package resourceobserve

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"
)

//go:embed collector.py
var collectorSource []byte

const maxSnapshotSize = 1 << 20

type Snapshot struct {
	GeneratedAt string        `json:"generated_at"`
	Nodes       []Node        `json:"nodes"`
	History     []NodeHistory `json:"history,omitempty"`
	Warnings    []Threshold   `json:"warnings,omitempty"`
	Pending     bool          `json:"pending,omitempty"`
	Stale       bool          `json:"stale,omitempty"`
	Notice      string        `json:"notice,omitempty"`
}
type Threshold struct {
	NodeID   string  `json:"node_id"`
	Metric   string  `json:"metric"`
	DeviceID string  `json:"device_id,omitempty"`
	Warn     float64 `json:"warn"`
	Critical float64 `json:"critical"`
}
type Fan struct {
	ID     string   `json:"id"`
	Name   string   `json:"name"`
	RPM    *float64 `json:"rpm"`
	Source string   `json:"source"`
}
type Memory struct {
	Name            string   `json:"name"`
	Total           *float64 `json:"total_bytes"`
	Used            *float64 `json:"used_bytes"`
	Definition      string   `json:"definition,omitempty"`
	PressureFreePct *float64 `json:"pressure_free_pct,omitempty"`
}
type GPU struct {
	ID          string   `json:"id,omitempty"`
	FanPct      *float64 `json:"fan_pct,omitempty"`
	Name        string   `json:"name"`
	Utilization *float64 `json:"utilization_pct"`
	Used        *float64 `json:"used_bytes"`
	Total       *float64 `json:"total_bytes"`
	Temperature *float64 `json:"temperature_c"`
	MemoryKind  string   `json:"memory_kind"`
	Source      string   `json:"source"`
}
type Temperature struct {
	Name    string   `json:"name"`
	Kind    string   `json:"kind"`
	Celsius *float64 `json:"temperature_c"`
}
type Disk struct {
	IOSampledAt          *string  `json:"io_sampled_at,omitempty"`
	Model                string   `json:"model,omitempty"`
	TemperatureSampledAt *string  `json:"temperature_sampled_at,omitempty"`
	Used                 *float64 `json:"used_bytes"`
	Available            *float64 `json:"available_bytes"`
	Name                 string   `json:"name"`
	Kind                 string   `json:"kind"`
	Bus                  string   `json:"bus,omitempty"`
	Mapping              string   `json:"mapping,omitempty"`
	Health               string   `json:"health,omitempty"`
	Total                *float64 `json:"total_bytes"`
	Read                 *float64 `json:"read_bytes_s"`
	Write                *float64 `json:"write_bytes_s"`
	Combined             *float64 `json:"combined_bytes_s,omitempty"`
	Temperature          *float64 `json:"temperature_c,omitempty"`
}
type Volume struct {
	Name      string   `json:"name"`
	Total     *float64 `json:"total_bytes"`
	Used      *float64 `json:"used_bytes"`
	Available *float64 `json:"available_bytes,omitempty"`
	Device    string   `json:"device,omitempty"`
	Source    string   `json:"source"`
}
type Network struct {
	Name            string   `json:"name"`
	LinkSpeed       *float64 `json:"link_speed_bps"`
	LinkSpeedSource string   `json:"link_speed_source,omitempty"`
	RX              *float64 `json:"rx_bytes_s"`
	TX              *float64 `json:"tx_bytes_s"`
}
type LLM struct {
	Engine          string   `json:"engine,omitempty"`
	ObservedModel   string   `json:"observed_model,omitempty"`
	ModelSampledAt  string   `json:"model_sampled_at,omitempty"`
	RequestCount    *float64 `json:"request_count"`
	DecodeEngine    *float64 `json:"decode_tps_engine"`
	PrefillEngine   *float64 `json:"prefill_tps_engine"`
	Name            string   `json:"name"`
	Status          string   `json:"status"`
	Decode          *float64 `json:"decode_tps"`
	Prefill         *float64 `json:"prefill_tps"`
	DecodeLifetime  *float64 `json:"decode_tps_lifetime,omitempty"`
	PrefillLifetime *float64 `json:"prefill_tps_lifetime,omitempty"`
	Basis           *string  `json:"basis"`
	Source          string   `json:"source"`
	SampledAt       string   `json:"sampled_at"`
}
type Node struct {
	CPUModel      string        `json:"cpu_model,omitempty"`
	Fans          []Fan         `json:"fans"`
	DiskInventory string        `json:"disk_inventory,omitempty"`
	RTT           *float64      `json:"rtt_ms"`
	Loss          *float64      `json:"loss_pct"`
	ID            string        `json:"id"`
	Status        string        `json:"status"`
	SampledAt     *string       `json:"sampled_at"`
	AttemptedAt   string        `json:"attempted_at"`
	CPU           *float64      `json:"cpu_pct"`
	Memory        *Memory       `json:"memory"`
	GPUs          []GPU         `json:"gpus"`
	Temperatures  []Temperature `json:"temperatures"`
	Disks         []Disk        `json:"disks"`
	Volumes       []Volume      `json:"volumes"`
	Network       []Network     `json:"network"`
	LLMs          []LLM         `json:"llms"`
	Source        *string       `json:"source"`
	SampleSeconds *float64      `json:"sample_seconds,omitempty"`
}

type ObserveFunc func(context.Context) (Snapshot, error)

// Reader caches briefly and coalesces simultaneous clients. It never requests
// a benchmark or starts polling in the background when the tab is closed.
type Reader struct {
	mu       sync.Mutex
	observe  ObserveFunc
	now      func() time.Time
	maxAge   time.Duration
	last     Snapshot
	lastAt   time.Time
	pending  chan struct{}
	haveLast bool
}

func New(observe ObserveFunc) *Reader {
	return &Reader{observe: observe, now: time.Now, maxAge: 20 * time.Second}
}
func (r *Reader) Read(ctx context.Context) (Snapshot, error) {
	for {
		r.mu.Lock()
		if r.haveLast && r.now().Sub(r.lastAt) < r.maxAge {
			s := r.last
			r.mu.Unlock()
			return s, nil
		}
		if r.pending != nil {
			done := r.pending
			r.mu.Unlock()
			select {
			case <-ctx.Done():
				return Snapshot{}, ctx.Err()
			case <-done:
				continue
			}
		}
		r.pending = make(chan struct{})
		r.mu.Unlock()
		// Work is shared across clients. Its own fixed deadline bounds the request
		// even if the first browser navigates away.
		runCtx, cancel := context.WithTimeout(context.Background(), 78*time.Second)
		s, err := r.observe(runCtx)
		cancel()
		r.mu.Lock()
		if err == nil {
			s = retainPrevious(s, r.last)
			r.last = s
			r.haveLast = true
			r.lastAt = r.now()
		} else if r.haveLast {
			s = r.last
			s.Stale = true
			s.Notice = "取得失敗。表示は前回取得値です。"
			r.lastAt = r.now()
			r.last = s
			err = nil
		}
		close(r.pending)
		r.pending = nil
		r.mu.Unlock()
		return s, err
	}
}
func retainPrevious(current, previous Snapshot) Snapshot {
	previousNodes := make(map[string]Node, len(previous.Nodes))
	for _, n := range previous.Nodes {
		previousNodes[n.ID] = n
	}
	for i, n := range current.Nodes {
		if n.Status == "取得不可・稼働不明" {
			if p, ok := previousNodes[n.ID]; ok && p.SampledAt != nil {
				// Keep last timestamp and metrics explicitly marked previous. Model
				// availability is an independent current observation, not carried over.
				p.Status = "未取得（前回値）"
				p.AttemptedAt = n.AttemptedAt
				p.LLMs = n.LLMs
				current.Nodes[i] = p
			}
		}
	}
	return current
}

// ObserveOwnerConfig executes only the embedded collector. Config missing
// means the feature is unconfigured; no network or CLI is contacted.
func ObserveOwnerConfig(configPath string) ObserveFunc {
	return func(ctx context.Context) (Snapshot, error) {
		if configPath == "" {
			return Snapshot{GeneratedAt: time.Now().UTC().Format(time.RFC3339Nano), Nodes: []Node{}, Notice: "観測元未設定"}, nil
		}
		if _, err := os.Lstat(configPath); errors.Is(err, os.ErrNotExist) {
			return Snapshot{GeneratedAt: time.Now().UTC().Format(time.RFC3339Nano), Nodes: []Node{}, Notice: "観測元未設定"}, nil
		}
		// Embedded source cannot be influenced by HTTP parameters or caller input.
		source := base64.StdEncoding.EncodeToString(collectorSource)
		bootstrap := "import base64; COLLECTOR_SOURCE=base64.b64decode('" + source + "').decode('utf-8'); exec(compile(COLLECTOR_SOURCE,'<resourceobserve>','exec'))"
		cmd := exec.CommandContext(ctx, "/usr/bin/python3", "-I", "-c", bootstrap, configPath)
		// Inherit the service's existing OpenSSH config; do not print stderr/raw output.
		cmd.Stderr = io.Discard
		out, err := cmd.StdoutPipe()
		if err != nil {
			return Snapshot{}, errors.New("collector unavailable")
		}
		if err = cmd.Start(); err != nil {
			return Snapshot{}, errors.New("collector unavailable")
		}
		data, readErr := io.ReadAll(io.LimitReader(out, maxSnapshotSize+1))
		if len(data) > maxSnapshotSize {
			_ = cmd.Process.Kill()
		}
		waitErr := cmd.Wait()
		if readErr != nil || waitErr != nil || len(data) > maxSnapshotSize {
			return Snapshot{}, errors.New("resource observation unavailable")
		}
		return decodeSnapshot(data)
	}
}
func DefaultConfigPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".rencrow", "resource-monitor.json")
}
func decodeSnapshot(data []byte) (Snapshot, error) {
	var result Snapshot
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if dec.Decode(&result) != nil || dec.Decode(new(any)) != io.EOF || len(result.Nodes) > 32 {
		return Snapshot{}, errors.New("invalid resource observation")
	}
	if _, err := time.Parse(time.RFC3339Nano, result.GeneratedAt); err != nil {
		return Snapshot{}, errors.New("invalid observation time")
	}
	return result, nil
}
