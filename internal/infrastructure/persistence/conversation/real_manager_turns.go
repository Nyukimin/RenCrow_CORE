package conversation

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Nyukimin/RenCrow_CORE/internal/application/persistencequeue"
	domconv "github.com/Nyukimin/RenCrow_CORE/internal/domain/conversation"
	"github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/conversation/l1sqlite"
	"github.com/Nyukimin/RenCrow_CORE/internal/turntiming"
	modulecore "github.com/Nyukimin/RenCrow_CORE/modules/core"
)

const (
	conversationTurnOverlayRetentionLimit        = 256
	conversationTurnFollowerLease                = time.Minute
	conversationTurnRedisProjectionTimeout       = 5 * time.Second
	conversationTurnFollowerWorkTimeout          = 45 * time.Second
	conversationTurnOutboxBookkeepingReserve     = 10 * time.Second
	conversationTurnProjectionBookkeepingTimeout = 2 * time.Second
	conversationTurnMinimumWorkBudget            = 100 * time.Millisecond
)

type conversationTurnOwnerReadScopeKey struct{}

type conversationTurnOwnerReadScope struct {
	sessionID string
	ownerID   string
	head      *domconv.Thread
	closed    *domconv.Thread
}

// conversationTurnOwnerReadProvider exposes a manager-verified owner view.
// Session-only storage reads do not receive this capability.
type conversationTurnOwnerReadProvider interface {
	recallForOwner(context.Context, string, string, string, int) ([]domconv.Message, error)
	loadActiveConversationThreadForOwner(context.Context, string, string) (*domconv.Thread, error)
}

type conversationTurnOwnerReadVersion struct {
	exists   bool
	revision uint64
}

// ConversationTurnTargets reports the followers owned by the advanced
// manager. Callers must not choose these targets; the engine obtains them from
// this capability before committing the L1 ledger row.
func (r *RealConversationManager) ConversationTurnTargets() []domconv.ConversationTurnTarget {
	if r == nil {
		return nil
	}
	return []domconv.ConversationTurnTarget{
		domconv.ConversationTurnTargetRedisProjection,
		domconv.ConversationTurnTargetThreadFollowers,
	}
}

