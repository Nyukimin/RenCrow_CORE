package main

import (
	"context"
	"sync"
	"time"
)

// The expensive projection is a read-only observation, not a browser RPC
// transaction. Keep precisely one bounded observation in flight, independent
// of any individual browser disconnect. Return "observing" rather than
// declaring the source unavailable while that observation is still running.
const (
	observationReadBudget = 18 * time.Second
	observationWaitBudget = 2 * time.Second
	observationReuse      = 8 * time.Second
	observationRetry      = 2 * time.Second
)

type observationState uint8

const (
	observationAvailable observationState = iota
	observationUnavailable
	observationPending
)

type observationResult struct {
	value    studioSnapshot
	state    observationState
	finished time.Time
}

type observationFlight struct {
	done   chan struct{}
	result observationResult
}

type observationReader struct {
	mu      sync.Mutex
	read    func(context.Context) (studioSnapshot, bool)
	budget  time.Duration
	wait    time.Duration
	reuse   time.Duration
	retry   time.Duration
	latest  *observationResult
	running *observationFlight
}

func newObservationReader(read func(context.Context) (studioSnapshot, bool)) *observationReader {
	return &observationReader{read: read, budget: observationReadBudget, wait: observationWaitBudget,
		reuse: observationReuse, retry: observationRetry}
}

func (r *observationReader) observe(ctx context.Context) (studioSnapshot, observationState) {
	r.mu.Lock()
	if latest := r.latest; latest != nil {
		ttl := r.reuse
		if latest.state == observationUnavailable {
			ttl = r.retry
		}
		if age := time.Since(latest.finished); age >= 0 && age < ttl {
			r.mu.Unlock()
			return latest.value, latest.state
		}
	}
	flight := r.running
	if flight == nil {
		flight = &observationFlight{done: make(chan struct{})}
		r.running = flight
		// Exactly one goroutine performs source I/O, and its deadline cannot
		// be extended by joining callers or by their polling cadence.
		go r.collect(flight)
	}
	r.mu.Unlock()

	timer := time.NewTimer(r.wait)
	defer timer.Stop()
	select {
	case <-flight.done:
		return flight.result.value, flight.result.state
	case <-ctx.Done():
		return studioSnapshot{}, observationPending
	case <-timer.C:
		// Do not return an expired previous observation as a success. The
		// browser may explicitly display its own previous observation with
		// a pending/stale label until the next authorized read.
		return studioSnapshot{}, observationPending
	}
}

func (r *observationReader) collect(flight *observationFlight) {
	ctx, cancel := context.WithTimeout(context.Background(), r.budget)
	defer cancel()
	value, ok := r.read(ctx)
	result := observationResult{value: value, state: observationAvailable, finished: time.Now()}
	if !ok {
		result.value = studioSnapshot{}
		result.state = observationUnavailable
	}

	r.mu.Lock()
	r.latest = &result
	flight.result = result
	r.running = nil
	close(flight.done)
	r.mu.Unlock()
}
