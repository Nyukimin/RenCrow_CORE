package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	chromeadapter "github.com/Nyukimin/RenCrow_CORE/internal/adapter/chrome"
	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/config"
	entryadapter "github.com/Nyukimin/RenCrow_CORE/internal/adapter/entry"
	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/viewer"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/orchestrator"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/persistencequeue"
	domainattachment "github.com/Nyukimin/RenCrow_CORE/internal/domain/attachment"
	domainconversation "github.com/Nyukimin/RenCrow_CORE/internal/domain/conversation"
	domainsession "github.com/Nyukimin/RenCrow_CORE/internal/domain/session"
	domaintask "github.com/Nyukimin/RenCrow_CORE/internal/domain/task"
	domaintool "github.com/Nyukimin/RenCrow_CORE/internal/domain/tool"
	"github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/eventstore"
	"github.com/Nyukimin/RenCrow_CORE/internal/turntiming"
	modulechat "github.com/Nyukimin/RenCrow_CORE/modules/chat"
	modulecore "github.com/Nyukimin/RenCrow_CORE/modules/core"
)

type canonicalViewerSessionRepository interface {
	LoadOrCreateCanonical(context.Context, string, domainconversation.ChannelAddress, time.Time) (*domainsession.Session, bool, error)
}

type canonicalViewerOwnerSessionRepository interface {
	LoadOrCreateCanonicalForOwner(context.Context, string, domainconversation.ChannelAddress, string, time.Time) (domainsession.CanonicalSessionOwnerResolution, error)
}

type canonicalViewerSynchronousOwnerSessionRepository interface {
	LoadOrCreateCanonicalForOwnerSynchronously(context.Context, string, domainconversation.ChannelAddress, string, time.Time) (domainsession.CanonicalSessionOwnerResolution, error)
}

type canonicalViewerSessionReader interface {
	LoadCanonical(context.Context, string, domainconversation.ChannelAddress) (*domainsession.Session, bool, error)
}

type canonicalViewerV2SessionRepository interface {
	LoadCanonicalWithCreationIntent(context.Context, string, domainconversation.ChannelAddress) (*domainsession.Session, *domainsession.CreationIntent, bool, error)
	ReserveCanonicalV2(context.Context, string, domainconversation.ChannelAddress, string, time.Time) (*domainsession.Session, bool, error)
}

type canonicalViewerV2ErrorPublicationBindingReader interface {
	CurrentReservedV2ErrorPublicationBinding(context.Context, string, string, domainconversation.ChannelAddress) (domainsession.CanonicalSessionPublicationBinding, error)
}

type viewerSessionRuntimeVersionReader interface {
	ReadSessionState(context.Context, modulecore.SessionID, string) (eventstore.SessionState, bool, error)
}

type viewerSessionRuntimeVersionProjection interface {
	SessionRuntimeVersion(context.Context, modulecore.SessionID, string) (string, bool, error)
}

const (
	publicViewerChatID  = "viewer-user"
	cmdViewerChatPrefix = "cmd:"
)

// viewerSessionIdentity keeps the public Viewer transport identity separate
// from the authenticated Viewer user's established private transport namespace.
// The owner ID remains the authenticated user; a client marker is not an Agent
// or Session owner.
func viewerSessionIdentity(ctx context.Context) (domainconversation.ChannelAddress, string, string, error) {
	chatID := publicViewerChatID
	ownerID := ""
	if userScope, verified := domaintool.AuthenticatedHTTPUserScopeFromContext(ctx); verified {
		ownerID = userScope.AuthenticatedUserID
		if err := domainsession.ValidateOwnerID(ownerID); err != nil || !agentOpsUserIDPattern.MatchString(ownerID) {
			return domainconversation.ChannelAddress{}, "", "", fmt.Errorf("authenticated Viewer owner ID is invalid")
		}
		chatID = cmdViewerChatPrefix + ownerID
	}
	address, err := domainconversation.NewChannelAddress("viewer", chatID)
	if err != nil {
		return domainconversation.ChannelAddress{}, "", "", err
	}
	return address, chatID, ownerID, nil
}

type viewerBridgeFactories struct {
	ViewerSendFromOrch   func(messageProcessor) http.HandlerFunc
	V2ConversationEvents http.HandlerFunc
	SpeechCancel         http.HandlerFunc
	SpeechProgress       http.HandlerFunc
	EntryFromOrch        func(messageProcessor) http.HandlerFunc
	ChromeBridgeFromOrch func(messageProcessor) (http.HandlerFunc, http.HandlerFunc, http.HandlerFunc)
}

func validatePublicCanonicalViewerSession(sess *domainsession.Session, logicalDate string, address domainconversation.ChannelAddress) error {
	if sess == nil {
		return fmt.Errorf("canonical Viewer session resolution returned no Session")
	}
	if sess.OwnerID() != "" || sess.LogicalDate() != logicalDate || sess.ChannelAddress() != address ||
		modulecore.SessionID(sess.ID()).Validate() != nil {
		return fmt.Errorf("public canonical Viewer session resolution returned conflicting identity")
	}
	return nil
}