// LoadActiveConversationThread returns the active typed projection. An
// explicitly admitted request sees its pending RAM head before L1 catches up.
// Redis is deliberately not consulted for canonical EndTurn boundary decisions.
func (r *RealConversationManager) LoadActiveConversationThread(ctx context.Context, sessionID string) (*domconv.Thread, error) {
	if r == nil {
		return nil, domconv.ErrConversationTurnUnavailable
	}
	if active, _ := r.conversationTurnOverlayForRead(ctx, sessionID); active != nil {
		return active, nil
	}
	if r == nil || r.l1Store == nil {
		return nil, domconv.ErrConversationTurnUnavailable
	}
	store, ok := r.l1Store.(conversationTurnL1Store)
	if !ok {
		return nil, domconv.ErrConversationTurnUnavailable
	}
	events, err := store.LoadActiveConversationThreadProjection(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	return conversationThreadFromL1Projection(events, domconv.ThreadActive)
}

// RecallForOwner permits the persisted session owner to read the accepted RAM
// head while its writer is pending. The normal session-only Recall route
// continues to expose only durable state unless it carries queue admission.
func (r *RealConversationManager) recallForOwner(ctx context.Context, sessionID, ownerID, query string, topK int) ([]domconv.Message, error) {
	if r == nil || ctx == nil || modulecore.SessionID(sessionID).Validate() != nil || strings.TrimSpace(ownerID) == "" {
		return nil, domconv.ErrConversationTurnInvalid
	}
	ownerID = strings.TrimSpace(ownerID)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ownerScope, version, err := r.conversationTurnReadScope(ctx, sessionID, ownerID)
	if err != nil {
		return nil, err
	}
	ownerCtx := context.WithValue(ctx, conversationTurnOwnerReadScopeKey{}, ownerScope)
	messages, err := r.Recall(ownerCtx, sessionID, query, topK)
	if err != nil {
		return nil, err
	}
	if err := r.validatePersistedConversationSessionOwner(ctx, sessionID, ownerID); err != nil {
		return nil, err
	}
	if err := r.validateConversationTurnOwnerReadVersion(sessionID, ownerID, version); err != nil {
		return nil, err
	}
	return messages, nil
}

// LoadActiveConversationThreadForOwner is the owner-scoped counterpart to the
// legacy session-only view. It validates the persisted session owner before
// returning a snapshot when no persistencequeue admission exists.
func (r *RealConversationManager) loadActiveConversationThreadForOwner(ctx context.Context, sessionID, ownerID string) (*domconv.Thread, error) {
	if r == nil || ctx == nil || modulecore.SessionID(sessionID).Validate() != nil || strings.TrimSpace(ownerID) == "" {
		return nil, domconv.ErrConversationTurnInvalid
	}
	ownerID = strings.TrimSpace(ownerID)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ownerScope, version, err := r.conversationTurnReadScope(ctx, sessionID, ownerID)
	if err != nil {
		return nil, err
	}
	thread := cloneThreadForStore(ownerScope.head)
	if err := r.validatePersistedConversationSessionOwner(ctx, sessionID, ownerID); err != nil {
		return nil, err
	}
	if err := r.validateConversationTurnOwnerReadVersion(sessionID, ownerID, version); err != nil {
		return nil, err
	}
	if thread == nil {
		return nil, domconv.ErrThreadNotFound
	}
	return thread, nil
}

func (r *RealConversationManager) conversationTurnReadScope(ctx context.Context, sessionID, ownerID string) (conversationTurnOwnerReadScope, conversationTurnOwnerReadVersion, error) {
	if err := r.validatePersistedConversationSessionOwner(ctx, sessionID, ownerID); err != nil {
		return conversationTurnOwnerReadScope{}, conversationTurnOwnerReadVersion{}, err
	}

	var version conversationTurnOwnerReadVersion
	var head, closed *domconv.Thread
	r.turnOverlayMu.RLock()
	if overlay := r.turnOverlays[sessionID]; overlay != nil {
		if overlay.ownerID != ownerID {
			r.turnOverlayMu.RUnlock()
			return conversationTurnOwnerReadScope{}, conversationTurnOwnerReadVersion{}, domconv.ErrConversationTurnConflict
		}
		if overlay.headFailure != nil {
			err := overlay.headFailure
			r.turnOverlayMu.RUnlock()
			return conversationTurnOwnerReadScope{}, conversationTurnOwnerReadVersion{}, err
		}
		version = conversationTurnOwnerReadVersion{exists: true, revision: overlay.revision}
		head = cloneThreadForStore(overlay.head)
		closed = cloneThreadForStore(overlay.closed)
	}
	r.turnOverlayMu.RUnlock()

	if head == nil {
		store, ok := r.l1Store.(conversationTurnL1Store)
		if !ok {
			return conversationTurnOwnerReadScope{}, conversationTurnOwnerReadVersion{}, domconv.ErrConversationTurnUnavailable
		}
		var err error
		head, err = r.loadConversationTurnHeadForOwner(ctx, store, sessionID, ownerID)
		if err != nil {
			return conversationTurnOwnerReadScope{}, conversationTurnOwnerReadVersion{}, err
		}
	}
	if err := r.validatePersistedConversationSessionOwner(ctx, sessionID, ownerID); err != nil {
		return conversationTurnOwnerReadScope{}, conversationTurnOwnerReadVersion{}, err
	}
	if err := r.validateConversationTurnOwnerReadVersion(sessionID, ownerID, version); err != nil {
		return conversationTurnOwnerReadScope{}, conversationTurnOwnerReadVersion{}, err
	}
	return conversationTurnOwnerReadScope{sessionID: sessionID, ownerID: ownerID, head: head, closed: closed}, version, nil
}

func (r *RealConversationManager) validatePersistedConversationSessionOwner(ctx context.Context, sessionID, ownerID string) error {
	if r == nil || ctx == nil || r.redisStore == nil {
		return domconv.ErrConversationTurnUnavailable
	}
	session, err := r.redisStore.GetSession(ctx, sessionID)
	if errors.Is(err, domconv.ErrSessionNotFound) {
		binding, boundOwnerID, bindingErr := resolveBoundConversationOwner(ctx, sessionID)
		if bindingErr == nil && binding.ValidateForPublication() == nil &&
			binding.BindingGeneration() != domconv.BindingGenerationUnavailable &&
			binding.Audience() == domconv.SessionAudiencePrivate && boundOwnerID == ownerID {
			// The authenticated ingress binding establishes ownership for a
			// session whose first turn has not yet persisted its Redis session.
			// This is a read-only admission; CommitConversationTurn remains the
			// only route that creates the session record.
			return nil
		}
		return domconv.ErrConversationTurnUnavailable
	}
	if err != nil {
		return fmt.Errorf("load persisted conversation session owner: %w", err)
	}
	if session == nil {
		return domconv.ErrConversationTurnUnavailable
	}
	persistedOwnerID := strings.TrimSpace(session.UserID)
	if strings.TrimSpace(session.ID) != sessionID || persistedOwnerID == "" {
		return domconv.ErrConversationTurnUnavailable
	}
	if persistedOwnerID != ownerID {
		return domconv.ErrConversationTurnConflict
	}
	return nil
}

func (r *RealConversationManager) conversationTurnOwnerReadVersion(sessionID, ownerID string) (conversationTurnOwnerReadVersion, error) {
	r.turnOverlayMu.RLock()
	defer r.turnOverlayMu.RUnlock()
	overlay := r.turnOverlays[sessionID]
	if overlay == nil {
		return conversationTurnOwnerReadVersion{}, nil
	}
	if overlay.ownerID != ownerID {
		return conversationTurnOwnerReadVersion{}, domconv.ErrConversationTurnConflict
	}
	if overlay.headFailure != nil {
		return conversationTurnOwnerReadVersion{}, overlay.headFailure
	}
	return conversationTurnOwnerReadVersion{exists: true, revision: overlay.revision}, nil
}

func (r *RealConversationManager) validateConversationTurnOwnerReadVersion(sessionID, ownerID string, expected conversationTurnOwnerReadVersion) error {
	actual, err := r.conversationTurnOwnerReadVersion(sessionID, ownerID)
	if err != nil {
		return err
	}
	if actual != expected {
		return domconv.ErrConversationTurnConflict
	}
	return nil
}

// PrepareConversationTurn reserves the session's current RAM head for one
// typed turn. A cold L1 projection read happens after the reservation is
// visible and without holding the global overlay mutex.
func (r *RealConversationManager) PrepareConversationTurn(ctx context.Context, turnID modulecore.TurnID, sessionID, ownerID string) (*domconv.ConversationTurnPreparation, error) {
	if r == nil || ctx == nil || r.l1Store == nil || turnID.Validate() != nil || modulecore.SessionID(sessionID).Validate() != nil || strings.TrimSpace(ownerID) == "" {
		return nil, domconv.ErrConversationTurnInvalid
	}
	store, ok := r.l1Store.(conversationTurnL1Store)
	if !ok {
		return nil, domconv.ErrConversationTurnUnavailable
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ownerID = strings.TrimSpace(ownerID)

	r.turnOverlayMu.Lock()
	if r.turnOverlays == nil {
		r.turnOverlays = make(map[string]*conversationTurnOverlay)
	}
	overlay := r.turnOverlays[sessionID]
	if overlay != nil {
		if overlay.headFailure != nil {
			failure := overlay.headFailure
			r.turnOverlayMu.Unlock()
			return nil, failure
		}
		if overlay.ownerID != ownerID || overlay.preparation != nil || overlay.preparingTurnID != "" || overlay.syncTurnID != "" {
			r.turnOverlayMu.Unlock()
			return nil, domconv.ErrConversationTurnConflict
		}
		if overlay.head != nil {
			preparation := &domconv.ConversationTurnPreparation{
				TurnID: turnID, SessionID: sessionID, OwnerID: ownerID,
				Revision: overlay.revision, ActiveThread: cloneThreadForStore(overlay.head),
			}
			overlay.preparation = cloneConversationTurnPreparation(preparation)
			r.turnOverlayMu.Unlock()
			return preparation, nil
		}
		overlay.preparingTurnID = turnID
	} else {
		if !r.makeConversationTurnOverlayRoomLocked() {
			r.turnOverlayMu.Unlock()
			return nil, domconv.ErrConversationTurnUnavailable
		}
		overlay = &conversationTurnOverlay{ownerID: ownerID, preparingTurnID: turnID}
		r.turnOverlays[sessionID] = overlay
	}
	revision := overlay.revision
	r.turnOverlayMu.Unlock()

	active, err := r.loadConversationTurnHeadForOwner(ctx, store, sessionID, ownerID)
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		r.clearConversationTurnPreparationRead(sessionID, ownerID, turnID, revision)
		return nil, err
	}

	r.turnOverlayMu.Lock()
	current := r.turnOverlays[sessionID]
	if current == nil || current.ownerID != ownerID || current.preparingTurnID != turnID || current.revision != revision || current.headFailure != nil {
		r.turnOverlayMu.Unlock()
		return nil, domconv.ErrConversationTurnConflict
	}
	current.preparingTurnID = ""
	current.head = cloneThreadForStore(active)
	preparation := &domconv.ConversationTurnPreparation{
		TurnID: turnID, SessionID: sessionID, OwnerID: ownerID,
		Revision: revision, ActiveThread: cloneThreadForStore(active),
	}
	current.preparation = cloneConversationTurnPreparation(preparation)
	r.pruneConversationTurnOverlaysLocked(conversationTurnOverlayRetentionLimit)
	r.turnOverlayMu.Unlock()
	return preparation, nil
}

func (r *RealConversationManager) loadConversationTurnHead(ctx context.Context, store conversationTurnL1Store, sessionID string) (*domconv.Thread, error) {
	events, err := store.LoadActiveConversationThreadProjection(ctx, sessionID)
	if errors.Is(err, domconv.ErrThreadNotFound) {
		if err := r.missingActiveConversationHeadError(ctx, store, sessionID); err != nil {
			return nil, err
		}
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return conversationThreadFromL1Projection(events, domconv.ThreadActive)
}

// loadConversationTurnHeadForOwner resolves an empty active projection from the
// typed L1 snapshot. Reset heads intentionally have no message projection, so
// their thread identity and domain must come from conversation_active_thread.
// The snapshot is accepted only for an already-persisted, matching session
// owner; first-session ownership is established by the authenticated ingress.
func (r *RealConversationManager) loadConversationTurnHeadForOwner(ctx context.Context, store conversationTurnL1Store, sessionID, ownerID string) (*domconv.Thread, error) {
	events, err := store.LoadActiveConversationThreadProjection(ctx, sessionID)
	if errors.Is(err, domconv.ErrThreadNotFound) {
		if err := r.missingActiveConversationHeadError(ctx, store, sessionID); err != nil {
			return nil, err
		}
		return nil, nil
	}
	if err != nil && !errors.Is(err, domconv.ErrConversationTurnInvalid) {
		return nil, err
	}
	if err == nil && len(events) != 0 {
		return conversationThreadFromL1Projection(events, domconv.ThreadActive)
	}
	projectionInvalid := errors.Is(err, domconv.ErrConversationTurnInvalid)
	if err := r.validatePersistedConversationSessionOwner(ctx, sessionID, ownerID); err != nil {
		return nil, err
	}
	headStore, ok := r.l1Store.(conversationHeadL1Store)
	if !ok {
		return nil, domconv.ErrConversationTurnUnavailable
	}
	snapshot, err := headStore.LoadActiveConversationHead(ctx, sessionID, ownerID)
	if err != nil {
		if errors.Is(err, domconv.ErrThreadNotFound) {
			return nil, domconv.ErrConversationTurnUnavailable
		}
		return nil, err
	}
	if err := r.validatePersistedConversationSessionOwner(ctx, sessionID, ownerID); err != nil {
		return nil, err
	}
	if (projectionInvalid || len(events) == 0) && snapshot.MessageCount != 0 {
		return nil, domconv.ErrConversationTurnInvalid
	}
	return conversationThreadFromHeadSnapshot(snapshot, sessionID, ownerID)
}

func conversationThreadFromHeadSnapshot(snapshot domconv.ConversationHeadSnapshot, sessionID, ownerID string) (*domconv.Thread, error) {
	if snapshot.SessionID != sessionID || snapshot.OwnerID != ownerID ||
		modulecore.SessionID(snapshot.SessionID).Validate() != nil ||
		snapshot.Thread.ID.Validate() != nil || snapshot.Thread.Seq.Validate() != nil || snapshot.Thread.Kind.Validate() != nil ||
		snapshot.Domain == "" || !utf8.ValidString(snapshot.Domain) || strings.IndexByte(snapshot.Domain, 0) >= 0 ||
		snapshot.MessageCount < 0 || snapshot.MessageCount > 12 || int64(len(snapshot.Messages)) != snapshot.MessageCount || snapshot.UpdatedAt.IsZero() {
		return nil, domconv.ErrConversationTurnInvalid
	}
	thread := &domconv.Thread{
		ID: snapshot.Thread.ID, ThreadSeq: snapshot.Thread.Seq, ThreadKind: snapshot.Thread.Kind,
		SessionID: snapshot.SessionID, Domain: snapshot.Domain, Turns: make([]domconv.Message, 0, len(snapshot.Messages)),
		Targets: []string{}, Cooldown: map[string]int{}, StartTime: snapshot.UpdatedAt.UTC(), Status: domconv.ThreadActive,
	}
	for _, message := range snapshot.Messages {
		if message.ID.Validate() != nil || message.CreatedAt.IsZero() || !utf8.ValidString(message.Message) || strings.IndexByte(message.Message, 0) >= 0 {
			return nil, domconv.ErrConversationTurnInvalid
		}
		if thread.Domain != stringMeta(message.Meta, "domain") {
			return nil, domconv.ErrConversationTurnInvalid
		}
		createdAt := message.CreatedAt.UTC()
		thread.Turns = append(thread.Turns, domconv.Message{
			Speaker: message.Speaker, Msg: message.Message, Timestamp: createdAt, Meta: cloneConversationTurnMeta(message.Meta),
		})
		if len(thread.Turns) == 1 || createdAt.Before(thread.StartTime) {
			thread.StartTime = createdAt
		}
	}
	return thread, nil
}

func (r *RealConversationManager) missingActiveConversationHeadError(ctx context.Context, store conversationTurnL1Store, sessionID string) error {
	hasTurnReceipt, err := store.HasConversationTurnReceiptsForSession(ctx, sessionID)
	if err != nil {
		return err
	}
	if hasTurnReceipt {
		return domconv.ErrConversationTurnUnavailable
	}
	_, _, _, hasThreadReference, err := r.l1Store.LatestConversationThreadReference(ctx, sessionID)
	if err != nil {
		return err
	}
	if hasThreadReference {
		return domconv.ErrConversationTurnUnavailable
	}
	return nil
}

func (r *RealConversationManager) clearConversationTurnPreparationRead(sessionID, ownerID string, turnID modulecore.TurnID, revision uint64) {
	r.turnOverlayMu.Lock()
	defer r.turnOverlayMu.Unlock()
	overlay := r.turnOverlays[sessionID]
	if overlay == nil || overlay.ownerID != ownerID || overlay.preparingTurnID != turnID || overlay.revision != revision {
		return
	}
	overlay.preparingTurnID = ""
	if len(overlay.pending) == 0 && overlay.preparation == nil && overlay.syncTurnID == "" {
		delete(r.turnOverlays, sessionID)
	}
}

// ReleaseConversationTurnPreparation releases a lease abandoned before the
// matching EndTurn was admitted. Releasing an already consumed lease is safe.
func (r *RealConversationManager) ReleaseConversationTurnPreparation(_ context.Context, preparation *domconv.ConversationTurnPreparation) error {
	if r == nil || preparation == nil {
		return nil
	}
	r.turnOverlayMu.Lock()
	defer r.turnOverlayMu.Unlock()
	overlay := r.turnOverlays[preparation.SessionID]
	if overlay == nil || overlay.preparation == nil {
		return nil
	}
	if !sameConversationTurnPreparation(overlay.preparation, preparation) {
		return domconv.ErrConversationTurnConflict
	}
	overlay.preparation = nil
	if len(overlay.pending) == 0 && overlay.preparingTurnID == "" && overlay.syncTurnID == "" && overlay.head == nil {
		delete(r.turnOverlays, preparation.SessionID)
	} else {
		r.pruneConversationTurnOverlaysLocked(conversationTurnOverlayRetentionLimit)
	}
	return nil
}

// ValidateConversationTurnPreparation confirms that a caller still carries the
// exact immutable head snapshot held by the canonical RAM overlay.
func (r *RealConversationManager) ValidateConversationTurnPreparation(ctx context.Context, preparation *domconv.ConversationTurnPreparation) error {
	if r == nil || ctx == nil || preparation == nil {
		return domconv.ErrConversationTurnInvalid
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	r.turnOverlayMu.RLock()
	defer r.turnOverlayMu.RUnlock()
	overlay := r.turnOverlays[preparation.SessionID]
	if overlay == nil || overlay.ownerID != preparation.OwnerID || overlay.revision != preparation.Revision ||
		overlay.preparation == nil || overlay.preparingTurnID != "" || overlay.syncTurnID != "" ||
		!sameConversationTurnPreparation(overlay.preparation, preparation) {
		return domconv.ErrConversationTurnConflict
	}
	return nil
}

// retainConversationTurnPublicationEpoch captures a reset fence while the
// exact prepared head is current. The ticket owns no head lease and can outlive
// ordinary EndTurn consumption; its bounded reference is invalidated by the
// next thread lifecycle operation for this session.
func (r *RealConversationManager) retainConversationTurnPublicationEpoch(preparation *domconv.ConversationTurnPreparation) (conversationTurnPublicationEpochGuard, error) {
	if r == nil || preparation == nil || modulecore.SessionID(preparation.SessionID).Validate() != nil || preparation.OwnerID == "" {
		return nil, domconv.ErrConversationTurnInvalid
	}
	r.turnOverlayMu.Lock()
	defer r.turnOverlayMu.Unlock()
	overlay := r.turnOverlays[preparation.SessionID]
	if overlay == nil || overlay.ownerID != preparation.OwnerID || overlay.revision != preparation.Revision ||
		overlay.preparation == nil || overlay.preparingTurnID != "" || overlay.syncTurnID != "" ||
		!sameConversationTurnPreparation(overlay.preparation, preparation) {
		return nil, domconv.ErrConversationTurnConflict
	}
	if r.publicationEpochs == nil {
		r.publicationEpochs = make(map[string]*conversationTurnPublicationEpoch)
	}
	epoch := r.publicationEpochs[preparation.SessionID]
	if epoch == nil {
		if len(r.publicationEpochs) >= conversationTurnOverlayRetentionLimit {
			return nil, domconv.ErrConversationTurnUnavailable
		}
		epoch = &conversationTurnPublicationEpoch{generation: 1}
		r.publicationEpochs[preparation.SessionID] = epoch
	}
	epoch.refs.Add(1)
	return &conversationTurnPublicationEpochLease{
		manager: r, sessionID: preparation.SessionID, ownerID: preparation.OwnerID,
		epoch: epoch, generation: epoch.generation,
	}, nil
}

type conversationTurnPublicationEpochLease struct {
	manager    *RealConversationManager
	sessionID  string
	ownerID    string
	epoch      *conversationTurnPublicationEpoch
	generation uint64

	mu       sync.Mutex
	released bool
}

// Use holds the manager's short RAM read guard through claim. Reset/lifecycle
// invalidation takes the matching write guard, so a claim that wins completes
// before reset while a reset that wins drops the pending event.
func (l *conversationTurnPublicationEpochLease) Use(claim func() error) error {
	if l == nil || l.manager == nil || l.epoch == nil || claim == nil {
		return domconv.ErrConversationTurnUnavailable
	}
	l.mu.Lock()
	released := l.released
	l.mu.Unlock()
	if released {
		return domconv.ErrConversationTurnUnavailable
	}
	r := l.manager
	r.turnOverlayMu.RLock()
	defer r.turnOverlayMu.RUnlock()
	l.mu.Lock()
	released = l.released
	l.mu.Unlock()
	if released || r.publicationEpochs[l.sessionID] != l.epoch || l.epoch.generation != l.generation {
		return domconv.ErrConversationTurnConflict
	}
	return claim()
}

func (l *conversationTurnPublicationEpochLease) Retain() conversationTurnPublicationEpochGuard {
	if l == nil || l.epoch == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.released {
		return nil
	}
	l.epoch.refs.Add(1)
	return &conversationTurnPublicationEpochLease{
		manager: l.manager, sessionID: l.sessionID, ownerID: l.ownerID,
		epoch: l.epoch, generation: l.generation,
	}
}

func (l *conversationTurnPublicationEpochLease) Release() {
	if l == nil || l.manager == nil || l.epoch == nil {
		return
	}
	l.mu.Lock()
	if l.released {
		l.mu.Unlock()
		return
	}
	l.released = true
	epoch := l.epoch
	manager := l.manager
	sessionID := l.sessionID
	l.mu.Unlock()
	if epoch.refs.Add(-1) != 0 {
		return
	}
	manager.turnOverlayMu.Lock()
	if manager.publicationEpochs[sessionID] == epoch && epoch.refs.Load() == 0 {
		delete(manager.publicationEpochs, sessionID)
	}
	manager.turnOverlayMu.Unlock()
}

// CommitConversationTurn is the canonical manager boundary for an EndTurn.
// Admitted requests require a prepared RAM head, update that overlay, and enqueue
// persistence without reading L1. Synchronous requests commit L1 before applying
// the active Redis projection. Closed-thread followers remain durable but
// ineligible until the exact public final response has been appended to the
// canonical event store.
func (r *RealConversationManager) CommitConversationTurn(ctx context.Context, request domconv.ConversationTurnRequest) (domconv.ConversationTurnResult, error) {
	base := failedConversationTurnManagerResult(request, domconv.ConversationTurnErrorUnavailable)
	if r == nil || r.l1Store == nil {
		return base, domconv.ErrConversationTurnUnavailable
	}
	store, ok := r.l1Store.(conversationTurnL1Store)
	if !ok {
		return base, domconv.ErrConversationTurnUnavailable
	}
	preparation := cloneConversationTurnPreparation(request.Preparation)
	request.Preparation = nil
	normalized, err := domconv.NormalizeConversationTurnRequest(request)
	if err != nil {
		base.ErrorCode = domconv.ConversationTurnErrorInvalid
		return base, err
	}
	normalized.Preparation = preparation
	if admission, admitted := persistencequeue.AdmissionFromContext(ctx); admitted {
		if preparation == nil && !r.hasPendingConversationTurn(normalized.SessionID, normalized.TurnID) {
			base.ErrorCode = domconv.ConversationTurnErrorUnavailable
			return base, domconv.ErrConversationTurnUnavailable
		}
		turntiming.Mark(ctx, turntiming.PointConversationRAMAcceptStarted)
		result, acceptErr := r.acceptConversationTurn(ctx, store, admission, normalized)
		turntiming.Mark(ctx, turntiming.PointConversationRAMAcceptEnded)
		if acceptErr != nil && preparation != nil {
			_ = r.ReleaseConversationTurnPreparation(context.Background(), preparation)
		}
		return result, acceptErr
	}
	return r.commitConversationTurnSynchronouslyWithReservation(ctx, store, normalized)
}

func (r *RealConversationManager) hasPendingConversationTurn(sessionID string, turnID modulecore.TurnID) bool {
	r.turnOverlayMu.RLock()
	defer r.turnOverlayMu.RUnlock()
	overlay := r.turnOverlays[sessionID]
	if overlay == nil {
		return false
	}
	for _, pending := range overlay.pending {
		if pending.request.TurnID == turnID {
			return true
		}
	}
	return false
}

func (r *RealConversationManager) commitConversationTurnSynchronouslyWithReservation(ctx context.Context, store conversationTurnL1Store, request domconv.ConversationTurnRequest) (domconv.ConversationTurnResult, error) {
	base := failedConversationTurnManagerResult(request, domconv.ConversationTurnErrorUnavailable)
	r.turnOverlayMu.Lock()
	if r.turnOverlays == nil {
		r.turnOverlays = make(map[string]*conversationTurnOverlay)
	}
	overlay := r.turnOverlays[request.SessionID]
	if request.Preparation == nil {
		if overlay != nil && (overlay.ownerID != request.OwnerID || len(overlay.pending) > 0 ||
			overlay.preparation != nil || overlay.preparingTurnID != "" || overlay.syncTurnID != "" || overlay.headFailure != nil) {
			r.turnOverlayMu.Unlock()
			base.ErrorCode = domconv.ConversationTurnErrorConflict
			return base, domconv.ErrConversationTurnConflict
		}
		if overlay == nil {
			if !r.makeConversationTurnOverlayRoomLocked() {
				r.turnOverlayMu.Unlock()
				base.ErrorCode = domconv.ConversationTurnErrorUnavailable
				return base, domconv.ErrConversationTurnUnavailable
			}
			overlay = &conversationTurnOverlay{ownerID: request.OwnerID}
			r.turnOverlays[request.SessionID] = overlay
		}
		overlay.syncTurnID = request.TurnID
	} else {
		if overlay == nil || overlay.ownerID != request.OwnerID || overlay.preparation == nil ||
			!sameConversationTurnPreparation(overlay.preparation, request.Preparation) || overlay.revision != request.Preparation.Revision ||
			len(overlay.pending) > 0 || overlay.headFailure != nil || overlay.syncTurnID != "" {
			r.turnOverlayMu.Unlock()
			base.ErrorCode = domconv.ConversationTurnErrorConflict
			return base, domconv.ErrConversationTurnConflict
		}
		overlay.syncTurnID = request.TurnID
	}
	r.turnOverlayMu.Unlock()

	if request.Preparation == nil {
		active, headErr := r.loadConversationTurnHead(ctx, store, request.SessionID)
		if headErr == nil {
			headErr = ctx.Err()
		}
		if headErr != nil {
			r.turnOverlayMu.Lock()
			if current := r.turnOverlays[request.SessionID]; current == overlay && current.syncTurnID == request.TurnID {
				current.syncTurnID = ""
				if current.head == nil && len(current.pending) == 0 && current.preparation == nil && current.preparingTurnID == "" {
					delete(r.turnOverlays, request.SessionID)
				}
			}
			r.turnOverlayMu.Unlock()
			base.ErrorCode = conversationTurnFollowerErrorCode(headErr)
			return base, headErr
		}
		r.turnOverlayMu.Lock()
		current := r.turnOverlays[request.SessionID]
		if current != overlay || current.syncTurnID != request.TurnID {
			r.turnOverlayMu.Unlock()
			base.ErrorCode = domconv.ConversationTurnErrorConflict
			return base, domconv.ErrConversationTurnConflict
		}
		current.head = cloneThreadForStore(active)
		r.turnOverlayMu.Unlock()
	}
	r.turnOverlayMu.RLock()
	current := r.turnOverlays[request.SessionID]
	if current != overlay || current.syncTurnID != request.TurnID {
		r.turnOverlayMu.RUnlock()
		base.ErrorCode = domconv.ConversationTurnErrorConflict
		return base, domconv.ErrConversationTurnConflict
	}
	preCommitHead := cloneThreadForStore(current.head)
	r.turnOverlayMu.RUnlock()

	result, err := r.commitConversationTurnSynchronously(ctx, store, request)
	durable := result.Status == domconv.ConversationTurnCompleted || result.Status == domconv.ConversationTurnPartial
	var committedHead *domconv.Thread
	if durable {
		committedHead, _ = projectCommittedConversationTurn(preCommitHead, request, result)
	}
	r.turnOverlayMu.Lock()
	if current := r.turnOverlays[request.SessionID]; current == overlay && current.syncTurnID == request.TurnID {
		current.syncTurnID = ""
		if request.Preparation != nil && sameConversationTurnPreparation(current.preparation, request.Preparation) {
			current.preparation = nil
		}
		if durable && committedHead != nil {
			current.head = cloneThreadForStore(committedHead)
			current.revision++
			current.closed = nil
			current.closedByTurnID = ""
		} else if durable {
			// The durable write succeeded but projection failed. Drop the stale
			// head so the next preparation cold-loads the committed L1 snapshot.
			delete(r.turnOverlays, request.SessionID)
		} else if len(current.pending) == 0 && current.preparation == nil && current.preparingTurnID == "" && current.head == nil {
			delete(r.turnOverlays, request.SessionID)
		}
		r.pruneConversationTurnOverlaysLocked(conversationTurnOverlayRetentionLimit)
	}
	r.turnOverlayMu.Unlock()
	return result, err
}

func projectCommittedConversationTurn(active *domconv.Thread, request domconv.ConversationTurnRequest, result domconv.ConversationTurnResult) (*domconv.Thread, error) {
	if result.TurnID != request.TurnID || result.SessionID != request.SessionID || result.ThreadID.Validate() != nil ||
		result.ThreadSeq.Validate() != nil || result.ThreadKind.Validate() != nil {
		return nil, domconv.ErrConversationTurnUnavailable
	}
	if result.IdempotentReplay {
		if active == nil {
			return nil, domconv.ErrConversationTurnUnavailable
		}
		return cloneThreadForStore(active), nil
	}

	var activeState *domconv.ConversationTurnActiveThreadState
	if active != nil {
		activeState = &domconv.ConversationTurnActiveThreadState{
			Thread:       domconv.ConversationTurnThreadIdentity{ID: active.ID, Seq: active.ThreadSeq, Kind: active.ThreadKind},
			Domain:       active.Domain,
			MessageCount: int64(len(active.Turns)),
		}
	}
	plan, err := domconv.PlanConversationTurnThread(domconv.ConversationTurnThreadPlanInput{
		Active: activeState, Boundary: request.Boundary, Domain: request.Domain, NewThreadID: result.ThreadID,
	})
	if err != nil || plan.Thread != (domconv.ConversationTurnThreadIdentity{ID: result.ThreadID, Seq: result.ThreadSeq, Kind: result.ThreadKind}) ||
		plan.ClosedThread != (domconv.ConversationTurnThreadIdentity{ID: result.ClosedThreadID, Seq: result.ClosedThreadSeq, Kind: result.ClosedThreadKind}) {
		return nil, domconv.ErrConversationTurnUnavailable
	}
	if request.ThreadPlan != nil && (request.ThreadPlan.SessionID != request.SessionID || request.ThreadPlan.OwnerID != request.OwnerID || request.ThreadPlan.Plan != plan) {
		return nil, domconv.ErrConversationTurnUnavailable
	}
	thread, _, err := acceptedConversationThread(request, plan, active)
	if err != nil {
		return nil, domconv.ErrConversationTurnUnavailable
	}
	return thread, nil
}

func (r *RealConversationManager) commitConversationTurnSynchronously(ctx context.Context, store conversationTurnL1Store, normalized domconv.ConversationTurnRequest) (domconv.ConversationTurnResult, error) {
	base := failedConversationTurnManagerResult(normalized, domconv.ConversationTurnErrorUnavailable)
	// The background recovery worker may replay legacy Redis projection rows.
	// Keep this acquisition cancellation-aware so a caller can leave while a
	// recovery pass owns the required projection boundary.
	if err := r.turnProjectionMu.Lock(ctx); err != nil {
		return base, err
	}
	defer r.turnProjectionMu.Unlock()
	result, err := store.CommitConversationTurn(ctx, normalized)
	if err != nil {
		return result, err
	}
	idempotentReplay := result.IdempotentReplay
	redisTarget := string(domconv.ConversationTurnTargetRedisProjection)
	if !conversationTurnTargetRequested(normalized.Targets, domconv.ConversationTurnTargetRedisProjection) || !conversationTurnResultHasTarget(result.PendingTargets, redisTarget) {
		return result, nil
	}
	redisStarted := time.Now().UTC()
	claimCtx, claimCancel := context.WithDeadline(ctx, redisStarted.Add(conversationTurnRedisProjectionTimeout))
	claim, claimErr := store.ClaimConversationTurnOutboxTarget(claimCtx, string(normalized.TurnID), redisTarget, redisStarted, conversationTurnFollowerLease)
	claimCancel()
	if claimErr != nil {
		return result, claimErr
	}
	if claim == nil {
		return result, domconv.ErrConversationTurnUnavailable
	}
	if claim.Target != redisTarget {
		return result, domconv.ErrConversationTurnConflict
	}
	workDeadline, hasWorkBudget := conversationTurnWorkDeadline(redisStarted, conversationTurnRedisProjectionTimeout, claim.LeaseExpiresAt, time.Now().UTC())
	var operationErr error
	if !hasWorkBudget {
		operationErr = domconv.ErrConversationTurnUnavailable
	} else if err := ctx.Err(); err != nil {
		operationErr = err
	} else {
		if callerDeadline, ok := ctx.Deadline(); ok && callerDeadline.Before(workDeadline) {
			workDeadline = callerDeadline
		}
		if time.Until(workDeadline) < conversationTurnMinimumWorkBudget {
			operationErr = domconv.ErrConversationTurnUnavailable
		} else {
			workCtx, workCancel := context.WithDeadline(ctx, workDeadline)
			operationErr = r.applyConversationTurnOutbox(workCtx, claim)
			workCancel()
		}
	}
	finishedAt := time.Now().UTC()
	if operationErr != nil {
		code := conversationTurnFollowerErrorCode(operationErr)
		bookCtx, bookCancel := conversationTurnProjectionBookkeepingContext()
		updated, finishErr := store.FailConversationTurnOutbox(bookCtx, string(claim.TurnID), claim.Target, claim.LeaseToken, code, finishedAt)
		bookCancel()
		if finishErr != nil {
			return updated, finishErr
		}
		return updated, operationErr
	}
	bookCtx, bookCancel := conversationTurnProjectionBookkeepingContext()
	updated, finishErr := store.CompleteConversationTurnOutbox(bookCtx, string(claim.TurnID), claim.Target, claim.LeaseToken, finishedAt)
	bookCancel()
	if finishErr != nil {
		return updated, finishErr
	}
	result = updated
	result.IdempotentReplay = idempotentReplay
	if conversationTurnResultHasTarget(result.PendingTargets, redisTarget) {
		return result, domconv.ErrConversationTurnUnavailable
	}
	return result, nil
}

func (r *RealConversationManager) acceptConversationTurn(
	ctx context.Context,
	store conversationTurnL1Store,
	admission *persistencequeue.Admission,
	request domconv.ConversationTurnRequest,
) (domconv.ConversationTurnResult, error) {
	base := failedConversationTurnManagerResult(request, domconv.ConversationTurnErrorUnavailable)
	if !conversationTurnTargetRequested(request.Targets, domconv.ConversationTurnTargetRedisProjection) {
		base.ErrorCode = domconv.ConversationTurnErrorInvalid
		return base, domconv.ErrConversationTurnInvalid
	}
	request = cloneConversationTurnRequest(request)
	preparation := cloneConversationTurnPreparation(request.Preparation)
	request.Preparation = nil
	request.ThreadPlan = nil
	payloadSHA, err := domconv.ConversationTurnPayloadSHA256(request)
	if err != nil {
		base.ErrorCode = domconv.ConversationTurnErrorInvalid
		return base, err
	}

	r.turnOverlayMu.Lock()
	defer r.turnOverlayMu.Unlock()
	if r.turnOverlays == nil {
		r.turnOverlays = make(map[string]*conversationTurnOverlay)
	}
	previous, hadPrevious := r.turnOverlays[request.SessionID]
	if hadPrevious {
		if previous.ownerID != request.OwnerID {
			base.ErrorCode = domconv.ConversationTurnErrorConflict
			return base, domconv.ErrConversationTurnConflict
		}
		if previous.headFailure != nil {
			base.ErrorCode = domconv.ConversationTurnErrorUnavailable
			return base, domconv.ErrConversationTurnUnavailable
		}
		for _, pending := range previous.pending {
			if pending.request.TurnID != request.TurnID {
				continue
			}
			if pending.payloadSHA != payloadSHA {
				base.ErrorCode = domconv.ConversationTurnErrorConflict
				return base, domconv.ErrConversationTurnConflict
			}
			replay := cloneConversationTurnResult(pending.result)
			replay.IdempotentReplay = true
			return replay, nil
		}
	}

	if !hadPrevious || previous.ownerID != request.OwnerID || previous.preparation == nil ||
		!sameConversationTurnPreparation(previous.preparation, preparation) || previous.revision != preparation.Revision ||
		previous.preparingTurnID != "" || previous.syncTurnID != "" || previous.headFailure != nil {
		base.ErrorCode = domconv.ConversationTurnErrorConflict
		return base, domconv.ErrConversationTurnConflict
	}
	active := cloneThreadForStore(previous.head)
	var activeState *domconv.ConversationTurnActiveThreadState
	if active != nil {
		activeState = &domconv.ConversationTurnActiveThreadState{
			Thread: domconv.ConversationTurnThreadIdentity{ID: active.ID, Seq: active.ThreadSeq, Kind: active.ThreadKind},
			Domain: active.Domain, MessageCount: int64(len(active.Turns)),
		}
	}
	plan, err := domconv.PlanConversationTurnThread(domconv.ConversationTurnThreadPlanInput{
		Active: activeState, Boundary: request.Boundary, Domain: request.Domain, NewThreadID: modulecore.NewThreadID(),
	})
	if err != nil {
		base.ErrorCode = domconv.ConversationTurnErrorInvalid
		return base, err
	}
	request.ThreadPlan = &domconv.ConversationTurnThreadPlanBinding{
		SessionID: request.SessionID, OwnerID: request.OwnerID, Plan: plan,
	}
	head, closed, err := acceptedConversationThread(request, plan, active)
	if err != nil {
		base.ErrorCode = domconv.ConversationTurnErrorInternal
		return base, err
	}
	accepted := acceptedConversationTurnResult(request, plan, payloadSHA)
	commandBytes, err := json.Marshal(request)
	if err != nil {
		base.ErrorCode = domconv.ConversationTurnErrorInternal
		return base, domconv.ErrConversationTurnInternal
	}
	commandRequest := cloneConversationTurnRequest(request)
	next := cloneConversationTurnOverlay(previous)
	if !hadPrevious {
		next = &conversationTurnOverlay{ownerID: request.OwnerID}
	}
	next.head = head
	next.revision = previous.revision + 1
	next.preparingTurnID = ""
	next.preparation = nil
	next.syncTurnID = ""
	if closed != nil {
		next.closed = closed
		next.closedByTurnID = string(request.TurnID)
	}
	next.pending = append(next.pending, acceptedConversationTurn{
		request: commandRequest, payloadSHA: payloadSHA, result: cloneConversationTurnResult(accepted),
	})
	r.turnOverlays[request.SessionID] = next
	_, err = admission.Enqueue(persistencequeue.PersistenceCommand{
		Owner:     persistencequeue.OwnerConversation,
		Kind:      "conversation_turn",
		SizeBytes: int64(len(commandBytes)),
		Apply: func(workerCtx context.Context) error {
			return r.applyAcceptedConversationTurn(workerCtx, commandRequest)
		},
	})
	if err != nil {
		if hadPrevious {
			r.turnOverlays[request.SessionID] = previous
		} else {
			delete(r.turnOverlays, request.SessionID)
		}
		base.ErrorCode = domconv.ConversationTurnErrorUnavailable
		return base, err
	}
	return accepted, nil
}

func (r *RealConversationManager) applyAcceptedConversationTurn(ctx context.Context, request domconv.ConversationTurnRequest) error {
	store, ok := r.l1Store.(conversationTurnL1Store)
	if !ok {
		r.failAcceptedConversationTurn(request.SessionID, request.TurnID, domconv.ErrConversationTurnUnavailable)
		return domconv.ErrConversationTurnUnavailable
	}
	result, err := r.commitConversationTurnSynchronously(ctx, store, request)
	if err == nil && (!conversationTurnResultHasTarget(result.CompletedTargets, string(domconv.ConversationTurnTargetRedisProjection)) ||
		conversationTurnResultHasTarget(result.PendingTargets, string(domconv.ConversationTurnTargetRedisProjection))) {
		err = domconv.ErrConversationTurnUnavailable
	}
	if err != nil {
		r.failAcceptedConversationTurn(request.SessionID, request.TurnID, err)
		return err
	}
	r.completeAcceptedConversationTurn(request.SessionID, request.TurnID)
	return nil
}

func acceptedConversationThread(
	request domconv.ConversationTurnRequest,
	plan domconv.ConversationTurnThreadPlan,
	active *domconv.Thread,
) (*domconv.Thread, *domconv.Thread, error) {
	var thread *domconv.Thread
	var closed *domconv.Thread
	if active != nil && active.ID == plan.Thread.ID {
		thread = cloneThreadForStore(active)
	} else {
		var err error
		thread, err = domconv.NewThread(request.SessionID, plan.Domain, plan.Thread.Kind, plan.Thread.Seq)
		if err != nil {
			return nil, nil, domconv.ErrConversationTurnInvalid
		}
		thread.ID = plan.Thread.ID
		if active != nil {
			if plan.ClosedThread.ID != active.ID || plan.ClosedThread.Seq != active.ThreadSeq || plan.ClosedThread.Kind != active.ThreadKind {
				return nil, nil, domconv.ErrConversationTurnConflict
			}
			closed = cloneThreadForStore(active)
			if err := closed.Close(); err != nil {
				return nil, nil, domconv.ErrConversationTurnInvalid
			}
		}
	}
	thread.Domain = plan.Domain
	now := time.Now().UTC()
	userMeta := conversationTurnOverlayMessageMeta(request, domconv.SpeakerUser)
	agentMeta := conversationTurnOverlayMessageMeta(request, request.AgentSpeaker)
	userMessage := domconv.NewMessage(domconv.SpeakerUser, request.UserMessage, userMeta)
	userMessage.Timestamp = now
	agentMessage := domconv.NewMessage(request.AgentSpeaker, request.AgentMessage, agentMeta)
	agentMessage.Timestamp = now.Add(time.Nanosecond)
	if err := thread.AddMessage(userMessage); err != nil {
		return nil, nil, domconv.ErrConversationTurnInvalid
	}
	if err := thread.AddMessage(agentMessage); err != nil || int64(len(thread.Turns)) != plan.MessageCount {
		return nil, nil, domconv.ErrConversationTurnInvalid
	}
	return thread, closed, nil
}

func conversationTurnOverlayMessageMeta(request domconv.ConversationTurnRequest, speaker domconv.Speaker) map[string]interface{} {
	messageID := request.UserMessageID
	from := string(speaker)
	to := string(request.AgentSpeaker)
	if speaker == request.AgentSpeaker {
		messageID = request.AgentMessageID
		to = string(domconv.SpeakerUser)
	}
	return map[string]interface{}{
		"domain": string(request.Domain), "message_id": string(messageID), "turn_id": string(request.TurnID),
		"speaker": string(speaker), "from": from, "to": to,
	}
}

func acceptedConversationTurnResult(request domconv.ConversationTurnRequest, plan domconv.ConversationTurnThreadPlan, payloadSHA string) domconv.ConversationTurnResult {
	requested := make([]string, 0, len(request.Targets))
	for _, target := range request.Targets {
		requested = append(requested, string(target))
	}
	result := domconv.ConversationTurnResult{
		TurnID: request.TurnID, TraceID: request.TraceID, RootTaskID: request.RootTaskID, SessionID: request.SessionID,
		ThreadID: plan.Thread.ID, ThreadSeq: plan.Thread.Seq, ThreadKind: plan.Thread.Kind,
		ClosedThreadID: plan.ClosedThread.ID, ClosedThreadSeq: plan.ClosedThread.Seq, ClosedThreadKind: plan.ClosedThread.Kind,
		UserMessageID: request.UserMessageID, AgentMessageID: request.AgentMessageID,
		MessageIDs: []string{string(request.UserMessageID), string(request.AgentMessageID)}, PayloadSHA256: payloadSHA,
		Status: domconv.ConversationTurnAccepted, RequestedTargets: requested, PendingTargets: append([]string(nil), requested...),
	}
	return result
}

func cloneConversationTurnRequest(request domconv.ConversationTurnRequest) domconv.ConversationTurnRequest {
	request.Targets = append([]domconv.ConversationTurnTarget(nil), request.Targets...)
	request.RecallTraceItems = append([]domconv.RecallTraceItem(nil), request.RecallTraceItems...)
	for index := range request.RecallTraceItems {
		request.RecallTraceItems[index].SourceURLs = append([]string(nil), request.RecallTraceItems[index].SourceURLs...)
	}
	if request.ThreadPlan != nil {
		plan := *request.ThreadPlan
		request.ThreadPlan = &plan
	}
	request.Preparation = cloneConversationTurnPreparation(request.Preparation)
	return request
}

func cloneConversationTurnPreparation(preparation *domconv.ConversationTurnPreparation) *domconv.ConversationTurnPreparation {
	if preparation == nil {
		return nil
	}
	copyPreparation := *preparation
	copyPreparation.ActiveThread = cloneThreadForStore(preparation.ActiveThread)
	return &copyPreparation
}

func sameConversationTurnPreparation(left, right *domconv.ConversationTurnPreparation) bool {
	return left != nil && right != nil && left.TurnID == right.TurnID && left.SessionID == right.SessionID &&
		left.OwnerID == right.OwnerID && left.Revision == right.Revision && reflect.DeepEqual(left.ActiveThread, right.ActiveThread)
}

func cloneConversationTurnResult(result domconv.ConversationTurnResult) domconv.ConversationTurnResult {
	result.MessageIDs = append([]string(nil), result.MessageIDs...)
	result.RequestedTargets = append([]string(nil), result.RequestedTargets...)
	result.PendingTargets = append([]string(nil), result.PendingTargets...)
	result.CompletedTargets = append([]string(nil), result.CompletedTargets...)
	return result
}

func cloneConversationTurnOverlay(overlay *conversationTurnOverlay) *conversationTurnOverlay {
	if overlay == nil {
		return nil
	}
	copyOverlay := *overlay
	copyOverlay.head = cloneThreadForStore(overlay.head)
	copyOverlay.closed = cloneThreadForStore(overlay.closed)
	copyOverlay.preparation = cloneConversationTurnPreparation(overlay.preparation)
	copyOverlay.pending = make([]acceptedConversationTurn, len(overlay.pending))
	for index, pending := range overlay.pending {
		copyOverlay.pending[index] = acceptedConversationTurn{
			request: cloneConversationTurnRequest(pending.request), payloadSHA: pending.payloadSHA,
			result: cloneConversationTurnResult(pending.result),
		}
	}
	return &copyOverlay
}

func (r *RealConversationManager) makeConversationTurnOverlayRoomLocked() bool {
	r.pruneConversationTurnOverlaysLocked(conversationTurnOverlayRetentionLimit - 1)
	return len(r.turnOverlays) < conversationTurnOverlayRetentionLimit
}

// pruneConversationTurnOverlaysLocked drops only quiescent heads. Those heads
// were loaded from or committed to L1, so the next turn can cold-activate the
// same context. In-flight leases, pending writes, failures, and lifecycle
// barriers remain resident and can make a new session unavailable at capacity.
func (r *RealConversationManager) pruneConversationTurnOverlaysLocked(targetSize int) {
	if r == nil || len(r.turnOverlays) <= targetSize {
		return
	}
	keys := make([]string, 0, len(r.turnOverlays))
	for sessionID, overlay := range r.turnOverlays {
		if conversationTurnOverlayQuiescent(overlay) {
			keys = append(keys, sessionID)
		}
	}
	sort.Strings(keys)
	for _, sessionID := range keys {
		if len(r.turnOverlays) <= targetSize {
			return
		}
		delete(r.turnOverlays, sessionID)
	}
}

func conversationTurnOverlayQuiescent(overlay *conversationTurnOverlay) bool {
	return overlay != nil && overlay.headFailure == nil && overlay.preparation == nil &&
		overlay.preparingTurnID == "" && overlay.syncTurnID == "" && len(overlay.pending) == 0 && overlay.closed == nil
}

type conversationThreadLifecycleReservation struct {
	overlay              *conversationTurnOverlay
	previous             *conversationTurnOverlay
	turnID               modulecore.TurnID
	blocksColdActivation bool
}

func (r *RealConversationManager) conversationThreadLifecycleRequired(ctx context.Context, sessionID string) (bool, error) {
	r.turnOverlayMu.RLock()
	var overlayHasHead bool
	if overlay := r.turnOverlays[sessionID]; overlay != nil {
		overlayHasHead = overlay.head != nil || overlay.headFailure != nil ||
			(overlay.preparation != nil && overlay.preparation.ActiveThread != nil)
	}
	r.turnOverlayMu.RUnlock()
	store, ok := r.l1Store.(conversationTurnL1Store)
	if !ok {
		return overlayHasHead, nil
	}
	hasReceipt, err := store.HasConversationTurnReceiptsForSession(ctx, sessionID)
	if err != nil {
		return false, err
	}
	if hasReceipt {
		return true, nil
	}
	_, _, _, hasThreadReference, err := r.l1Store.LatestConversationThreadReference(ctx, sessionID)
	if err != nil {
		return false, err
	}
	return overlayHasHead || hasThreadReference, nil
}

func (r *RealConversationManager) beginConversationThreadFlush(ctx context.Context, thread *domconv.Thread) (*conversationThreadLifecycleReservation, error) {
	if r == nil || thread == nil || modulecore.SessionID(thread.SessionID).Validate() != nil || thread.ID.Validate() != nil {
		return nil, domconv.ErrConversationTurnInvalid
	}
	shouldReserve := false
	blocksColdActivation := false
	ownerID := ""
	r.turnOverlayMu.RLock()
	if overlay := r.turnOverlays[thread.SessionID]; overlay != nil {
		ownerID = overlay.ownerID
		blocksColdActivation = overlay.headFailure != nil
		shouldReserve = blocksColdActivation ||
			(overlay.head != nil && overlay.head.ID == thread.ID) ||
			(overlay.preparation != nil && overlay.preparation.ActiveThread != nil && overlay.preparation.ActiveThread.ID == thread.ID)
	}
	r.turnOverlayMu.RUnlock()
	if !shouldReserve {
		if store, ok := r.l1Store.(conversationTurnL1Store); ok {
			events, err := store.LoadActiveConversationThreadProjection(ctx, thread.SessionID)
			if err != nil && !errors.Is(err, domconv.ErrThreadNotFound) {
				return nil, err
			}
			if err == nil {
				active, err := conversationThreadFromL1Projection(events, domconv.ThreadActive)
				if err != nil {
					return nil, err
				}
				shouldReserve = active.ID == thread.ID
			}
		}
	}
	if !shouldReserve {
		return nil, nil
	}
	return r.beginConversationThreadLifecycle(thread.SessionID, ownerID, blocksColdActivation)
}

func (r *RealConversationManager) beginConversationThreadLifecycle(sessionID, ownerID string, blocksColdActivation bool) (*conversationThreadLifecycleReservation, error) {
	r.turnOverlayMu.Lock()
	defer r.turnOverlayMu.Unlock()
	if r.turnOverlays == nil {
		r.turnOverlays = make(map[string]*conversationTurnOverlay)
	}
	overlay := r.turnOverlays[sessionID]
	var previous *conversationTurnOverlay
	if overlay != nil {
		if len(overlay.pending) > 0 || overlay.syncTurnID != "" {
			return nil, domconv.ErrConversationTurnConflict
		}
		ownerID = strings.TrimSpace(ownerID)
		if ownerID != "" && overlay.ownerID != "" && overlay.ownerID != ownerID {
			return nil, domconv.ErrConversationTurnConflict
		}
		previous = cloneConversationTurnOverlay(overlay)
	} else {
		if !r.makeConversationTurnOverlayRoomLocked() {
			return nil, domconv.ErrConversationTurnUnavailable
		}
		overlay = &conversationTurnOverlay{ownerID: strings.TrimSpace(ownerID)}
		r.turnOverlays[sessionID] = overlay
	}
	if epoch := r.publicationEpochs[sessionID]; epoch != nil {
		epoch.generation++
		if epoch.generation == 0 {
			epoch.generation++
		}
	}
	turnID := modulecore.NewTurnID()
	overlay.syncTurnID = turnID
	overlay.headFailure = domconv.ErrConversationTurnUnavailable
	overlay.preparation = nil
	overlay.preparingTurnID = ""
	overlay.revision++
	return &conversationThreadLifecycleReservation{
		overlay: overlay, previous: previous, turnID: turnID, blocksColdActivation: blocksColdActivation,
	}, nil
}

func (r *RealConversationManager) finishConversationThreadLifecycle(sessionID string, reservation *conversationThreadLifecycleReservation, success bool) {
	if r == nil || reservation == nil {
		return
	}
	r.turnOverlayMu.Lock()
	defer r.turnOverlayMu.Unlock()
	current := r.turnOverlays[sessionID]
	if current != reservation.overlay || current.syncTurnID != reservation.turnID {
		return
	}
	if !success {
		if reservation.previous == nil {
			delete(r.turnOverlays, sessionID)
			return
		}
		previous := reservation.previous
		previous.preparation = nil
		previous.preparingTurnID = ""
		previous.syncTurnID = ""
		previous.revision = current.revision
		r.turnOverlays[sessionID] = previous
		return
	}
	current.syncTurnID = ""
	current.preparation = nil
	current.preparingTurnID = ""
	current.head = nil
	current.closed = nil
	current.closedByTurnID = ""
	if reservation.blocksColdActivation {
		// L1 currently has no reset marker. Keep the owner-scoped session blocked
		// so a later preparation cannot silently reactivate the old durable head.
		current.headFailure = domconv.ErrConversationTurnUnavailable
	} else {
		delete(r.turnOverlays, sessionID)
		return
	}
	r.pruneConversationTurnOverlaysLocked(conversationTurnOverlayRetentionLimit)
}

func (r *RealConversationManager) conversationTurnOverlayForRead(ctx context.Context, sessionID string) (*domconv.Thread, *domconv.Thread) {
	_, admitted := persistencequeue.AdmissionFromContext(ctx)
	scope, ownerScoped := ctx.Value(conversationTurnOwnerReadScopeKey{}).(conversationTurnOwnerReadScope)
	if !admitted && !ownerScoped {
		return nil, nil
	}
	if ownerScoped {
		if scope.sessionID != sessionID || strings.TrimSpace(scope.ownerID) == "" {
			return nil, nil
		}
		return cloneThreadForStore(scope.head), cloneThreadForStore(scope.closed)
	}
	r.turnOverlayMu.RLock()
	overlay := r.turnOverlays[sessionID]
	if overlay == nil {
		r.turnOverlayMu.RUnlock()
		return nil, nil
	}
	head := cloneThreadForStore(overlay.head)
	closed := cloneThreadForStore(overlay.closed)
	r.turnOverlayMu.RUnlock()
	return head, closed
}

func (r *RealConversationManager) failAcceptedConversationTurn(sessionID string, turnID modulecore.TurnID, err error) {
	r.turnOverlayMu.Lock()
	defer r.turnOverlayMu.Unlock()
	if overlay := r.turnOverlays[sessionID]; overlay != nil {
		for _, pending := range overlay.pending {
			if pending.request.TurnID == turnID {
				overlay.headFailure = err
				return
			}
		}
	}
}

func (r *RealConversationManager) completeAcceptedConversationTurn(sessionID string, turnID modulecore.TurnID) {
	r.turnOverlayMu.Lock()
	defer r.turnOverlayMu.Unlock()
	overlay := r.turnOverlays[sessionID]
	if overlay == nil {
		return
	}
	for index, pending := range overlay.pending {
		if pending.request.TurnID != turnID {
			continue
		}
		overlay.pending = append(overlay.pending[:index], overlay.pending[index+1:]...)
		if overlay.closedByTurnID == string(turnID) {
			overlay.closed = nil
			overlay.closedByTurnID = ""
		}
		// Keep head as the effective projection when this pending entry becomes
		// durable. If later turns are pending, head already includes them; if not,
		// it is now the committed head for the next preparation.
		if len(overlay.pending) == 0 && overlay.preparation == nil && overlay.preparingTurnID == "" && overlay.syncTurnID == "" && overlay.head == nil {
			delete(r.turnOverlays, sessionID)
		}
		return
	}
}

func conversationTurnWorkDeadline(started time.Time, timeout time.Duration, leaseExpiresAt, now time.Time) (time.Time, bool) {
	if started.IsZero() || timeout <= 0 || leaseExpiresAt.IsZero() || now.IsZero() {
		return time.Time{}, false
	}
	deadline := started.Add(timeout)
	leaseDeadline := leaseExpiresAt.Add(-conversationTurnOutboxBookkeepingReserve)
	if leaseDeadline.Before(deadline) {
		deadline = leaseDeadline
	}
	if deadline.Sub(now) < conversationTurnMinimumWorkBudget {
		return time.Time{}, false
	}
	return deadline, true
}

func conversationTurnTargetRequested(targets []domconv.ConversationTurnTarget, target domconv.ConversationTurnTarget) bool {
	for _, candidate := range targets {
		if candidate == target {
			return true
		}
	}
	return false
}

func conversationTurnResultHasTarget(targets []string, target string) bool {
	for _, candidate := range targets {
		if candidate == target {
			return true
		}
	}
	return false
}

// MarkConversationTurnResponsePublished records the exact public final event
// boundary in the selected L1 owner. The caller invokes this only after the
// canonical event append and normal event projections have succeeded.
func (r *RealConversationManager) MarkConversationTurnResponsePublished(ctx context.Context, turnID modulecore.TurnID, traceID modulecore.TraceID, sessionID modulecore.SessionID, at time.Time) error {
	if r == nil || r.l1Store == nil {
		return domconv.ErrConversationTurnUnavailable
	}
	store, ok := r.l1Store.(conversationTurnL1Store)
	if !ok {
		return domconv.ErrConversationTurnUnavailable
	}
	return store.MarkConversationTurnResponsePublished(ctx, turnID, traceID, sessionID, at)
}

// ReconcileConversationTurnResponsePublications marks only exact public final
// envelopes already durable in the canonical EventStore. L1 reply text alone
// never opens the thread-follower gate.
func (r *RealConversationManager) ReconcileConversationTurnResponsePublications(ctx context.Context, events interface {
	HasPublicConversationFinalResponse(context.Context, modulecore.TraceID, modulecore.TurnID, modulecore.SessionID) (bool, error)
}, limit int) error {
	if r == nil || r.l1Store == nil || events == nil {
		return domconv.ErrConversationTurnUnavailable
	}
	store, ok := r.l1Store.(conversationTurnL1Store)
	if !ok {
		return domconv.ErrConversationTurnUnavailable
	}
	if limit <= 0 || limit > 100 {
		return domconv.ErrConversationTurnInvalid
	}
	r.publicationReconcileMu.Lock()
	defer r.publicationReconcileMu.Unlock()
	candidates, err := store.ListUnpublishedConversationTurnThreadFollowersAfter(ctx, r.publicationCursor, limit)
	if err != nil {
		return err
	}
	if len(candidates) == 0 {
		r.publicationCursor = ""
		return nil
	}
	var firstErr error
	for _, candidate := range candidates {
		r.publicationCursor = string(candidate.TurnID)
		published, err := events.HasPublicConversationFinalResponse(ctx, candidate.TraceID, candidate.TurnID, modulecore.SessionID(candidate.SessionID))
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if !published {
			continue
		}
		if err := store.MarkConversationTurnResponsePublished(ctx, candidate.TurnID, candidate.TraceID, modulecore.SessionID(candidate.SessionID), time.Now().UTC()); err != nil {
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

func hasPublicConversationFinalResponse(events []modulecore.EventEnvelope, traceID modulecore.TraceID, turnID modulecore.TurnID, sessionID modulecore.SessionID) bool {
	for _, event := range events {
		if event.TraceID != traceID || event.TurnID != turnID || event.SessionID != sessionID || event.ComponentID != "orchestrator" || event.EventType != "agent.response" || event.Payload == nil {
			continue
		}
		to, ok := event.Payload["to"].(string)
		if ok && strings.EqualFold(strings.TrimSpace(to), "user") {
			return true
		}
	}
	return false
}

// DrainConversationTurnOutbox replays a bounded batch of all eligible targets.
// It alternates target ownership and excludes each claim for the rest of this
// pass so a failed remote claim cannot consume attempts repeatedly.
func (r *RealConversationManager) DrainConversationTurnOutbox(ctx context.Context, limit int) error {
	if limit <= 0 {
		limit = 100
	}
	if limit > 100 {
		limit = 100
	}
	if r == nil || r.l1Store == nil {
		return domconv.ErrConversationTurnUnavailable
	}
	store, ok := r.l1Store.(conversationTurnL1Store)
	if !ok {
		return domconv.ErrConversationTurnUnavailable
	}
	excluded := make(map[string]struct{}, limit)
	var firstFollowerErr error
	nextTargetIndex := 0
	targets := []string{string(domconv.ConversationTurnTargetRedisProjection), string(domconv.ConversationTurnTargetThreadFollowers)}
	for processed := 0; processed < limit; {
		var claim *domconv.ConversationTurnOutbox
		var claimErr error
		var projectionLocked bool
		var targetStarted time.Time
		var targetTimeout time.Duration
		for attempt := 0; attempt < len(targets); attempt++ {
			target := targets[nextTargetIndex%len(targets)]
			nextTargetIndex++
			if target == string(domconv.ConversationTurnTargetRedisProjection) {
				if !r.turnProjectionMu.TryLock() {
					continue
				}
				projectionLocked = true
				targetTimeout = conversationTurnRedisProjectionTimeout
			} else {
				targetTimeout = conversationTurnFollowerWorkTimeout
			}
			targetStarted = time.Now().UTC()
			claimCtx, claimCancel := context.WithDeadline(ctx, targetStarted.Add(targetTimeout))
			claim, claimErr = store.ClaimNextConversationTurnOutboxTargetExcluding(claimCtx, target, targetStarted, conversationTurnFollowerLease, excluded)
			claimCancel()
			if claimErr != nil || claim != nil {
				break
			}
			if projectionLocked {
				r.turnProjectionMu.Unlock()
				projectionLocked = false
			}
		}
		if claimErr != nil {
			if projectionLocked {
				r.turnProjectionMu.Unlock()
			}
			return claimErr
		}
		if claim == nil {
			break
		}
		processed++
		key := conversationTurnOutboxKey(claim.TurnID, claim.Target)
		if _, already := excluded[key]; already {
			if projectionLocked {
				r.turnProjectionMu.Unlock()
			}
			return domconv.ErrConversationTurnConflict
		}
		excluded[key] = struct{}{}
		workDeadline, hasWorkBudget := conversationTurnWorkDeadline(targetStarted, targetTimeout, claim.LeaseExpiresAt, time.Now().UTC())
		var operationErr error
		if !hasWorkBudget {
			operationErr = domconv.ErrConversationTurnUnavailable
		} else if err := ctx.Err(); err != nil {
			operationErr = err
		} else {
			if callerDeadline, ok := ctx.Deadline(); ok && callerDeadline.Before(workDeadline) {
				workDeadline = callerDeadline
			}
			if time.Until(workDeadline) < conversationTurnMinimumWorkBudget {
				operationErr = domconv.ErrConversationTurnUnavailable
			} else {
				workCtx, workCancel := context.WithDeadline(ctx, workDeadline)
				operationErr = r.applyConversationTurnOutbox(workCtx, claim)
				workCancel()
			}
		}
		finishedAt := time.Now().UTC()
		bookCtx, bookCancel := conversationTurnBookkeepingContext()
		if projectionLocked {
			bookCancel()
			bookCtx, bookCancel = conversationTurnProjectionBookkeepingContext()
		}
		if operationErr != nil {
			code := conversationTurnFollowerErrorCode(operationErr)
			_, claimErr = store.FailConversationTurnOutbox(bookCtx, string(claim.TurnID), claim.Target, claim.LeaseToken, code, finishedAt)
			if claimErr == nil && firstFollowerErr == nil {
				firstFollowerErr = operationErr
			}
		} else {
			_, claimErr = store.CompleteConversationTurnOutbox(bookCtx, string(claim.TurnID), claim.Target, claim.LeaseToken, finishedAt)
		}
		bookCancel()
		if projectionLocked {
			r.turnProjectionMu.Unlock()
		}
		if claimErr != nil {
			return claimErr
		}
	}
	return firstFollowerErr
}

// conversationTurnBookkeepingContext returns a short-lived context detached
// from the caller. The outbox ledger update must succeed even when the
// follower's own context already expired; otherwise a timed-out follower can
// never be marked failed and remains leased until a later worker pass.
func conversationTurnBookkeepingContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 10*time.Second)
}

// conversationTurnProjectionBookkeepingContext caps the time the manager can
// retain the Redis projection lock after Redis work has returned.
func conversationTurnProjectionBookkeepingContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), conversationTurnProjectionBookkeepingTimeout)
}

func (r *RealConversationManager) applyConversationTurnOutbox(ctx context.Context, outbox *domconv.ConversationTurnOutbox) error {
	if outbox == nil {
		return domconv.ErrConversationTurnInvalid
	}
	payload, err := decodeConversationTurnOutboxPayload(outbox)
	if err != nil {
		return err
	}
	switch domconv.ConversationTurnTarget(outbox.Target) {
	case domconv.ConversationTurnTargetRedisProjection:
		return r.applyRedisConversationProjection(ctx, outbox, payload.OwnerID)
	case domconv.ConversationTurnTargetThreadFollowers:
		return r.applyConversationThreadFollowers(ctx, outbox)
	default:
		return domconv.ErrConversationTurnInvalid
	}
}

type conversationTurnOutboxPayload struct {
	Version          string                `json:"version"`
	TurnID           modulecore.TurnID     `json:"turn_id"`
	TraceID          modulecore.TraceID    `json:"trace_id"`
	RootTaskID       modulecore.TaskID     `json:"root_task_id"`
	SessionID        string                `json:"session_id"`
	OwnerID          string                `json:"owner_id"`
	ThreadID         modulecore.ThreadID   `json:"thread_id"`
	ThreadSeq        modulecore.ThreadSeq  `json:"thread_seq"`
	ThreadKind       modulecore.ThreadKind `json:"thread_kind"`
	ClosedThreadID   modulecore.ThreadID   `json:"closed_thread_id,omitempty"`
	ClosedThreadSeq  modulecore.ThreadSeq  `json:"closed_thread_seq,omitempty"`
	ClosedThreadKind modulecore.ThreadKind `json:"closed_thread_kind,omitempty"`
	UserMessageID    modulecore.MessageID  `json:"user_message_id"`
	AgentMessageID   modulecore.MessageID  `json:"agent_message_id"`
	Target           string                `json:"target"`
	PayloadSHA256    string                `json:"payload_sha256"`
}

func decodeConversationTurnOutboxPayload(outbox *domconv.ConversationTurnOutbox) (conversationTurnOutboxPayload, error) {
	if outbox == nil || strings.TrimSpace(outbox.PayloadJSON) == "" {
		return conversationTurnOutboxPayload{}, domconv.ErrConversationTurnInvalid
	}
	var payload conversationTurnOutboxPayload
	decoder := json.NewDecoder(strings.NewReader(outbox.PayloadJSON))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&payload); err != nil {
		return payload, domconv.ErrConversationTurnInvalid
	}
	var trailing interface{}
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return payload, domconv.ErrConversationTurnInvalid
	}
	canonical, err := json.Marshal(payload)
	if err != nil || !bytes.Equal(canonical, []byte(outbox.PayloadJSON)) {
		return payload, domconv.ErrConversationTurnInvalid
	}
	if err := validateConversationThreadTuple(payload.ThreadID, payload.ThreadSeq, payload.ThreadKind, true); err != nil {
		return payload, err
	}
	if err := validateConversationThreadTuple(outbox.ThreadID, outbox.ThreadSeq, outbox.ThreadKind, true); err != nil {
		return payload, err
	}
	if err := validateConversationThreadTuple(payload.ClosedThreadID, payload.ClosedThreadSeq, payload.ClosedThreadKind, false); err != nil {
		return payload, err
	}
	if err := validateConversationThreadTuple(outbox.ClosedThreadID, outbox.ClosedThreadSeq, outbox.ClosedThreadKind, false); err != nil {
		return payload, err
	}
	if payload.TurnID.Validate() != nil || payload.TraceID.Validate() != nil || payload.RootTaskID.Validate() != nil || payload.UserMessageID.Validate() != nil || payload.AgentMessageID.Validate() != nil || payload.UserMessageID == payload.AgentMessageID ||
		outbox.TurnID.Validate() != nil || outbox.TraceID.Validate() != nil || outbox.RootTaskID.Validate() != nil {
		return payload, domconv.ErrConversationTurnInvalid
	}
	if payload.Version != "rencrow.conversation_turn_outbox.v2" || payload.TurnID != outbox.TurnID || payload.TraceID != outbox.TraceID || payload.RootTaskID != outbox.RootTaskID || payload.SessionID != outbox.SessionID || strings.TrimSpace(payload.OwnerID) == "" || payload.ThreadID != outbox.ThreadID || payload.ThreadSeq != outbox.ThreadSeq || payload.ThreadKind != outbox.ThreadKind || payload.Target != outbox.Target || payload.PayloadSHA256 != outbox.PayloadSHA256 {
		return payload, domconv.ErrConversationTurnInvalid
	}
	if payload.ClosedThreadID != outbox.ClosedThreadID || payload.ClosedThreadSeq != outbox.ClosedThreadSeq || payload.ClosedThreadKind != outbox.ClosedThreadKind {
		return payload, domconv.ErrConversationTurnInvalid
	}
	return payload, nil
}

