package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/boardcommunication"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/agentheartbeat"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/conversationruntime"
	"github.com/Nyukimin/RenCrow_CORE/internal/domain/agent"
	domainconversation "github.com/Nyukimin/RenCrow_CORE/internal/domain/conversation"
	"github.com/Nyukimin/RenCrow_CORE/internal/domain/llm"
	"github.com/Nyukimin/RenCrow_CORE/internal/domain/session"
	"github.com/Nyukimin/RenCrow_CORE/internal/domain/superagent"
	domaintask "github.com/Nyukimin/RenCrow_CORE/internal/domain/task"
	"github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/eventstore"
	modulecore "github.com/Nyukimin/RenCrow_CORE/modules/core"
)

var ErrBoardCommunicationCompositionUnavailable = errors.New("BOARD communication composition unavailable")

const boardInboxQueueSnapshotLimit = 5000

const (
	// An exact canonical mismatch is not a transient timeout. Preserve the
	// unacknowledged item, avoid hot retry, and let other valid work progress.
	boardInboxStructuralRetryBase = 5 * time.Minute
	boardInboxStructuralRetryMax  = 30 * time.Minute
)

type scheduledBoardInboxQueueItem struct {
	WorkID    string
	Title     string
	Priority  domaintask.Priority
	CreatedAt time.Time
	NotBefore *time.Time
}

// boardCommunicationCompositionStore is one existing EventStore handle for
// the pin, owner admission and Mio outcome journal, peer acceptance, and B2
// publication delivery. It adds no persistence surface of its own.
type boardCommunicationCompositionStore interface {
	ReadBoardConnectionPin(context.Context) (eventstore.BoardConnectionPin, bool, error)
	PinBoardConnection(context.Context, eventstore.BoardConnectionPin) (eventstore.BoardConnectionPin, error)
	ReadBoardOwnerRequestStatus(context.Context, eventstore.BoardPublicationScope, modulecore.TurnID) (eventstore.BoardOwnerRequestReadback, bool, error)
	ReserveBoardOwnerRequest(context.Context, eventstore.BoardOwnerRequestReservationInput) (eventstore.BoardOwnerRequestReservation, error)
	AcceptBoardOwnerRequest(context.Context, eventstore.BoardOwnerRequestAcceptInput) (eventstore.AcceptedTurn, error)
	ReadSessionState(context.Context, modulecore.SessionID, string) (eventstore.SessionState, bool, error)
	ReadCompleteSessionTail(context.Context, modulecore.SessionID, modulecore.EventSeq) (eventstore.CanonicalTail, error)
	ReadBoardPeerThreadSession(context.Context, eventstore.BoardPeerThreadSessionKey) (eventstore.BoardPeerThreadSessionBinding, bool, error)
	BindBoardPeerThreadSession(context.Context, eventstore.BoardPeerThreadSessionBinding) (eventstore.BoardPeerThreadSessionBinding, error)
	FindAcceptedBoardPeerRequest(context.Context, eventstore.BoardPeerRequestSource) (eventstore.AcceptedTurn, bool, error)
	AcceptBoardPeerRequest(context.Context, eventstore.BoardPeerRequestAcceptInput) (eventstore.AcceptedTurn, error)
	ReadPendingBoardOwnerRequests(context.Context, eventstore.BoardPublicationScope, modulecore.EventSeq, int) (eventstore.BoardOwnerRequestPendingPage, error)
	ReadPendingBoardOwnerRequestsForResponder(context.Context, eventstore.BoardPublicationScope, string, modulecore.EventSeq, int) (eventstore.BoardOwnerRequestPendingPage, error)
	ReadBoardOwnerRequestStatusForResponder(context.Context, eventstore.BoardPublicationScope, modulecore.TurnID, string) (eventstore.BoardOwnerRequestReadback, bool, error)
	LoadBoardPublicationByTurn(context.Context, eventstore.BoardPublicationTurnLookupInput) (eventstore.BoardPublicationOutcome, bool, error)
	LoadBoardPublicationByParentMessage(context.Context, eventstore.BoardPublicationLookupInput) (eventstore.BoardPublicationOutcome, bool, error)
	NextBoardPublicationDue(context.Context, eventstore.BoardPublicationScope, time.Time) (time.Time, error)
	RecordBoardTerminalReply(context.Context, eventstore.BoardTerminalReplySource) (eventstore.BoardTerminalReplyReceipt, bool, error)
	conversationruntime.BoardOwnerRequestJournal
	conversationruntime.ExternalTurnJournal
	boardPublicationDeliveryJournal
}

var _ boardCommunicationCompositionStore = (*eventstore.SQLiteStore)(nil)

type boardCommunicationCanonicalSessionOwner interface {
	LoadOrCreateCanonicalForOwner(context.Context, string, domainconversation.ChannelAddress, string, time.Time) (session.CanonicalSessionOwnerResolution, error)
}

type boardCommunicationConversationProvider interface {
	GenerateConversation(context.Context, domainconversation.ConversationScope, llm.GenerateRequest) (llm.GenerateResponse, error)
}

// boardCommunicationPeerCallbacks are the typed EventStore/read-view and
// external-only runtime seams. The private claim is forwarded only with the
// exact accepted request and canonical source that produced it.
type boardCommunicationPeerCallbacks struct {
	FindAccepted     func(context.Context, boardInboxSource) (conversationruntime.ReadViewRequest, bool, error)
	Accept           func(context.Context, boardInboxSource) (conversationruntime.ReadViewRequest, error)
	Process          func(context.Context, conversationruntime.ReadViewRequest, boardInboxSource, boardInboxClaim, *agent.MioAgent, boardCommunicationConversationProvider) (conversationruntime.TurnResult, error)
	HasOutcome       func(context.Context, conversationruntime.ReadViewRequest) (bool, error)
	Correlate        func(context.Context, boardInboxSource) (bool, error)
	ValidateFollowup func(context.Context, boardInboxSource) (bool, error)
}

type boardCommunicationCompositionDeps struct {
	Store                  boardCommunicationCompositionStore
	Sessions               boardCommunicationCanonicalSessionOwner
	Mio                    *agent.MioAgent
	PeerChat               *agent.BoardPeerChatRuntime
	OwnerRequestChat       *agent.BoardPeerChatRuntime
	Conversation           boardCommunicationConversationProvider
	Peer                   boardCommunicationPeerCallbacks
	Client                 *boardcommunication.Client
	Pin                    eventstore.BoardConnectionPin
	InboxScope             boardInboxScope
	UsePrincipalScopedPins bool
	ActorAdmission         conversationruntime.ActorAdmission
	Service                *boardCommunicationService
	Now                    func() time.Time
	OwnerID                string
	ActorID                string
	AllowedChannelIDs      []string
	AllowedPeerIDs         []string
}

type boardCommunicationComposition struct {
	deps                        boardCommunicationCompositionDeps
	ownerMio                    *conversationruntime.BoardOwnerRequestRuntime
	ownerAgent                  *conversationruntime.BoardOwnerRequestRuntime
	ownerRequestActorID         string
	peerMio                     *conversationruntime.Runtime
	peerResponder               *agent.BoardPeerChatRuntime
	peerOwner                   boardInboxOwner
	boardClient                 *boardcommunication.Client
	ownerPendingAfter           modulecore.EventSeq
	deferredMu                  sync.Mutex
	deferredInboxItems          map[string]time.Time
	structuralInboxFailures     map[string]uint8
	yieldAfterStructuralFailure bool
}

func newBoardCommunicationComposition(deps boardCommunicationCompositionDeps) (*boardCommunicationComposition, error) {
	if deps.Store == nil || deps.Sessions == nil || deps.Client == nil || deps.Service == nil || deps.Now == nil || deps.OwnerID == "" {
		return nil, ErrBoardCommunicationCompositionUnavailable
	}
	var ownerRuntime *conversationruntime.BoardOwnerRequestRuntime
	var peerComposer conversationruntime.PromptComposer
	var peerGenerator conversationruntime.EmissionGenerator
	responderActorID := ""
	if deps.PeerChat == nil {
		if deps.Mio == nil || deps.Conversation == nil || deps.ActorID == "" || deps.UsePrincipalScopedPins {
			return nil, ErrBoardCommunicationCompositionUnavailable
		}
		var err error
		ownerRuntime, err = conversationruntime.NewBoardOwnerRequestRuntime(conversationruntime.BoardOwnerRequestRuntimeDependencies{
			Composer: deps.Mio,
			Generator: agent.NewMioEmissionGenerator(responseFirstConversationProvider{
				provider: deps.Conversation,
			}),
			Journal: deps.Store, ActorAdmission: deps.ActorAdmission,
			PolicyVersion: responseFirstPolicyVer,
		})
		if err != nil {
			return nil, ErrBoardCommunicationCompositionUnavailable
		}
		peerComposer = deps.Mio
		peerGenerator = agent.NewMioEmissionGenerator(responseFirstConversationProvider{provider: deps.Conversation})
	} else {
		responderActorID = string(deps.PeerChat.Actor())
		if !domainconversation.IsExternalPeerResponderActor(responderActorID) ||
			responderActorID != deps.InboxScope.ResponderActorID || responderActorID != deps.Pin.PrincipalID ||
			!deps.UsePrincipalScopedPins || deps.PeerChat.Composer == nil || deps.PeerChat.Generator == nil {
			return nil, ErrBoardCommunicationCompositionUnavailable
		}
		peerComposer = deps.PeerChat.Composer
		peerGenerator = deps.PeerChat.Generator
	}
	peerRuntime, err := conversationruntime.NewExternalRuntime(conversationruntime.RuntimeDependencies{
		ReadViews:                conversationruntime.NewReadViewService(boardCommunicationCanonicalTailReader{store: deps.Store}),
		Composer:                 peerComposer,
		Generator:                peerGenerator,
		ExternalJournal:          deps.Store,
		ExternalResponderActorID: responderActorID,
		ActorAdmission:           deps.ActorAdmission,
		Config:                   conversationruntime.RuntimeConfig{PolicyVersion: responseFirstPolicyVer},
	})
	if err != nil {
		return nil, ErrBoardCommunicationCompositionUnavailable
	}
	var ownerAgent *conversationruntime.BoardOwnerRequestRuntime
	ownerRequestActorID := ""
	if deps.OwnerRequestChat != nil {
		ownerRequestActorID = string(deps.OwnerRequestChat.Actor())
		principalActorID, principalIsInternal := domainconversation.BoardCommunicationMeetingInternalActorID(deps.Pin.PrincipalID)
		if !principalIsInternal || ownerRequestActorID != principalActorID ||
			deps.OwnerRequestChat.Purpose() != domainconversation.PurposeBoardOwnerRequest ||
			(ownerRequestActorID == "mio" && (deps.UsePrincipalScopedPins || deps.InboxScope.ResponderActorID != "")) ||
			(ownerRequestActorID != "mio" && (!deps.UsePrincipalScopedPins || deps.InboxScope.ResponderActorID != ownerRequestActorID)) {
			return nil, ErrBoardCommunicationCompositionUnavailable
		}
		ownerAgent, err = conversationruntime.NewBoardOwnerRequestRuntime(conversationruntime.BoardOwnerRequestRuntimeDependencies{
			Composer: deps.OwnerRequestChat.Composer, Generator: deps.OwnerRequestChat.Generator,
			Journal: deps.Store, ActorAdmission: deps.ActorAdmission,
			PolicyVersion: responseFirstPolicyVer, TargetActorID: ownerRequestActorID,
		})
		if err != nil {
			return nil, ErrBoardCommunicationCompositionUnavailable
		}
	}
	composition := &boardCommunicationComposition{
		deps: deps, ownerMio: ownerRuntime, ownerAgent: ownerAgent, ownerRequestActorID: ownerRequestActorID,
		peerMio: peerRuntime, peerResponder: deps.PeerChat, boardClient: deps.Client,
	}
	callbacks := deps.Peer
	if callbacks.FindAccepted == nil {
		callbacks.FindAccepted = composition.findAcceptedPeerRequest
	}
	if callbacks.Accept == nil {
		callbacks.Accept = composition.acceptPeerRequest
	}
	if callbacks.Process == nil {
		callbacks.Process = composition.processClaimedPeerRequest
	}
	if callbacks.HasOutcome == nil {
		callbacks.HasOutcome = composition.hasDurablePeerOutcome
	}
	if callbacks.Correlate == nil {
		callbacks.Correlate = composition.correlateTerminalPeerReply
	}
	if callbacks.ValidateFollowup == nil {
		callbacks.ValidateFollowup = composition.validateBrowserReplyFollowup
	}
	composition.peerOwner = boardCommunicationPeerOwner{
		callbacks: callbacks, mio: deps.Mio, conversation: deps.Conversation,
	}
	return composition, nil
}

