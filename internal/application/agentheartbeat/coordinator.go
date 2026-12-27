package agentheartbeat

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	domaintask "github.com/Nyukimin/RenCrow_CORE/internal/domain/task"
	modulecore "github.com/Nyukimin/RenCrow_CORE/modules/core"
)

const (
	Interval                = 10 * time.Second
	defaultDiscoveryTimeout = 2 * time.Second
	maxSeriesWorkIDs        = 4096
	// Bound ordinary BOARD preference; owner-high retains priority.
	maxOrdinaryBoardBurst = 3
	// A short, authoritative BOARD retry delay is not equivalent to an empty queue.
	// This limits the admission hint to one ordinary claim window.
	MaxBoardRetryAdmissionWindow = 75 * time.Second
)

var (
	ErrSchedulerClosed   = errors.New("agent heartbeat scheduler is closed")
	ErrUnknownActor      = errors.New("agent is not registered with the heartbeat scheduler")
	ErrGameActorReserved = errors.New("actor is reserved by an active GAME Task")
	ErrGameGroupReleased = errors.New("GAME Task actor reservation was released")
	ErrGameGroupMissing  = errors.New("GAME Task actor reservation is unavailable")
	ErrActorPaused       = errors.New("actor is paused for automatic work")
)

// Work describes a task discovered without claiming or executing it. Run owns
// those effects after the scheduler has reserved the actor's single work slot.
type Work struct {
	ID        string
	Priority  domaintask.Priority
	CreatedAt time.Time
	// PendingBoardRetryUntil is a non-executable planning hint from Board when
	// found=false. Priority is the eligible pending request's actual priority.
	// It neither reserves an actor nor grants authority to retry early.
	PendingBoardRetryUntil time.Time
	ActivityKind           ActivityKind
	VisibilityTaskID       modulecore.TaskID
	// Participants adds actors to reserve with idle Work. It is ignored for
	// BOARD and private work.
	Participants []string
	// GameTaskControllerID marks a short, non-cognitive controller step. The
	// controller may reconcile its own GAME Task without occupying its
	// assignee's LLM/heartbeat actor slot.
	GameTaskControllerID string
	// CooperativeDrain declares that the task owner safely records a stopped
	// checkpoint/result through its existing stop channel.
	CooperativeDrain bool
	Run              func(context.Context, <-chan struct{}) error
}

// GameGroupReservation is the durable Task-derived admission identity that
// the heartbeat scheduler restores before it exposes actor work.
type GameGroupReservation struct {
	LaunchKey string
	GameID    string
	SessionID string
	Actors    []string
}

// ActivityKind is a fixed, safe category for a live activity projection.
type ActivityKind string

const (
	ActivityKindBoard      ActivityKind = "board"
	ActivityKindPrivate    ActivityKind = "private"
	ActivityKindGame       ActivityKind = "game"
	ActivityKindRoutine    ActivityKind = "routine"
	ActivityKindForeground ActivityKind = "foreground"
	ActivityKindTask       ActivityKind = "task"
)

func activityKindFor(source workSource, requested ActivityKind) ActivityKind {
	switch source {
	case workSourceBoard:
		return ActivityKindBoard
	case workSourcePrivate:
		return ActivityKindPrivate
	case workSourceRoutine:
		return ActivityKindRoutine
	case workSourceIdle:
		switch requested {
		case ActivityKindGame, ActivityKindRoutine:
			return requested
		default:
			return ""
		}
	default:
		return ActivityKindForeground
	}
}

// Source discovers and plans one candidate for an actor. It must honor ctx;
// the scheduler bounds each call and never overlaps scans for the same actor.
type Source func(context.Context, string) (Work, bool, error)

type Sources struct {
	DueRoutine Source
	Board      Source
	Private    Source
	Idle       Source
	// IdleRequiresBoard blocks Idle unless Board is configured and successfully
	// confirms no work. A nil Board is unavailable when this is true.
	IdleRequiresBoard bool
	// PausedActors suppresses autonomous source discovery and GAME-group
	// admission for these registered actors. Visibility and explicit foreground
	// admission remain unchanged.
	PausedActors map[string]struct{}
	// BoardBatchActors is set only for reviewed named reply-only BOARD responders.
	// A missing actor cannot authorize concurrent thread lanes.
	BoardBatchActors map[string]bool
}

type Scheduler struct {
	mu                 sync.Mutex
	agents             map[string]*agentState
	sources            Sources
	report             func(actor, stage string, err error)
	reportMu           sync.Mutex
	changed            chan struct{}
	discoveryTimeout   time.Duration
	nextOrder          uint64
	tickGeneration     uint64
	started            bool
	closed             bool
	startCtx           context.Context
	done               chan struct{}
	liveControl        LiveControlState
	controlPersist     func(LiveControlState) error
	controlInitialized bool
	controlFault       bool
}

type agentState struct {
	actor                   string
	active                  *reservation
	gameGroup               *gameGroupReservation
	gameController          *gameControllerReservation
	pendingGameControllerID string

	waiters []*waiter

	scanning          bool
	scanCancel        context.CancelFunc
	scanDirty         bool
	nextScan          context.Context
	nextScanTick      uint64
	nextScanAllowIdle bool
	scanGeneration    uint64
	scanTick          uint64

	rescanAfterRun     bool
	rescanContext      context.Context
	rescanTick         uint64
	rescanAllowIdle    bool
	pendingWake        bool
	seriesTick         uint64
	seriesSeen         map[string]struct{}
	seriesSaturated    bool
	ordinaryBoardBurst int
}

type reservation struct {
	scheduler        *Scheduler
	actor            string
	actors           []string
	priority         domaintask.Priority
	background       bool
	idle             bool
	cooperativeDrain bool
	routineFairTurn  bool
	source           workSource
	activityKind     ActivityKind
	gameID           string
	gameLaunchKey    string
	gameSessionID    string
	gameTaskTurn     bool
	visibilityTaskID modulecore.TaskID
	workID           string
	stop             chan struct{}
	stopClosed       bool
	cancel           context.CancelFunc
}

type gameGroupReservation struct {
	launchKey string
	gameID    string
	sessionID string
	actors    []string
	closing   bool
}

type gameControllerReservation struct {
	launchKey  string
	stop       chan struct{}
	stopClosed bool
	cancel     context.CancelFunc
}

type workSource uint8

const (
	workSourceNone workSource = iota
	workSourceBoard
	workSourcePrivate
	workSourceIdle
	workSourceRoutine
)

type waiter struct {
	priority      domaintask.Priority
	order         uint64
	activityKind  ActivityKind
	gameID        string
	gameLaunchKey string
	gameSessionID string
	gameTaskTurn  bool
	ready         chan struct{}
	lease         *reservation
	err           error
}

type reservationContextKey struct{}

// New creates a per-actor scheduler. Actor order is retained and duplicate or
// empty names are ignored.
func New(actors []string, sources Sources, report func(actor, stage string, err error)) *Scheduler {
	if sources.BoardBatchActors != nil {
		reviewed := make(map[string]bool, len(sources.BoardBatchActors))
		for actor, v := range sources.BoardBatchActors {
			reviewed[actor] = v
		}
		sources.BoardBatchActors = reviewed
	}

	s := &Scheduler{
		agents:           make(map[string]*agentState, len(actors)),
		sources:          sources,
		report:           report,
		done:             make(chan struct{}),
		changed:          make(chan struct{}),
		discoveryTimeout: defaultDiscoveryTimeout,
	}
	for _, actor := range actors {
		if actor == "" {
			continue
		}
		if _, exists := s.agents[actor]; !exists {
			s.agents[actor] = &agentState{actor: actor}
		}
	}
	return s
}

// LivingActivity is the privacy-safe activity state of one actor's scheduler
// slot. It excludes work IDs, errors, and source payloads. Title is populated
// only by an optional read-time lookup after publication visibility is checked.
type LivingActivity struct {
	ActorID      string
	State        string
	ActivityKind string
	GameID       string
	Title        string
}

// ForegroundWaiterPriority is the privacy-safe scheduler projection for one
// queued slot waiter. Waiters do not carry task identity or title.
type ForegroundWaiterPriority struct {
	Position int
	Priority string
}

// ForegroundWaiterQueue is the ordered set of foreground requests waiting for
// one actor's active scheduler slot.
type ForegroundWaiterQueue struct {
	ActorID string
	Count   int
	Items   []ForegroundWaiterPriority
}