func validateConversationThreadTuple(threadID modulecore.ThreadID, threadSeq modulecore.ThreadSeq, threadKind modulecore.ThreadKind, required bool) error {
	if threadID == "" {
		if required || threadSeq != 0 || threadKind != "" {
			return domconv.ErrConversationTurnInvalid
		}
		return nil
	}
	if threadID.Validate() != nil || threadSeq.Validate() != nil || threadKind.Validate() != nil {
		return domconv.ErrConversationTurnInvalid
	}
	return nil
}

func (r *RealConversationManager) applyRedisConversationProjection(ctx context.Context, outbox *domconv.ConversationTurnOutbox, ownerID string) error {
	if r.redisStore == nil {
		return domconv.ErrConversationTurnUnavailable
	}
	store, ok := r.l1Store.(conversationTurnL1Store)
	if !ok {
		return domconv.ErrConversationTurnUnavailable
	}
	events, err := store.LoadActiveConversationThreadProjection(ctx, outbox.SessionID)
	if err != nil {
		return err
	}
	thread, err := conversationThreadFromL1Projection(events, domconv.ThreadActive)
	if err != nil {
		return err
	}
	if thread.ID != outbox.ThreadID || thread.ThreadSeq != outbox.ThreadSeq || thread.ThreadKind != outbox.ThreadKind {
		return domconv.ErrConversationTurnInvalid
	}
	session, err := r.redisStore.GetSession(ctx, outbox.SessionID)
	if errors.Is(err, domconv.ErrSessionNotFound) {
		session = domconv.NewSessionConversation(outbox.SessionID, strings.TrimSpace(ownerID))
	} else if err != nil {
		return domconv.ErrConversationTurnUnavailable
	}
	if session == nil {
		return domconv.ErrConversationTurnUnavailable
	}
	if strings.TrimSpace(ownerID) != "" {
		session.UserID = strings.TrimSpace(ownerID)
	}
	session.LastThreadID = thread.ID
	session.LastThreadSeq = thread.ThreadSeq
	session.LastThreadKind = thread.ThreadKind
	session.UpdatedAt = time.Now().UTC()
	if err := r.redisStore.SaveThread(ctx, thread); err != nil {
		return domconv.ErrConversationTurnUnavailable
	}
	if err := r.redisStore.SaveSession(ctx, session); err != nil {
		return domconv.ErrConversationTurnUnavailable
	}
	return nil
}

