package resourceobserve

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"sync"
	"time"
)

// Each authorized node publishes independently; slow SMART readers cannot
// hold CPU/IO observations for other nodes until the end of the scan.
type streamEvent struct {
	Type      string      `json:"type"`
	Nodes     []Node      `json:"nodes,omitempty"`
	Node      *Node       `json:"node,omitempty"`
	NodeID    string      `json:"node_id,omitempty"`
	SampledAt string      `json:"sampled_at,omitempty"`
	Values    []Disk      `json:"values,omitempty"`
	Warnings  []Threshold `json:"warnings,omitempty"`
}
type StreamObserver func(context.Context, bool, func(streamEvent)) error

type ProgressReader struct {
	mu           sync.Mutex
	observe      StreamObserver
	now          func() time.Time
	last         Snapshot
	lastFinished time.Time
	tempNext     time.Time
	history      map[string][]HistorySample
	continuous   context.Context
	activated    bool
}

func NewProgressReader(f StreamObserver) *ProgressReader {
	return &ProgressReader{observe: f, now: time.Now, last: Snapshot{Nodes: []Node{}}}
}

// NewContinuousProgressReader owns one collection clock per Viewer API, not
// per browser. It starts only after the authorized Viewer requests it. A
// paused/closed browser cannot cancel in-flight or subsequent observations.
func NewContinuousProgressReader(ctx context.Context, f StreamObserver) *ProgressReader {
	r := NewProgressReader(f)
	r.continuous = ctx
	return r
}
func (r *ProgressReader) Read(ctx context.Context) (Snapshot, error) {
	if err := ctx.Err(); err != nil {
		return Snapshot{}, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	if r.continuous != nil && !r.activated && r.continuous.Err() == nil {
		r.activated = true
		go r.collectionClock()
	}
	r.scheduleLocked(now)
	snapshot := r.last
	snapshot.History = r.historySnapshot(now)
	return snapshot, nil
}
func (r *ProgressReader) scheduleLocked(now time.Time) {
	if r.observe == nil || (r.continuous != nil && r.continuous.Err() != nil) {
		return
	}
	if !r.last.Pending && (r.lastFinished.IsZero() || now.Sub(r.lastFinished) >= 20*time.Second) {
		temps := now.After(r.tempNext)
		if temps {
			r.tempNext = now.Add(5 * time.Minute)
		}
		r.last.Pending = true
		// A failed scan before its first manifest must not silently relabel old
		// metrics as current. Preserve original samples and their timestamps.
		next := append([]Node(nil), r.last.Nodes...)
		for i, n := range next {
			if n.Status == "オンライン" && n.SampledAt != nil {
				n.Status = "取得中（前回値）"
				next[i] = n
			}
		}
		r.last.Nodes = next
		r.last.Notice = "各端末の取得中。取得済みの端末から表示します。"
		if r.last.GeneratedAt == "" {
			r.last.GeneratedAt = now.UTC().Format(time.RFC3339Nano)
		}
		go r.collect(temps)
	}
}
func (r *ProgressReader) collectionClock() {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-r.continuous.Done():
			return
		case <-ticker.C:
			r.mu.Lock()
			now := r.now()
			r.historySnapshot(now)
			r.scheduleLocked(now)
			r.mu.Unlock()
		}
	}
}