// LivingSnapshot returns mutex-owned scheduler facts for the LIVING read
// projection. Any optional title lookup runs after releasing the scheduler
// mutex and must enforce the caller's publication-visibility policy. ok is
// false until the owner has started and after it shuts down, so callers cannot
// turn a lost scheduler into an idle-looking response.
func (s *Scheduler) LivingSnapshot(ctx context.Context, titleLookup func(context.Context, modulecore.TaskID) (string, error)) ([]LivingActivity, bool) {
	return s.livingSnapshot(ctx, titleLookup, false)
}

// OwnerLivingSnapshot returns the same scheduler facts as LivingSnapshot but
// permits the authenticated CORE owner projection to resolve the current
// Task title for every source. Public callers must keep using LivingSnapshot
// with their publication visibility policy.
func (s *Scheduler) OwnerLivingSnapshot(ctx context.Context, titleLookup func(context.Context, modulecore.TaskID) (string, error)) ([]LivingActivity, bool) {
	return s.livingSnapshot(ctx, titleLookup, true)
}

// OwnerForegroundWaiterSnapshot returns only queued waiter priorities and
// positions. It exposes no work identity, input, or title.
func (s *Scheduler) OwnerForegroundWaiterSnapshot() ([]ForegroundWaiterQueue, bool) {
	if s == nil {
		return nil, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.started || s.closed {
		return nil, false
	}
	actors := make([]string, 0, len(s.agents))
	for actor := range s.agents {
		actors = append(actors, actor)
	}
	sort.Strings(actors)
	queues := make([]ForegroundWaiterQueue, 0, len(actors))
	for _, actor := range actors {
		state := s.agents[actor]
		waiters := append([]*waiter(nil), state.waiters...)
		sortWaiters(waiters)
		queue := ForegroundWaiterQueue{
			ActorID: actor,
			Count:   len(waiters),
			Items:   make([]ForegroundWaiterPriority, 0, len(waiters)),
		}
		for index, item := range waiters {
			queue.Items = append(queue.Items, ForegroundWaiterPriority{
				Position: index + 1,
				Priority: string(item.priority),
			})
		}
		queues = append(queues, queue)
	}
	return queues, true
}

func (s *Scheduler) livingSnapshot(ctx context.Context, titleLookup func(context.Context, modulecore.TaskID) (string, error), ownerView bool) ([]LivingActivity, bool) {
	if s == nil {
		return nil, false
	}
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	if !s.started || s.closed {
		s.mu.Unlock()
		return nil, false
	}

	actors := make([]string, 0, len(s.agents))
	for actor := range s.agents {
		actors = append(actors, actor)
	}
	sort.Strings(actors)
	activities := make([]LivingActivity, 0, len(actors))
	titleCandidates := make([]struct {
		activityIndex int
		taskID        modulecore.TaskID
	}, 0, len(actors))
	for _, actor := range actors {
		state := s.agents[actor]
		paused := s.automaticPausedLocked(actor)
		activity := LivingActivity{ActorID: actor, State: "waiting"}
		switch {
		case state.active != nil:
			activity.State = "running"
			activity.ActivityKind = string(state.active.activityKind)
			if state.active.activityKind == ActivityKindGame {
				activity.GameID = publicLivingGameID(state.active.gameID)
			}
			if activity.ActivityKind == "" && state.active.source == workSourceNone {
				activity.ActivityKind = string(ActivityKindForeground)
			}
			if state.active.stopClosed {
				activity.State = "stopping"
			}
			if (ownerView || state.active.source == workSourcePrivate) && state.active.visibilityTaskID.Validate() == nil {
				titleCandidates = append(titleCandidates, struct {
					activityIndex int
					taskID        modulecore.TaskID
				}{activityIndex: len(activities), taskID: state.active.visibilityTaskID})
			}
		case paused:
			// Paused automatic slots remain visible without being reported as
			// available while no explicit foreground lease owns the actor.
			activity.State = "paused"
		case state.scanning:
			activity.State = "checking"
		}
		activities = append(activities, activity)
	}
	s.mu.Unlock()

	if titleLookup != nil {
		for _, candidate := range titleCandidates {
			if err := ctx.Err(); err != nil {
				break
			}
			title, err := titleLookup(ctx, candidate.taskID)
			if err == nil && title != "" {
				activities[candidate.activityIndex].Title = title
			}
		}
	}
	return activities, true
}

func publicLivingGameID(gameID string) string {
	switch gameID {
	case "nethack", "herzog_zwei", "territory_commander", "survival_garden":
		return gameID
	default:
		return ""
	}
}

// Tick starts a nonblocking discovery pass for every registered actor.
func (s *Scheduler) Tick(ctx context.Context) {
	if s == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	tickGeneration := s.nextTickGenerationLocked()
	actors := make([]string, 0, len(s.agents))
	for actor := range s.agents {
		actors = append(actors, actor)
	}
	s.mu.Unlock()
	sort.Strings(actors)
	for _, actor := range actors {
		s.kickScanAt(ctx, actor, tickGeneration)
	}
}

// Wake requests a fresh Board-to-Private discovery pass after the caller has
// committed the state that can make work eligible. It is a coalesced hint; it
// does not persist queue state or permit idle work. Before Start, the initial
// Start sweep serves the hint.
func (s *Scheduler) Wake(actor string) error {
	if s == nil {
		return ErrSchedulerClosed
	}
	s.mu.Lock()
	state := s.agents[actor]
	if state == nil {
		s.mu.Unlock()
		return ErrUnknownActor
	}
	if s.closed {
		s.mu.Unlock()
		return ErrSchedulerClosed
	}
	if !s.started {
		state.pendingWake = true
		s.mu.Unlock()
		return nil
	}
	ctx := s.startCtx
	tick := state.seriesTick
	if tick == 0 {
		tick = s.tickGeneration
	}
	s.mu.Unlock()
	s.kickScanMode(ctx, actor, tick, false)
	return nil
}

// Start performs an immediate heartbeat, then starts one nonblocking tick per
// Interval. Cancelling ctx closes the scheduler and cooperatively stops active
// background work; a reservation remains held until its owner returns.
func (s *Scheduler) Start(ctx context.Context) error {
	if s == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		s.shutdown()
		return nil
	}
	s.mu.Lock()
	s.started = true
	s.startCtx = ctx
	s.mu.Unlock()
	s.Tick(ctx)
	ticker := time.NewTicker(Interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			s.shutdown()
			return nil
		case <-ticker.C:
			s.Tick(ctx)
		}
	}
}

// Wait waits for shutdown and for all actor scans and reservations to finish.
// Use a fresh bounded context after Start returns; canceled owner work may need
// to finish its checkpoint and finalization before the slot is released.
func (s *Scheduler) Wait(ctx context.Context) error {
	if s == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	for {
		s.mu.Lock()
		if s.closed && s.drainedLocked() {
			s.mu.Unlock()
			return nil
		}
		changed := s.changed
		s.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changed:
		}
	}
}

// Acquire waits for the actor's work slot. Waiters are ordered by descending
// priority and FIFO within equal priorities. A higher-priority waiter requests
// a cooperative stop of lower-priority background work, but owns the slot only
// after that work has returned and finalized.
func (s *Scheduler) Acquire(ctx context.Context, actor string, priority domaintask.Priority) (func(), error) {
	return s.acquire(ctx, actor, priority, "", "", "", "", false)
}

// AcquireGameTurn acquires the actor's existing scheduler slot for one game
// decision. Reentrant calls temporarily overlay the current reservation and
// restore its previous activity when released.
func (s *Scheduler) AcquireGameTurn(ctx context.Context, actor string, priority domaintask.Priority, gameID string) (func(), error) {
	return s.acquire(ctx, actor, priority, ActivityKindGame, gameID, "", "", false)
}

// AcquireGameTaskTurn admits a decision only for the exact group reservation
// and GAMES session already bound to its durable Task launch receipt.
func (s *Scheduler) AcquireGameTaskTurn(
	ctx context.Context,
	actor string,
	priority domaintask.Priority,
	gameID string,
	launchKey string,
	sessionID string,
) (func(), error) {
	return s.acquire(ctx, actor, priority, ActivityKindGame, gameID, launchKey, sessionID, true)
}