func (r *RealConversationManager) applyConversationThreadFollowers(ctx context.Context, outbox *domconv.ConversationTurnOutbox) error {
	if err := validateConversationThreadTuple(outbox.ClosedThreadID, outbox.ClosedThreadSeq, outbox.ClosedThreadKind, false); err != nil {
		return err
	}
	if outbox.ClosedThreadID == "" || r.redisStore == nil || r.archiveStore == nil {
		return domconv.ErrConversationTurnUnavailable
	}
	store, ok := r.l1Store.(conversationTurnL1Store)
	if !ok {
		return domconv.ErrConversationTurnUnavailable
	}
	archive, ok := r.archiveStore.(conversationThreadArchiveStore)
	if !ok {
		return domconv.ErrConversationTurnUnavailable
	}
	events, err := store.LoadConversationThreadProjection(ctx, outbox.SessionID, outbox.ClosedThreadID)
	if err != nil {
		return err
	}
	thread, err := conversationThreadFromL1Projection(events, domconv.ThreadClosed)
	if err != nil {
		return err
	}
	if thread.ID != outbox.ClosedThreadID || thread.ThreadSeq != outbox.ClosedThreadSeq || thread.ThreadKind != outbox.ClosedThreadKind {
		return domconv.ErrConversationTurnInvalid
	}
	summary, err := archive.GetThreadSummary(ctx, outbox.ClosedThreadID)
	if err != nil && !errors.Is(err, domconv.ErrThreadNotFound) {
		return domconv.ErrConversationTurnUnavailable
	}
	if err != nil || summary == nil {
		residual, generationMode, failureCode := r.generateSummaryResidual(ctx, thread)
		var embedding []float32
		if r.embedder != nil {
			embedding, err = r.embedder.Embed(ctx, residual.Summary)
			if err != nil {
				return domconv.ErrConversationTurnUnavailable
			}
		}
		summary, err = r.persistConversationThreadFollowerSummary(ctx, thread, residual, generationMode, failureCode, embedding)
		if err != nil {
			return err
		}
	}
	if err := validateConversationThreadFollowerSummary(summary, thread); err != nil {
		return err
	}
	if len(summary.Embedding) > 0 {
		if r.vectordbStore == nil {
			return domconv.ErrConversationTurnUnavailable
		}
		if err := r.vectordbStore.SaveThreadSummary(ctx, summary); err != nil {
			return domconv.ErrConversationTurnUnavailable
		}
	}
	redisCtx, redisCancel := context.WithTimeout(ctx, conversationTurnRedisProjectionTimeout)
	defer redisCancel()
	if err := r.redisStore.DeleteThread(redisCtx, thread.ID); err != nil {
		return domconv.ErrConversationTurnUnavailable
	}
	return nil
}