func buildViewerBridgeHandlers(
	cfg *config.Config,
	deps *Dependencies,
	reportPath string,
	ttsRuntime ttsEntryRuntime,
	sessionRepo orchestrator.SessionRepository,
) viewerBridgeFactories {
	speechCancellationRegistry := viewer.NewSpeechCancellationRegistry()
	sessionProtocolAdmission := newViewerSessionProtocolAdmission(cfg, deps, sessionRepo)
	if deps != nil && deps.responseFirst != nil {
		if reservationReader, ok := sessionRepo.(responseFirstReservationReader); ok {
			deps.responseFirst.reservations = reservationReader
		}
	}
	resolveSession := func(ctx context.Context) (*domainsession.Session, bool, error) {
		address, _, authenticatedUserID, err := viewerSessionIdentity(ctx)
		if err != nil {
			return nil, false, err
		}
		now := time.Now().UTC()
		logicalDate := now.Format("2006-01-02")
		if authenticatedUserID != "" {
			var resolution domainsession.CanonicalSessionOwnerResolution
			if _, admitted := persistencequeue.AdmissionFromContext(ctx); !admitted {
				ownerRepo, ok := sessionRepo.(canonicalViewerSynchronousOwnerSessionRepository)
				if !ok {
					return nil, false, fmt.Errorf("synchronous owner-aware canonical Viewer session repository is unavailable")
				}
				resolution, err = ownerRepo.LoadOrCreateCanonicalForOwnerSynchronously(ctx, logicalDate, address, authenticatedUserID, now)
			} else {
				ownerRepo, ok := sessionRepo.(canonicalViewerOwnerSessionRepository)
				if !ok {
					return nil, false, fmt.Errorf("owner-aware canonical Viewer session repository is unavailable")
				}
				resolution, err = ownerRepo.LoadOrCreateCanonicalForOwner(ctx, logicalDate, address, authenticatedUserID, now)
			}
			if err != nil {
				return nil, false, fmt.Errorf("resolve owner-bound canonical Viewer session: %w", err)
			}
			if resolution.Status != domainsession.CanonicalSessionOwnerCreated && resolution.Status != domainsession.CanonicalSessionOwnerMatched {
				return nil, false, fmt.Errorf("owner-bound canonical Viewer session resolution rejected: %s", resolution.Status)
			}
			if resolution.Session == nil || resolution.BoundOwnerID != authenticatedUserID ||
				domainsession.ValidateOwnerID(resolution.BoundOwnerID) != nil ||
				resolution.Session.OwnerID() != authenticatedUserID ||
				resolution.Session.LogicalDate() != logicalDate || resolution.Session.ChannelAddress() != address ||
				modulecore.SessionID(resolution.Session.ID()).Validate() != nil {
				return nil, false, fmt.Errorf("owner-bound canonical Viewer session resolution returned conflicting identity")
			}
			return resolution.Session, resolution.Status == domainsession.CanonicalSessionOwnerCreated, nil
		}
		canonicalRepo, ok := sessionRepo.(canonicalViewerSessionRepository)
		if !ok {
			return nil, false, fmt.Errorf("canonical Viewer session repository is unavailable")
		}
		canonicalReader, ok := sessionRepo.(canonicalViewerSessionReader)
		if !ok {
			return nil, false, fmt.Errorf("canonical Viewer session reader is unavailable")
		}
		if sess, found, readErr := canonicalReader.LoadCanonical(ctx, logicalDate, address); readErr != nil {
			return nil, false, readErr
		} else if found {
			if err := validatePublicCanonicalViewerSession(sess, logicalDate, address); err != nil {
				return nil, false, err
			}
			return sess, false, nil
		}
		sess, created, err := canonicalRepo.LoadOrCreateCanonical(ctx, logicalDate, address, now)
		if err != nil {
			// A v2 reservation can win after the read-only lookup. Re-resolve the
			// canonical identity so protocol admission can reject the legacy path
			// using the owner pin/reservation instead of losing that decision to
			// the mutating lookup's generic error.
			existing, found, readErr := canonicalReader.LoadCanonical(ctx, logicalDate, address)
			if readErr == nil && found && existing != nil {
				if identityErr := validatePublicCanonicalViewerSession(existing, logicalDate, address); identityErr != nil {
					return nil, false, identityErr
				}
				return existing, false, nil
			}
			if readErr != nil {
				return nil, false, fmt.Errorf("canonical Viewer session lookup failed: %w", err)
			}
			return nil, false, err
		}
		if err := validatePublicCanonicalViewerSession(sess, logicalDate, address); err != nil {
			return nil, false, err
		}
		return sess, created, nil
	}
	loadExistingSession := func(ctx context.Context) (*domainsession.Session, bool, error) {
		canonicalRepo, ok := sessionRepo.(canonicalViewerSessionReader)
		if !ok {
			return nil, false, fmt.Errorf("canonical Viewer session reader is unavailable")
		}
		address, err := domainconversation.NewChannelAddress("viewer", "viewer-user")
		if err != nil {
			return nil, false, err
		}
		logicalDate := time.Now().UTC().Format("2006-01-02")
		return canonicalRepo.LoadCanonical(ctx, logicalDate, address)
	}
	viewerSendFromOrch := func(proc messageProcessor) http.HandlerFunc {
		ownerID := ""
		var ownerToken []byte
		if cfg != nil && cfg.LocalAgentOps.Enabled {
			configuredUserID := strings.TrimSpace(cfg.LocalAgentOps.UserID)
			if agentOpsUserIDPattern.MatchString(configuredUserID) {
				if token, err := readAgentOpsToken(cfg.LocalAgentOps.AuthTokenFile); err == nil {
					ownerID = configuredUserID
					ownerToken = token
				}
			}
		}
		attachmentStore := newRuntimeAttachmentStore(cfg)
		resolveSessionID := func(ctx context.Context) (modulecore.SessionID, error) {
			sess, _, err := resolveSession(ctx)
			if err != nil {
				return "", err
			}
			sessionID := modulecore.SessionID(sess.ID())
			if err := sessionID.Validate(); err != nil {
				return "", err
			}
			return sessionID, nil
		}
		resolveSessionBinding := func(ctx context.Context) (domainsession.CanonicalSessionPublicationBinding, error) {
			sess, _, err := resolveSession(ctx)
			if err != nil {
				return domainsession.CanonicalSessionPublicationBinding{}, err
			}
			binding, err := domainsession.NewCanonicalSessionPublicationBinding(sess)
			if err != nil {
				return domainsession.CanonicalSessionPublicationBinding{}, err
			}
			address, _, authenticatedUserID, err := viewerSessionIdentity(ctx)
			if err != nil {
				return domainsession.CanonicalSessionPublicationBinding{}, err
			}
			if binding.ChannelAddress() != address || binding.OwnerID() != authenticatedUserID {
				return domainsession.CanonicalSessionPublicationBinding{}, fmt.Errorf("canonical Viewer publication binding conflicts with ingress identity")
			}
			return binding, nil
		}
		resolveV2SessionBinding := func(ctx context.Context) (domainsession.CanonicalSessionPublicationBinding, error) {
			canonicalRepo, ok := sessionRepo.(canonicalViewerV2SessionRepository)
			if !ok || deps.responseFirst == nil {
				return domainsession.CanonicalSessionPublicationBinding{}, fmt.Errorf("canonical Viewer v2 reservation owner is unavailable")
			}
			address, _, authenticatedUserID, err := viewerSessionIdentity(ctx)
			if err != nil {
				return domainsession.CanonicalSessionPublicationBinding{}, err
			}
			if authenticatedUserID != "" && authenticatedUserID != deps.responseFirst.ownerID {
				return domainsession.CanonicalSessionPublicationBinding{}, fmt.Errorf("canonical Viewer v2 owner conflicts with authenticated CMD user")
			}
			bindingFor := func(sess *domainsession.Session, reserved bool) (domainsession.CanonicalSessionPublicationBinding, error) {
				if sess == nil {
					return domainsession.CanonicalSessionPublicationBinding{}, fmt.Errorf("canonical Viewer v2 Session is unavailable")
				}
				if authenticatedUserID != "" && reserved {
					reader, ok := sessionRepo.(canonicalViewerV2ErrorPublicationBindingReader)
					if !ok {
						return domainsession.CanonicalSessionPublicationBinding{}, fmt.Errorf("canonical Viewer v2 error publication authority is unavailable")
					}
					return reader.CurrentReservedV2ErrorPublicationBinding(ctx, sess.ID(), authenticatedUserID, address)
				}
				binding, err := domainsession.NewCanonicalSessionPublicationBinding(sess)
				if err != nil {
					return domainsession.CanonicalSessionPublicationBinding{}, err
				}
				if binding.ChannelAddress() != address || binding.OwnerID() != authenticatedUserID {
					return domainsession.CanonicalSessionPublicationBinding{}, fmt.Errorf("canonical Viewer v2 publication binding conflicts with ingress identity")
				}
				return binding, nil
			}
			now := time.Now().UTC()
			logicalDate := now.Format("2006-01-02")
			if existing, intent, found, lookupErr := canonicalRepo.LoadCanonicalWithCreationIntent(ctx, logicalDate, address); lookupErr != nil {
				return domainsession.CanonicalSessionPublicationBinding{}, lookupErr
			} else if found && existing != nil {
				sessionID := modulecore.SessionID(existing.ID())
				if err := sessionID.Validate(); err != nil {
					return domainsession.CanonicalSessionPublicationBinding{}, err
				}
				if intent != nil {
					if intent.Runtime != "v2" || intent.OwnerID != deps.responseFirst.ownerID {
						return domainsession.CanonicalSessionPublicationBinding{}, fmt.Errorf("canonical Viewer v2 reservation belongs to a different owner")
					}
					return bindingFor(existing, true)
				}
				if err := deps.responseFirst.ValidateExistingSession(ctx, sessionID); err == nil {
					return bindingFor(existing, false)
				}
			}
			createdAt, err := time.Parse("2006-01-02", logicalDate)
			if err != nil {
				return domainsession.CanonicalSessionPublicationBinding{}, err
			}
			sess, _, err := canonicalRepo.ReserveCanonicalV2(ctx, logicalDate, address, deps.responseFirst.ownerID, createdAt.UTC())
			if err != nil {
				return domainsession.CanonicalSessionPublicationBinding{}, err
			}
			if sess == nil {
				return domainsession.CanonicalSessionPublicationBinding{}, fmt.Errorf("canonical Viewer v2 reservation returned no session")
			}
			return bindingFor(sess, true)
		}
		resolveV2SessionID := func(ctx context.Context) (modulecore.SessionID, error) {
			binding, err := resolveV2SessionBinding(ctx)
			if err != nil {
				return "", err
			}
			return binding.SessionID(), nil
		}
		acquireLegacyActor := func(ctx context.Context, recipient modulechat.ViewerRecipient) (func(), error) {
			if deps == nil || deps.agentAdmission == nil || !isAgentHeartbeatActor(string(recipient)) {
				return nil, nil
			}
			release, err := deps.agentAdmission.Acquire(ctx, string(recipient), domaintask.PriorityHigh)
			if err != nil {
				return nil, fmt.Errorf("acquire %s legacy Viewer actor: %w", recipient, err)
			}
			if release == nil {
				return nil, fmt.Errorf("acquire %s legacy Viewer actor: admission returned no release", recipient)
			}
			return release, nil
		}
		messageHandler := func(ctx context.Context, req viewer.SendRequest) (string, error) {
			// The pre-session hook already holds the actor for RAM-admitted turns.
			if _, ramAdmitted := persistencequeue.AdmissionFromContext(ctx); !ramAdmitted {
				release, err := acquireLegacyActor(ctx, req.To)
				if err != nil {
					return "", err
				}
				if release != nil {
					defer release()
				}
			}
			// AuthenticatedViewerOwnerID accepts only the HTTP User scope installed
			// after Viewer ingress validates the configured owner Bearer. Capture
			// that proof before deriving Mio's Agent scope; publication gates below
			// continue to bind it to the unchanged canonical owner/session binding.
			authenticatedMioOwnerID := ""
			authenticatedMioViewerUser := false
			if deps != nil && deps.eventHub != nil && req.To == "mio" && isAuthenticatedMioViewerProvenance(req.Provenance) {
				var authErr error
				authenticatedMioOwnerID, authenticatedMioViewerUser, authErr = viewer.AuthenticatedViewerOwnerID(ctx)
				if authErr != nil {
					return "", authErr
				}
			}
			// The typed owner scope is supplied by Viewer ingress only after
			// validating the configured loopback owner Bearer. Derivation preserves
			// that scope while keeping anonymous clients public-only.
			trustedCtx, scopeErr := domaintool.DeriveAgentToolExecutionScope(ctx, req.TraceID, string(req.To), "chat", "", false)
			if scopeErr != nil {
				return "", scopeErr
			}
			ctx = trustedCtx
			ctx = domainattachment.WithTrustedRequestAttachments(ctx, req.Attachments)
			_, chatID, _, identityErr := viewerSessionIdentity(ctx)
			if identityErr != nil {
				return "", identityErr
			}
			log.Printf("[main] viewerSendFromOrch: start root_task_id=%s trace_id=%s message_id=%s viewer_client_id=%q recipient=%s attachments=%d %s", req.RootTaskID, req.TraceID, req.MessageID, req.ViewerClientID, req.To, len(req.Attachments), req.Provenance.LogFields())
			processReq := orchestrator.ProcessMessageRequest{
				MessageID:       req.MessageID,
				AgentMessageID:  req.AgentMessageID,
				TurnID:          req.TurnID,
				TraceID:         req.TraceID,
				RootTaskID:      req.RootTaskID,
				SessionID:       req.SessionID,
				Channel:         "viewer",
				ChatID:          chatID,
				UserMessage:     req.Message,
				To:              string(req.To),
				OperationSource: req.Provenance.OperationSource,
				AudioOutput:     orchestrator.AudioOutputIntent(req.AudioOutput),
				Attachments:     req.Attachments,
			}
			var deltaPublisher *mioDeltaPublicationQueue
			if ownerID != "" && deps != nil && deps.eventHub != nil && req.To == "mio" &&
				isAuthenticatedMioViewerProvenance(req.Provenance) {
				if authenticatedMioViewerUser && authenticatedMioOwnerID == ownerID {
					deltaPublisher = newMioDeltaPublicationQueue(authenticatedMioOwnerID, deps.eventHub)
					processReq = orchestrator.WithMioAnswerDeltaAdmission(processReq, func(delta orchestrator.MioAnswerDelta, qualification domainconversation.PreparedChatTurnPublicationGuard) (func(bool), error) {
						return deltaPublisher.Admit(ctx, delta, qualification)
					}, deltaPublisher.CloseAndWait)
				}
			}
			if processReq.AudioOutput == orchestrator.AudioOutputRequested {
				defer deps.captureViewerTTSTurn(string(req.TraceID), req.ViewerClientID)()
			}
			resp, err := proc.ProcessMessage(ctx, processReq)
			var publicationErr error
			if deltaPublisher != nil {
				publicationErr = deltaPublisher.CloseAndWait()
			}
			if err != nil {
				log.Printf("[main] viewerSendFromOrch: error root_task_id=%s trace_id=%s message_id=%s viewer_client_id=%q recipient=%s %s err=%v", req.RootTaskID, req.TraceID, req.MessageID, req.ViewerClientID, req.To, req.Provenance.LogFields(), err)
				return "", err
			}
			if publicationErr != nil {
				log.Printf("[main] viewerSendFromOrch: transient Mio delta publication failed root_task_id=%s trace_id=%s message_id=%s err=%v", req.RootTaskID, req.TraceID, req.MessageID, publicationErr)
				return "", publicationErr
			}
			if deps != nil && deps.reconcileActorGameActivity != nil && isAgentHeartbeatActor(string(req.To)) {
				if reconcileErr := deps.reconcileActorGameActivity(ctx, string(req.To)); reconcileErr != nil {
					log.Printf("[main] viewerSendFromOrch: post-turn activity reconciliation failed actor=%s: %v", req.To, reconcileErr)
				}
			}
			log.Printf("[main] viewerSendFromOrch: complete task_id=%s root_task_id=%s trace_id=%s message_id=%s viewer_client_id=%q recipient=%s route=%s %s", resp.TaskID, resp.RootTaskID, resp.TraceID, resp.MessageID, req.ViewerClientID, req.To, resp.Route, req.Provenance.LogFields())
			return resp.Response, nil
		}
		errorHandler := func(ctx context.Context, req viewer.SendRequest, err error) {
			if deps.eventRelay == nil {
				return
			}
			if req.To == modulechat.ViewerRecipientMio && req.PublicationBinding.Audience() == domainconversation.SessionAudiencePrivate {
				if publishErr := publishRuntimeViewerTerminalError(ctx, deps.eventRelay, req.PublicationBinding,
					modulecore.TraceID(req.TraceID), modulecore.TurnID(req.TurnID), modulecore.MessageID(req.MessageID),
					req.RootTaskID, req.SessionID, req.To, req.Provenance, true, err); publishErr != nil {
					log.Printf("[Viewer] error event publication failed task=%s: %v", req.RootTaskID, publishErr)
				}
				return
			}

			// Keep the established generic failure signal for public Mio turns and
			// other recipients. The authenticated Viewer→Mio owner exception above carries
			// its exact accepted publication binding and stronger envelope.
			_, chatID, _, identityErr := viewerSessionIdentity(ctx)
			if identityErr != nil {
				log.Printf("[Viewer] error event identity unavailable task=%s: %v", req.RootTaskID, identityErr)
				return
			}
			event := orchestrator.NewEventWithTraceID(modulecore.TraceID(req.TraceID),
				"viewer.error", "system", "viewer", err.Error(), "", req.RootTaskID, req.SessionID, "viewer", chatID)
			if recorder := turntiming.FromContext(ctx); recorder != nil {
				snapshot := recorder.Snapshot()
				event.Timing = &snapshot
			}
			if publishErr := deps.eventRelay.OnEvent(event); publishErr != nil {
				log.Printf("[Viewer] error event publication failed task=%s: %v", req.RootTaskID, publishErr)
			}
		}
		var v2Options *viewer.V2SendOptions
		var timing *turntiming.BatchRecorder
		var processing *viewer.V2ProcessingLifecycle
		if deps.responseFirst != nil && deps.responseFirst.processing != nil {
			timing = deps.responseFirst.processing.timing
			processing = deps.responseFirst.processing.lifecycle
		}
		var legacyPreSessionAdmission viewer.LegacyPreSessionAdmissionHook
		if deps != nil && deps.combinedChatProcessorEligible {
			legacyPreSessionAdmission = func(requestContext context.Context, identity viewer.LegacyPreSessionAdmissionIdentity) (context.Context, func(), error) {
				// Acquire Mio before binding the event relay. The previous actor
				// may still need to publish canonical events after sending its final.
				releaseActor, err := acquireLegacyActor(requestContext, identity.Recipient)
				if err != nil {
					return nil, nil, err
				}
				admittedContext, releaseChat, err := admitRuntimeLegacyViewerChat(
					requestContext,
					deps.persistenceQueue,
					deps.taskStore,
					deps.combinedChatAdmissionEnabled,
					deps.eventRelay,
					identity,
				)
				if releaseActor == nil {
					return admittedContext, releaseChat, err
				}
				return admittedContext, func() {
					defer releaseActor()
					if releaseChat != nil {
						releaseChat()
					}
				}, err
			}
		}
		v2Options = &viewer.V2SendOptions{
			Admission:                   sessionProtocolAdmission,
			LegacyResolveSessionBinding: resolveSessionBinding,
			LegacyPreSessionAdmission:   legacyPreSessionAdmission,
			ForegroundPin: func(r *http.Request, request viewer.ForegroundPinRequest) (viewer.ForegroundPinLease, error) {
				return pinViewerForegroundPresence(deps, r, request)
			},
		}
		if cfg != nil && strings.EqualFold(strings.TrimSpace(cfg.ConversationRuntime.Version), "v2") && deps.responseFirst != nil {
			v2Options.Enabled = true
			v2Options.ActorID = responseFirstActorID
			v2Options.ResolveSessionID = resolveV2SessionID
			v2Options.ResolveSessionBinding = resolveV2SessionBinding
			v2Options.Accept = deps.responseFirst.Accept
			v2Options.Process = deps.responseFirst.Process
			v2Options.Timing = timing
			v2Options.Processing = processing
			v2Options.OnError = func(errorCtx context.Context, accepted viewer.V2AcceptedTurn, err error) {
				log.Printf("[Viewer] response-first processing failed session_id=%s turn_id=%s error_type=%T", accepted.SessionID, accepted.TurnID, err)
				if deps.eventRelay != nil {
					if publishErr := publishRuntimeViewerTerminalError(errorCtx, deps.eventRelay, accepted.PublicationBinding,
						accepted.TraceID, accepted.TurnID, accepted.InputMessageID, "", string(accepted.SessionID),
						modulechat.ViewerRecipientMio, viewer.RequestProvenance{}, false, err); publishErr != nil {
						log.Printf("[Viewer] response-first error event publication failed session_id=%s error_type=%T", accepted.SessionID, publishErr)
					}
				}
			}
		}
		handler := viewer.HandleSendWithProtocolV2(messageHandler, errorHandler, attachmentStore, resolveSessionID, speechCancellationRegistry, v2Options)
		return viewer.WithCMDMioOwnerAuthentication(handler, ownerID, ownerToken)
	}
	v2ConversationEvents := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if deps == nil || deps.eventHub == nil || deps.responseFirst == nil {
			http.Error(w, "response-first conversation stream is unavailable", http.StatusServiceUnavailable)
			return
		}
		sess, found, err := loadExistingSession(r.Context())
		if err != nil || !found || sess == nil {
			http.Error(w, "canonical Viewer session is unavailable", http.StatusServiceUnavailable)
			return
		}
		sessionID := modulecore.SessionID(sess.ID())
		if sessionID.Validate() != nil {
			http.Error(w, "canonical Viewer session is invalid", http.StatusServiceUnavailable)
			return
		}
		state, found, err := deps.responseFirst.store.ReadSessionState(r.Context(), sessionID, deps.responseFirst.ownerID)
		if err != nil || !found || state.RuntimeVersion != responseFirstRuntimeVer {
			// EventSource retries this temporary failure after the first v2 send
			// pins a newly-created canonical session.
			http.Error(w, "owner-authorized response-first session is unavailable", http.StatusServiceUnavailable)
			return
		}
		deps.eventHub.HandleSessionPublicSSE(w, r, viewer.SessionPublicReplayScope{
			SessionID: sessionID, OwnerID: deps.responseFirst.ownerID, ActorID: responseFirstActorID, CutoverSeq: state.CutoverSeq,
		})
	})
	entryFromOrch := func(proc messageProcessor) http.HandlerFunc {
		return entryadapter.HandleWithObserver(
			func(ctx context.Context, req entryadapter.Request) (entryadapter.Result, error) {
				return processEntryRequestWithRuntime(ctx, proc, req, reportPath, ttsRuntime)
			},
			func(ctx context.Context, stage entryadapter.Stage, req entryadapter.Request, result *entryadapter.Result, err error) {
				route := ""
				taskID := ""
				eventSessionID := strings.TrimSpace(req.SessionID)
				if result != nil {
					route = result.Route
					taskID = result.TaskID
					if strings.TrimSpace(result.SessionID) != "" {
						eventSessionID = strings.TrimSpace(result.SessionID)
					}
				}
				if modulecore.SessionID(eventSessionID).Validate() != nil {
					eventSessionID = ""
				}
				if deps.eventRelay != nil {
					if publishErr := deps.eventRelay.OnEvent(orchestrator.NewEvent(
						"entry.stage",
						req.Platform,
						"system",
						string(stage),
						route,
						taskID,
						eventSessionID,
						req.Channel,
						req.UserID,
					)); publishErr != nil {
						log.Printf("[Entry] stage event publication failed stage=%s session=%s task=%s: %v", stage, req.SessionID, taskID, publishErr)
					}
				}
				switch stage {
				case entryadapter.StageReceived:
					log.Printf("[entry] stage=%s channel=%s user=%s session=%s", stage, req.Channel, req.UserID, req.SessionID)
				case entryadapter.StagePlanning:
					log.Printf("[entry] stage=%s session=%s", stage, req.SessionID)
				case entryadapter.StageCompleted:
					log.Printf("[entry] stage=%s session=%s route=%s task=%s", stage, req.SessionID, route, taskID)
				case entryadapter.StageFailed:
					log.Printf("[entry] stage=%s session=%s err=%v", stage, req.SessionID, err)
				default:
					log.Printf("[entry] stage=%s session=%s", stage, req.SessionID)
				}
			},
		)
	}
	chromeBridgeFromOrch := func(proc messageProcessor) (http.HandlerFunc, http.HandlerFunc, http.HandlerFunc) {
		bridge := chromeadapter.HandleBridge(func(ctx context.Context, req entryadapter.Request) (entryadapter.Result, error) {
			return processEntryRequestWithRuntime(ctx, proc, req, reportPath, ttsRuntime)
		})
		var sessionAccess chromeadapter.SessionAccessFilter
		var eventAccess chromeadapter.SessionEventAccessFilter
		var history func() []orchestrator.OrchestratorEvent
		var eventStream viewer.EventStream
		if deps != nil && deps.eventHub != nil && deps.sessionVisibility != nil {
			history = deps.eventHub.History
			eventStream = deps.eventHub
			visibility := deps.sessionVisibility
			sessionAccess = func(ctx context.Context, sessionID string) (bool, error) {
				return visibility.CanAccessSession(ctx, sessionID, "")
			}
			eventAccess = func(ctx context.Context, event orchestrator.OrchestratorEvent) (bool, error) {
				binding, allowed, err := visibility.ResolveEvent(ctx, event, "")
				if err != nil || !allowed {
					return false, err
				}
				return visibility.IsCurrent(ctx, binding)
			}
		}
		status := chromeadapter.HandleBridgeStatusWithSessionEventAccess(history, func() time.Time {
			return time.Now().UTC()
		}, sessionAccess, eventAccess)
		events := chromeadapter.HandleBridgeEventsWithSessionEventAccess(eventStream, sessionAccess, eventAccess)
		return bridge, status, events
	}
	return viewerBridgeFactories{
		ViewerSendFromOrch:   viewerSendFromOrch,
		V2ConversationEvents: v2ConversationEvents,
		SpeechCancel:         speechCancellationRegistry.HandleCancel(),
		SpeechProgress:       speechCancellationRegistry.HandleProgress(activeViewerControl.IsActiveAudio),
		EntryFromOrch:        entryFromOrch,
		ChromeBridgeFromOrch: chromeBridgeFromOrch,
	}
}

