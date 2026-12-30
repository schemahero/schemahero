// Package plantiming collects opt-in, payload-free timings for a plan.
package plantiming

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sync"
	"time"
)

type Metric struct {
	Count   int   `json:"count"`
	TotalNS int64 `json:"total_ns"`
	MaxNS   int64 `json:"max_ns"`
	Items   int   `json:"items,omitempty"`
}

type Recorder struct {
	mu      sync.Mutex
	metrics map[string]Metric
}

func New() *Recorder {
	return &Recorder{metrics: make(map[string]Metric)}
}

type contextKey struct{}

func WithRecorder(ctx context.Context, recorder *Recorder) context.Context {
	if recorder == nil {
		return ctx
	}
	return context.WithValue(ctx, contextKey{}, recorder)
}

func FromContext(ctx context.Context) *Recorder {
	recorder, _ := ctx.Value(contextKey{}).(*Recorder)
	return recorder
}

func (r *Recorder) Start(phase string, items int) func() {
	if r == nil {
		return func() {}
	}
	start := time.Now()
	return func() {
		elapsed := time.Since(start).Nanoseconds()
		r.mu.Lock()
		defer r.mu.Unlock()
		metric := r.metrics[phase]
		metric.Count++
		metric.TotalNS += elapsed
		metric.MaxNS = max(metric.MaxNS, elapsed)
		metric.Items += items
		r.metrics[phase] = metric
	}
}

func (r *Recorder) Snapshot() map[string]Metric {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	snapshot := make(map[string]Metric, len(r.metrics))
	for phase, metric := range r.metrics {
		snapshot[phase] = metric
	}
	return snapshot
}

func (r *Recorder) Merge(metrics map[string]Metric) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for phase, incoming := range metrics {
		current := r.metrics[phase]
		current.Count += incoming.Count
		current.TotalNS += incoming.TotalNS
		current.MaxNS = max(current.MaxNS, incoming.MaxNS)
		current.Items += incoming.Items
		r.metrics[phase] = current
	}
}

func (r *Recorder) Write(w io.Writer, success bool) {
	report := struct {
		Version int               `json:"version"`
		Success bool              `json:"success"`
		Phases  map[string]Metric `json:"phases"`
	}{1, success, r.Snapshot()}
	data, err := json.Marshal(report)
	if err == nil {
		fmt.Fprintf(w, "schemahero-timings %s\n", data)
	}
}