func (r *RealConversationManager) persistConversationThreadFollowerSummary(ctx context.Context, thread *domconv.Thread, residual domconv.SummaryResidual, generationMode, failureCode string, embedding []float32) (*domconv.ThreadSummary, error) {
	if r.archiveStore == nil {
		return nil, domconv.ErrConversationTurnUnavailable
	}
	roles, evidenceSHA256, err := deriveThreadSummaryEvidence(thread)
	if err != nil {
		return nil, domconv.ErrConversationTurnInvalid
	}
	archiveAt, err := stableThreadSummaryTime(thread)
	if err != nil {
		return nil, domconv.ErrConversationTurnInvalid
	}
	receipt := &domconv.ThreadSummaryReceipt{
		SchemaVersion:  domconv.ThreadSummaryReceiptSchemaVersion,
		GenerationMode: generationMode,
		Provider:       strings.TrimSpace(residual.Provider), FailureCode: failureCode,
		EvidenceSHA256: evidenceSHA256, SourceTurnCount: len(thread.Turns), Roles: append([]string(nil), roles...), CreatedAt: archiveAt.UTC(),
	}
	if err := receipt.ValidateForWrite(); err != nil || domconv.ValidateSummaryResidual(residual) != nil {
		return nil, domconv.ErrConversationTurnInvalid
	}
	summary := &domconv.ThreadSummary{
		ThreadID: thread.ID, ThreadSeq: thread.ThreadSeq, ThreadKind: thread.ThreadKind,
		SessionID: thread.SessionID, Domain: thread.Domain,
		Summary: residual.Summary, Keywords: append([]string(nil), residual.Keywords...), Roles: append([]string(nil), roles...), Receipt: receipt,
		Embedding: append([]float32(nil), embedding...), StartTime: thread.StartTime, EndTime: archiveAt.UTC(),
	}
	if err := r.archiveStore.SaveThreadSummaryWithReceipt(ctx, summary, receipt); err != nil {
		return nil, domconv.ErrConversationTurnUnavailable
	}
	return summary, nil
}