func publishRuntimeViewerTerminalError(
	ctx context.Context,
	relay *idleAwareEventListener,
	binding domainsession.CanonicalSessionPublicationBinding,
	traceID modulecore.TraceID,
	turnID modulecore.TurnID,
	messageID modulecore.MessageID,
	rootTaskID, sessionID string,
	recipient modulechat.ViewerRecipient,
	provenance viewer.RequestProvenance,
	requireAuthenticatedViewerProvenance bool,
	processingErr error,
) error {
	if relay == nil || processingErr == nil {
		return nil
	}
	if recipient != modulechat.ViewerRecipientMio || binding.Validate() != nil ||
		string(binding.SessionID()) != sessionID || traceID.Validate() != nil ||
		turnID.Validate() != nil || messageID.Validate() != nil {
		return errors.New("terminal Viewer error has no accepted canonical publication binding")
	}
	address := binding.ChannelAddress()
	if address.ChannelType() != "viewer" {
		return errors.New("terminal Viewer error has a non-Viewer canonical address")
	}
	if binding.Audience() == domainconversation.SessionAudiencePrivate {
		ownerID, authenticated, authErr := viewer.AuthenticatedViewerOwnerID(ctx)
		if authErr != nil || !authenticated || ownerID != binding.OwnerID() ||
			address.ExternalConversationID() != "cmd:"+ownerID ||
			requireAuthenticatedViewerProvenance && !isAuthenticatedMioViewerProvenance(provenance) {
			return errors.New("terminal Viewer error owner does not match authenticated Mio Viewer ingress")
		}
	} else if binding.Audience() != domainconversation.SessionAudiencePublic || binding.OwnerID() != "" ||
		address.ExternalConversationID() != publicViewerChatID {
		return errors.New("terminal Viewer error has an invalid public canonical address")
	}

	event := orchestrator.NewEventWithTraceID(traceID,
		"viewer.error", "system", "viewer", processingErr.Error(), "CHAT", rootTaskID,
		string(binding.SessionID()), address.ChannelType(), address.ExternalConversationID(),
	)
	event.Visibility = string(binding.Audience())
	event.PublicationIncarnation = binding.PublicationIncarnation()
	event.TurnID = turnID
	event.MessageID = messageID
	if recorder := turntiming.FromContext(ctx); recorder != nil {
		snapshot := recorder.Snapshot()
		event.Timing = &snapshot
	}
	return relay.OnEvent(event)
}