// acceptOwnerRequest is the authenticated owner callback. The implementation
// must reserve, resolve the existing canonical Session, durably accept, and
// only then signal the optional local processor.
func (c *boardCommunicationComposition) acceptOwnerRequest(ctx context.Context, ownerID string, request boardOwnerHTTPRequest) (boardOwnerHTTPAcceptedReceipt, error) {
	if c == nil || c.ownerMio == nil || ctx == nil || c.deps.Store == nil || c.deps.Sessions == nil || c.deps.Now == nil ||
		ownerID == "" || ownerID != c.deps.OwnerID || !validBoardOwnerHTTPRequestForComposition(request, c.deps.AllowedChannelIDs, c.deps.AllowedPeerIDs) {
		return boardOwnerHTTPAcceptedReceipt{}, errBoardOwnerHTTPInvalid
	}
	if err := ctx.Err(); err != nil {
		return boardOwnerHTTPAcceptedReceipt{}, err
	}
	pin, found, err := c.deps.Store.ReadBoardConnectionPin(ctx)
	if err != nil {
		return boardOwnerHTTPAcceptedReceipt{}, err
	}
	if !found || !sameBoardCommunicationPin(pin, c.deps.Pin) || pin.OwnerID != ownerID {
		return boardOwnerHTTPAcceptedReceipt{}, errBoardOwnerHTTPNotFound
	}
	return c.acceptOwnerRequestWithPin(ctx, ownerID, request, pin, "", c.deps.ActorID)
}

func (c *boardCommunicationComposition) ownerHTTPCallbacks() boardOwnerHTTPCallbacks {
	return boardOwnerHTTPCallbacks{
		Accept: c.acceptOwnerRequest, Status: c.ownerRequestStatus,
		AgentAccept: c.acceptAgentOwnerRequest, AgentStatus: c.agentOwnerRequestStatus,
	}
}

func (c *boardCommunicationComposition) ownerRequestStatus(ctx context.Context, ownerID string, turnID modulecore.TurnID) (boardOwnerHTTPStatusReceipt, bool, error) {
	if c == nil || c.ownerMio == nil || ctx == nil || ownerID == "" || ownerID != c.deps.OwnerID || turnID.Validate() != nil {
		return boardOwnerHTTPStatusReceipt{}, false, errBoardOwnerHTTPNotFound
	}
	return readBoardOwnerHTTPStatus(ctx, c.deps.Store, ownerID, turnID, c.deps.Pin.PrincipalID, c.deps.Pin.CutoverAt)
}

func (c *boardCommunicationComposition) acceptAgentOwnerRequest(ctx context.Context, ownerID string, request boardOwnerHTTPRequest) (boardOwnerHTTPAcceptedReceipt, error) {
	if c == nil || c.ownerAgent == nil || c.deps.OwnerRequestChat == nil || ctx == nil ||
		c.deps.Store == nil || c.deps.Sessions == nil || c.deps.Client == nil || c.deps.Now == nil ||
		ownerID == "" || ownerID != c.deps.OwnerID || request.ActorID != c.ownerRequestActorID ||
		!validBoardAgentOwnerHTTPRequestForComposition(request, c.ownerRequestActorID, c.deps.InboxScope.Pin, c.deps.InboxScope) {
		return boardOwnerHTTPAcceptedReceipt{}, errBoardOwnerHTTPInvalid
	}
	if err := ctx.Err(); err != nil {
		return boardOwnerHTTPAcceptedReceipt{}, err
	}
	pin, found, err := readBoardConnectionPinForPrincipal(ctx, c.deps.Store, c.deps.Pin.PrincipalID, c.deps.UsePrincipalScopedPins)
	if err != nil {
		return boardOwnerHTTPAcceptedReceipt{}, err
	}
	if !found || !sameBoardCommunicationPin(pin, c.deps.Pin) || pin.OwnerID != ownerID {
		return boardOwnerHTTPAcceptedReceipt{}, errBoardOwnerHTTPNotFound
	}
	identity, err := c.deps.Client.ReadConnection(ctx)
	if err != nil {
		return boardOwnerHTTPAcceptedReceipt{}, err
	}
	if identity.PrincipalID != pin.PrincipalID || identity.JournalInstanceID != pin.JournalInstanceID {
		return boardOwnerHTTPAcceptedReceipt{}, boardcommunication.ErrConnectionIdentityMismatch
	}
	contexts, err := c.deps.Client.ListContexts(ctx)
	if err != nil {
		return boardOwnerHTTPAcceptedReceipt{}, err
	}
	if !containsBoardDeliveryContext(contexts, request.ChannelID) {
		return boardOwnerHTTPAcceptedReceipt{}, errBoardOwnerHTTPNotFound
	}
	return c.acceptOwnerRequestWithPin(ctx, ownerID, request, pin, c.ownerRequestActorID, boardCommunicationOwnerActor)
}

func (c *boardCommunicationComposition) acceptOwnerRequestWithPin(
	ctx context.Context,
	ownerID string,
	request boardOwnerHTTPRequest,
	pin eventstore.BoardConnectionPin,
	targetActorID string,
	admissionActorID string,
) (boardOwnerHTTPAcceptedReceipt, error) {
	source := conversationruntime.BoardOwnerRequestSource{
		OwnerID: ownerID, BoardInstanceID: pin.JournalInstanceID, CorePrincipalID: pin.PrincipalID,
		TargetActorID: targetActorID, ChannelID: request.ChannelID, PeerPrincipalID: request.PeerID,
		Title: request.Title, IdempotencyKey: request.IdempotencyKey,
	}
	reservation, err := c.deps.Store.ReserveBoardOwnerRequest(ctx, eventstore.BoardOwnerRequestReservationInput{
		Source: source, ActorID: admissionActorID, Instruction: request.Instruction, Now: c.deps.Now().UTC(),
	})
	if err != nil {
		return boardOwnerHTTPAcceptedReceipt{}, boardOwnerRequestHTTPError(err)
	}
	address, err := boardOwnerRequestSessionAddress(reservation.Source)
	if err != nil {
		return boardOwnerHTTPAcceptedReceipt{}, errBoardOwnerHTTPInvalid
	}
	admittedAt := reservation.AdmittedAt.UTC()
	resolution, err := resolveBoardCanonicalSession(ctx, c.deps.Sessions, admittedAt.Format("2006-01-02"), address, ownerID, admittedAt)
	if err != nil {
		return boardOwnerHTTPAcceptedReceipt{}, err
	}
	if resolution.Session == nil || resolution.BoundOwnerID != ownerID ||
		(resolution.Status != session.CanonicalSessionOwnerCreated && resolution.Status != session.CanonicalSessionOwnerMatched) {
		return boardOwnerHTTPAcceptedReceipt{}, errBoardOwnerHTTPNotFound
	}
	state, stateFound, err := c.deps.Store.ReadSessionState(ctx, modulecore.SessionID(resolution.Session.ID()), ownerID)
	if err != nil {
		return boardOwnerHTTPAcceptedReceipt{}, err
	}
	generationEpoch := int64(1)
	createNewSession := !stateFound
	if stateFound {
		if state.SessionID != modulecore.SessionID(resolution.Session.ID()) || state.OwnerID != ownerID ||
			state.RuntimeVersion != conversationruntime.ConversationRuntimeV2 || state.GenerationEpoch <= 0 {
			return boardOwnerHTTPAcceptedReceipt{}, errBoardOwnerHTTPConflict
		}
		generationEpoch = state.GenerationEpoch
	}
	accepted, err := c.deps.Store.AcceptBoardOwnerRequest(ctx, eventstore.BoardOwnerRequestAcceptInput{
		Reservation: reservation, ActorID: admissionActorID, Instruction: request.Instruction,
		SessionID: modulecore.SessionID(resolution.Session.ID()), RuntimeVersion: conversationruntime.ConversationRuntimeV2,
		GenerationEpoch: generationEpoch, CreateNewSession: createNewSession,
	})
	if err != nil {
		return boardOwnerHTTPAcceptedReceipt{}, err
	}
	if accepted.TriggerKind != "board_owner_request" || accepted.ActorID != admissionActorID ||
		accepted.SessionID != modulecore.SessionID(resolution.Session.ID()) || (accepted.State != "accepted" && accepted.State != "completed") ||
		accepted.InputEvent.EventType != "conversation.board_owner_request" || accepted.InputEvent.SessionID != accepted.SessionID ||
		accepted.InputEvent.TurnID != accepted.TurnID || accepted.InputEvent.MessageID != accepted.InputMessageID ||
		accepted.TurnID.Validate() != nil || accepted.SessionID.Validate() != nil || accepted.InputMessageID.Validate() != nil ||
		accepted.InputEvent.TraceID.Validate() != nil || !accepted.InputEvent.OccurredAt.Equal(reservation.AdmittedAt) {
		return boardOwnerHTTPAcceptedReceipt{}, errBoardOwnerHTTPConflict
	}
	receipt := boardOwnerHTTPAcceptedReceipt{
		OwnerID: ownerID, SessionID: accepted.SessionID, TurnID: accepted.TurnID,
		TraceID: accepted.InputEvent.TraceID, InputMessageID: accepted.InputMessageID,
		AcceptedAt: accepted.InputEvent.OccurredAt.UTC(), Durable: true,
	}
	if !validBoardOwnerHTTPAcceptedReceipt(receipt, ownerID) {
		return boardOwnerHTTPAcceptedReceipt{}, errBoardOwnerHTTPConflict
	}
	c.deps.Service.NotifyDurableAcceptance()
	return receipt, nil
}

func (c *boardCommunicationComposition) agentOwnerRequestStatus(ctx context.Context, ownerID string, turnID modulecore.TurnID) (boardOwnerHTTPStatusReceipt, bool, error) {
	if c == nil || c.ownerAgent == nil || c.deps.OwnerRequestChat == nil {
		return boardOwnerHTTPStatusReceipt{}, false, errBoardOwnerHTTPNotFound
	}
	return readBoardOwnerAgentHTTPStatus(ctx, c.deps.Store, ownerID, turnID, c.deps.Pin.PrincipalID,
		c.deps.Pin.CutoverAt, c.ownerRequestActorID, c.deps.UsePrincipalScopedPins)
}

type boardCommunicationPeerOwner struct {
	callbacks    boardCommunicationPeerCallbacks
	mio          *agent.MioAgent
	conversation boardCommunicationConversationProvider
}

func (o boardCommunicationPeerOwner) FindAcceptedBoardRequest(ctx context.Context, source boardInboxSource) (conversationruntime.ReadViewRequest, bool, error) {
	if o.callbacks.FindAccepted == nil {
		return conversationruntime.ReadViewRequest{}, false, ErrBoardCommunicationCompositionUnavailable
	}
	return o.callbacks.FindAccepted(ctx, source)
}

func (o boardCommunicationPeerOwner) AcceptBoardRequest(ctx context.Context, source boardInboxSource) (conversationruntime.ReadViewRequest, error) {
	if o.callbacks.Accept == nil {
		return conversationruntime.ReadViewRequest{}, ErrBoardCommunicationCompositionUnavailable
	}
	return o.callbacks.Accept(ctx, source)
}

func (o boardCommunicationPeerOwner) ProcessClaimedBoardRequest(ctx context.Context, accepted conversationruntime.ReadViewRequest, source boardInboxSource, claim boardInboxClaim) (conversationruntime.TurnResult, error) {
	if o.callbacks.Process == nil {
		return conversationruntime.TurnResult{}, ErrBoardCommunicationCompositionUnavailable
	}
	return o.callbacks.Process(ctx, accepted, source, claim, o.mio, o.conversation)
}