func validateConversationThreadFollowerSummary(summary *domconv.ThreadSummary, thread *domconv.Thread) error {
	if summary == nil || thread == nil || summary.ThreadID != thread.ID || summary.ThreadSeq != thread.ThreadSeq || summary.ThreadKind != thread.ThreadKind || summary.SessionID != thread.SessionID || summary.Receipt == nil {
		return domconv.ErrConversationTurnInvalid
	}
	roles, evidence, err := deriveThreadSummaryEvidence(thread)
	if err != nil || summary.Domain != thread.Domain || summary.Receipt.ValidateForWrite() != nil || summary.Receipt.EvidenceSHA256 != evidence || summary.Receipt.SourceTurnCount != len(thread.Turns) || !sameStringSlice(summary.Receipt.Roles, roles) || !sameStringSlice(summary.Roles, roles) {
		return domconv.ErrConversationTurnInvalid
	}
	return nil
}

func conversationThreadFromL1Projection(events []l1sqlite.L1MemoryEvent, status domconv.ThreadStatus) (*domconv.Thread, error) {
	if len(events) < 2 || len(events) > 12 || len(events)%2 != 0 {
		return nil, domconv.ErrConversationTurnInvalid
	}
	if status != domconv.ThreadActive && status != domconv.ThreadClosed {
		return nil, domconv.ErrConversationTurnInvalid
	}
	thread := &domconv.Thread{ID: events[0].ThreadID, ThreadSeq: events[0].ThreadSeq, ThreadKind: events[0].ThreadKind, SessionID: events[0].SessionID, Domain: stringMeta(events[0].Meta, "domain"), Turns: make([]domconv.Message, 0, len(events)), Targets: []string{}, Cooldown: map[string]int{}, StartTime: events[0].CreatedAt.UTC(), Status: status}
	if thread.ID.Validate() != nil || thread.ThreadSeq.Validate() != nil || thread.ThreadKind.Validate() != nil || modulecore.SessionID(thread.SessionID).Validate() != nil || thread.Domain == "" {
		return nil, domconv.ErrConversationTurnInvalid
	}
	for _, event := range events {
		if event.ThreadID != thread.ID || event.ThreadSeq != thread.ThreadSeq || event.ThreadKind != thread.ThreadKind || event.SessionID != thread.SessionID {
			return nil, domconv.ErrConversationTurnInvalid
		}
		thread.Turns = append(thread.Turns, domconv.Message{Speaker: event.Speaker, Msg: event.Message, Timestamp: event.CreatedAt.UTC(), Meta: cloneConversationTurnMeta(event.Meta)})
		if event.CreatedAt.Before(thread.StartTime) {
			thread.StartTime = event.CreatedAt.UTC()
		}
	}
	end := thread.Turns[len(thread.Turns)-1].Timestamp
	if status == domconv.ThreadClosed {
		thread.EndTime = &end
	}
	return thread, nil
}

