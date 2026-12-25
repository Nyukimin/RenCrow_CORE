package resourceobserve

import (
	"math"
	"sort"
	"time"
)

// History stores observations, not polling ticks or interpolated values. Each
// GPU/LLM retains its own identity and LLM's independent observation time.
type HistorySample struct {
	At             string   `json:"at"`
	CPU            *float64 `json:"cpu_pct"`
	CPUTemperature *float64 `json:"cpu_temperature_c"`
	RAM            *float64 `json:"ram_pct"`
	GPUs           []GPU    `json:"gpus,omitempty"`
	LLMs           []LLM    `json:"llms,omitempty"`
}
type NodeHistory struct {
	ID      string          `json:"id"`
	Samples []HistorySample `json:"samples"`
}

func observationNumber(v *float64) bool {
	return v != nil && !math.IsNaN(*v) && !math.IsInf(*v, 0) && *v >= 0
}
func historyTime(raw string, now time.Time) (time.Time, bool) {
	at, err := time.Parse(time.RFC3339Nano, raw)
	return at, err == nil && !at.Before(now.Add(-60*time.Second)) && !at.After(now.Add(5*time.Second))
}
func historyPoint(node Node, now time.Time) (HistorySample, bool) {
	var point HistorySample
	if node.Status == "オンライン" && node.SampledAt != nil {
		if _, ok := historyTime(*node.SampledAt, now); ok {
			point.At = *node.SampledAt
			point.CPU = node.CPU
			point.GPUs = append([]GPU(nil), node.GPUs...)
			for _, t := range node.Temperatures {
				if t.Kind == "cpu" && observationNumber(t.Celsius) && (point.CPUTemperature == nil || *t.Celsius > *point.CPUTemperature) {
					point.CPUTemperature = t.Celsius
				}
			}
			if m := node.Memory; m != nil && observationNumber(m.Used) && observationNumber(m.Total) && *m.Total > 0 && *m.Used <= *m.Total {
				p := *m.Used / *m.Total * 100
				point.RAM = &p
			}
		}
	}
	// A backend's normal generation counters are independent of a failed host
	// sensor observation. Record only current decode values with their own time.
	for _, m := range node.LLMs {
		if (m.Status != "生成中" && m.Status != "推論中") || (!observationNumber(m.Decode) && !observationNumber(m.DecodeEngine)) {
			continue
		}
		if _, ok := historyTime(m.SampledAt, now); ok {
			point.LLMs = append(point.LLMs, m)
			if point.At == "" {
				point.At = m.SampledAt
			}
		}
	}
	return point, point.At != ""
}
func trimHistory(samples []HistorySample, now time.Time) []HistorySample {
	keep := make([]HistorySample, 0, len(samples))
	for _, p := range samples {
		_, alive := historyTime(p.At, now)
		for _, m := range p.LLMs {
			if _, ok := historyTime(m.SampledAt, now); ok {
				alive = true
				break
			}
		}
		if alive {
			keep = append(keep, p)
		}
	}
	// A fixed number of genuine points bounds memory even if the source emits
	// too frequently. High-frequency sources remain independent of UI polling.
	sort.SliceStable(keep, func(i, j int) bool {
		a, _ := time.Parse(time.RFC3339Nano, keep[i].At)
		b, _ := time.Parse(time.RFC3339Nano, keep[j].At)
		return a.Before(b)
	})
	if len(keep) > 128 {
		keep = keep[len(keep)-128:]
	}
	return keep
}
func (r *ProgressReader) recordHistory(n Node) {
	now := r.now()
	point, ok := historyPoint(n, now)
	if !ok {
		return
	}
	if r.history == nil {
		r.history = map[string][]HistorySample{}
	}
	items := trimHistory(r.history[n.ID], now)
	for _, p := range items {
		if p.At == point.At {
			r.history[n.ID] = items
			return
		}
	}
	r.history[n.ID] = trimHistory(append(items, point), now)
}
func (r *ProgressReader) historySnapshot(now time.Time) []NodeHistory {
	ids := make([]string, 0, len(r.history))
	for id := range r.history {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	result := make([]NodeHistory, 0, len(ids))
	for _, id := range ids {
		samples := trimHistory(r.history[id], now)
		if len(samples) == 0 {
			delete(r.history, id)
			continue
		}
		r.history[id] = samples
		result = append(result, NodeHistory{ID: id, Samples: append([]HistorySample(nil), samples...)})
	}
	return result
}