// TryReserveGameGroup atomically reserves every player actor for one GAME Task.
// The group is a logical admission claim and does not occupy any actor's short
// work slot. Prepared Tasks call this only after a fresh active-session check.
func (s *Scheduler) TryReserveGameGroup(ctx context.Context, launchKey, gameID string, actors []string) (bool, error) {
	if ctx == nil {
		return false, errors.New("GAME group reservation context is nil")
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	group, err := newGameGroupReservation(launchKey, gameID, "", actors)
	if err != nil {
		return false, err
	}
	if s == nil {
		return false, ErrSchedulerClosed
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return false, ErrSchedulerClosed
	}
	for _, actor := range group.actors {
		if s.automaticPausedLocked(actor) {
			s.mu.Unlock()
			return false, nil
		}
	}
	var wakeCtx context.Context
	wakeTick := s.tickGeneration
	allExisting := true
	for _, actor := range group.actors {
		state := s.agents[actor]
		if state == nil {
			s.mu.Unlock()
			return false, fmt.Errorf("GAME group actor %q is not registered", actor)
		}
		if state.gameGroup != nil {
			if sameGameGroup(*state.gameGroup, *group) {
				continue
			}
			s.mu.Unlock()
			return false, nil
		}
		allExisting = false
		if state.active != nil || len(state.waiters) != 0 ||
			(state.gameController != nil && state.gameController.launchKey != launchKey) {
			s.mu.Unlock()
			return false, nil
		}
	}
	if allExisting {
		s.mu.Unlock()
		return true, nil
	}
	if err := ctx.Err(); err != nil {
		s.mu.Unlock()
		return false, err
	}
	for _, actor := range group.actors {
		if s.agents[actor].gameGroup != nil {
			s.mu.Unlock()
			return false, nil
		}
	}
	for _, actor := range group.actors {
		s.agents[actor].gameGroup = group
		s.agents[actor].pendingGameControllerID = launchKey
	}
	if s.started && s.startCtx != nil {
		wakeCtx = s.startCtx
	} else {
		for _, actor := range group.actors {
			s.agents[actor].pendingWake = true
		}
	}
	s.signalChangedLocked()
	s.mu.Unlock()
	if wakeCtx != nil {
		for _, actor := range group.actors {
			s.kickScanMode(wakeCtx, actor, wakeTick, false)
		}
	}
	return true, nil
}

// RestoreGameGroups installs Task-derived launching/running/unknown groups
// before scheduler Start or request admission. The restore is all-or-none.
func (s *Scheduler) RestoreGameGroups(groups []GameGroupReservation) error {
	if s == nil {
		return ErrSchedulerClosed
	}
	prepared := make([]*gameGroupReservation, 0, len(groups))
	claimed := make(map[string]string)
	byKey := make(map[string]*gameGroupReservation, len(groups))
	for _, value := range groups {
		group, err := newGameGroupReservation(value.LaunchKey, value.GameID, value.SessionID, value.Actors)
		if err != nil {
			return err
		}
		if prior := byKey[group.launchKey]; prior != nil {
			if !sameGameGroup(*prior, *group) || prior.sessionID != group.sessionID {
				return fmt.Errorf("launch key %q has conflicting restored GAME groups", group.launchKey)
			}
			continue
		}
		byKey[group.launchKey] = group
		for _, actor := range group.actors {
			if prior, exists := claimed[actor]; exists && prior != group.launchKey {
				return fmt.Errorf("actor %q has conflicting restored GAME groups", actor)
			}
			claimed[actor] = group.launchKey
		}
		prepared = append(prepared, group)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.started {
		return errors.New("GAME groups must be restored before scheduler start")
	}
	for actor := range claimed {
		state := s.agents[actor]
		if state == nil {
			return fmt.Errorf("restored GAME group actor %q is not registered", actor)
		}
		if state.active != nil || len(state.waiters) != 0 || state.scanning || state.gameGroup != nil || state.gameController != nil {
			return fmt.Errorf("restored GAME group actor %q is already admitted", actor)
		}
	}
	for _, group := range prepared {
		for _, actor := range group.actors {
			s.agents[actor].gameGroup = group
			s.agents[actor].pendingGameControllerID = group.launchKey
		}
	}
	s.signalChangedLocked()
	return nil
}

// BindGameGroup fixes the receipt session ID after the first exact keyed GAMES
// response. It is idempotent only for the same session.
func (s *Scheduler) BindGameGroup(launchKey, sessionID string) error {
	if strings.TrimSpace(launchKey) == "" || strings.TrimSpace(launchKey) != launchKey ||
		strings.TrimSpace(sessionID) == "" || strings.TrimSpace(sessionID) != sessionID {
		return errors.New("GAME group launch key and session ID are required")
	}
	if s == nil {
		return ErrSchedulerClosed
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrSchedulerClosed
	}
	var group *gameGroupReservation
	for _, state := range s.agents {
		if state.gameGroup != nil && state.gameGroup.launchKey == launchKey {
			group = state.gameGroup
			break
		}
	}
	if group == nil {
		return errors.New("GAME group reservation is unavailable")
	}
	if group.sessionID != "" && group.sessionID != sessionID {
		return errors.New("GAME group is already bound to a different GAMES session")
	}
	group.sessionID = sessionID
	for _, actor := range group.actors {
		if state := s.agents[actor]; state != nil {
			s.grantNextLocked(state)
		}
	}
	s.signalChangedLocked()
	return nil
}

// MarkGameGroupClosing fences new decisions after the durable receipt has
// reached terminal state and before Task finalization. Existing leases retain
// their ownership until their callers release them.
func (s *Scheduler) MarkGameGroupClosing(launchKey, sessionID string) error {
	if strings.TrimSpace(launchKey) == "" || strings.TrimSpace(launchKey) != launchKey ||
		strings.TrimSpace(sessionID) == "" || strings.TrimSpace(sessionID) != sessionID {
		return errors.New("GAME group launch key and session ID are required")
	}
	if s == nil {
		return ErrSchedulerClosed
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrSchedulerClosed
	}
	for _, state := range s.agents {
		group := state.gameGroup
		if group == nil || group.launchKey != launchKey {
			continue
		}
		if group.sessionID != sessionID {
			return errors.New("GAME group session does not match terminal receipt")
		}
		group.closing = true
		s.signalChangedLocked()
		return nil
	}
	return ErrGameGroupMissing
}

// CanLaunchLegacyGame leaves existing legacy multi-session behavior intact,
// while refusing a new manual/autoplay launch that overlaps a Task-owned group.
func (s *Scheduler) CanLaunchLegacyGame(actors []string) (bool, error) {
	if _, err := canonicalGameActors(actors); err != nil {
		return false, err
	}
	if s == nil {
		return false, ErrSchedulerClosed
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false, ErrSchedulerClosed
	}
	for _, actor := range actors {
		state := s.agents[actor]
		if state == nil {
			return false, fmt.Errorf("GAME group actor %q is not registered", actor)
		}
		if s.automaticPausedLocked(actor) {
			return false, ErrActorPaused
		}
		if state.gameGroup != nil {
			return false, nil
		}
	}
	return true, nil
}

// ReleaseGameGroup drops all player actors only after the canonical Task
// terminal receipt has committed. Bound game-turn waiters are rejected; a
// non-cognitive Task controller is allowed to finish its acknowledgement.
func (s *Scheduler) ReleaseGameGroup(launchKey string) error {
	if strings.TrimSpace(launchKey) == "" || strings.TrimSpace(launchKey) != launchKey {
		return errors.New("GAME group launch key is invalid")
	}
	if s == nil {
		return ErrSchedulerClosed
	}
	var scans []struct {
		actor string
		tick  uint64
	}
	s.mu.Lock()
	var scanCtx context.Context
	if s.started && s.startCtx != nil {
		scanCtx = s.startCtx
	}
	found := false
	for _, state := range s.agents {
		if state.gameGroup == nil || state.gameGroup.launchKey != launchKey {
			continue
		}
		found = true
		state.gameGroup = nil
		state.pendingGameControllerID = ""
		remaining := state.waiters[:0]
		for _, waiting := range state.waiters {
			if waiting.gameTaskTurn && waiting.gameLaunchKey == launchKey {
				waiting.err = ErrGameGroupReleased
				close(waiting.ready)
				continue
			}
			remaining = append(remaining, waiting)
		}
		state.waiters = remaining
		s.grantNextLocked(state)
		scans = append(scans, struct {
			actor string
			tick  uint64
		}{actor: state.actor, tick: state.seriesTick})
		if scanCtx == nil {
			state.pendingWake = true
		}
	}
	s.signalChangedLocked()
	s.mu.Unlock()
	if !found {
		return nil
	}
	if scanCtx != nil {
		for _, scan := range scans {
			s.kickScanMode(scanCtx, scan.actor, scan.tick, true)
		}
	}
	return nil
}

func newGameGroupReservation(launchKey, gameID, sessionID string, actors []string) (*gameGroupReservation, error) {
	actors, err := canonicalGameActors(actors)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(launchKey) == "" || strings.TrimSpace(launchKey) != launchKey ||
		strings.TrimSpace(gameID) == "" || strings.TrimSpace(gameID) != gameID ||
		(sessionID != "" && (strings.TrimSpace(sessionID) != sessionID || len(sessionID) > 256)) {
		return nil, errors.New("GAME group identity is invalid")
	}
	return &gameGroupReservation{launchKey: launchKey, gameID: gameID, sessionID: sessionID, actors: actors}, nil
}

func canonicalGameActors(actors []string) ([]string, error) {
	if len(actors) == 0 || len(actors) > 4 {
		return nil, errors.New("GAME group must have between one and four actors")
	}
	canonical := append([]string(nil), actors...)
	seen := make(map[string]struct{}, len(canonical))
	for _, actor := range canonical {
		if strings.TrimSpace(actor) == "" || strings.TrimSpace(actor) != actor {
			return nil, errors.New("GAME group actor identity is invalid")
		}
		if _, duplicate := seen[actor]; duplicate {
			return nil, fmt.Errorf("GAME group actor %q is duplicated", actor)
		}
		seen[actor] = struct{}{}
	}
	return canonical, nil
}

func sameGameGroup(left, right gameGroupReservation) bool {
	if left.launchKey != right.launchKey || left.gameID != right.gameID || len(left.actors) != len(right.actors) {
		return false
	}
	for index := range left.actors {
		if left.actors[index] != right.actors[index] {
			return false
		}
	}
	return true
}

func groupContainsActor(group *gameGroupReservation, actor string) bool {
	if group == nil {
		return false
	}
	for _, member := range group.actors {
		if member == actor {
			return true
		}
	}
	return false
}

func closeGameControllerStop(controller *gameControllerReservation) {
	if controller != nil && !controller.stopClosed {
		close(controller.stop)
		controller.stopClosed = true
	}
}

func (s *Scheduler) gameControllerRunningLocked(launchKey string) bool {
	for _, state := range s.agents {
		if state.gameController != nil && state.gameController.launchKey == launchKey {
			return true
		}
	}
	return false
}

func (s *Scheduler) gameGroupAllowsLocked(state *agentState, gameID, launchKey, sessionID string, gameTaskTurn bool) bool {
	if state == nil || state.gameGroup == nil {
		return !gameTaskTurn
	}
	group := state.gameGroup
	if !gameTaskTurn || gameID == "" || launchKey == "" || sessionID == "" ||
		group.gameID != gameID || group.launchKey != launchKey ||
		group.closing || (group.sessionID != "" && group.sessionID != sessionID) {
		return false
	}
	for _, actor := range group.actors {
		if actor == state.actor {
			return true
		}
	}
	return false
}

func (s *Scheduler) acquire(
	ctx context.Context,
	actor string,
	priority domaintask.Priority,
	activityKind ActivityKind,
	gameID string,
	gameLaunchKey string,
	gameSessionID string,
	gameTaskTurn bool,
) (func(), error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s == nil {
		return nil, ErrSchedulerClosed
	}
	if current, ok := ctx.Value(reservationContextKey{}).(*reservation); ok && current.scheduler == s && current.owns(actor) {
		s.mu.Lock()
		state := s.agents[actor]
		if state != nil && state.active == current && state.gameGroup != nil && !gameTaskTurn {
			s.mu.Unlock()
			return nil, ErrGameActorReserved
		}
		if state != nil && state.active == current && s.gameGroupAllowsLocked(state, gameID, gameLaunchKey, gameSessionID, gameTaskTurn) {
			previousKind, previousGameID := current.activityKind, current.gameID
			if activityKind != "" {
				current.activityKind = activityKind
				current.gameID = gameID
				s.signalChangedLocked()
			}
			s.mu.Unlock()
			if activityKind == "" {
				return func() {}, nil
			}
			var once sync.Once
			return func() {
				once.Do(func() {
					s.mu.Lock()
					if state := s.agents[actor]; state != nil && state.active == current {
						current.activityKind = previousKind
						current.gameID = previousGameID
						s.signalChangedLocked()
					}
					s.mu.Unlock()
				})
			}, nil
		}
		s.mu.Unlock()
	}

	s.mu.Lock()
	state := s.agents[actor]
	if state == nil {
		s.mu.Unlock()
		return nil, ErrUnknownActor
	}
	if s.closed {
		s.mu.Unlock()
		return nil, ErrSchedulerClosed
	}
	if err := s.newForegroundErrorLocked(actor, state, activityKind, gameID, gameLaunchKey, gameSessionID, gameTaskTurn); err != nil {
		s.mu.Unlock()
		return nil, err
	}
	if gameTaskTurn && (state.gameGroup == nil || !s.gameGroupAllowsLocked(state, gameID, gameLaunchKey, gameSessionID, true)) {
		s.mu.Unlock()
		return nil, ErrGameGroupMissing
	}
	if (state.gameGroup != nil || state.gameController != nil) && !gameTaskTurn && activityKind == ActivityKindGame {
		s.mu.Unlock()
		return nil, ErrGameActorReserved
	}
	groupReserved := state.gameGroup != nil || state.gameController != nil
	if !groupReserved {
		s.cancelScanLocked(state)
	}
	s.nextOrder++
	w := &waiter{
		priority: priority, order: s.nextOrder, activityKind: activityKind, gameID: gameID,
		gameLaunchKey: gameLaunchKey, gameSessionID: gameSessionID, gameTaskTurn: gameTaskTurn,
		ready: make(chan struct{}),
	}
	state.waiters = append(state.waiters, w)
	sortWaiters(state.waiters)
	if !groupReserved {
		s.requestStopLocked(state, priority)
	}
	s.signalChangedLocked()
	s.grantNextLocked(state)
	s.mu.Unlock()

	select {
	case <-w.ready:
		s.mu.Lock()
		closed := s.closed
		ctxErr := ctx.Err()
		lease := w.lease
		waiterErr := w.err
		granted := lease != nil && state.active == lease
		var rescan *rescanRequest
		if granted && (closed || ctxErr != nil) {
			rescan = s.releaseLocked(state, lease)
			s.signalChangedLocked()
		}
		s.mu.Unlock()
		if waiterErr != nil {
			return nil, waiterErr
		}
		if closed {
			if rescan != nil {
				s.kickRescanRequest(rescan)
			}
			return nil, ErrSchedulerClosed
		}
		if ctxErr != nil {
			if rescan != nil {
				s.kickRescanRequest(rescan)
			}
			return nil, ctxErr
		}
		if !granted {
			return nil, ErrSchedulerClosed
		}
		return s.releaseFunc(lease), nil
	case <-ctx.Done():
		s.cancelWaiter(state, w)
		return nil, ctx.Err()
	case <-s.done:
		s.cancelWaiter(state, w)
		return nil, ErrSchedulerClosed
	}
}

// TryAcquire reserves the actor slot only when it is immediately idle. It does
// not queue, cancel a scan, or request a stop from existing work.
func (s *Scheduler) TryAcquire(ctx context.Context, actor string, priority domaintask.Priority) (func(), bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	if s == nil {
		return nil, false, ErrSchedulerClosed
	}
	if current, ok := ctx.Value(reservationContextKey{}).(*reservation); ok && current.scheduler == s && current.owns(actor) {
		s.mu.Lock()
		state := s.agents[actor]
		if state != nil && state.active == current && state.gameGroup == nil {
			s.mu.Unlock()
			return func() {}, true, nil
		}
		s.mu.Unlock()
	}

	s.mu.Lock()
	state := s.agents[actor]
	if state == nil {
		s.mu.Unlock()
		return nil, false, ErrUnknownActor
	}
	if s.closed {
		s.mu.Unlock()
		return nil, false, ErrSchedulerClosed
	}
	if s.actorDisabledLocked(actor) {
		s.mu.Unlock()
		return nil, false, ErrActorDisabled
	}
	if s.liveControl.AutonomousDrain {
		s.mu.Unlock()
		return nil, false, nil
	}
	// An in-progress scan may be about to discover BOARD work. Yield to it
	// instead of canceling it for this legacy low-priority execution.
	if state.gameGroup != nil || state.gameController != nil || state.scanning || state.active != nil || len(state.waiters) != 0 {
		s.mu.Unlock()
		return nil, false, nil
	}
	lease := &reservation{
		scheduler: s,
		actor:     actor,
		priority:  priority,
		stop:      make(chan struct{}),
	}
	state.active = lease
	s.signalChangedLocked()
	s.mu.Unlock()

	if err := ctx.Err(); err != nil {
		s.releaseFunc(lease)()
		return nil, false, err
	}
	return s.releaseFunc(lease), true, nil
}

// CanStartIdle reports whether an actor currently has an unreserved work slot.
// It is advisory; idle group admission rechecks every participant atomically.
func (s *Scheduler) CanStartIdle(actorID string) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	state := s.agents[actorID]
	paused := s.automaticPausedLocked(actorID)
	return !s.closed && !paused && state != nil && state.gameGroup == nil && state.gameController == nil && state.active == nil && len(state.waiters) == 0
}

// Select returns the highest-priority work, then the oldest item, then the
// lexicographically smallest stable ID. Input order resolves a fully equal tie.
func Select(works []Work) (Work, bool) {
	if len(works) == 0 {
		return Work{}, false
	}
	best := works[0]
	for _, candidate := range works[1:] {
		if priorityRank(candidate.Priority) > priorityRank(best.Priority) ||
			(priorityRank(candidate.Priority) == priorityRank(best.Priority) && candidate.CreatedAt.Before(best.CreatedAt)) ||
			(priorityRank(candidate.Priority) == priorityRank(best.Priority) && candidate.CreatedAt.Equal(best.CreatedAt) && candidate.ID < best.ID) {
			best = candidate
		}
	}
	return best, true
}

func (s *Scheduler) kickScanAt(parent context.Context, actor string, tickGeneration uint64) {
	s.kickScanMode(parent, actor, tickGeneration, true)
}

func (s *Scheduler) kickScanMode(parent context.Context, actor string, tickGeneration uint64, allowIdle bool) {
	if parent == nil {
		parent = context.Background()
	}
	s.mu.Lock()
	state := s.agents[actor]
	groupControllerOnly := state != nil && state.gameGroup != nil
	activePrivate := state != nil && state.active != nil && state.active.background && state.active.source == workSourcePrivate && !state.active.idle
	// Observe later BOARD arrivals during a low-priority due routine without
	// claiming, overlapping execution, or stopping an unproven system job.
	activeLowRoutine := state != nil && state.active != nil && state.active.background && state.active.source == workSourceRoutine && priorityRank(state.active.priority) < priorityRank(domaintask.PriorityNormal)
	activeDiscovery := activePrivate || activeLowRoutine
	paused := s.automaticPausedLocked(actor)
	if state == nil || s.closed || (paused && !groupControllerOnly) || parent.Err() != nil {
		s.mu.Unlock()
		return
	}
	if tickGeneration > state.seriesTick {
		state.seriesTick = tickGeneration
		state.seriesSeen = make(map[string]struct{})
		state.seriesSaturated = false
		if state.active != nil && state.active.workID != "" {
			state.seriesSeen[workKey(state.active.source, state.active.workID)] = struct{}{}
		}
	}
	if state.gameController != nil {
		s.mergeRescanLocked(state, parent, tickGeneration, false)
		s.mu.Unlock()
		return
	}
	if (!groupControllerOnly && len(state.waiters) != 0) || (state.active != nil && !state.active.idle && !activeDiscovery) {
		s.mergeRescanLocked(state, parent, tickGeneration, allowIdle)
		s.mu.Unlock()
		return
	}
	if state.scanning {
		if !state.scanDirty || tickGeneration > state.nextScanTick {
			state.nextScanTick = tickGeneration
			state.nextScanAllowIdle = allowIdle
		} else if tickGeneration == state.nextScanTick {
			state.nextScanAllowIdle = state.nextScanAllowIdle || allowIdle
		}
		state.scanDirty = true
		state.nextScan = parent
		if state.active != nil && allowIdle {
			s.mergeRescanLocked(state, parent, tickGeneration, true)
		}
		s.mu.Unlock()
		return
	}
	scanCtx, cancel := context.WithCancel(parent)
	requestedIdle := allowIdle
	allowIdle = allowIdle && state.active == nil && !groupControllerOnly
	if state.active != nil && requestedIdle {
		s.mergeRescanLocked(state, parent, tickGeneration, true)
	}
	var expectedActive *reservation
	if activeDiscovery {
		expectedActive = state.active
	}
	state.scanGeneration++
	generation := state.scanGeneration
	state.scanTick = tickGeneration
	state.scanning = true
	state.scanCancel = cancel
	state.pendingWake = false
	s.signalChangedLocked()
	s.mu.Unlock()
	go s.scanActor(parent, scanCtx, actor, allowIdle, expectedActive, groupControllerOnly, generation, tickGeneration)
}

func (s *Scheduler) scanActor(parent, scanCtx context.Context, actor string, allowIdle bool, expectedActive *reservation, groupControllerOnly bool, generation, tickGeneration uint64) {
	defer func() {
		var next context.Context
		var nextTick uint64
		var nextAllowIdle bool
		s.mu.Lock()
		if state := s.agents[actor]; state != nil {
			state.scanning = false
			state.scanCancel = nil
			if state.scanDirty {
				next = state.nextScan
				nextTick = state.nextScanTick
				nextAllowIdle = state.nextScanAllowIdle
				state.scanDirty = false
				state.nextScan = nil
				state.nextScanTick = 0
				state.nextScanAllowIdle = false
			}
		}
		s.signalChangedLocked()
		s.mu.Unlock()
		if next != nil && next.Err() == nil {
			s.kickScanMode(next, actor, nextTick, nextAllowIdle)
		}
	}()
	boardOnly := expectedActive != nil
	var work Work
	var source workSource
	if groupControllerOnly {
		if candidate, found, err := s.ask(s.sources.Private, scanCtx, actor); err != nil {
			s.reportError(actor, "private", err, scanCtx)
		} else if found {
			work, source = candidate, workSourcePrivate
		}
	} else {
		work, source = s.discover(scanCtx, actor, allowIdle, boardOnly)
	}
	if source == workSourceNone || parent.Err() != nil || scanCtx.Err() != nil {
		return
	}
	s.mu.Lock()
	state := s.agents[actor]
	_, repeated := state.seriesSeen[workKey(source, work.ID)]
	saturated := state.seriesSaturated
	s.mu.Unlock()
	if repeated || saturated {
		return
	}
	s.startWork(parent, actor, work, source, expectedActive, generation, tickGeneration)
}

func (s *Scheduler) discover(ctx context.Context, actor string, allowIdle bool, boardOnly bool) (Work, workSource) {
	work, source, boardAvailable, tasksEmpty := s.discoverTasks(ctx, actor, boardOnly)
	if source != workSourceNone {
		return work, source
	}
	if ctx.Err() != nil || boardOnly || !allowIdle || !tasksEmpty || (s.sources.IdleRequiresBoard && !boardAvailable) {
		return Work{}, workSourceNone
	}

	if work, found, err := s.ask(s.sources.Idle, ctx, actor); err != nil {
		s.reportError(actor, "idle", err, ctx)
		return Work{}, workSourceNone
	} else if found {
		return work, workSourceIdle
	}
	return Work{}, workSourceNone
}

func (s *Scheduler) discoverTasks(ctx context.Context, actor string, boardOnly bool) (Work, workSource, bool, bool) {
	boardAvailable := s.sources.Board != nil
	tasksEmpty := true
	var dueRoutine Work
	var hasDueRoutine bool
	var holdLowWork bool
	if !boardOnly {
		if work, found, err := s.ask(s.sources.DueRoutine, ctx, actor); err != nil {
			// Unknown due state must not authorize idle work.
			tasksEmpty = false
			s.reportError(actor, "due-routine", err, ctx)
		} else if found {
			// Preserve the existing mandatory priority contract. Only low
			// routines yield to higher-priority conversation.
			if priorityRank(work.Priority) >= priorityRank(domaintask.PriorityNormal) {
				return work, workSourceRoutine, boardAvailable, false
			}
			dueRoutine, hasDueRoutine = work, true
			tasksEmpty = false
		}
	}
	if work, found, err := s.ask(s.sources.Board, ctx, actor); err != nil {
		boardAvailable = false
		s.reportError(actor, "board", err, ctx)
	} else if found {
		if !hasDueRoutine || work.Priority == domaintask.PriorityHigh ||
			(priorityRank(work.Priority) > priorityRank(dueRoutine.Priority) && s.ordinaryBoardTurn(actor)) {
			return work, workSourceBoard, boardAvailable, false
		}
		return dueRoutine, workSourceRoutine, boardAvailable, false
	} else if s.validBoardRetryHint(work) {
		// A short claim/backoff gap must not admit an uninterruptible low
		// routine before the existing request can retry. Ready BOARD work
		// always takes its usual path; required routine fairness still applies.
		holdLowWork = !hasDueRoutine || work.Priority == domaintask.PriorityHigh || s.ordinaryBoardTurn(actor)
		if holdLowWork {
			tasksEmpty = false
		}
	}
	if hasDueRoutine && !holdLowWork {
		return dueRoutine, workSourceRoutine, boardAvailable, false
	}
	if ctx.Err() != nil || boardOnly {
		return Work{}, workSourceNone, boardAvailable, false
	}

	if work, found, err := s.ask(s.sources.Private, ctx, actor); err != nil {
		s.reportError(actor, "private", err, ctx)
		return Work{}, workSourceNone, boardAvailable, false
	} else if found && (!holdLowWork || priorityRank(work.Priority) >= priorityRank(domaintask.PriorityNormal)) {
		// A pending retry is not a reason to hold another normal/high user task.
		return work, workSourcePrivate, boardAvailable, false
	}
	return Work{}, workSourceNone, boardAvailable, tasksEmpty && ctx.Err() == nil
}

func (s *Scheduler) validBoardRetryHint(work Work) bool {
	wait := time.Until(work.PendingBoardRetryUntil)
	return work.ID == "" && work.Run == nil && wait > 0 && wait <= MaxBoardRetryAdmissionWindow &&
		(work.Priority == domaintask.PriorityNormal || work.Priority == domaintask.PriorityHigh)
}

// Update this counter only on an accepted reservation, never a discarded scan.
func (s *Scheduler) ordinaryBoardTurn(actor string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	state := s.agents[actor]
	return state != nil && state.ordinaryBoardBurst < maxOrdinaryBoardBurst
}

func (s *Scheduler) ask(source Source, parent context.Context, actor string) (work Work, found bool, err error) {
	if source == nil {
		return Work{}, false, nil
	}
	if err := parent.Err(); err != nil {
		return Work{}, false, err
	}
	ctx, cancel := context.WithTimeout(parent, s.discoveryTimeout)
	defer cancel()
	defer func() {
		if recovered := recover(); recovered != nil {
			work = Work{}
			found = false
			err = fmt.Errorf("source panicked: %v", recovered)
		}
	}()
	work, found, err = source(ctx, actor)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return Work{}, false, ctxErr
	}
	if err != nil {
		return Work{}, false, err
	}
	if !found {
		if err := ctx.Err(); err != nil {
			return Work{}, false, err
		}
		// Only retain bounded, non-executable retry metadata. The caller
		// still receives found=false, so no runner is executed.
		if s.validBoardRetryHint(work) {
			return Work{Priority: work.Priority, PendingBoardRetryUntil: work.PendingBoardRetryUntil}, false, nil
		}
		return Work{}, false, nil
	}
	if work.ID == "" {
		return Work{}, false, errors.New("source returned work with an empty ID")
	}
	if work.Run == nil {
		return Work{}, false, fmt.Errorf("source returned work %q without a runner", work.ID)
	}
	return work, true, nil
}