func cloneConversationTurnMeta(meta map[string]interface{}) map[string]interface{} {
	if meta == nil {
		return nil
	}
	copyMeta := make(map[string]interface{}, len(meta))
	for key, value := range meta {
		copyMeta[key] = value
	}
	return copyMeta
}

func stringMeta(meta map[string]interface{}, key string) string {
	if meta == nil {
		return ""
	}
	value, _ := meta[key].(string)
	return strings.TrimSpace(value)
}

func sameStringSlice(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}

func conversationTurnOutboxKey(turnID modulecore.TurnID, target string) string {
	return string(turnID) + "\x00" + target
}

func conversationTurnFollowerErrorCode(err error) domconv.ConversationTurnErrorCode {
	switch {
	case errors.Is(err, domconv.ErrConversationTurnInvalid):
		return domconv.ConversationTurnErrorInvalid
	case errors.Is(err, domconv.ErrConversationTurnConflict):
		return domconv.ConversationTurnErrorConflict
	case errors.Is(err, domconv.ErrConversationTurnInternal):
		return domconv.ConversationTurnErrorInternal
	default:
		return domconv.ConversationTurnErrorUnavailable
	}
}

func failedConversationTurnManagerResult(request domconv.ConversationTurnRequest, code domconv.ConversationTurnErrorCode) domconv.ConversationTurnResult {
	return domconv.ConversationTurnResult{
		TurnID: request.TurnID, TraceID: request.TraceID, RootTaskID: request.RootTaskID,
		UserMessageID: request.UserMessageID, AgentMessageID: request.AgentMessageID,
		MessageIDs: []string{string(request.UserMessageID), string(request.AgentMessageID)},
		SessionID:  strings.TrimSpace(request.SessionID), Status: domconv.ConversationTurnFailed, ErrorCode: code,
	}
}
