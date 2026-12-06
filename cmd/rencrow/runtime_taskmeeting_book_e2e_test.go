package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/boardcommunication"
	"github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/eventstore"
)

const nativeBookMeetingBoardBearer = "native-book-meeting-board-token"

type nativeBookMeetingBoardWire struct {
	t               *testing.T
	mu              sync.Mutex
	server          *httptest.Server
	client          *boardcommunication.Client
	identity        boardcommunication.ConnectionIdentity
	threadID        string
	channelID       string
	title           string
	messages        []boardcommunication.BoardMessage
	storedSends     map[string]nativeBookMeetingStoredSend
	threadReadCount int
}

type nativeBookMeetingStoredSend struct {
	request boardcommunication.SendRequest
	receipt boardcommunication.SendReceipt
}

type nativeBookMeetingSendRequest struct {
	ChannelID      string   `json:"channel_id"`
	ThreadID       string   `json:"thread_id"`
	Title          string   `json:"title"`
	Body           string   `json:"body"`
	Recipients     []string `json:"recipients"`
	Mentions       []string `json:"mentions"`
	IdempotencyKey string   `json:"idempotency_key"`
}

func newNativeBookMeetingBoardWire(t *testing.T, threadID, channelID, title string) *nativeBookMeetingBoardWire {
	t.Helper()
	wire := &nativeBookMeetingBoardWire{
		t: t, identity: boardInboxTestIdentity, threadID: threadID, channelID: channelID, title: title,
		messages:    []boardcommunication.BoardMessage{{ID: "existing-message", Seq: 1, By: "peer-alpha", At: "2026-12-06T00:00:00Z", Body: "Existing book discussion", Mentions: []string{}, Recipients: []string{}, ChannelID: channelID, ThreadID: threadID}},
		storedSends: make(map[string]nativeBookMeetingStoredSend),
	}
	wire.server = httptest.NewServer(http.HandlerFunc(wire.serveHTTP))
	client, err := boardcommunication.NewClient(boardcommunication.Options{
		URL: wire.server.URL, ExpectedConnection: wire.identity,
		TokenSource: func(context.Context) ([]byte, error) { return []byte(nativeBookMeetingBoardBearer), nil },
	})
	if err != nil {
		t.Fatalf("create pinned synthetic BOARD client: %v", err)
	}
	wire.client = client
	t.Cleanup(func() {
		client.Close()
		wire.server.Close()
	})
	return wire
}

func (wire *nativeBookMeetingBoardWire) boot(ownerID string) *boardCommunicationBoot {
	pin := eventstore.BoardConnectionPin{OwnerID: ownerID, PrincipalID: wire.identity.PrincipalID,
		JournalInstanceID: wire.identity.JournalInstanceID, CutoverAt: time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC)}
	composition := &boardCommunicationComposition{
		deps:        boardCommunicationCompositionDeps{Pin: pin, AllowedChannelIDs: []string{wire.channelID}},
		boardClient: wire.client,
	}
	return &boardCommunicationBoot{composition: composition}
}