func (s *Scheduler) startWork(parent context.Context, actor string, work Work, source workSource, expectedActive *reservation, generation, tickGeneration uint64) {
	if source == workSourceIdle && len(work.Participants) != 0 {
		s.startIdleGroup(parent, actor, work, generation, tickGeneration)
		return
	}
	s.mu.Lock()
	state := s.agents[actor]
	if state == nil || s.closed || parent.Err() != nil || state.scanGeneration != generation ||
		(s.automaticPausedLocked(actor) && !(state.gameGroup != nil && work.GameTaskControllerID != "" && state.gameGroup.launchKey == work.GameTaskControllerID)) ||
		(expectedActive != nil && state.active != expectedActive) {
		s.mu.Unlock()
		return
	}
	if work.GameTaskControllerID != "" {
		group := state.gameGroup
		if source != workSourcePrivate ||
			(group != nil && (group.launchKey != work.GameTaskControllerID ||
				state.pendingGameControllerID != work.GameTaskControllerID || !groupContainsActor(group, actor))) {
			s.mu.Unlock()
			return
		}
		if state.active != nil || (group == nil && len(state.waiters) != 0) ||
			state.gameController != nil || s.gameControllerRunningLocked(work.GameTaskControllerID) {
			s.mergeRescanLocked(state, parent, tickGeneration, false)
			s.mu.Unlock()
			return
		}
		runCtx, cancel := context.WithCancel(parent)
		controller := &gameControllerReservation{
			launchKey: work.GameTaskControllerID,
			stop:      make(chan struct{}),
			cancel:    cancel,
		}
		state.gameController = controller
		state.pendingGameControllerID = work.GameTaskControllerID
		if state.seriesSeen == nil {
			state.seriesSeen = make(map[string]struct{})
		}
		markSeriesWork(state, source, work.ID)
		s.signalChangedLocked()
		s.mu.Unlock()
		go s.runGameController(runCtx, actor, controller, work)
		return
	}
	if state.gameGroup != nil || state.gameController != nil {
		// Task-owned controller work bypasses this path; ordinary
		// BOARD/private/idle work remains queued until its reservation ends.
		s.mu.Unlock()
		return
	}
	if expectedActive != nil {
		s.mergeRescanLocked(state, parent, tickGeneration, false)
		if source == workSourceBoard && len(state.waiters) == 0 && expectedActive.background &&
			(expectedActive.source == workSourcePrivate || (expectedActive.source == workSourceRoutine && expectedActive.cooperativeDrain && (!expectedActive.routineFairTurn || work.Priority == domaintask.PriorityHigh))) &&
			!expectedActive.idle && priorityRank(work.Priority) > priorityRank(expectedActive.priority) {
			s.closeStopLocked(state.active)
		}
		s.mu.Unlock()
		return
	}
	if state.active != nil || len(state.waiters) != 0 {
		if state.active != nil && state.active.background &&
			((state.active.idle && source != workSourceIdle) ||
				(source != workSourceIdle && (state.active.source != workSourceRoutine || (state.active.cooperativeDrain && (!state.active.routineFairTurn || work.Priority == domaintask.PriorityHigh))) && priorityRank(work.Priority) > priorityRank(state.active.priority))) {
			s.closeStopLocked(state.active)
		}
		s.mergeRescanLocked(state, parent, tickGeneration, false)
		s.mu.Unlock()
		return
	}

	runCtx, cancel := context.WithCancel(parent)
	lease := &reservation{
		scheduler:        s,
		actor:            actor,
		priority:         work.Priority,
		background:       true,
		idle:             source == workSourceIdle,
		cooperativeDrain: work.CooperativeDrain,
		routineFairTurn:  source == workSourceRoutine && state.ordinaryBoardBurst >= maxOrdinaryBoardBurst,
		source:           source,
		activityKind:     activityKindFor(source, work.ActivityKind),
		stop:             make(chan struct{}),
		cancel:           cancel,
		workID:           work.ID,
	}
	if source == workSourcePrivate {
		lease.visibilityTaskID = work.VisibilityTaskID
	}
	state.active = lease
	if source == workSourceRoutine {
		state.ordinaryBoardBurst = 0
	} else if source == workSourceBoard && work.Priority != domaintask.PriorityHigh && state.ordinaryBoardBurst < maxOrdinaryBoardBurst {
		state.ordinaryBoardBurst++
	}
	if state.seriesSeen == nil {
		state.seriesSeen = make(map[string]struct{})
	}
	markSeriesWork(state, source, work.ID)
	s.mergeRescanLocked(state, parent, tickGeneration, false)
	state.pendingWake = false
	s.signalChangedLocked()
	runCtx = context.WithValue(runCtx, reservationContextKey{}, lease)
	s.mu.Unlock()
	go s.runWork(runCtx, lease, work)
}