// isAuthenticatedMioViewerProvenance narrows an already validated HTTP User
// scope to the two supported Mio ingress contracts; client metadata alone is
// never an authentication proof.
func isAuthenticatedMioViewerProvenance(provenance viewer.RequestProvenance) bool {
	return (provenance.OperationSource == "RenCrow_CMD" && provenance.InteractionProfile == "cmd-chat") ||
		(provenance.OperationSource == "RenCrow_CORE" && provenance.InteractionProfile == "core-viewer")
}

func pinViewerForegroundPresence(deps *Dependencies, r *http.Request, request viewer.ForegroundPinRequest) (viewer.ForegroundPinLease, error) {
	if deps == nil || deps.surfacePresence == nil {
		return nil, &viewer.ForegroundPinError{StatusCode: http.StatusServiceUnavailable, ErrorCode: "foreground_not_ready", Message: "foreground presence is unavailable"}
	}
	client, profile, ok := surfacePresenceRequestProfile(r)
	if !ok {
		return nil, &viewer.ForegroundPinError{StatusCode: http.StatusForbidden, ErrorCode: "profile_surface_mismatch", Message: "trusted interaction profile is required"}
	}
	principal, ok := surfacePresenceRequestPrincipal(r)
	if !ok {
		return nil, &viewer.ForegroundPinError{StatusCode: http.StatusForbidden, ErrorCode: "authenticated_actor_invalid", Message: "authenticated actor is invalid"}
	}
	if client == "RenCrow_ASSISTANT" && profile == "assistant-core" {
		pin, err := deps.surfacePresence.PinForegroundRequest()
		if err != nil {
			return nil, surfacePresenceForegroundPinError(err)
		}
		return pin, nil
	}
	surface, ok := viewerForegroundPresenceSurface(profile)
	if !ok || !surfacePresenceProfileAllows(client, profile, surface) {
		return nil, &viewer.ForegroundPinError{StatusCode: http.StatusForbidden, ErrorCode: "profile_surface_mismatch", Message: "interaction profile does not allow foreground send"}
	}
	if !validSurfacePresenceViewerClientIDV2(request.ViewerClientID) {
		return nil, &viewer.ForegroundPinError{StatusCode: http.StatusBadRequest, ErrorCode: "invalid_viewer_client_id", Message: "viewer_client_id must be 1 to 128 UTF-8 bytes"}
	}
	if request.Presence == nil {
		return nil, &viewer.ForegroundPinError{StatusCode: http.StatusConflict, ErrorCode: "presence_required", Message: "register and claim foreground presence before sending"}
	}
	identity := surfacePresenceIdentity{principal: principal, clientType: client, viewerClientID: request.ViewerClientID}
	pin, err := deps.surfacePresence.PinForeground(identity,
		request.Presence.RuntimeEpoch,
		request.Presence.RegistrationReceipt,
		request.Presence.ClaimSeq,
	)
	if err == nil {
		return pin, nil
	}
	return nil, surfacePresenceForegroundPinError(err)
}