func (wire *nativeBookMeetingBoardWire) serveHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer "+nativeBookMeetingBoardBearer ||
		r.Header.Get("X-BOARD-Principal-ID") != wire.identity.PrincipalID ||
		r.Header.Get("X-BOARD-Journal-Instance-ID") != wire.identity.JournalInstanceID {
		writeNativeBookMeetingBoardJSON(w, http.StatusForbidden, map[string]any{"error": "synthetic pin mismatch"})
		return
	}
	w.Header().Set("X-Correlation-ID", "correlation-book-meeting")
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/connection":
		writeNativeBookMeetingBoardJSON(w, http.StatusOK, map[string]any{"principal_id": wire.identity.PrincipalID,
			"journal_instance_id": wire.identity.JournalInstanceID, "correlation_id": "correlation-book-meeting"})
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/threads/"+wire.threadID:
		wire.mu.Lock()
		wire.threadReadCount++
		messages := append([]boardcommunication.BoardMessage(nil), wire.messages...)
		wire.mu.Unlock()
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		if limit > 0 && len(messages) > limit {
			messages = messages[:limit]
		}
		writeNativeBookMeetingBoardJSON(w, http.StatusOK, map[string]any{"thread": boardcommunication.BoardThread{
			ID: wire.threadID, Space: wire.channelID, Title: wire.title, CreatedAt: "2026-12-06T00:00:00Z", UpdatedAt: "2026-12-06T00:00:00Z",
			Participants: []string{}, Messages: messages,
		}, "next_cursor": "", "correlation_id": "correlation-book-meeting"})
	case r.Method == http.MethodPost && r.URL.Path == "/api/v1/threads/"+wire.threadID+"/messages":
		var request nativeBookMeetingSendRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			wire.t.Errorf("decode send: %v", err)
			writeNativeBookMeetingBoardJSON(w, http.StatusBadRequest, map[string]any{"error": "bad request"})
			return
		}
		wire.mu.Lock()
		if prior, exists := wire.storedSends[request.IdempotencyKey]; exists {
			wire.mu.Unlock()
			if prior.request.ChannelID != request.ChannelID || prior.request.ThreadID != request.ThreadID || prior.request.Title != request.Title ||
				prior.request.Body != request.Body || !sameTaskMeetingBoardRecipients(prior.request.Recipients, request.Recipients) ||
				!sameTaskMeetingBoardRecipients(prior.request.Mentions, request.Mentions) {
				wire.t.Errorf("BOARD idempotency replay changed the frozen payload: prior=%+v request=%+v", prior.request, request)
				writeNativeBookMeetingBoardJSON(w, http.StatusConflict, map[string]any{"error": "idempotency_conflict"})
				return
			}
			writeNativeBookMeetingBoardJSON(w, http.StatusCreated, map[string]any{"receipt": prior.receipt, "correlation_id": "correlation-book-meeting"})
			return
		}
		if request.ChannelID != wire.channelID || request.ThreadID != wire.threadID || request.Title != "" || request.Body == "" || len(request.Recipients) != 0 || request.IdempotencyKey == "" {
			wire.t.Errorf("book minutes did not target the existing thread: %+v", request)
		}
		messageID := fmt.Sprintf("book-message-%d", len(wire.messages))
		sequence := int64(len(wire.messages) + 1)
		receipt := boardcommunication.SendReceipt{ThreadID: wire.threadID, MessageID: messageID,
			StoredAt: time.Date(2026, 12, 6, 0, 1, 0, 0, time.UTC), Status: "stored"}
		wire.messages = append(wire.messages, boardcommunication.BoardMessage{ID: messageID, Seq: sequence, By: wire.identity.PrincipalID,
			At: "2026-12-06T00:01:00Z", Body: request.Body, Mentions: []string{}, Recipients: []string{}, ChannelID: wire.channelID, ThreadID: wire.threadID})
		wire.storedSends[request.IdempotencyKey] = nativeBookMeetingStoredSend{request: boardcommunication.SendRequest{ChannelID: request.ChannelID, ThreadID: request.ThreadID,
			Title: request.Title, Body: request.Body, Recipients: append([]string{}, request.Recipients...), Mentions: append([]string{}, request.Mentions...), IdempotencyKey: request.IdempotencyKey}, receipt: receipt}
		wire.mu.Unlock()
		writeNativeBookMeetingBoardJSON(w, http.StatusCreated, map[string]any{"receipt": receipt, "correlation_id": "correlation-book-meeting"})
	default:
		wire.t.Errorf("unexpected BOARD request %s %s", r.Method, r.URL.String())
		writeNativeBookMeetingBoardJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
	}
}

func writeNativeBookMeetingBoardJSON(w http.ResponseWriter, status int, value any) {
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func (wire *nativeBookMeetingBoardWire) sentMessages() []boardcommunication.SendRequest {
	wire.mu.Lock()
	defer wire.mu.Unlock()
	result := make([]boardcommunication.SendRequest, 0, len(wire.messages)-1)
	for _, message := range wire.messages[1:] {
		result = append(result, boardcommunication.SendRequest{ChannelID: message.ChannelID, ThreadID: message.ThreadID, Body: message.Body,
			Recipients: append([]string{}, message.Recipients...)})
	}
	return result
}

func (wire *nativeBookMeetingBoardWire) sendCount() int {
	wire.mu.Lock()
	defer wire.mu.Unlock()
	return len(wire.messages) - 1
}

func (wire *nativeBookMeetingBoardWire) threadReads() int {
	wire.mu.Lock()
	defer wire.mu.Unlock()
	return wire.threadReadCount
}