func (s *Scheduler) runGameController(ctx context.Context, actor string, controller *gameControllerReservation, work Work) {
	defer func() {
		if recovered := recover(); recovered != nil {
			s.reportError(actor, "game-controller", fmt.Errorf("work %q panicked: %v", work.ID, recovered), nil)
		}
		if controller.cancel != nil {
			controller.cancel()
		}
		s.mu.Lock()
		state := s.agents[actor]
		if state != nil && state.gameController == controller {
			state.gameController = nil
			if state.gameGroup != nil && state.gameGroup.launchKey == controller.launchKey {
				state.pendingGameControllerID = controller.launchKey
			} else {
				state.pendingGameControllerID = ""
			}
			if !s.closed {
				s.mergeRescanLocked(state, s.rescanContextLocked(context.Background()), state.seriesTick, false)
			}
			s.grantNextLocked(state)
		}
		next := s.takeRescanLocked(state, nil)
		s.signalChangedLocked()
		s.mu.Unlock()
		s.kickRescanRequest(next)
	}()
	if err := work.Run(ctx, controller.stop); err != nil {
		if runErr := ctx.Err(); runErr == nil || !errors.Is(err, runErr) {
			s.reportError(actor, "game-controller", err, nil)
		}
	}
}

func (s *Scheduler) startIdleGroup(parent context.Context, actor string, work Work, generation, tickGeneration uint64) {
	actors := make([]string, 1, len(work.Participants)+1)
	actors[0] = actor
	seen := map[string]struct{}{actor: {}}
	for _, participant := range work.Participants {
		if participant == "" {
			s.reportError(actor, "idle", errors.New("idle work listed an empty participant"), parent)
			return
		}
		if _, duplicate := seen[participant]; duplicate {
			s.reportError(actor, "idle", fmt.Errorf("idle work listed participant %q more than once or as its primary actor", participant), parent)
			return
		}
		seen[participant] = struct{}{}
		actors = append(actors, participant)
	}

	// Fail early for participants already owned or queued. Repeat this check at
	// commit because an Acquire or another scan may race the bounded probes.
	s.mu.Lock()
	primary := s.agents[actor]
	if primary == nil || s.closed || s.automaticPausedLocked(actor) || parent.Err() != nil || primary.scanGeneration != generation || primary.scanTick != tickGeneration || primary.active != nil || primary.gameGroup != nil || primary.gameController != nil || len(primary.waiters) != 0 {
		s.mu.Unlock()
		return
	}
	for _, participant := range actors[1:] {
		state := s.agents[participant]
		if state == nil || s.automaticPausedLocked(participant) || state.active != nil || state.gameGroup != nil || state.gameController != nil || len(state.waiters) != 0 {
			s.mu.Unlock()
			return
		}
	}
	s.mu.Unlock()

	// Recheck every extra actor's task sources under one bounded context. These
	// probes are read-only; the lock below decides whether their slots can join
	// the same idle reservation.
	probeCtx, cancelProbe := context.WithTimeout(parent, s.discoveryTimeout)
	defer cancelProbe()
	for _, participant := range actors[1:] {
		_, source, boardAvailable, empty := s.discoverTasks(probeCtx, participant, false)
		if source != workSourceNone {
			// The probe itself never claims work. Ask the participant's normal
			// scan to pick it up promptly if its current scan did not already do so.
			if probeCtx.Err() == nil {
				s.kickScanMode(parent, participant, tickGeneration, false)
			}
			return
		}
		if probeCtx.Err() != nil || !empty || (s.sources.IdleRequiresBoard && !boardAvailable) {
			return
		}
	}
	if probeCtx.Err() != nil {
		return
	}

	s.mu.Lock()
	primary = s.agents[actor]
	if primary == nil || s.closed || s.automaticPausedLocked(actor) || parent.Err() != nil || primary.scanGeneration != generation || primary.scanTick != tickGeneration || primary.active != nil || primary.gameGroup != nil || primary.gameController != nil || len(primary.waiters) != 0 {
		s.mu.Unlock()
		return
	}
	for _, participant := range actors[1:] {
		state := s.agents[participant]
		if state == nil || s.automaticPausedLocked(participant) || state.active != nil || state.gameGroup != nil || state.gameController != nil || len(state.waiters) != 0 {
			s.mu.Unlock()
			return
		}
	}

	runCtx, cancel := context.WithCancel(parent)
	lease := &reservation{
		scheduler:    s,
		actor:        actor,
		actors:       append([]string(nil), actors...),
		priority:     work.Priority,
		background:   true,
		idle:         true,
		source:       workSourceIdle,
		activityKind: activityKindFor(workSourceIdle, work.ActivityKind),
		stop:         make(chan struct{}),
		cancel:       cancel,
		workID:       work.ID,
	}
	for _, participant := range actors {
		state := s.agents[participant]
		if participant != actor && state.scanning {
			nextScan, nextTick, nextAllowIdle := state.nextScan, state.nextScanTick, state.nextScanAllowIdle
			keepNextScan := state.scanDirty && nextScan != nil
			s.cancelScanLocked(state)
			state.scanDirty = true
			if keepNextScan {
				// A newer heartbeat may already be queued. Preserve its context and
				// generation instead of replacing them with this older routine scan.
				state.nextScan = nextScan
				state.nextScanTick = nextTick
				state.nextScanAllowIdle = nextAllowIdle
			} else {
				state.nextScan = parent
				state.nextScanTick = tickGeneration
				state.nextScanAllowIdle = true
			}
		}
		state.active = lease
		s.mergeRescanLocked(state, parent, tickGeneration, false)
		if state.seriesSeen == nil {
			state.seriesSeen = make(map[string]struct{})
		}
		markSeriesWork(state, workSourceIdle, work.ID)
	}
	s.signalChangedLocked()
	runCtx = context.WithValue(runCtx, reservationContextKey{}, lease)
	s.mu.Unlock()
	go s.runWork(runCtx, lease, work)
}