func (o boardCommunicationPeerOwner) HasDurableBoardOutcome(ctx context.Context, accepted conversationruntime.ReadViewRequest) (bool, error) {
	if o.callbacks.HasOutcome == nil {
		return false, ErrBoardCommunicationCompositionUnavailable
	}
	return o.callbacks.HasOutcome(ctx, accepted)
}

func (o boardCommunicationPeerOwner) CorrelateTerminalBoardReply(ctx context.Context, source boardInboxSource) (bool, error) {
	if o.callbacks.Correlate == nil {
		return false, ErrBoardCommunicationCompositionUnavailable
	}
	return o.callbacks.Correlate(ctx, source)
}

func (o boardCommunicationPeerOwner) ValidateBrowserReplyFollowup(ctx context.Context, source boardInboxSource) (bool, error) {
	if o.callbacks.ValidateFollowup == nil {
		return false, ErrBoardCommunicationCompositionUnavailable
	}
	return o.callbacks.ValidateFollowup(ctx, source)
}

func (c *boardCommunicationComposition) findAcceptedPeerRequest(ctx context.Context, source boardInboxSource) (conversationruntime.ReadViewRequest, bool, error) {
	if c == nil || ctx == nil || c.deps.Store == nil {
		return conversationruntime.ReadViewRequest{}, false, ErrBoardCommunicationCompositionUnavailable
	}
	if err := c.validateResponderBinding(source.Binding); err != nil {
		return conversationruntime.ReadViewRequest{}, false, err
	}
	peerSource, err := boardPeerRequestSource(c.deps.InboxScope.Pin, source)
	if err != nil {
		return conversationruntime.ReadViewRequest{}, false, err
	}
	accepted, found, err := c.deps.Store.FindAcceptedBoardPeerRequest(ctx, peerSource)
	if err != nil || !found {
		return conversationruntime.ReadViewRequest{}, found, err
	}
	request, err := c.readAcceptedPeerRequest(ctx, accepted, source)
	if err != nil {
		return conversationruntime.ReadViewRequest{}, false, err
	}
	return request, true, nil
}

func (c *boardCommunicationComposition) acceptPeerRequest(ctx context.Context, source boardInboxSource) (conversationruntime.ReadViewRequest, error) {
	if c == nil || ctx == nil || c.deps.Store == nil || c.deps.Sessions == nil {
		return conversationruntime.ReadViewRequest{}, ErrBoardCommunicationCompositionUnavailable
	}
	if err := c.validateResponderBinding(source.Binding); err != nil {
		return conversationruntime.ReadViewRequest{}, err
	}
	peerSource, err := boardPeerRequestSource(c.deps.InboxScope.Pin, source)
	if err != nil {
		return conversationruntime.ReadViewRequest{}, err
	}
	key := eventstore.BoardPeerThreadSessionKey{
		Scope: peerSource.Scope, ChannelID: source.Binding.ChannelID,
		ThreadID: source.Binding.ThreadID, ThreadCreatedAt: source.ThreadCreatedAt.UTC(),
		ResponderActorID: source.Binding.ResponderActorID,
	}
	address, err := boardPeerThreadSessionAddress(key)
	if err != nil {
		return conversationruntime.ReadViewRequest{}, err
	}
	createdAt := source.ThreadCreatedAt.UTC()
	resolution, err := resolveBoardCanonicalSession(ctx, c.deps.Sessions,
		createdAt.Format("2006-01-02"), address, c.deps.OwnerID, createdAt)
	if err != nil {
		return conversationruntime.ReadViewRequest{}, err
	}
	if resolution.Session == nil || resolution.BoundOwnerID != c.deps.OwnerID ||
		(resolution.Status != session.CanonicalSessionOwnerCreated && resolution.Status != session.CanonicalSessionOwnerMatched) {
		return conversationruntime.ReadViewRequest{}, ErrBoardInboxCanonicalMismatch
	}
	resolvedSessionID := modulecore.SessionID(resolution.Session.ID())
	state, stateFound, err := c.deps.Store.ReadSessionState(ctx, resolvedSessionID, c.deps.OwnerID)
	if err != nil {
		return conversationruntime.ReadViewRequest{}, err
	}
	generationEpoch := int64(1)
	createNewSession := !stateFound
	if stateFound {
		if state.SessionID != resolvedSessionID || state.OwnerID != c.deps.OwnerID ||
			state.RuntimeVersion != conversationruntime.ConversationRuntimeV2 || state.GenerationEpoch <= 0 {
			return conversationruntime.ReadViewRequest{}, ErrBoardInboxCanonicalMismatch
		}
		generationEpoch = state.GenerationEpoch
	}
	threadBinding, found, err := c.deps.Store.ReadBoardPeerThreadSession(ctx, key)
	if err != nil {
		return conversationruntime.ReadViewRequest{}, err
	}
	if found && (threadBinding.Key != key || threadBinding.SessionID != resolvedSessionID ||
		(!stateFound && !threadBinding.CreateNewSession)) {
		return conversationruntime.ReadViewRequest{}, ErrBoardInboxCanonicalMismatch
	}
	if !found {
		threadBinding, err = c.deps.Store.BindBoardPeerThreadSession(ctx, eventstore.BoardPeerThreadSessionBinding{
			Key: key, SessionID: resolvedSessionID, CreateNewSession: createNewSession,
		})
		if err != nil {
			return conversationruntime.ReadViewRequest{}, err
		}
		if threadBinding.Key != key || threadBinding.SessionID != resolvedSessionID ||
			threadBinding.CreateNewSession != createNewSession {
			return conversationruntime.ReadViewRequest{}, ErrBoardInboxCanonicalMismatch
		}
	}
	accepted, err := c.deps.Store.AcceptBoardPeerRequest(ctx, eventstore.BoardPeerRequestAcceptInput{
		Source: peerSource, SessionID: threadBinding.SessionID, RuntimeVersion: conversationruntime.ConversationRuntimeV2,
		GenerationEpoch: generationEpoch,
	})
	if err != nil {
		return conversationruntime.ReadViewRequest{}, err
	}
	return c.readAcceptedPeerRequest(ctx, accepted, source)
}

func (c *boardCommunicationComposition) readAcceptedPeerRequest(ctx context.Context, accepted eventstore.AcceptedTurn, source boardInboxSource) (conversationruntime.ReadViewRequest, error) {
	if c == nil || ctx == nil || c.deps.Store == nil {
		return conversationruntime.ReadViewRequest{}, ErrBoardCommunicationCompositionUnavailable
	}
	if err := c.validateResponderBinding(source.Binding); err != nil {
		return conversationruntime.ReadViewRequest{}, err
	}
	if err := validateAcceptedBoardRequest(conversationruntime.ReadViewRequest{
		Principal: conversationruntime.Principal{OwnerID: c.deps.OwnerID, ActorID: accepted.ActorID},
		Session:   conversationruntime.SessionState{OwnerID: c.deps.OwnerID},
		Accepted:  toConversationAcceptedTurn(accepted),
	}, c.deps.InboxScope.Pin, source.Binding); err != nil {
		return conversationruntime.ReadViewRequest{}, err
	}
	state, found, err := c.deps.Store.ReadSessionState(ctx, accepted.SessionID, c.deps.OwnerID)
	if err != nil {
		return conversationruntime.ReadViewRequest{}, err
	}
	if !found || state.SessionID != accepted.SessionID || state.OwnerID != c.deps.OwnerID ||
		state.RuntimeVersion != conversationruntime.ConversationRuntimeV2 ||
		state.GenerationEpoch != accepted.GenerationEpoch || accepted.State == "" {
		return conversationruntime.ReadViewRequest{}, ErrBoardInboxCanonicalMismatch
	}
	request := conversationruntime.ReadViewRequest{
		Principal: conversationruntime.Principal{OwnerID: c.deps.OwnerID, ActorID: accepted.ActorID},
		Session: conversationruntime.SessionState{
			SessionID: state.SessionID, OwnerID: state.OwnerID, RuntimeVersion: state.RuntimeVersion,
			CutoverSeq: state.CutoverSeq, AdmissionSeq: state.AdmissionSeq,
			ProjectionWatermark: state.ProjectionWatermark, GenerationEpoch: state.GenerationEpoch,
		},
		Accepted: toConversationAcceptedTurn(accepted),
	}
	if err := validateAcceptedBoardRequest(request, c.deps.InboxScope.Pin, source.Binding); err != nil {
		return conversationruntime.ReadViewRequest{}, err
	}
	return request, nil
}

func (c *boardCommunicationComposition) processClaimedPeerRequest(
	ctx context.Context,
	accepted conversationruntime.ReadViewRequest,
	source boardInboxSource,
	claim boardInboxClaim,
	mio *agent.MioAgent,
	provider boardCommunicationConversationProvider,
) (conversationruntime.TurnResult, error) {
	if c == nil || ctx == nil || c.peerMio == nil ||
		!claim.LeaseUntil.After(c.deps.Now().UTC()) {
		return conversationruntime.TurnResult{}, ErrBoardCommunicationCompositionUnavailable
	}
	if err := c.validateResponderBinding(source.Binding); err != nil {
		return conversationruntime.TurnResult{}, err
	}
	if c.peerResponder == nil && (mio != c.deps.Mio || provider != c.deps.Conversation) {
		return conversationruntime.TurnResult{}, ErrBoardCommunicationCompositionUnavailable
	}
	if err := validateAcceptedBoardRequest(accepted, c.deps.InboxScope.Pin, source.Binding); err != nil {
		return conversationruntime.TurnResult{}, err
	}
	lookup, err := conversationruntime.ExternalTurnLookupForRequest(accepted)
	if err != nil {
		return conversationruntime.TurnResult{}, err
	}
	committed, found, err := c.deps.Store.LoadExternalCommittedOutcome(ctx, lookup)
	if err != nil {
		return conversationruntime.TurnResult{}, err
	}
	result := conversationruntime.TurnResult{}
	if !found {
		generationDeadline := claim.LeaseUntil.Add(-boardPeerPublicationReserve)
		if !generationDeadline.After(c.deps.Now().UTC()) {
			return result, nil
		}
		generationCtx, cancel := context.WithDeadline(ctx, generationDeadline)
		result = c.peerMio.RunAcceptedTurn(generationCtx, conversationruntime.AcceptedTurnInput{ReadViewRequest: accepted})
		cancel()
		if result.Status != conversationruntime.TurnStatusPublicationPending {
			if errors.Is(result.Cause, context.DeadlineExceeded) && ctx.Err() == nil {
				return result, nil
			}
			if result.Cause != nil {
				return result, result.Cause
			}
			return result, fmt.Errorf("external peer processing ended in state %q", result.Status)
		}
		committed, found, err = c.deps.Store.LoadExternalCommittedOutcome(ctx, lookup)
		if err != nil || !found {
			if err == nil {
				err = conversationruntime.ErrExternalTurnJournalRequired
			}
			return result, err
		}
	} else {
		result = conversationruntime.TurnResult{Status: conversationruntime.TurnStatusPublicationPending, Committed: true}
	}
	if err := conversationruntime.ValidateExternalCommittedBundle(committed, lookup, accepted.Accepted); err != nil {
		return result, err
	}
	if !claim.LeaseUntil.After(c.deps.Now().UTC().Add(boardPeerPublicationReserve)) {
		return result, nil
	}
	progressed, err := runBoardPublicationDelivery(ctx, c.boardClient, c.deps.Store, boardPublicationDeliveryInput{
		Scope: boardPublicationScope(c.deps.InboxScope.Pin), ResponderActorID: source.Binding.ResponderActorID,
		Now: c.deps.Now().UTC(), LeaseDuration: boardPublicationLeaseDuration,
		ClaimHint: &boardPublicationClaimHint{
			Source: source, Claim: claim,
			CanonicalResponseMessageID: committed.PublicationIntent.CanonicalResponseMessageID,
		},
	})
	if err != nil {
		var retryScheduled *boardPublicationRetryScheduledError
		if errors.As(err, &retryScheduled) && ctx.Err() == nil && !errors.Is(err, boardcommunication.ErrConnectionIdentityMismatch) {
			return result, nil
		}
		return result, err
	}
	if progressed && c.deps.Service != nil {
		c.deps.Service.NotifyPublicationSettled()
	}
	return result, nil
}

