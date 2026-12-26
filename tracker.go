package main

import (
	"sync"
	"time"
)

type attemptPhase uint8

const (
	attemptPending attemptPhase = iota
	attemptActive
	attemptFinished
)

type attemptIdentity struct {
	requestID         string
	fallbackRequestID string
	fallbackIndex     int
	numberOfRetries   int
}

type attemptState struct {
	tracker      *idleTracker
	provider     string
	overflow     bool
	preserveIdle bool
	phase        attemptPhase
	identity     attemptIdentity
}

type providerState struct {
	normalPending      int
	normalActive       int
	overflowActive     int
	lastNormalFinished time.Time
}

type idleTracker struct {
	mu                sync.Mutex
	now               func() time.Time
	startedAt         time.Time
	assumeIdleOnStart bool
	providers         map[string]*providerState
}

func newIdleTracker(providers []string, now func() time.Time, assumeIdleOnStart bool) *idleTracker {
	tracker := &idleTracker{
		now:               now,
		startedAt:         now(),
		assumeIdleOnStart: assumeIdleOnStart,
		providers:         make(map[string]*providerState, len(providers)),
	}
	for _, provider := range providers {
		tracker.providers[provider] = &providerState{}
	}
	return tracker
}

func (t *idleTracker) tracks(provider string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	_, ok := t.providers[provider]
	return ok
}

func (t *idleTracker) providerLocked(provider string) *providerState {
	state := t.providers[provider]
	if state == nil {
		state = &providerState{}
		t.providers[provider] = state
	}
	return state
}

func (t *idleTracker) beginOverflow(provider string) *attemptState {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.providerLocked(provider).overflowActive++
	return &attemptState{tracker: t, provider: provider, overflow: true, phase: attemptActive}
}

func (t *idleTracker) beginNormalPending(provider string) *attemptState {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.providerLocked(provider).normalPending++
	return &attemptState{tracker: t, provider: provider, phase: attemptPending}
}

func (t *idleTracker) activate(attempt *attemptState) {
	if attempt == nil || attempt.tracker != t {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if attempt.phase != attemptPending {
		return
	}
	state := t.providerLocked(attempt.provider)
	if state.normalPending > 0 {
		state.normalPending--
	}
	state.normalActive++
	attempt.phase = attemptActive
}

func (t *idleTracker) cancelPending(attempt *attemptState) {
	if attempt == nil || attempt.tracker != t {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if attempt.phase != attemptPending {
		return
	}
	state := t.providerLocked(attempt.provider)
	if state.normalPending > 0 {
		state.normalPending--
	}
	attempt.phase = attemptFinished
}

func (t *idleTracker) finish(attempt *attemptState) {
	if attempt == nil || attempt.tracker != t {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if attempt.phase == attemptFinished {
		return
	}
	state := t.providerLocked(attempt.provider)
	switch attempt.phase {
	case attemptPending:
		if state.normalPending > 0 {
			state.normalPending--
		}
		if !attempt.preserveIdle {
			state.lastNormalFinished = t.now()
		}
	case attemptActive:
		if attempt.overflow {
			if state.overflowActive > 0 {
				state.overflowActive--
			}
		} else {
			if state.normalActive > 0 {
				state.normalActive--
			}
			if !attempt.preserveIdle {
				state.lastNormalFinished = t.now()
			}
		}
	}
	attempt.phase = attemptFinished
}

// inFlightCounts returns the plugin-observed pending, active, and overflow attempts
// currently assigned to each provider.
func (t *idleTracker) inFlightCounts(source, target string) (int, int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	sourceState := t.providerLocked(source)
	targetState := t.providerLocked(target)
	sourceInFlight := sourceState.normalPending + sourceState.normalActive + sourceState.overflowActive
	targetInFlight := targetState.normalPending + targetState.normalActive + targetState.overflowActive
	return sourceInFlight, targetInFlight
}

func (t *idleTracker) checkOverflow(provider string, threshold time.Duration) (bool, time.Duration, int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	state := t.providerLocked(provider)
	lastFinished := state.lastNormalFinished
	if lastFinished.IsZero() {
		lastFinished = t.startedAt
	}
	idle := t.now().Sub(lastFinished)
	directRequests := state.normalPending + state.normalActive
	if directRequests > 0 {
		return false, idle, directRequests
	}
	if state.lastNormalFinished.IsZero() && t.assumeIdleOnStart {
		return true, idle, 0
	}
	return idle >= threshold, idle, 0
}

func (t *idleTracker) canOverflow(provider string, threshold time.Duration) (bool, time.Duration) {
	eligible, idle, _ := t.checkOverflow(provider, threshold)
	return eligible, idle
}