func (s *Scheduler) runWork(ctx context.Context, lease *reservation, work Work) {
	defer func() {
		if recovered := recover(); recovered != nil {
			s.reportError(lease.actor, "run", fmt.Errorf("work %q panicked: %v", work.ID, recovered), nil)
		}
		if lease.cancel != nil {
			lease.cancel()
		}
		s.finishReservation(lease)
	}()
	if err := work.Run(ctx, lease.stop); err != nil {
		if runErr := ctx.Err(); runErr == nil || !errors.Is(err, runErr) {
			s.reportError(lease.actor, "run", err, nil)
		}
	}
}

func (s *Scheduler) releaseFunc(lease *reservation) func() {
	var once sync.Once
	return func() {
		once.Do(func() {
			if lease != nil && !lease.background {
				s.mu.Lock()
				if state := s.agents[lease.actor]; state != nil && state.active == lease {
					s.mergeRescanLocked(state, s.rescanContextLocked(context.Background()), state.seriesTick, false)
				}
				s.mu.Unlock()
			}
			s.finishReservation(lease)
		})
	}
}

func (s *Scheduler) finishReservation(lease *reservation) {
	s.mu.Lock()
	next := s.releaseGroupLocked(lease)
	s.signalChangedLocked()
	s.mu.Unlock()
	for _, scan := range next {
		s.kickRescanRequest(&scan)
	}
}

