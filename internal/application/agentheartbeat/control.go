package agentheartbeat

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
)

// LiveControlState is owner intent, not inferred readiness. A missing entry
// keeps legacy boot-time automatic pause behavior (foreground remains legal).
// A deliberate false entry prevents all new actor admission; true explicitly
// overrides a legacy automatic pause. Older admitted work keeps its lease.
type LiveControlState struct {
	Version          int             `json:"version"`
	Revision         uint64          `json:"revision"`
	Agents           map[string]bool `json:"agents"`
	BoardThreadSlots map[string]int  `json:"board_thread_slots,omitempty"`
	AutonomousDrain  bool            `json:"autonomous_drain"`
	LastRequestID    string          `json:"last_request_id,omitempty"`
	LastDigest       string          `json:"last_digest,omitempty"`
}

type LiveControlCommand struct {
	ExpectedRevision uint64 `json:"expected_revision"`
	RequestID        string `json:"request_id"`
	AgentID          string `json:"agent_id,omitempty"`
	Enabled          *bool  `json:"enabled,omitempty"`
	AutonomousDrain  *bool  `json:"autonomous_drain,omitempty"`
	BoardThreadSlots *int   `json:"board_thread_slots,omitempty"`
}

type LiveAgentStatus struct {
	ActorID                   string `json:"actor_id"`
	Enabled                   bool   `json:"enabled"`
	AutomaticPaused           bool   `json:"automatic_paused"`
	State                     string `json:"state"`
	Active                    bool   `json:"active"`
	ActivityKind              string `json:"activity_kind,omitempty"`
	CooperativeStopRequested  bool   `json:"cooperative_stop_requested,omitempty"`
	Scanning                  bool   `json:"scanning"`
	AdmittedWaiters           int    `json:"admitted_waiters"`
	GameReserved              bool   `json:"game_reserved"`
	BoardThreadSlotsRequested int    `json:"board_thread_slots_requested"`
	BoardThreadBatchCapable   bool   `json:"board_thread_batch_capable"`
}

type LiveControlSnapshot struct {
	Revision          uint64            `json:"revision"`
	Available         bool              `json:"available"`
	AutonomousDrain   bool              `json:"autonomous_drain"`
	AutonomousDrained bool              `json:"autonomous_drained"`
	Agents            []LiveAgentStatus `json:"agents"`
}

var (
	ErrActorDisabled            = errors.New("actor is disabled by owner")
	ErrLiveControlUnavailable   = errors.New("live owner control is unavailable")
	ErrLiveControlConflict      = errors.New("live owner control revision or request identity conflicts")
	ErrLiveControlCommitUnknown = errors.New("live owner control durable commit outcome is unknown")
	ErrLiveControlInvalid       = errors.New("invalid live owner control command or state")
	controlRequestID            = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)
)

func NewLiveControlState() LiveControlState {
	return LiveControlState{Version: 1, Agents: map[string]bool{}}
}
func cloneLiveControlState(s LiveControlState) LiveControlState {
	x := s
	x.Agents = make(map[string]bool, len(s.Agents))
	for k, v := range s.Agents {
		x.Agents[k] = v
	}
	if s.BoardThreadSlots != nil {
		x.BoardThreadSlots = make(map[string]int, len(s.BoardThreadSlots))
		for k, v := range s.BoardThreadSlots {
			x.BoardThreadSlots[k] = v
		}
	}
	return x
}

func (s *Scheduler) validateControlStateLocked(v LiveControlState) error {
	if v.Version != 1 || v.Agents == nil {
		return ErrLiveControlInvalid
	}
	if v.Revision == 0 && (len(v.Agents) != 0 || len(v.BoardThreadSlots) != 0 || v.AutonomousDrain || v.LastRequestID != "" || v.LastDigest != "") {
		return ErrLiveControlInvalid
	}
	if v.Revision > 0 {
		if !controlRequestID.MatchString(v.LastRequestID) || len(v.LastDigest) != 64 {
			return ErrLiveControlInvalid
		}
		if _, err := hex.DecodeString(v.LastDigest); err != nil {
			return ErrLiveControlInvalid
		}
	}
	for a := range v.Agents {
		if s.agents[a] == nil {
			return ErrLiveControlInvalid
		}
	}
	for a, n := range v.BoardThreadSlots {
		if s.agents[a] == nil || n != 2 {
			return ErrLiveControlInvalid
		}
	}
	return nil
}