func (r *ProgressReader) collect(temps bool) {
	parent := r.continuous
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, 105*time.Second)
	defer cancel()
	err := r.observe(ctx, temps, r.publish)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.last.Pending = false
	r.lastFinished = r.now()
	unfinished := false
	next := append([]Node(nil), r.last.Nodes...)
	for i, n := range next {
		if n.Status == "取得中" || n.Status == "取得中（前回値）" {
			if n.SampledAt == nil {
				n.Status = "取得不可・稼働不明"
			} else {
				n.Status = "未取得（前回値）"
			}
			next[i] = n
			unfinished = true
		}
	}
	r.last.Nodes = next
	r.last.Stale = err != nil || unfinished
	if r.last.Stale {
		r.last.Notice = "一部または全体の取得が未完了。端末ごとの取得時刻を確認してください。"
	} else if len(r.last.Nodes) == 0 {
		r.last.Notice = "観測元未設定"
	} else {
		r.last.Notice = ""
	}
}
func (r *ProgressReader) publish(e streamEvent) {
	r.mu.Lock()
	defer r.mu.Unlock()
	old := r.last.Nodes
	switch e.Type {
	case "manifest":
		r.last.Warnings = append([]Threshold(nil), e.Warnings...)
		nodes := append([]Node(nil), e.Nodes...)
		authorized := make(map[string]bool, len(nodes))
		for _, n := range nodes {
			authorized[n.ID] = true
		}
		for id := range r.history {
			if !authorized[id] {
				delete(r.history, id)
			}
		}
		for i, n := range nodes {
			if n.Status != "取得中" {
				continue
			}
			for _, p := range old {
				if p.ID == n.ID && p.SampledAt != nil {
					p.Status = "取得中（前回値）"
					p.AttemptedAt = n.AttemptedAt
					nodes[i] = p
					break
				}
			}
		}
		r.last.Nodes = nodes
	case "node":
		if e.Node == nil {
			return
		}
		next := append([]Node(nil), old...)
		for i, p := range next {
			if p.ID != e.Node.ID {
				continue
			}
			n := retainPrevious(Snapshot{Nodes: []Node{*e.Node}}, Snapshot{Nodes: []Node{p}}).Nodes[0]
			// OS physical index plus reported model/capacity/bus must all match.
			// Expose only the original sensor timestamp, not the newer base timestamp.
			if n.Status == "オンライン" {
				n.Disks = append([]Disk(nil), n.Disks...)
				for j, d := range n.Disks {
					if d.Temperature != nil {
						continue
					}
					for _, prev := range p.Disks {
						if sameDisk(d, prev) && prev.Temperature != nil && prev.TemperatureSampledAt != nil {
							d.Temperature = prev.Temperature
							d.TemperatureSampledAt = prev.TemperatureSampledAt
							n.Disks[j] = d
							break
						}
					}
				}
			}
			next[i] = n
			r.recordHistory(*e.Node)
			break
		}
		r.last.Nodes = next
	case "temperature":
		if _, err := time.Parse(time.RFC3339Nano, e.SampledAt); err != nil {
			return
		}
		next := append([]Node(nil), old...)
		for i, n := range next {
			if n.ID != e.NodeID {
				continue
			}
			n.Disks = append([]Disk(nil), n.Disks...)
			for j, d := range n.Disks {
				for _, v := range e.Values {
					if sameDisk(d, v) && v.Temperature != nil {
						ts := e.SampledAt
						if v.TemperatureSampledAt != nil {
							if _, err := time.Parse(time.RFC3339Nano, *v.TemperatureSampledAt); err == nil {
								ts = *v.TemperatureSampledAt
							}
						}
						d.Temperature = v.Temperature
						d.TemperatureSampledAt = &ts
						n.Disks[j] = d
						break
					}
				}
			}
			next[i] = n
			break
		}
		r.last.Nodes = next
	default:
		return
	}
	r.last.GeneratedAt = r.now().UTC().Format(time.RFC3339Nano)
}
func sameDisk(a, b Disk) bool {
	return a.Name != "" && a.Name == b.Name && a.Model != "" && a.Model == b.Model && a.Bus == b.Bus && a.Total != nil && b.Total != nil && *a.Total == *b.Total
}
func ObserveOwnerConfigStream(configPath string) StreamObserver {
	return func(ctx context.Context, temps bool, emit func(streamEvent)) error {
		if configPath == "" {
			emit(streamEvent{Type: "manifest", Nodes: []Node{}})
			return nil
		}
		if _, err := os.Lstat(configPath); errors.Is(err, os.ErrNotExist) {
			emit(streamEvent{Type: "manifest", Nodes: []Node{}})
			return nil
		}
		source := base64.StdEncoding.EncodeToString(collectorSource)
		bootstrap := "import base64; COLLECTOR_SOURCE=base64.b64decode('" + source + "').decode('utf-8'); exec(compile(COLLECTOR_SOURCE,'<resourceobserve>','exec'))"
		args := []string{"-I", "-c", bootstrap, "--stream", configPath}
		if temps {
			args = append(args, "--temps")
		}
		cmd := exec.CommandContext(ctx, "/usr/bin/python3", args...)
		cmd.Stderr = io.Discard
		out, err := cmd.StdoutPipe()
		if err != nil {
			return err
		}
		if err = cmd.Start(); err != nil {
			return err
		}
		scan := bufio.NewScanner(io.LimitReader(out, 8*maxSnapshotSize))
		scan.Buffer(make([]byte, 4096), maxSnapshotSize)
		count := 0
		bad := false
		for scan.Scan() {
			count++
			var e streamEvent
			d := json.NewDecoder(bytes.NewReader(scan.Bytes()))
			d.DisallowUnknownFields()
			if count > 96 || d.Decode(&e) != nil || d.Decode(new(any)) != io.EOF || !validEvent(e, count) {
				bad = true
				break
			}
			emit(e)
		}
		if bad || scan.Err() != nil {
			_ = cmd.Process.Kill()
		}
		err = cmd.Wait()
		if bad || scan.Err() != nil || err != nil || count == 0 {
			return errors.New("resource observation incomplete")
		}
		return nil
	}
}
func validEvent(e streamEvent, count int) bool {
	if count == 1 {
		return e.Type == "manifest" && len(e.Nodes) <= 32
	}
	switch e.Type {
	case "node":
		return e.Node != nil && e.Node.ID != ""
	case "temperature":
		return e.NodeID != "" && len(e.Values) <= 64
	default:
		return false
	}
}