type rescanRequest struct {
	actor     string
	ctx       context.Context
	tick      uint64
	allowIdle bool
}

func (s *Scheduler) releaseGroupLocked(lease *reservation) []rescanRequest {
	if lease == nil {
		return nil
	}
	actors := lease.actors
	if len(actors) == 0 {
		actors = []string{lease.actor}
	}
	released := make([]*agentState, 0, len(actors))
	for _, actor := range actors {
		state := s.agents[actor]
		if state == nil || state.active != lease {
			continue
		}
		state.active = nil
		released = append(released, state)
	}
	for _, state := range released {
		s.grantNextLocked(state)
	}
	var next []rescanRequest
	for _, state := range released {
		if state.active == nil && len(state.waiters) == 0 {
			if request := s.takeRescanLocked(state, nil); request != nil {
				next = append(next, *request)
			}
		}
	}
	return next
}

func (s *Scheduler) mergeRescanLocked(state *agentState, ctx context.Context, tick uint64, allowIdle bool) {
	if state == nil {
		return
	}
	if s.started && s.startCtx != nil {
		ctx = s.startCtx
	}
	if !state.rescanAfterRun || tick > state.rescanTick {
		state.rescanAllowIdle = allowIdle
		state.rescanTick = tick
	} else if tick == state.rescanTick {
		state.rescanAllowIdle = state.rescanAllowIdle || allowIdle
	}
	if ctx != nil {
		state.rescanContext = ctx
	}
	state.rescanAfterRun = true
}