// InstallLiveControl is the one startup integration point. Persist is called
// before mutating the live revision, under admission exclusion. It must commit
// atomically or return an error without altering the durable state. Never
// access model services or perform unbounded IO in persist.
func (s *Scheduler) InstallLiveControl(v LiveControlState, persist func(LiveControlState) error) error {
	if s == nil {
		return ErrLiveControlUnavailable
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.started || s.closed || s.controlInitialized || persist == nil {
		return ErrLiveControlUnavailable
	}
	if err := s.validateControlStateLocked(v); err != nil {
		return err
	}
	s.liveControl = cloneLiveControlState(v)
	s.controlPersist = persist
	s.controlInitialized = true
	return nil
}

// FailClosedLiveControl is used only before startup if an existing owner
// state cannot be read/validated. All new cognitive work is denied; the file
// is not overwritten and management reports unavailable rather than "on".
func (s *Scheduler) FailClosedLiveControl() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.started || s.controlInitialized {
		return
	}
	s.controlFault = true
	s.controlInitialized = true
}
func (s *Scheduler) actorDisabledLocked(a string) bool {
	if s.controlFault {
		return true
	}
	v, ok := s.liveControl.Agents[a]
	return ok && !v
}
func (s *Scheduler) automaticPausedLocked(a string) bool {
	if s.controlFault || s.liveControl.AutonomousDrain {
		return true
	}
	if v, ok := s.liveControl.Agents[a]; ok {
		return !v
	}
	_, paused := s.sources.PausedActors[a]
	return paused
}