func (c *boardCommunicationComposition) hasDurablePeerOutcome(ctx context.Context, accepted conversationruntime.ReadViewRequest) (bool, error) {
	if c == nil || ctx == nil || c.deps.Store == nil {
		return false, ErrBoardCommunicationCompositionUnavailable
	}
	if accepted.Principal.OwnerID != c.deps.OwnerID || accepted.Session.OwnerID != c.deps.OwnerID ||
		accepted.Accepted.TriggerKind != "external_peer_message" || accepted.Accepted.SessionID != accepted.Session.SessionID {
		return false, ErrBoardInboxCanonicalMismatch
	}
	lookup, err := conversationruntime.ExternalTurnLookupForRequest(accepted)
	if err != nil {
		return false, ErrBoardInboxCanonicalMismatch
	}
	binding := lookup.SourceBinding
	if c.validateResponderBinding(binding) != nil || binding.BoardInstanceID != c.deps.InboxScope.Pin.JournalInstanceID ||
		binding.RecipientPrincipalID != c.deps.InboxScope.Pin.PrincipalID {
		return false, ErrBoardInboxCanonicalMismatch
	}
	outcome, found, err := c.deps.Store.LoadBoardPublicationByTurn(ctx, eventstore.BoardPublicationTurnLookupInput{
		Scope: boardPublicationScope(c.deps.InboxScope.Pin), SessionID: accepted.Accepted.SessionID,
		TurnID: accepted.Accepted.TurnID, ResponderActorID: binding.ResponderActorID,
	})
	if err != nil || !found {
		return false, err
	}
	if outcome.Scope != boardPublicationScope(c.deps.InboxScope.Pin) || outcome.WorkID == "" ||
		outcome.CanonicalMessage.MessageID == "" || outcome.SendReceipt.MessageID != outcome.CanonicalMessage.MessageID ||
		outcome.CanonicalMessage.SenderPrincipalID != c.deps.InboxScope.Pin.PrincipalID ||
		outcome.CanonicalMessage.ChannelID != binding.ChannelID || outcome.CanonicalMessage.ThreadID != binding.ThreadID ||
		outcome.CanonicalMessage.ReplyTo != binding.MessageID || outcome.ExpectedPeerPrincipalID != binding.SenderPrincipalID ||
		!containsBoardInboxID(outcome.CanonicalMessage.Recipients, binding.SenderPrincipalID) {
		return false, ErrBoardInboxCanonicalMismatch
	}
	return true, nil
}

func (c *boardCommunicationComposition) nextBoardPublicationDue(ctx context.Context, scope eventstore.BoardPublicationScope, now time.Time) (time.Time, error) {
	if c == nil || c.deps.Store == nil {
		return time.Time{}, ErrBoardCommunicationCompositionUnavailable
	}
	actorID := c.publicationResponderActorID()
	if actorID == "" {
		return c.deps.Store.NextBoardPublicationDue(ctx, scope, now)
	}
	if actorID == "mio" {
		return c.deps.Store.NextBoardPublicationDue(ctx, scope, now)
	}
	if !domainconversation.IsExternalPeerResponderActor(actorID) {
		return time.Time{}, ErrBoardCommunicationCompositionUnavailable
	}
	store, ok := c.deps.Store.(interface {
		NextBoardPublicationDueForResponder(context.Context, eventstore.BoardPublicationScope, string, time.Time) (time.Time, error)
	})
	if !ok {
		return time.Time{}, ErrBoardCommunicationCompositionUnavailable
	}
	return store.NextBoardPublicationDueForResponder(ctx, scope, actorID, now)
}

func (c *boardCommunicationComposition) publicationResponderActorID() string {
	if c == nil {
		return ""
	}
	if c.ownerRequestActorID != "" {
		return c.ownerRequestActorID
	}
	if c.peerResponder != nil {
		return string(c.peerResponder.Actor())
	}
	return ""
}

func (c *boardCommunicationComposition) correlateTerminalPeerReply(ctx context.Context, source boardInboxSource) (bool, error) {
	if c == nil || ctx == nil || c.deps.Store == nil {
		return false, ErrBoardCommunicationCompositionUnavailable
	}
	if err := c.validateResponderBinding(source.Binding); err != nil {
		return false, err
	}
	terminalSource, err := boardTerminalReplySource(c.deps.InboxScope.Pin, source)
	if err != nil {
		return false, err
	}
	receipt, recorded, err := c.deps.Store.RecordBoardTerminalReply(ctx, terminalSource)
	if errors.Is(err, eventstore.ErrBoardCommunicationReadbackConflict) {
		return false, nil
	}
	if err != nil || !recorded {
		return false, err
	}
	if receipt.Scope != terminalSource.Scope || receipt.BoardMessageID != terminalSource.Binding.MessageID ||
		receipt.ParentBoardMessageID != terminalSource.Binding.ReplyTo {
		return false, ErrBoardInboxCanonicalMismatch
	}
	return true, nil
}

func (c *boardCommunicationComposition) validateBrowserReplyFollowup(ctx context.Context, source boardInboxSource) (bool, error) {
	if c == nil || ctx == nil || c.deps.Store == nil || source.Message.By != "ren-browser" ||
		source.Message.Kind != "reply" || source.Message.ReplyTo == "" ||
		!superagent.IsPrivateChatQueueActorID(boardInboxScopeActorID(c.deps.InboxScope)) ||
		!containsBoardInboxID(c.deps.InboxScope.AllowedPeerIDs, "ren-browser") {
		return false, nil
	}
	if err := c.validateResponderBinding(source.Binding); err != nil {
		return false, nil
	}
	source.Binding.Classification = domainconversation.ExternalPeerClassificationBrowserReplyFollowup
	peerSource, err := boardPeerRequestSource(c.deps.InboxScope.Pin, source)
	if err != nil {
		return false, nil
	}
	validator, ok := c.deps.Store.(interface {
		ValidateBoardBrowserReplyFollowup(context.Context, eventstore.BoardPeerRequestSource) (bool, error)
	})
	if !ok {
		return false, nil
	}
	return validator.ValidateBoardBrowserReplyFollowup(ctx, peerSource)
}