func (s *Scheduler) rescanContextLocked(fallback context.Context) context.Context {
	if s.started && s.startCtx != nil {
		return s.startCtx
	}
	return fallback
}

func (s *Scheduler) takeRescanLocked(state *agentState, fallback context.Context) *rescanRequest {
	if state == nil || state.active != nil || len(state.waiters) != 0 {
		return nil
	}
	if !state.rescanAfterRun && !state.pendingWake {
		return nil
	}
	if !s.started && state.pendingWake && !state.rescanAfterRun {
		return nil
	}
	ctx := state.rescanContext
	if s.started && s.startCtx != nil {
		ctx = s.startCtx
	}
	if ctx == nil {
		ctx = fallback
	}
	if ctx == nil {
		return nil
	}
	request := &rescanRequest{actor: state.actor, ctx: ctx, tick: state.seriesTick, allowIdle: state.rescanAllowIdle}
	state.rescanAfterRun = false
	state.rescanContext = nil
	state.rescanTick = 0
	state.rescanAllowIdle = false
	state.pendingWake = false
	return request
}

func (s *Scheduler) kickRescanRequest(request *rescanRequest) {
	if request == nil || request.ctx == nil || request.ctx.Err() != nil {
		return
	}
	s.kickScanMode(request.ctx, request.actor, request.tick, request.allowIdle)
}

func (s *Scheduler) releaseLocked(state *agentState, lease *reservation) *rescanRequest {
	if state.active != lease {
		return nil
	}
	if !lease.background {
		s.mergeRescanLocked(state, s.rescanContextLocked(context.Background()), state.seriesTick, false)
	}
	state.active = nil
	if state.waiters != nil {
		s.grantNextLocked(state)
	}
	return s.takeRescanLocked(state, nil)
}

func (lease *reservation) owns(actor string) bool {
	if lease == nil {
		return false
	}
	if len(lease.actors) == 0 {
		return lease.actor == actor
	}
	for _, reservedActor := range lease.actors {
		if reservedActor == actor {
			return true
		}
	}
	return false
}

func (s *Scheduler) grantNextLocked(state *agentState) {
	if s.closed || state.active != nil || len(state.waiters) == 0 {
		return
	}
	sortWaiters(state.waiters)
	waiterIndex := -1
	for index, candidate := range state.waiters {
		if s.waiterEligibleLocked(state, candidate) {
			waiterIndex = index
			break
		}
	}
	if waiterIndex < 0 {
		return
	}
	w := state.waiters[waiterIndex]
	state.waiters = append(state.waiters[:waiterIndex], state.waiters[waiterIndex+1:]...)
	lease := &reservation{
		scheduler:     s,
		actor:         state.actor,
		priority:      w.priority,
		activityKind:  w.activityKind,
		gameID:        w.gameID,
		gameLaunchKey: w.gameLaunchKey,
		gameSessionID: w.gameSessionID,
		gameTaskTurn:  w.gameTaskTurn,
		stop:          make(chan struct{}),
	}
	state.active = lease
	w.lease = lease
	close(w.ready)
	s.signalChangedLocked()
}

func (s *Scheduler) waiterEligibleLocked(state *agentState, candidate *waiter) bool {
	if candidate == nil {
		return false
	}
	group := state.gameGroup
	if group == nil {
		return state.gameController == nil && !candidate.gameTaskTurn
	}
	if !candidate.gameTaskTurn || group.closing || group.sessionID == "" ||
		candidate.gameLaunchKey != group.launchKey || candidate.gameSessionID != group.sessionID || candidate.gameID != group.gameID {
		return false
	}
	for _, actor := range group.actors {
		if actor == state.actor {
			return true
		}
	}
	return false
}

func (s *Scheduler) requestStopLocked(state *agentState, priority domaintask.Priority) {
	active := state.active
	if active != nil && active.background &&
		(active.idle || ((active.source != workSourceRoutine || active.cooperativeDrain) && priorityRank(priority) > priorityRank(active.priority))) {
		s.closeStopLocked(active)
	}
}

func (s *Scheduler) closeStopLocked(lease *reservation) {
	if lease != nil && !lease.stopClosed {
		close(lease.stop)
		lease.stopClosed = true
	}
}

func (s *Scheduler) cancelWaiter(state *agentState, w *waiter) {
	s.mu.Lock()
	for i, queued := range state.waiters {
		if queued == w {
			state.waiters = append(state.waiters[:i], state.waiters[i+1:]...)
			break
		}
	}
	var next *rescanRequest
	if w.lease != nil && state.active == w.lease {
		next = s.releaseLocked(state, w.lease)
	} else {
		s.grantNextLocked(state)
	}
	s.signalChangedLocked()
	s.mu.Unlock()
	s.kickRescanRequest(next)
}

func (s *Scheduler) shutdown() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	close(s.done)
	for _, state := range s.agents {
		if state.scanCancel != nil {
			state.scanCancel()
		}
		state.scanDirty = false
		state.nextScan = nil
		if state.active != nil {
			s.closeStopLocked(state.active)
			if state.active.cancel != nil {
				state.active.cancel()
			}
		}
		if state.gameController != nil {
			closeGameControllerStop(state.gameController)
			if state.gameController.cancel != nil {
				state.gameController.cancel()
			}
		}
	}
	s.signalChangedLocked()
	s.mu.Unlock()
}

func (s *Scheduler) cancelScanLocked(state *agentState) {
	if state.scanCancel != nil {
		state.scanCancel()
	}
	state.scanGeneration++
	state.scanDirty = false
	state.nextScan = nil
	state.nextScanTick = 0
	state.nextScanAllowIdle = false
}

func (s *Scheduler) drainedLocked() bool {
	for _, state := range s.agents {
		if state.scanning || state.active != nil || state.gameController != nil {
			return false
		}
	}
	return true
}

func (s *Scheduler) signalChangedLocked() {
	if s.changed == nil {
		s.changed = make(chan struct{})
		return
	}
	close(s.changed)
	s.changed = make(chan struct{})
}

func (s *Scheduler) nextTickGenerationLocked() uint64 {
	s.tickGeneration++
	return s.tickGeneration
}

func workKey(source workSource, id string) string {
	return fmt.Sprintf("%d:%s", source, id)
}

func markSeriesWork(state *agentState, source workSource, id string) {
	key := workKey(source, id)
	if _, exists := state.seriesSeen[key]; exists {
		return
	}
	if len(state.seriesSeen) >= maxSeriesWorkIDs {
		state.seriesSaturated = true
		return
	}
	state.seriesSeen[key] = struct{}{}
}

func (s *Scheduler) reportError(actor, stage string, err error, ctx context.Context) {
	if err == nil || (ctx != nil && ctx.Err() != nil) || s.report == nil {
		return
	}
	s.reportMu.Lock()
	defer s.reportMu.Unlock()
	defer func() { _ = recover() }()
	s.report(actor, stage, err)
}

func sortWaiters(waiters []*waiter) {
	sort.SliceStable(waiters, func(i, j int) bool {
		left, right := priorityRank(waiters[i].priority), priorityRank(waiters[j].priority)
		if left != right {
			return left > right
		}
		return waiters[i].order < waiters[j].order
	})
}

func priorityRank(priority domaintask.Priority) int {
	switch priority {
	case domaintask.PriorityCritical:
		return 4
	case domaintask.PriorityHigh:
		return 3
	case domaintask.PriorityNormal:
		return 2
	case domaintask.PriorityLow:
		return 1
	default:
		return 0
	}
}