// AutomaticPaused preserves the existing static-pause policy when the live
// controller has not been enabled, while allowing a deliberate owner ON.
func (s *Scheduler) AutomaticPaused(a string) bool {
	if s == nil {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.agents[a] == nil || s.automaticPausedLocked(a)
}
func (s *Scheduler) liveSnapshotLocked() LiveControlSnapshot {
	x := LiveControlSnapshot{Revision: s.liveControl.Revision, Available: s.controlInitialized && !s.controlFault && s.controlPersist != nil && !s.closed, AutonomousDrain: s.liveControl.AutonomousDrain, AutonomousDrained: true, Agents: []LiveAgentStatus{}}
	for a, st := range s.agents {
		y := LiveAgentStatus{ActorID: a, Enabled: !s.actorDisabledLocked(a), AutomaticPaused: s.automaticPausedLocked(a), State: "on", Active: st.active != nil, Scanning: st.scanning, AdmittedWaiters: len(st.waiters), GameReserved: st.gameGroup != nil || st.gameController != nil, BoardThreadSlotsRequested: s.requestedBoardThreadSlotsLocked(a), BoardThreadBatchCapable: s.sources.BoardBatchActors[a]}
		if st.active != nil {
			y.ActivityKind = string(st.active.activityKind)
			y.CooperativeStopRequested = st.active.stopClosed
			if st.active.background || st.active.legacyBackground {
				x.AutonomousDrained = false
			}
		}
		if st.scanning || y.GameReserved {
			x.AutonomousDrained = false
		}
		if !y.Enabled {
			y.State = "off"
			if y.Active || y.Scanning || y.AdmittedWaiters > 0 || y.GameReserved {
				y.State = "draining"
			}
		} else if y.AutomaticPaused {
			y.State = "paused"
		}
		x.Agents = append(x.Agents, y)
	}
	sort.Slice(x.Agents, func(i, j int) bool { return x.Agents[i].ActorID < x.Agents[j].ActorID })
	return x
}
func (s *Scheduler) LiveControlSnapshot() LiveControlSnapshot {
	if s == nil {
		return LiveControlSnapshot{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.liveSnapshotLocked()
}

// ApplyLiveControl atomically commits owner intent with a stable request ID
// and expected revision. Previously admitted foreground waiters are not
// silently discarded. New background discovery is canceled immediately; the
// owner's declared safe cooperative stop points are used, never context-kill
// or process termination. Other active work drains normally.
func (s *Scheduler) ApplyLiveControl(ctx context.Context, c LiveControlCommand) (LiveControlSnapshot, error) {
	if s == nil || ctx == nil {
		return LiveControlSnapshot{}, ErrLiveControlUnavailable
	}
	if err := ctx.Err(); err != nil {
		return LiveControlSnapshot{}, err
	}
	mutations := 0
	if c.Enabled != nil {
		mutations++
	}
	if c.AutonomousDrain != nil {
		mutations++
	}
	if c.BoardThreadSlots != nil {
		mutations++
	}
	if !controlRequestID.MatchString(c.RequestID) || mutations != 1 || ((c.Enabled != nil || c.BoardThreadSlots != nil) != (c.AgentID != "")) ||
		(c.BoardThreadSlots != nil && *c.BoardThreadSlots != 1 && *c.BoardThreadSlots != 2) {
		return LiveControlSnapshot{}, ErrLiveControlInvalid
	}
	b, _ := json.Marshal(c)
	h := sha256.Sum256(b)
	digest := hex.EncodeToString(h[:])
	s.mu.Lock()
	if s.closed || s.controlFault || s.controlPersist == nil {
		v := s.liveSnapshotLocked()
		s.mu.Unlock()
		return v, ErrLiveControlUnavailable
	}
	if c.RequestID == s.liveControl.LastRequestID {
		v := s.liveSnapshotLocked()
		ok := digest == s.liveControl.LastDigest
		s.mu.Unlock()
		if !ok {
			return v, ErrLiveControlConflict
		}
		return v, nil
	}
	if c.ExpectedRevision != s.liveControl.Revision || s.liveControl.Revision == ^uint64(0) {
		v := s.liveSnapshotLocked()
		s.mu.Unlock()
		return v, ErrLiveControlConflict
	}
	if (c.Enabled != nil || c.BoardThreadSlots != nil) && s.agents[c.AgentID] == nil {
		v := s.liveSnapshotLocked()
		s.mu.Unlock()
		return v, ErrUnknownActor
	}
	next := cloneLiveControlState(s.liveControl)
	if c.Enabled != nil {
		next.Agents[c.AgentID] = *c.Enabled
	} else if c.BoardThreadSlots != nil {
		if *c.BoardThreadSlots == 2 && !s.sources.BoardBatchActors[c.AgentID] {
			v := s.liveSnapshotLocked()
			s.mu.Unlock()
			return v, ErrLiveControlInvalid
		}
		if *c.BoardThreadSlots == 1 {
			delete(next.BoardThreadSlots, c.AgentID)
		} else {
			if next.BoardThreadSlots == nil {
				next.BoardThreadSlots = map[string]int{}
			}
			next.BoardThreadSlots[c.AgentID] = 2
		}
	} else {
		next.AutonomousDrain = *c.AutonomousDrain
	}
	next.Revision++
	next.LastRequestID = c.RequestID
	next.LastDigest = digest
	if err := ctx.Err(); err != nil {
		s.mu.Unlock()
		return LiveControlSnapshot{}, err
	}
	if err := s.controlPersist(cloneLiveControlState(next)); err != nil {
		if errors.Is(err, ErrLiveControlCommitUnknown) {
			// Never continue admitting work against a revision whose durable
			// commit may have occurred. Preserve accepted work; deny new.
			s.controlFault = true
			for _, st := range s.agents {
				if st.gameGroup == nil {
					s.cancelScanLocked(st)
				}
			}
			s.signalChangedLocked()
		}
		v := s.liveSnapshotLocked()
		s.mu.Unlock()
		return v, fmt.Errorf("%w: durable commit failed", ErrLiveControlUnavailable)
	}
	s.liveControl = next
	for a, st := range s.agents {
		if s.automaticPausedLocked(a) {
			// A previously accepted GAME group must be allowed to finish its
			// exact committed controller and turns; no new groups are admitted.
			if st.gameGroup == nil {
				s.cancelScanLocked(st)
			}
			if st.active != nil && st.active.background && (st.active.idle || st.active.cooperativeDrain) {
				s.closeStopLocked(st.active)
			}
		}
	}
	s.signalChangedLocked()
	v := s.liveSnapshotLocked()
	startCtx := s.startCtx
	started := s.started
	s.mu.Unlock()
	// Re-enable immediately instead of arbitrarily waiting for the next tick.
	if started && startCtx != nil && startCtx.Err() == nil {
		s.Tick(startCtx)
	}
	return v, nil
}

// Existing foreground work holds its original admission. New interactive
// work may still enter during a global *autonomous* drain, at the normal
// owner priority; an explicitly OFF actor denies new requests.
func (s *Scheduler) newForegroundErrorLocked(actor string, st *agentState, kind ActivityKind, gameID, launchKey, sessionID string, gameTaskTurn bool) error {
	if gameTaskTurn && st.gameGroup != nil && s.gameGroupAllowsLocked(st, gameID, launchKey, sessionID, true) {
		return nil
	}
	if s.actorDisabledLocked(actor) {
		return ErrActorDisabled
	}
	if kind == ActivityKindGame && s.automaticPausedLocked(actor) {
		return ErrActorPaused
	}
	return nil
}

// BoardThreadSlots is owner-requested logical admission, not engine capacity.
// Caller independently validates the immutable Gateway routing revision and
// actual physical quota. Missing or unavailable authority never enables a batch.
func (s *Scheduler) requestedBoardThreadSlotsLocked(actor string) int {
	if s.liveControl.BoardThreadSlots[actor] == 2 {
		return 2
	}
	return 1
}
func (s *Scheduler) BoardThreadSlots(actor string) int {
	if s == nil {
		return 1
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.agents[actor] == nil || !s.controlInitialized || s.controlFault || !s.sources.BoardBatchActors[actor] || s.automaticPausedLocked(actor) {
		return 1
	}
	return s.requestedBoardThreadSlotsLocked(actor)
}