func surfacePresenceForegroundPinError(err error) *viewer.ForegroundPinError {
	var apiErr *surfacePresenceAPIError
	if errors.As(err, &apiErr) && apiErr != nil {
		return &viewer.ForegroundPinError{StatusCode: apiErr.status, ErrorCode: apiErr.code, Message: apiErr.message}
	}
	return &viewer.ForegroundPinError{StatusCode: http.StatusServiceUnavailable, ErrorCode: "foreground_not_ready", Message: "foreground presence could not be pinned"}
}

func viewerForegroundPresenceSurface(profile string) (string, bool) {
	switch profile {
	case "portal-chat":
		return "chat", true
	case "portal-idlechat":
		return "idlechat", true
	case "portal-games":
		return "games", true
	case "core-viewer":
		return "other", true
	case "cmd-chat", "cmd-idlechat":
		return "cmd", true
	default:
		return "", false
	}
}

func newViewerSessionProtocolAdmission(cfg *config.Config, deps *Dependencies, sessionRepo orchestrator.SessionRepository) *viewer.SessionProtocolAdmission {
	var projection viewerSessionRuntimeVersionProjection
	configuredOwnerID := conversationRuntimeUserID(cfg)
	if deps != nil {
		if deps.responseFirst != nil {
			if canonicalProjection, ok := deps.responseFirst.store.(viewerSessionRuntimeVersionProjection); ok {
				projection = canonicalProjection
			}
			configuredOwnerID = deps.responseFirst.ownerID
		} else if canonicalProjection, ok := deps.canonicalEventStore.(viewerSessionRuntimeVersionProjection); ok {
			projection = canonicalProjection
		}
	}
	if projection == nil || strings.TrimSpace(configuredOwnerID) == "" {
		return viewer.NewSessionProtocolAdmission(func(context.Context, modulecore.SessionID) (string, bool, error) {
			return "", false, fmt.Errorf("EventStore session protocol projection is unavailable")
		})
	}
	ownerForRequest := func(ctx context.Context) (string, error) {
		ownerID := configuredOwnerID
		if userScope, verified := domaintool.AuthenticatedHTTPUserScopeFromContext(ctx); verified {
			ownerID = userScope.AuthenticatedUserID
		} else if scope, found := domaintool.ToolExecutionScopeFromContext(ctx); found &&
			(scope.AuthenticatedUserID != "" || scope.Allows(domaintool.DataScopeUser)) {
			return "", fmt.Errorf("authenticated Viewer owner proof is unavailable")
		}
		return ownerID, nil
	}
	versionLookup := func(ctx context.Context, sessionID modulecore.SessionID) (string, bool, error) {
		ownerID, err := ownerForRequest(ctx)
		if err != nil {
			return "", false, err
		}
		return projection.SessionRuntimeVersion(ctx, sessionID, ownerID)
	}
	reservationLookup := func(ctx context.Context, sessionID modulecore.SessionID) (bool, error) {
		reader, ok := sessionRepo.(responseFirstReservationReader)
		if !ok {
			return false, fmt.Errorf("owner-checked session reservation lookup is unavailable")
		}
		ownerID, err := ownerForRequest(ctx)
		if err != nil {
			return false, err
		}
		return reader.IsCanonicalV2Reserved(ctx, string(sessionID), ownerID)
	}
	return viewer.NewSessionProtocolAdmissionWithReservationLookup(versionLookup, reservationLookup)
}