// PlanScheduledBoardWork discovers one exact BOARD item without reading its
// canonical thread. The ordinary request/reply handler remains the only path
// that claims, processes, correlates, and acknowledges the selected item.
func (c *boardCommunicationComposition) validateScheduledBoardWork(ctx context.Context, actorID string) error {
	if c == nil || ctx == nil || c.deps.Store == nil || c.boardClient == nil || c.deps.Now == nil ||
		actorID == "" || actorID != boardInboxScopeActorID(c.deps.InboxScope) || !validBoardInboxScope(c.deps.InboxScope) {
		return ErrBoardCommunicationCompositionUnavailable
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	pin, found, err := readBoardConnectionPinForPrincipal(ctx, c.deps.Store, c.deps.Pin.PrincipalID, c.deps.UsePrincipalScopedPins)
	if err != nil || !found || !sameBoardCommunicationPin(pin, c.deps.Pin) {
		return errors.Join(ErrBoardCommunicationCompositionUnavailable, err)
	}
	identity, err := c.boardClient.ReadConnection(ctx)
	if err != nil {
		return err
	}
	if identity.PrincipalID != pin.PrincipalID || identity.JournalInstanceID != pin.JournalInstanceID {
		return boardcommunication.ErrConnectionIdentityMismatch
	}
	if err := verifyBoardConnectionContexts(ctx, c.boardClient, c.deps.AllowedChannelIDs); err != nil {
		return err
	}

	return nil
}

func (c *boardCommunicationComposition) PlanScheduledBoardWork(ctx context.Context, actorID string) (agentheartbeat.Work, bool, error) {
	if err := c.validateScheduledBoardWork(ctx, actorID); err != nil {
		return agentheartbeat.Work{}, false, err
	}

	deferred, structural, yield := c.boardInboxSelectionSnapshot()
	var retryHint agentheartbeat.Work
	item, priority, found, err := nextScheduledBoardInboxItemAndRetryHint(ctx, c.boardClient, c.deps.InboxScope, deferred, c.scheduledBoardInboxPriority, structural, yield, &retryHint)
	if err != nil {
		return agentheartbeat.Work{}, false, err
	}
	if !found {
		return retryHint, false, nil
	}
	return c.scheduledBoardInboxWork(item, priority), true, nil
}

func (c *boardCommunicationComposition) scheduledBoardInboxWork(item boardcommunication.InboxItem, priority domaintask.Priority) agentheartbeat.Work {
	return agentheartbeat.Work{
		ID: "board-inbox:" + item.ItemID, Priority: priority, CreatedAt: item.CreatedAt.UTC(),
		Run: func(runCtx context.Context, stop <-chan struct{}) error {
			if boardWorkStopRequested(stop) {
				return nil
			}
			// A plan can be discarded by the actor scheduler. Consume the
			// regular-work opportunity only when its existing runner starts.
			c.beginScheduledBoardInboxItem(item.ItemID)
			due, err := handleBoardInboxItemWithStop(runCtx, c.boardClient, c.peerOwner, c.deps.InboxScope, item, stop)
			if errors.Is(err, ErrBoardInboxCanonicalMismatch) {
				c.deferStructuralBoardInboxItem(item.ItemID)
				return err
			}
			if errors.Is(err, boardcommunication.ErrClaimActive) {
				c.deferBoardInboxItem(item.ItemID, due)
				return nil
			}
			if err != nil {
				if due.IsZero() {
					due = time.Now().UTC().Add(30 * time.Second)
				}
				c.deferBoardInboxItem(item.ItemID, due)
				return err
			}
			if !due.IsZero() {
				c.deferBoardInboxItem(item.ItemID, due)
				return nil
			}
			// A cooperative stop is not a repair/completion observation.
			if !boardWorkStopRequested(stop) {
				c.clearDeferredBoardInboxItem(item.ItemID)
			}
			return err
		},
	}
}

// ReadScheduledBoardInboxQueue returns eligible pending Inbox preview metadata
// in the canonical base priority/FIFO order, with not_before retry metadata.
// The work planner may yield one ordinary opportunity after a structural
// failure even when its retry delay has elapsed. It never reads a thread,
// claims an item, acknowledges it, or invokes the body_read-producing Inbox
// API. BOARD supplies only a bounded title excerpt and routing metadata.
func (c *boardCommunicationComposition) ReadScheduledBoardInboxQueue(ctx context.Context, actorID string) ([]scheduledBoardInboxQueueItem, error) {
	if c == nil || ctx == nil || c.deps.Store == nil || c.boardClient == nil || c.deps.Now == nil ||
		actorID == "" || actorID != boardInboxScopeActorID(c.deps.InboxScope) || !validBoardInboxScope(c.deps.InboxScope) {
		return nil, ErrBoardCommunicationCompositionUnavailable
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	pin, found, err := readBoardConnectionPinForPrincipal(ctx, c.deps.Store, c.deps.Pin.PrincipalID, c.deps.UsePrincipalScopedPins)
	if err != nil || !found || !sameBoardCommunicationPin(pin, c.deps.Pin) {
		return nil, errors.Join(ErrBoardCommunicationCompositionUnavailable, err)
	}
	identity, err := c.boardClient.ReadConnection(ctx)
	if err != nil {
		return nil, err
	}
	if identity.PrincipalID != pin.PrincipalID || identity.JournalInstanceID != pin.JournalInstanceID {
		return nil, boardcommunication.ErrConnectionIdentityMismatch
	}
	if err := verifyBoardConnectionContexts(ctx, c.boardClient, c.deps.AllowedChannelIDs); err != nil {
		return nil, err
	}

	deferred := c.deferredInboxSnapshot()
	now := c.deps.Now().UTC()
	cursor := ""
	visited := make(map[string]struct{})
	seenItems := make(map[string]struct{})
	queue := make([]scheduledBoardInboxQueueItem, 0)
	for pageCount := 0; pageCount < 256; pageCount++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		page, err := c.boardClient.InboxPreview(ctx, boardcommunication.PageRequest{Limit: boardInboxPageSize, Cursor: cursor})
		if err != nil {
			return nil, err
		}
		for _, item := range page.Items {
			routingItem := boardInboxPreviewRoutingItem(item)
			if !scheduledBoardInboxCandidate(c.deps.InboxScope, routingItem) {
				continue
			}
			priority, eligible, err := c.scheduledBoardInboxPriority(ctx, routingItem)
			if err != nil {
				return nil, err
			}
			if !eligible {
				continue
			}
			if item.ItemID == "" || item.CreatedAt.IsZero() {
				return nil, fmt.Errorf("scheduled BOARD inbox item has invalid metadata")
			}
			if _, duplicate := seenItems[item.ItemID]; duplicate {
				continue
			}
			seenItems[item.ItemID] = struct{}{}
			row := scheduledBoardInboxQueueItem{
				WorkID: "board-inbox:" + item.ItemID, Title: strings.TrimSpace(item.Title), Priority: priority, CreatedAt: item.CreatedAt.UTC(),
			}
			if row.Title == "" {
				row.Title = "BOARD inbox instruction"
			}
			if resumeAt := deferred[item.ItemID]; resumeAt.After(now) {
				resumeAt = resumeAt.UTC()
				row.NotBefore = &resumeAt
			}
			queue = append(queue, row)
			if len(queue) > boardInboxQueueSnapshotLimit {
				return nil, fmt.Errorf("scheduled BOARD inbox queue exceeds snapshot limit %d", boardInboxQueueSnapshotLimit)
			}
		}
		if page.NextCursor == "" {
			sort.Slice(queue, func(i, j int) bool {
				left, right := queue[i], queue[j]
				if left.Priority != right.Priority && boardInboxPriorityHigher(left.Priority, right.Priority) {
					return true
				}
				if left.Priority != right.Priority && boardInboxPriorityHigher(right.Priority, left.Priority) {
					return false
				}
				if !left.CreatedAt.Equal(right.CreatedAt) {
					return left.CreatedAt.Before(right.CreatedAt)
				}
				return left.WorkID < right.WorkID
			})
			return queue, nil
		}
		if page.NextCursor == cursor {
			return nil, ErrBoardInboxCursorStalled
		}
		if _, duplicate := visited[page.NextCursor]; duplicate {
			return nil, ErrBoardInboxCursorStalled
		}
		visited[cursor] = struct{}{}
		cursor = page.NextCursor
	}
	return nil, ErrBoardInboxCursorStalled
}

func boardInboxPreviewRoutingItem(item boardcommunication.InboxPreviewItem) boardcommunication.InboxItem {
	return boardcommunication.InboxItem{
		ItemID: item.ItemID, MessageID: item.MessageID, ChannelID: item.ChannelID, ThreadID: item.ThreadID,
		SenderID: item.SenderID, CreatedAt: item.CreatedAt, Kind: item.Kind, ReplyTo: item.ReplyTo,
		CausationID: item.CausationID, HopCount: item.HopCount,
		Mentions: append([]string(nil), item.Mentions...), Recipients: append([]string(nil), item.Recipients...),
	}
}

func nextScheduledBoardInboxItem(ctx context.Context, client *boardcommunication.Client, scope boardInboxScope) (boardcommunication.InboxItem, bool, error) {
	return nextScheduledBoardInboxItemSkipping(ctx, client, scope, nil)
}

func nextScheduledBoardInboxItemSkipping(ctx context.Context, client *boardcommunication.Client, scope boardInboxScope, deferred map[string]time.Time) (boardcommunication.InboxItem, bool, error) {
	return nextScheduledBoardInboxItemSkippingWithFilter(ctx, client, scope, deferred, nil)
}

func nextScheduledBoardInboxItemSkippingWithFilter(
	ctx context.Context,
	client *boardcommunication.Client,
	scope boardInboxScope,
	deferred map[string]time.Time,
	filter func(context.Context, boardcommunication.InboxItem) (bool, error),
) (boardcommunication.InboxItem, bool, error) {
	priorityFilter := func(ctx context.Context, item boardcommunication.InboxItem) (domaintask.Priority, bool, error) {
		if filter != nil {
			eligible, err := filter(ctx, item)
			if err != nil || !eligible {
				return domaintask.PriorityNormal, eligible, err
			}
		}
		return domaintask.PriorityNormal, true, nil
	}
	item, _, found, err := nextScheduledBoardInboxItemSkippingWithPriorityFilter(ctx, client, scope, deferred, priorityFilter)
	return item, found, err
}

func nextScheduledBoardInboxItemSkippingWithPriorityFilter(
	ctx context.Context,
	client *boardcommunication.Client,
	scope boardInboxScope,
	deferred map[string]time.Time,
	priorityFilter func(context.Context, boardcommunication.InboxItem) (domaintask.Priority, bool, error),
) (boardcommunication.InboxItem, domaintask.Priority, bool, error) {
	return nextScheduledBoardInboxItemWithRetryPreference(ctx, client, scope, deferred, priorityFilter, nil, false)
}

// The ordinary and retry choices are made in one complete canonical Inbox
// scan, preserving all existing scope/priority checks and body-read semantics.
// No second fetch, ACK, claim or new permission is needed for fairness.
func nextScheduledBoardInboxItemWithRetryPreference(
	ctx context.Context,
	client *boardcommunication.Client,
	scope boardInboxScope,
	deferred map[string]time.Time,
	priorityFilter func(context.Context, boardcommunication.InboxItem) (domaintask.Priority, bool, error),
	structural map[string]bool,
	yieldOrdinary bool,
) (boardcommunication.InboxItem, domaintask.Priority, bool, error) {
	return nextScheduledBoardInboxItemAndRetryHint(ctx, client, scope, deferred, priorityFilter, structural, yieldOrdinary, nil)
}

// One complete Inbox scan also witnesses any still-eligible short retry.
// Empty/stale/structural defers must not manufacture a reservation.
func nextScheduledBoardInboxItemAndRetryHint(
	ctx context.Context,
	client *boardcommunication.Client,
	scope boardInboxScope,
	deferred map[string]time.Time,
	priorityFilter func(context.Context, boardcommunication.InboxItem) (domaintask.Priority, bool, error),
	structural map[string]bool,
	yieldOrdinary bool,
	retryHint *agentheartbeat.Work,
) (boardcommunication.InboxItem, domaintask.Priority, bool, error) {
	if ctx == nil || client == nil || !validBoardInboxScope(scope) {
		return boardcommunication.InboxItem{}, domaintask.PriorityNormal, false, ErrBoardInboxInvalidScope
	}
	cursor := ""
	visited := make(map[string]struct{})
	var selected, regular boardcommunication.InboxItem
	selectedPriority, regularPriority := domaintask.PriorityNormal, domaintask.PriorityNormal
	earlier := func(item, existing boardcommunication.InboxItem, priority, existingPriority domaintask.Priority) bool {
		return existing.ItemID == "" || boardInboxPriorityHigher(priority, existingPriority) ||
			(priority == existingPriority && (item.CreatedAt.Before(existing.CreatedAt) ||
				(item.CreatedAt.Equal(existing.CreatedAt) && item.ItemID < existing.ItemID)))
	}
	for pageCount := 0; pageCount < 256; pageCount++ {
		if err := ctx.Err(); err != nil {
			return boardcommunication.InboxItem{}, domaintask.PriorityNormal, false, err
		}
		page, err := client.Inbox(ctx, boardcommunication.PageRequest{Limit: boardInboxPageSize, Cursor: cursor})
		if err != nil {
			return boardcommunication.InboxItem{}, domaintask.PriorityNormal, false, err
		}
		for _, item := range page.Items {
			if !scheduledBoardInboxCandidate(scope, item) {
				continue
			}
			due := deferred[item.ItemID]
			waiting := due.After(time.Now().UTC())
			if waiting && (retryHint == nil || !shortBoardRetryWindow(due, structural[item.ItemID])) {
				continue
			}
			priority := domaintask.PriorityNormal
			if priorityFilter != nil {
				var eligible bool
				var err error
				priority, eligible, err = priorityFilter(ctx, item)
				if err != nil {
					if waiting {
						// Unproven deferred authority cannot inhibit ready work.
						continue
					}
					return boardcommunication.InboxItem{}, domaintask.PriorityNormal, false, err
				}
				if !eligible {
					continue
				}
			}
			if waiting {
				noteScheduledBoardRetryHint(retryHint, priority, due, structural[item.ItemID])
				continue
			}
			if earlier(item, selected, priority, selectedPriority) {
				selected, selectedPriority = item, priority
			}
			if yieldOrdinary && !structural[item.ItemID] && earlier(item, regular, priority, regularPriority) {
				regular, regularPriority = item, priority
			}
		}
		if page.NextCursor == "" {
			// After a structural failure, give one non-failed eligible
			// request a turn, even if the failed item's backoff expired
			// while the actor was unavailable. Ordinary priority/FIFO is
			// unchanged within that class. Retry remains eligible after
			// that opportunity, or when there is no ordinary request.
			if yieldOrdinary && regular.ItemID != "" {
				return regular, regularPriority, true, nil
			}
			return selected, selectedPriority, selected.ItemID != "", nil
		}
		if page.NextCursor == cursor {
			return boardcommunication.InboxItem{}, domaintask.PriorityNormal, false, ErrBoardInboxCursorStalled
		}
		if _, ok := visited[page.NextCursor]; ok {
			return boardcommunication.InboxItem{}, domaintask.PriorityNormal, false, ErrBoardInboxCursorStalled
		}
		visited[cursor] = struct{}{}
		cursor = page.NextCursor
	}
	return boardcommunication.InboxItem{}, domaintask.PriorityNormal, false, ErrBoardInboxCursorStalled
}

func shortBoardRetryWindow(due time.Time, structural bool) bool {
	wait := time.Until(due)
	return !structural && wait > 0 && wait <= agentheartbeat.MaxBoardRetryAdmissionWindow
}

func noteScheduledBoardRetryHint(hint *agentheartbeat.Work, priority domaintask.Priority, due time.Time, structural bool) {
	if hint == nil || !shortBoardRetryWindow(due, structural) || (priority != domaintask.PriorityNormal && priority != domaintask.PriorityHigh) {
		return
	}
	// Prefer the genuine owner/high class; otherwise the earliest retry.
	if hint.PendingBoardRetryUntil.IsZero() || boardInboxPriorityHigher(priority, hint.Priority) ||
		(priority == hint.Priority && due.Before(hint.PendingBoardRetryUntil)) {
		*hint = agentheartbeat.Work{Priority: priority, PendingBoardRetryUntil: due.UTC()}
	}
}

func boardInboxPriorityHigher(left, right domaintask.Priority) bool {
	return left == domaintask.PriorityHigh && right != domaintask.PriorityHigh
}

func (c *boardCommunicationComposition) scheduledBoardInboxPriority(ctx context.Context, item boardcommunication.InboxItem) (domaintask.Priority, bool, error) {
	if c == nil || ctx == nil || c.deps.Store == nil {
		return domaintask.PriorityNormal, false, ErrBoardCommunicationCompositionUnavailable
	}
	scope := c.deps.InboxScope
	actorID := boardInboxScopeActorID(scope)
	if item.SenderID == "ren-browser" && item.Kind == "" && item.ReplyTo == "" && item.HopCount == 0 &&
		(item.CausationID == "" || item.CausationID == item.MessageID) &&
		containsBoardInboxID(scope.AllowedPeerIDs, "ren-browser") && superagent.IsPrivateChatQueueActorID(actorID) {
		return domaintask.PriorityHigh, true, nil
	}
	if !scheduledInboxReplyMetadata(item) {
		return domaintask.PriorityNormal, true, nil
	}
	parent, parentMatches, err := c.scheduledReplyCanonicalParent(ctx, item)
	if err != nil {
		if errors.Is(err, eventstore.ErrBoardPublicationScopeMismatch) {
			return domaintask.PriorityNormal, false, nil
		}
		return domaintask.PriorityNormal, false, err
	}
	if !parentMatches {
		return domaintask.PriorityNormal, false, nil
	}
	if item.SenderID != "ren-browser" || item.Kind != "reply" || !superagent.IsPrivateChatQueueActorID(actorID) ||
		!containsBoardInboxID(scope.AllowedPeerIDs, "ren-browser") {
		return domaintask.PriorityNormal, true, nil
	}
	message := parent.CanonicalMessage
	if message.ReplyTo != "" && message.CausationID != "" && message.HopCount >= 1 &&
		message.HopCount < domainconversation.BoardCommunicationMaxHopCount &&
		item.CausationID == message.CausationID && item.HopCount == message.HopCount+1 &&
		item.HopCount < domainconversation.BoardCommunicationMaxHopCount &&
		len(message.Recipients) == 1 && message.Recipients[0] == "ren-browser" &&
		len(item.Recipients) == 1 && item.Recipients[0] == scope.Pin.PrincipalID &&
		(len(item.Mentions) == 0 || (len(item.Mentions) == 1 && item.Mentions[0] == scope.Pin.PrincipalID)) {
		return domaintask.PriorityHigh, true, nil
	}
	return domaintask.PriorityNormal, true, nil
}

func (c *boardCommunicationComposition) scheduledReplyHasCanonicalParent(ctx context.Context, item boardcommunication.InboxItem) (bool, error) {
	_, found, err := c.scheduledReplyCanonicalParent(ctx, item)
	return found, err
}

func (c *boardCommunicationComposition) scheduledReplyCanonicalParent(ctx context.Context, item boardcommunication.InboxItem) (eventstore.BoardPublicationOutcome, bool, error) {
	if !scheduledInboxReplyMetadata(item) {
		return eventstore.BoardPublicationOutcome{}, true, nil
	}
	if c == nil || ctx == nil || c.deps.Store == nil {
		return eventstore.BoardPublicationOutcome{}, false, ErrBoardCommunicationCompositionUnavailable
	}
	scope := boardPublicationScope(c.deps.InboxScope.Pin)
	outcome, found, err := c.deps.Store.LoadBoardPublicationByParentMessage(ctx, eventstore.BoardPublicationLookupInput{
		Scope: scope, ParentMessageID: item.ReplyTo,
	})
	if err != nil || !found {
		return eventstore.BoardPublicationOutcome{}, false, err
	}
	message := outcome.CanonicalMessage
	if outcome.Scope != scope || outcome.WorkID == "" || message.MessageID != item.ReplyTo ||
		outcome.SendReceipt.MessageID != item.ReplyTo || outcome.SendReceipt.ThreadID != item.ThreadID ||
		message.SenderPrincipalID != scope.PrincipalID || message.ChannelID != item.ChannelID || message.ThreadID != item.ThreadID ||
		outcome.ExpectedPeerPrincipalID != item.SenderID || !containsBoardInboxID(message.Recipients, item.SenderID) {
		return eventstore.BoardPublicationOutcome{}, false, nil
	}
	return outcome, true, nil
}

func (c *boardCommunicationComposition) deferredInboxSnapshot() map[string]time.Time {
	d, _, _ := c.boardInboxSelectionSnapshot()
	return d
}

func (c *boardCommunicationComposition) boardInboxSelectionSnapshot() (map[string]time.Time, map[string]bool, bool) {
	if c == nil {
		return nil, nil, false
	}
	c.deferredMu.Lock()
	defer c.deferredMu.Unlock()
	now := time.Now().UTC()
	for id, due := range c.deferredInboxItems {
		if !due.After(now) {
			delete(c.deferredInboxItems, id)
		}
	}
	deferred := make(map[string]time.Time, len(c.deferredInboxItems))
	for id, due := range c.deferredInboxItems {
		deferred[id] = due
	}
	structural := make(map[string]bool, len(c.structuralInboxFailures))
	for id := range c.structuralInboxFailures {
		structural[id] = true
	}
	return deferred, structural, c.yieldAfterStructuralFailure
}

func (c *boardCommunicationComposition) beginScheduledBoardInboxItem(itemID string) {
	if c == nil || itemID == "" {
		return
	}
	c.deferredMu.Lock()
	defer c.deferredMu.Unlock()
	if _, failed := c.structuralInboxFailures[itemID]; !failed {
		c.yieldAfterStructuralFailure = false
	}
}

func (c *boardCommunicationComposition) deferStructuralBoardInboxItem(itemID string) {
	if c == nil || itemID == "" {
		return
	}
	c.deferredMu.Lock()
	defer c.deferredMu.Unlock()
	if c.deferredInboxItems == nil {
		c.deferredInboxItems = make(map[string]time.Time)
	}
	if c.structuralInboxFailures == nil {
		c.structuralInboxFailures = make(map[string]uint8)
	}
	attempts, exists := c.structuralInboxFailures[itemID]
	// Bound the scheduling hint, not the durable Inbox. If saturation occurs,
	// a new mismatch is still delayed; no item is discarded/acknowledged.
	if !exists && len(c.structuralInboxFailures) >= boardInboxQueueSnapshotLimit {
		victim := ""
		now := time.Now().UTC()
		for id := range c.structuralInboxFailures {
			if !c.deferredInboxItems[id].After(now) && (victim == "" || id < victim) {
				victim = id
			}
		}
		if victim != "" {
			delete(c.structuralInboxFailures, victim)
		}
	}
	if attempts < 4 {
		attempts++
	}
	delay := boardInboxStructuralRetryBase
	for i := uint8(1); i < attempts; i++ {
		delay *= 2
	}
	if delay > boardInboxStructuralRetryMax {
		delay = boardInboxStructuralRetryMax
	}
	if exists || len(c.structuralInboxFailures) < boardInboxQueueSnapshotLimit {
		c.structuralInboxFailures[itemID] = attempts
	}
	c.deferredInboxItems[itemID] = time.Now().UTC().Add(delay)
	c.yieldAfterStructuralFailure = true
}

func (c *boardCommunicationComposition) deferBoardInboxItem(itemID string, due time.Time) {
	if c == nil || itemID == "" {
		return
	}
	if due.IsZero() || !due.After(time.Now().UTC()) {
		due = time.Now().UTC().Add(30 * time.Second)
	}
	c.deferredMu.Lock()
	if c.deferredInboxItems == nil {
		c.deferredInboxItems = make(map[string]time.Time)
	}
	c.deferredInboxItems[itemID] = due.UTC()
	c.deferredMu.Unlock()
}

func (c *boardCommunicationComposition) clearDeferredBoardInboxItem(itemID string) {
	if c == nil || itemID == "" {
		return
	}
	c.deferredMu.Lock()
	delete(c.deferredInboxItems, itemID)
	delete(c.structuralInboxFailures, itemID)
	if len(c.structuralInboxFailures) == 0 {
		c.yieldAfterStructuralFailure = false
	}
	c.deferredMu.Unlock()
}

func scheduledBoardInboxCandidate(scope boardInboxScope, item boardcommunication.InboxItem) bool {
	if !item.CreatedAt.After(scope.Pin.CutoverAt) || item.SenderID == scope.Pin.PrincipalID ||
		!containsBoardInboxID(scope.AllowedChannelIDs, item.ChannelID) ||
		!containsBoardInboxID(item.Recipients, scope.Pin.PrincipalID) {
		return false
	}
	if !containsBoardInboxID(scope.AllowedPeerIDs, item.SenderID) {
		forward, reverse := boardInboxMeetingRouteDirections(scope, item)
		if forward && !scheduledInboxRequestMetadata(item) {
			return false
		}
		if reverse && !scheduledInboxReplyMetadata(item) {
			return false
		}
		return forward || reverse
	}
	return scheduledInboxRequestMetadata(item) || scheduledInboxReplyMetadata(item)
}

func scheduledInboxRequestMetadata(item boardcommunication.InboxItem) bool {
	return (item.Kind == "" || item.Kind == "request") && item.ReplyTo == ""
}

func scheduledInboxReplyMetadata(item boardcommunication.InboxItem) bool {
	return (item.Kind == "" || item.Kind == "reply") && item.ReplyTo != ""
}

func boardWorkStopRequested(stop <-chan struct{}) bool {
	if stop == nil {
		return false
	}
	select {
	case <-stop:
		return true
	default:
		return false
	}
}

func (c *boardCommunicationComposition) processCatchUp(ctx context.Context) (boardCommunicationServiceStep, error) {
	if c == nil || ctx == nil || c.boardClient == nil || c.deps.Store == nil || c.deps.Now == nil {
		return boardCommunicationServiceStep{}, ErrBoardCommunicationCompositionUnavailable
	}
	if err := ctx.Err(); err != nil {
		return boardCommunicationServiceStep{}, err
	}
	pin, found, err := readBoardConnectionPinForPrincipal(ctx, c.deps.Store, c.deps.Pin.PrincipalID, c.deps.UsePrincipalScopedPins)
	if err != nil || !found || !sameBoardCommunicationPin(pin, c.deps.Pin) {
		return boardCommunicationServiceStep{}, errors.Join(ErrBoardCommunicationCompositionUnavailable, err)
	}
	var inboxDue time.Time
	if !c.deps.InboxScope.SchedulerOwnsPeerDispatch {
		_, inboxDue, err = catchUpBoardInboxWithDue(ctx, c.boardClient, c.peerOwner, c.deps.InboxScope, make(map[string]boardcommunication.InboxItem))
		if err != nil {
			return boardCommunicationServiceStep{}, err
		}
	}
	scope := boardPublicationScope(pin)
	ownerRetryDue, ownerScanHasMore, err := c.processPendingBoardOwnerRequests(ctx, scope)
	if err != nil {
		return boardCommunicationServiceStep{}, err
	}
	if ownerScanHasMore {
		c.deps.Service.NotifyDurableAcceptance()
	}
	publicationProgressed, publicationErr := runBoardPublicationDelivery(ctx, c.boardClient, c.deps.Store, boardPublicationDeliveryInput{
		Scope: scope, ResponderActorID: c.publicationResponderActorID(),
		Now: c.deps.Now().UTC(), LeaseDuration: boardPublicationLeaseDuration,
	})
	if publicationErr != nil {
		var retryScheduled *boardPublicationRetryScheduledError
		if !errors.As(publicationErr, &retryScheduled) || ctx.Err() != nil ||
			errors.Is(publicationErr, boardcommunication.ErrConnectionIdentityMismatch) {
			return boardCommunicationServiceStep{}, publicationErr
		}
	}
	if publicationProgressed {
		c.deps.Service.NotifyPublicationSettled()
	}
	publicationDue, err := c.nextBoardPublicationDue(ctx, scope, c.deps.Now().UTC())
	if err != nil {
		return boardCommunicationServiceStep{}, err
	}
	if !ownerRetryDue.IsZero() {
		return boardCommunicationServiceStep{NextDueAt: earliestBoardCommunicationDue(inboxDue, publicationDue, ownerRetryDue)}, nil
	}
	return boardCommunicationServiceStep{NextDueAt: earliestBoardCommunicationDue(inboxDue, publicationDue)}, nil
}

func (c *boardCommunicationComposition) processPendingBoardOwnerRequests(
	ctx context.Context,
	scope eventstore.BoardPublicationScope,
) (time.Time, bool, error) {
	if c == nil || ctx == nil || c.deps.Store == nil || c.ownerMio == nil && c.ownerAgent == nil {
		return time.Time{}, false, nil
	}
	var retryDue time.Time
	scanHasMore := false
	for pageIndex := 0; pageIndex < boardOwnerPendingMaxPagesPerSweep; pageIndex++ {
		var pending eventstore.BoardOwnerRequestPendingPage
		var err error
		if c.ownerRequestActorID != "" {
			pending, err = c.deps.Store.ReadPendingBoardOwnerRequestsForResponder(ctx, scope, c.ownerRequestActorID, c.ownerPendingAfter, boardOwnerPendingPageSize)
		} else {
			pending, err = c.deps.Store.ReadPendingBoardOwnerRequests(ctx, scope, c.ownerPendingAfter, boardOwnerPendingPageSize)
		}
		if err != nil {
			return retryDue, scanHasMore, err
		}
		if len(pending.Items) == 0 {
			c.ownerPendingAfter = 0
			return retryDue, false, nil
		}
		for _, item := range pending.Items {
			if err := ctx.Err(); err != nil {
				return retryDue, scanHasMore, err
			}
			itemRetryDue, err := c.processOnePendingBoardOwnerRequest(ctx, scope, item)
			if err != nil {
				return retryDue, scanHasMore, err
			}
			retryDue = earliestBoardCommunicationDue(retryDue, itemRetryDue)
		}
		if len(pending.Items) < boardOwnerPendingPageSize {
			c.ownerPendingAfter = 0
			return retryDue, false, nil
		}
		if pending.NextAdmissionSeq <= c.ownerPendingAfter {
			return retryDue, scanHasMore, errBoardOwnerHTTPConflict
		}
		c.ownerPendingAfter = pending.NextAdmissionSeq
		scanHasMore = true
	}
	return retryDue, scanHasMore, nil
}

func (c *boardCommunicationComposition) processOnePendingBoardOwnerRequest(
	ctx context.Context,
	scope eventstore.BoardPublicationScope,
	item eventstore.BoardOwnerRequestPending,
) (time.Time, error) {
	if c == nil || ctx == nil || c.deps.Store == nil || c.deps.Now == nil {
		return time.Time{}, ErrBoardCommunicationCompositionUnavailable
	}
	if item.Accepted.TriggerKind != "board_owner_request" || item.Reservation.Source.OwnerID != c.deps.OwnerID ||
		item.Reservation.Source.CorePrincipalID != scope.PrincipalID || item.Accepted.SessionID == "" ||
		item.Lookup.TurnID != item.Accepted.TurnID {
		return time.Time{}, errBoardOwnerHTTPConflict
	}
	targetActor := item.Reservation.Source.TargetActorID
	runtime := c.ownerMio
	if targetActor != "" {
		if c.ownerAgent == nil || targetActor != c.ownerRequestActorID {
			return time.Time{}, errBoardOwnerHTTPConflict
		}
		runtime = c.ownerAgent
	} else if c.ownerRequestActorID != "" && c.ownerRequestActorID != "mio" {
		return time.Time{}, errBoardOwnerHTTPConflict
	}
	if runtime == nil {
		return time.Time{}, errBoardOwnerHTTPConflict
	}
	state, stateFound, err := c.deps.Store.ReadSessionState(ctx, item.Accepted.SessionID, c.deps.OwnerID)
	if err != nil || !stateFound || state.SessionID != item.Accepted.SessionID || state.OwnerID != c.deps.OwnerID ||
		state.RuntimeVersion != conversationruntime.ConversationRuntimeV2 || state.GenerationEpoch != item.Accepted.GenerationEpoch {
		if err == nil {
			err = ErrBoardInboxCanonicalMismatch
		}
		return time.Time{}, err
	}
	request := conversationruntime.ReadViewRequest{
		Principal: conversationruntime.Principal{OwnerID: c.deps.OwnerID, ActorID: item.Accepted.ActorID},
		Session: conversationruntime.SessionState{
			SessionID: state.SessionID, OwnerID: state.OwnerID, RuntimeVersion: state.RuntimeVersion,
			CutoverSeq: state.CutoverSeq, AdmissionSeq: state.AdmissionSeq,
			ProjectionWatermark: state.ProjectionWatermark, GenerationEpoch: state.GenerationEpoch,
		},
		Accepted: toConversationAcceptedTurn(item.Accepted),
	}
	result := runtime.RunAcceptedBoardOwnerRequest(ctx, conversationruntime.AcceptedTurnInput{ReadViewRequest: request})
	if result.Status == conversationruntime.BoardOwnerRequestStatusCommitted {
		return time.Time{}, nil
	}
	if result.Status != conversationruntime.BoardOwnerRequestStatusFailedBeforeCommit &&
		result.Status != conversationruntime.BoardOwnerRequestStatusCommitUncertain {
		return time.Time{}, fmt.Errorf("board owner request processing ended in state %q", result.Status)
	}
	return c.deps.Now().UTC().Add(5 * time.Second), nil
}

func (c *boardCommunicationComposition) validateResponderBinding(binding domainconversation.ExternalPeerBinding) error {
	if c == nil {
		return ErrBoardCommunicationCompositionUnavailable
	}
	actorID := "mio"
	if c.peerResponder != nil {
		actorID = string(c.peerResponder.Actor())
	}
	if binding.EffectiveResponderActorID() != actorID {
		return ErrBoardInboxCanonicalMismatch
	}
	if actorID == "mio" {
		if binding.ResponderActorID != "" {
			return ErrBoardInboxCanonicalMismatch
		}
		return nil
	}
	if binding.ResponderActorID != actorID || binding.RecipientPrincipalID != actorID {
		return ErrBoardInboxCanonicalMismatch
	}
	return nil
}

const (
	boardPublicationLeaseDuration     = time.Minute
	boardPeerPublicationReserve       = 15 * time.Second
	boardOwnerPendingPageSize         = 16
	boardOwnerPendingMaxPagesPerSweep = 4
)

type boardCommunicationSynchronousCanonicalSessionOwner interface {
	LoadOrCreateCanonicalForOwnerSynchronously(context.Context, string, domainconversation.ChannelAddress, string, time.Time) (session.CanonicalSessionOwnerResolution, error)
}

type boardCommunicationCanonicalTailReader struct {
	store interface {
		ReadCompleteSessionTail(context.Context, modulecore.SessionID, modulecore.EventSeq) (eventstore.CanonicalTail, error)
	}
}

func (r boardCommunicationCanonicalTailReader) ReadCompleteSessionTail(ctx context.Context, sessionID modulecore.SessionID, after modulecore.EventSeq) (conversationruntime.CanonicalTail, error) {
	if r.store == nil {
		return conversationruntime.CanonicalTail{}, ErrBoardCommunicationCompositionUnavailable
	}
	tail, err := r.store.ReadCompleteSessionTail(ctx, sessionID, after)
	if err != nil {
		return conversationruntime.CanonicalTail{}, err
	}
	result := conversationruntime.CanonicalTail{
		ThroughSeq: tail.ThroughSeq, Complete: tail.Complete,
		Messages: make([]conversationruntime.CanonicalMessage, 0, len(tail.Messages)),
	}
	for _, message := range tail.Messages {
		result.Messages = append(result.Messages, conversationruntime.CanonicalMessage{
			Event: message.Event, Index: toConversationMessageIndex(message.Index),
		})
	}
	return result, nil
}

func resolveBoardCanonicalSession(
	ctx context.Context,
	sessions boardCommunicationCanonicalSessionOwner,
	logicalDate string,
	address domainconversation.ChannelAddress,
	ownerID string,
	createdAt time.Time,
) (session.CanonicalSessionOwnerResolution, error) {
	if synchronous, ok := sessions.(boardCommunicationSynchronousCanonicalSessionOwner); ok {
		return synchronous.LoadOrCreateCanonicalForOwnerSynchronously(ctx, logicalDate, address, ownerID, createdAt)
	}
	return sessions.LoadOrCreateCanonicalForOwner(ctx, logicalDate, address, ownerID, createdAt)
}

func validBoardOwnerHTTPRequestForComposition(request boardOwnerHTTPRequest, channels, peers []string) bool {
	return validBoardOwnerHTTPValue(request.ChannelID, 512) && validBoardOwnerHTTPValue(request.PeerID, 512) &&
		validBoardOwnerHTTPValue(request.Title, 2048) && validBoardOwnerHTTPValue(request.IdempotencyKey, 512) &&
		validBoardOwnerHTTPInstruction(request.Instruction) && containsBoardInboxID(channels, request.ChannelID) &&
		containsBoardInboxID(peers, request.PeerID)
}

func validBoardAgentOwnerHTTPRequestForComposition(
	request boardOwnerHTTPRequest,
	actorID string,
	pin eventstore.BoardConnectionPin,
	scope boardInboxScope,
) bool {
	if actorID == "" || request.ActorID != actorID || !validBoardOwnerHTTPActorID(actorID) ||
		!validBoardOwnerHTTPValue(request.ChannelID, 512) || !validBoardOwnerHTTPValue(request.PeerID, 512) ||
		!validBoardOwnerHTTPValue(request.Title, 2048) || !validBoardOwnerHTTPValue(request.IdempotencyKey, 512) ||
		!validBoardOwnerHTTPInstruction(request.Instruction) || pin.PrincipalID == "" || request.PeerID == pin.PrincipalID ||
		!containsBoardInboxID(scope.AllowedChannelIDs, request.ChannelID) {
		return false
	}
	senderActorID, senderIsInternal := domainconversation.BoardCommunicationMeetingInternalActorID(pin.PrincipalID)
	if !senderIsInternal || senderActorID != actorID {
		return false
	}
	recipientActorID, recipientIsInternal := domainconversation.BoardCommunicationMeetingInternalActorID(request.PeerID)
	if !recipientIsInternal && !domainconversation.IsBoardCommunicationMeetingExternalPrincipal(request.PeerID) {
		return false
	}
	expectedRecipientActorID := ""
	if recipientIsInternal {
		expectedRecipientActorID = recipientActorID
	}
	for _, route := range scope.MeetingRoutes {
		if route.Matches(request.ChannelID, pin.PrincipalID, request.PeerID) &&
			route.RecipientActorID == expectedRecipientActorID {
			return true
		}
	}
	return false
}

func boardOwnerRequestHTTPError(err error) error {
	switch {
	case errors.Is(err, eventstore.ErrBoardOwnerRequestConflict):
		return errBoardOwnerHTTPConflict
	case errors.Is(err, eventstore.ErrBoardOwnerRequestPinMismatch), errors.Is(err, eventstore.ErrBoardOwnerRequestScopeMismatch):
		return errBoardOwnerHTTPNotFound
	default:
		return err
	}
}

func boardOwnerRequestSessionAddress(source conversationruntime.BoardOwnerRequestSource) (domainconversation.ChannelAddress, error) {
	encoded, err := json.Marshal(struct {
		BoardInstanceID string `json:"board_instance_id"`
		CorePrincipalID string `json:"core_principal_id"`
		OwnerID         string `json:"owner_id"`
		TargetActorID   string `json:"target_actor_id,omitempty"`
		IdempotencyKey  string `json:"idempotency_key"`
	}{source.BoardInstanceID, source.CorePrincipalID, source.OwnerID, source.TargetActorID, source.IdempotencyKey})
	if err != nil {
		return domainconversation.ChannelAddress{}, err
	}
	return domainconversation.NewChannelAddress("board", "owner-request:"+base64.RawURLEncoding.EncodeToString(encoded))
}

func boardPeerThreadSessionAddress(key eventstore.BoardPeerThreadSessionKey) (domainconversation.ChannelAddress, error) {
	encoded, err := json.Marshal(struct {
		BoardInstanceID  string `json:"board_instance_id"`
		CorePrincipalID  string `json:"core_principal_id"`
		ChannelID        string `json:"channel_id"`
		ThreadID         string `json:"thread_id"`
		ResponderActorID string `json:"responder_actor_id,omitempty"`
	}{key.Scope.JournalInstanceID, key.Scope.PrincipalID, key.ChannelID, key.ThreadID, key.ResponderActorID})
	if err != nil {
		return domainconversation.ChannelAddress{}, err
	}
	return domainconversation.NewChannelAddress("board", "thread:"+base64.RawURLEncoding.EncodeToString(encoded))
}

func boardPublicationScope(pin eventstore.BoardConnectionPin) eventstore.BoardPublicationScope {
	return eventstore.BoardPublicationScope{
		OwnerID: pin.OwnerID, JournalInstanceID: pin.JournalInstanceID, PrincipalID: pin.PrincipalID,
	}
}

func sameBoardCommunicationPin(left, right eventstore.BoardConnectionPin) bool {
	return left.OwnerID == right.OwnerID && left.JournalInstanceID == right.JournalInstanceID &&
		left.PrincipalID == right.PrincipalID && !left.CutoverAt.IsZero() && left.CutoverAt.Equal(right.CutoverAt)
}

func boardOwnerHTTPStatusReceiptFromReadback(readback eventstore.BoardOwnerRequestReadback) (boardOwnerHTTPStatusReceipt, error) {
	receipt := boardOwnerHTTPStatusReceipt{
		OwnerID: readback.OwnerID, SessionID: readback.SessionID, TurnID: readback.TurnID,
		TraceID: readback.TraceID, InputMessageID: readback.InputMessageID,
		Stage: readback.Stage, AcceptedAt: readback.AcceptedAt.UTC(), UpdatedAt: readback.UpdatedAt.UTC(), Durable: true,
	}
	if !validBoardOwnerHTTPStatusReceipt(receipt) {
		return boardOwnerHTTPStatusReceipt{}, errBoardOwnerHTTPNotFound
	}
	return receipt, nil
}

func boardOwnerHTTPAgentStatusReceiptFromReadback(readback eventstore.BoardOwnerRequestReadback, actorID string) (boardOwnerHTTPStatusReceipt, error) {
	if actorID == "" || readback.TargetActorID != actorID {
		return boardOwnerHTTPStatusReceipt{}, errBoardOwnerHTTPNotFound
	}
	stage := boardOwnerHTTPStageUnknown
	switch readback.Stage {
	case eventstore.BoardOwnerRequestStageAccepted:
		stage = boardOwnerHTTPStageAccepted
	case eventstore.BoardOwnerRequestStagePublicationPending:
		stage = boardOwnerHTTPStagePublicationPending
	case eventstore.BoardOwnerRequestStageCompleted:
		stage = boardOwnerHTTPStagePublicationSaved
		if readback.ReplyMessageID != "" {
			stage = boardOwnerHTTPStageReplyConfirmed
		}
	}
	receipt := boardOwnerHTTPStatusReceipt{
		OwnerID: readback.OwnerID, SessionID: readback.SessionID, TurnID: readback.TurnID,
		TraceID: readback.TraceID, InputMessageID: readback.InputMessageID,
		ActorID: readback.TargetActorID, BoardMessageID: readback.BoardMessageID,
		ThreadID: readback.BoardThreadID, ReplyMessageID: readback.ReplyMessageID,
		Stage: stage, AcceptedAt: readback.AcceptedAt.UTC(), UpdatedAt: readback.UpdatedAt.UTC(), Durable: true,
	}
	if !validBoardOwnerHTTPAgentStatusReceipt(receipt) {
		return boardOwnerHTTPStatusReceipt{}, errBoardOwnerHTTPNotFound
	}
	return receipt, nil
}

type boardOwnerHTTPStatusStore interface {
	ReadBoardConnectionPin(context.Context) (eventstore.BoardConnectionPin, bool, error)
	ReadBoardOwnerRequestStatus(context.Context, eventstore.BoardPublicationScope, modulecore.TurnID) (eventstore.BoardOwnerRequestReadback, bool, error)
}

type boardOwnerAgentStatusStore interface {
	ReadBoardConnectionPin(context.Context) (eventstore.BoardConnectionPin, bool, error)
	ReadBoardOwnerRequestStatusForResponder(context.Context, eventstore.BoardPublicationScope, modulecore.TurnID, string) (eventstore.BoardOwnerRequestReadback, bool, error)
}

func readBoardOwnerAgentHTTPStatus(
	ctx context.Context,
	store boardOwnerAgentStatusStore,
	ownerID string,
	turnID modulecore.TurnID,
	expectedPrincipalID string,
	expectedCutoverAt time.Time,
	actorID string,
	usePrincipalScopedPins bool,
) (boardOwnerHTTPStatusReceipt, bool, error) {
	if ctx == nil || store == nil || ownerID == "" || turnID.Validate() != nil || expectedPrincipalID == "" ||
		expectedCutoverAt.IsZero() || !validBoardOwnerHTTPActorID(actorID) {
		return boardOwnerHTTPStatusReceipt{}, false, errBoardOwnerHTTPNotFound
	}
	pin, found, err := readBoardConnectionPinForPrincipal(ctx, store, expectedPrincipalID, usePrincipalScopedPins)
	if err != nil || !found {
		return boardOwnerHTTPStatusReceipt{}, found, err
	}
	if pin.OwnerID != ownerID || pin.PrincipalID != expectedPrincipalID || !pin.CutoverAt.Equal(expectedCutoverAt) {
		return boardOwnerHTTPStatusReceipt{}, false, errBoardOwnerHTTPNotFound
	}
	scope := boardPublicationScope(pin)
	readback, found, err := store.ReadBoardOwnerRequestStatusForResponder(ctx, scope, turnID, actorID)
	if err != nil || !found {
		return boardOwnerHTTPStatusReceipt{}, found, err
	}
	if readback.Scope != scope || readback.OwnerID != ownerID || readback.TurnID != turnID || readback.TargetActorID != actorID {
		return boardOwnerHTTPStatusReceipt{}, false, errBoardOwnerHTTPNotFound
	}
	receipt, err := boardOwnerHTTPAgentStatusReceiptFromReadback(readback, actorID)
	if err != nil {
		return boardOwnerHTTPStatusReceipt{}, false, err
	}
	return receipt, true, nil
}

func readBoardOwnerHTTPStatus(
	ctx context.Context,
	store boardOwnerHTTPStatusStore,
	ownerID string,
	turnID modulecore.TurnID,
	expectedPrincipalID string,
	expectedCutoverAt time.Time,
) (boardOwnerHTTPStatusReceipt, bool, error) {
	if ctx == nil || store == nil || ownerID == "" || turnID.Validate() != nil || expectedPrincipalID == "" || expectedCutoverAt.IsZero() {
		return boardOwnerHTTPStatusReceipt{}, false, errBoardOwnerHTTPNotFound
	}
	pin, found, err := store.ReadBoardConnectionPin(ctx)
	if err != nil || !found {
		return boardOwnerHTTPStatusReceipt{}, found, err
	}
	if pin.OwnerID != ownerID || pin.PrincipalID != expectedPrincipalID || !pin.CutoverAt.Equal(expectedCutoverAt) {
		return boardOwnerHTTPStatusReceipt{}, false, errBoardOwnerHTTPNotFound
	}
	scope := boardPublicationScope(pin)
	readback, found, err := store.ReadBoardOwnerRequestStatus(ctx, scope, turnID)
	if err != nil || !found {
		return boardOwnerHTTPStatusReceipt{}, found, err
	}
	if readback.Scope != scope || readback.OwnerID != ownerID || readback.TurnID != turnID {
		return boardOwnerHTTPStatusReceipt{}, false, errBoardOwnerHTTPNotFound
	}
	receipt, err := boardOwnerHTTPStatusReceiptFromReadback(readback)
	if err != nil {
		return boardOwnerHTTPStatusReceipt{}, false, err
	}
	return receipt, true, nil
}

func boardPeerRequestSource(pin eventstore.BoardConnectionPin, source boardInboxSource) (eventstore.BoardPeerRequestSource, error) {
	binding := source.Binding
	if binding.Classification == "" {
		binding.Classification = domainconversation.ExternalPeerClassificationRequest
	}
	messageAt, err := time.Parse(time.RFC3339Nano, source.Message.At)
	if err != nil || messageAt.IsZero() || source.ThreadCreatedAt.IsZero() || source.Item.CreatedAt.IsZero() ||
		source.Message.ID != source.Item.MessageID || source.Message.By != source.Item.SenderID ||
		source.Message.Body != source.Item.Body || source.Message.ChannelID != source.Item.ChannelID ||
		source.Message.ThreadID != source.Item.ThreadID || pin.OwnerID == "" ||
		!source.Item.CreatedAt.After(pin.CutoverAt) || source.Item.SenderID == pin.PrincipalID {
		return eventstore.BoardPeerRequestSource{}, ErrBoardInboxCanonicalMismatch
	}
	switch binding.Classification {
	case domainconversation.ExternalPeerClassificationRequest:
		if source.Message.ReplyTo != "" || !isBoardInboxRequest(source.Message) || binding.ValidateNewRequest() != nil {
			return eventstore.BoardPeerRequestSource{}, ErrBoardInboxCanonicalMismatch
		}
	case domainconversation.ExternalPeerClassificationBrowserReplyFollowup:
		if source.Message.By != "ren-browser" || source.Message.Kind != "reply" || source.Message.ReplyTo == "" ||
			source.Item.Kind != source.Message.Kind || source.Item.ReplyTo != source.Message.ReplyTo ||
			source.Item.CausationID != source.Message.CausationID || source.Item.HopCount != source.Message.HopCount ||
			!isBoardInboxReplyCandidate(source.Message) || binding.ValidateBrowserReplyFollowup() != nil ||
			!superagent.IsPrivateChatQueueActorID(binding.EffectiveResponderActorID()) || source.Message.HopCount < 1 ||
			source.Message.HopCount >= domainconversation.BoardCommunicationMaxHopCount || source.Message.CausationID == "" {
			return eventstore.BoardPeerRequestSource{}, ErrBoardInboxCanonicalMismatch
		}
	default:
		return eventstore.BoardPeerRequestSource{}, ErrBoardInboxCanonicalMismatch
	}
	if binding.BoardInstanceID != pin.JournalInstanceID ||
		binding.RecipientPrincipalID != pin.PrincipalID || binding.ChannelID != source.Item.ChannelID ||
		binding.ThreadID != source.Item.ThreadID || binding.MessageID != source.Item.MessageID ||
		binding.SenderPrincipalID != source.Item.SenderID ||
		!containsBoardInboxID(source.Item.Recipients, pin.PrincipalID) {
		return eventstore.BoardPeerRequestSource{}, ErrBoardInboxCanonicalMismatch
	}
	return eventstore.BoardPeerRequestSource{
		Scope: boardPublicationScope(pin), Binding: binding, InboxItemID: source.Item.ItemID,
		InboxCreatedAt: source.Item.CreatedAt.UTC(), MessageAt: messageAt.UTC(), ThreadCreatedAt: source.ThreadCreatedAt.UTC(),
		Body: source.Message.Body, Recipients: append([]string(nil), source.Item.Recipients...),
		Mentions: append([]string(nil), source.Item.Mentions...), CausationID: source.Message.CausationID,
		HopCount: source.Message.HopCount,
	}, nil
}

func boardTerminalReplySource(pin eventstore.BoardConnectionPin, source boardInboxSource) (eventstore.BoardTerminalReplySource, error) {
	binding := source.Binding
	binding.Classification = domainconversation.ExternalPeerClassificationCorrelatedReplyTerminal
	messageAt, err := time.Parse(time.RFC3339Nano, source.Message.At)
	if err != nil || messageAt.IsZero() || source.ThreadCreatedAt.IsZero() || source.Item.CreatedAt.IsZero() ||
		!isBoardInboxReplyCandidate(source.Message) || source.Message.ID != source.Item.MessageID ||
		source.Message.By != source.Item.SenderID || source.Message.ChannelID != source.Item.ChannelID ||
		source.Message.ThreadID != source.Item.ThreadID || !containsBoardInboxID(source.Item.Recipients, pin.PrincipalID) {
		return eventstore.BoardTerminalReplySource{}, ErrBoardInboxCanonicalMismatch
	}
	if err := binding.Validate(); err != nil || binding.BoardInstanceID != pin.JournalInstanceID ||
		binding.RecipientPrincipalID != pin.PrincipalID || binding.ChannelID != source.Item.ChannelID ||
		binding.ThreadID != source.Item.ThreadID || binding.MessageID != source.Item.MessageID ||
		binding.SenderPrincipalID != source.Item.SenderID {
		return eventstore.BoardTerminalReplySource{}, ErrBoardInboxCanonicalMismatch
	}
	return eventstore.BoardTerminalReplySource{
		Scope: boardPublicationScope(pin), Binding: binding, InboxItemID: source.Item.ItemID,
		InboxCreatedAt: source.Item.CreatedAt.UTC(), MessageAt: messageAt.UTC(), ThreadCreatedAt: source.ThreadCreatedAt.UTC(),
		Body: source.Message.Body, Recipients: append([]string(nil), source.Item.Recipients...),
		Mentions: append([]string(nil), source.Item.Mentions...), CausationID: source.Message.CausationID,
		HopCount: source.Message.HopCount,
	}, nil
}

func earliestBoardCommunicationDue(values ...time.Time) time.Time {
	var earliest time.Time
	for _, value := range values {
		if value.IsZero() {
			continue
		}
		if earliest.IsZero() || value.Before(earliest) {
			earliest = value
		}
	}
	return earliest
}

var _ boardInboxOwner = boardCommunicationPeerOwner{}
