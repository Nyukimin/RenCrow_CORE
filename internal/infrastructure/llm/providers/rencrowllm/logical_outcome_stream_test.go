package rencrowllm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/domain/llm"
	domainrouting "github.com/Nyukimin/RenCrow_CORE/internal/domain/routing"
	infrarouting "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/routing"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

func logicalOutcomeRequest(onToken llm.StreamCallback, onEvent llm.LogicalOutcomeEventCallback) llm.GenerateRequest {
	return llm.GenerateRequest{
		Messages:              []llm.Message{{Role: "user", Content: "hello"}},
		LogicalOutcomeStream:  llm.LogicalOutcomeStreamV1,
		OnLogicalOutcomeEvent: onEvent,
		OnToken:               onToken,
	}
}

func writeLogicalSSE(w http.ResponseWriter, events ...string) {
	w.Header().Set("Content-Type", "text/event-stream")
	for _, event := range events {
		_, _ = fmt.Fprint(w, event)
	}
}

func TestGatewayProviderLogicalOutcomeStreamSendsOptInAndDispatchesTextOnly(t *testing.T) {
	var request map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode request: %v", err)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, ok := w.(http.Flusher)
		if !ok {
			t.Error("response writer does not support flushing")
			return
		}
		// Split a data line across flushed writes to exercise network fragmentation.
		for _, fragment := range []string{
			"event: answer_start\n",
			"data: {\"schema_version\":2,\"route\":\"CHAT\",",
			"\"payload_kind\":\"text\"}\n\n",
			"event: answer_delta\n",
			"data: {\"text\":\"hello \"}\n\n",
			"event: answer_delta\n",
			"data: {\"text\":\"world\"}\n\n",
			"event: answer_done\n",
			"data: {\"finish_reason\":\"stop\"}\n\n",
			"data: [DONE]\n\n",
		} {
			_, _ = fmt.Fprint(w, fragment)
			flusher.Flush()
		}
	}))
	defer server.Close()

	var tokens []string
	var events []llm.LogicalOutcomeEvent
	provider := NewGatewayProviderWithOptions("", "mio", server.URL, time.Second)
	response, err := provider.Generate(context.Background(), logicalOutcomeRequest(
		func(token string) { tokens = append(tokens, token) },
		func(event llm.LogicalOutcomeEvent) error {
			events = append(events, event)
			return nil
		},
	))
	if err != nil {
		t.Fatalf("Generate() error = %v", err)
	}
	if request["stream"] != true {
		t.Fatalf("request stream = %#v, want true", request["stream"])
	}
	metadata, _ := request["rencrow"].(map[string]any)
	if metadata["logical_outcome_stream"] != llm.LogicalOutcomeStreamV1 {
		t.Fatalf("rencrow.logical_outcome_stream = %#v, want %q", metadata["logical_outcome_stream"], llm.LogicalOutcomeStreamV1)
	}
	if response.Content != "hello world" || response.FinishReason != "stop" {
		t.Fatalf("response = %#v, want complete logical answer", response)
	}
	if strings.Join(tokens, "") != "hello world" {
		t.Fatalf("OnToken values = %#v, want only answer_delta text", tokens)
	}
	wantKinds := []llm.LogicalOutcomeEventKind{
		llm.LogicalOutcomeAnswerStart,
		llm.LogicalOutcomeAnswerDelta,
		llm.LogicalOutcomeAnswerDelta,
		llm.LogicalOutcomeAnswerDone,
	}
	if len(events) != len(wantKinds) {
		t.Fatalf("logical events = %#v, want %d events", events, len(wantKinds))
	}
	for i, want := range wantKinds {
		if events[i].Kind != want {
			t.Errorf("logical event %d kind = %q, want %q", i, events[i].Kind, want)
		}
	}
	if events[0].SchemaVersion != 2 || events[0].Route != "CHAT" || events[0].PayloadKind != "text" {
		t.Fatalf("answer_start = %#v, want schema v2 CHAT text", events[0])
	}
}

func TestGatewayProviderLogicalOutcomeStreamV2CarriesOnlyTerminalBoundaryMetadata(t *testing.T) {
	var gatewayRequest map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&gatewayRequest); err != nil {
			t.Errorf("decode request: %v", err)
		}
		writeLogicalSSE(w,
			"event: answer_start\n",
			"data: {\"schema_version\":3,\"route\":\"CHAT\",\"payload_kind\":\"text\"}\n\n",
			"event: answer_delta\n",
			"data: {\"text\":\"answer\"}\n\n",
			"event: answer_done\n",
			"data: {\"finish_reason\":\"stop\",\"thread_boundary\":\"new\"}\n\n",
			"data: [DONE]\n\n",
		)
	}))
	defer server.Close()

	var tokens strings.Builder
	var events []llm.LogicalOutcomeEvent
	provider := NewGatewayProviderWithOptions("", "mio", server.URL, time.Second)
	request := logicalOutcomeRequest(func(token string) { tokens.WriteString(token) }, func(event llm.LogicalOutcomeEvent) error {
		events = append(events, event)
		return nil
	})
	request.LogicalOutcomeStream = "v2"
	response, err := provider.Generate(context.Background(), request)
	if err != nil {
		t.Fatalf("Generate() error = %v", err)
	}
	if response.Content != "answer" || tokens.String() != "answer" {
		t.Fatalf("response/text callback = %#v / %q, want answer only", response, tokens.String())
	}
	if len(events) != 3 {
		t.Fatalf("logical events = %#v, want answer_start, delta, and done", events)
	}
	if events[0].SchemaVersion != 3 || events[1].ThreadBoundary != "" || events[2].ThreadBoundary != "new" {
		t.Fatalf("logical events = %#v, want v2 events with boundary only on answer_done", events)
	}
	metadata, _ := gatewayRequest["rencrow"].(map[string]any)
	if metadata["logical_outcome_stream"] != llm.LogicalOutcomeStreamV2 {
		t.Fatalf("rencrow.logical_outcome_stream = %#v, want %q", metadata["logical_outcome_stream"], llm.LogicalOutcomeStreamV2)
	}
}

func TestGatewayProviderSendsMioLogicalOutcomeSchema(t *testing.T) {
	var request map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode request: %v", err)
		}
		writeLogicalSSE(w, "event: retrieval_request\n", `data: {"schema_version":3,"route":"CHAT","requests":[{"source_kind":"research","query":"publisher record","references":[],"information_needed":"publication identifier"}],"thread_boundary":"unknown"}`+"\n\n", "data: [DONE]\n\n")
	}))
	defer server.Close()

	provider := NewGatewayProviderWithOptions("", "mio", server.URL, time.Second)
	classifier := infrarouting.NewLLMClassifier(provider, "")
	fixedRoute := domainrouting.RouteCHAT
	classification, err := classifier.ClassifyWithMioTurnOutcome(context.Background(), llm.GenerateRequest{
		LogicalOutcomeStream:  llm.LogicalOutcomeStreamV2,
		OnLogicalOutcomeEvent: func(llm.LogicalOutcomeEvent) error { return nil },
	}, &fixedRoute)
	if err != nil || len(classification.Outcome.Requests) != 1 || classification.Outcome.Requests[0].SourceKind != "research" {
		t.Fatalf("classification = %+v, err = %v", classification, err)
	}
	format, _ := request["response_format"].(map[string]any)
	if format["type"] != "json_object" || format["schema"] == nil {
		t.Fatalf("response_format = %v, want json_object with the Mio outcome schema", format)
	}
	compiler := jsonschema.NewCompiler()
	const resource = "urn:rencrow:mio-outcome-test"
	if err := compiler.AddResource(resource, format["schema"]); err != nil {
		t.Fatal(err)
	}
	schema, err := compiler.Compile(resource)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		content string
		valid   bool
	}{
		{`{"schema_version":3,"route":"CHAT","outcome":{"kind":"retrieve","requests":[{"source_kind":"research","query":"record","references":[],"information_needed":"identifier"}]},"thread_boundary":"unknown"}`, true},
		{`{"schema_version":3,"route":"CHAT","outcome":{"kind":"answer","text":"Hello!"},"thread_boundary":"keep"}`, true},
		{`{"schema_version":3,"route":"CHAT","outcome":{"kind":"retrieve","text":"An answer","requests":[]},"thread_boundary":"unknown"}`, false},
		{`{"schema_version":2,"route":"CHAT","outcome":{"kind":"answer","text":"Hello!"},"thread_boundary":"keep"}`, false},
		{`{"schema_version":3,"route":"PLAN","outcome":{"kind":"handoff"},"thread_boundary":"new"}`, false},
		{`{"schema_version":3,"route":"CHAT","outcome":{"kind":"retrieve","requests":[{"source_kind":"unregistered","query":"record","references":[],"information_needed":"identifier"}]},"thread_boundary":"unknown"}`, false},
	} {
		var outcome any
		if err := json.Unmarshal([]byte(tc.content), &outcome); err != nil {
			t.Fatal(err)
		}
		if err := schema.Validate(outcome); (err == nil) != tc.valid {
			t.Errorf("schema.Validate(%s) = %v, want valid=%t", tc.content, err, tc.valid)
		}
	}
}

func TestGatewayProviderLogicalOutcomeStreamV2BoundaryFallbackAndStrictKeys(t *testing.T) {
	for _, tc := range []struct {
		name         string
		terminal     string
		wantBoundary string
		wantError    bool
	}{
		{name: "missing boundary", terminal: `{"finish_reason":"stop"}`},
		{name: "null boundary", terminal: `{"finish_reason":"stop","thread_boundary":null}`},
		{name: "wrong boundary type", terminal: `{"finish_reason":"stop","thread_boundary":[]}`},
		{name: "oversized numeric boundary", terminal: `{"finish_reason":"stop","thread_boundary":1e400}`},
		{name: "unknown boundary value", terminal: `{"finish_reason":"stop","thread_boundary":"later"}`},
		{name: "duplicate boundary field", terminal: `{"finish_reason":"stop","thread_boundary":"new","thread_boundary":"keep"}`, wantError: true},
		{name: "duplicate nested field", terminal: `{"finish_reason":"stop","thread_boundary":{"x":1,"x":2}}`, wantError: true},
		{name: "unknown event field", terminal: `{"finish_reason":"stop","thread_boundary":"new","extra":true}`, wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				writeLogicalSSE(w,
					"event: answer_start\n",
					"data: {\"schema_version\":3,\"route\":\"CHAT\",\"payload_kind\":\"text\"}\n\n",
					"event: answer_delta\n",
					"data: {\"text\":\"answer\"}\n\n",
					"event: answer_done\n",
					"data: "+tc.terminal+"\n\n",
					"data: [DONE]\n\n",
				)
			}))
			defer server.Close()

			var events []llm.LogicalOutcomeEvent
			request := logicalOutcomeRequest(nil, func(event llm.LogicalOutcomeEvent) error {
				events = append(events, event)
				return nil
			})
			request.LogicalOutcomeStream = llm.LogicalOutcomeStreamV2
			provider := NewGatewayProviderWithOptions("", "mio", server.URL, time.Second)
			_, err := provider.Generate(context.Background(), request)
			if tc.wantError {
				if err == nil {
					t.Fatal("Generate() error = nil, want strict event rejection")
				}
				return
			}
			if err != nil {
				t.Fatalf("Generate() error = %v", err)
			}
			if len(events) != 3 || events[2].ThreadBoundary != tc.wantBoundary {
				t.Fatalf("events = %#v, want terminal boundary %q", events, tc.wantBoundary)
			}
		})
	}
}

func TestGatewayProviderLogicalOutcomeRetrievalDoesNotReachOnToken(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeLogicalSSE(w,
			"event: retrieval_request\n",
			"data: {\"schema_version\":2,\"route\":\"CHAT\",\"requests\":[{\"domain\":\"news\"}]}\n\n",
			"data: [DONE]\n\n",
		)
	}))
	defer server.Close()

	var tokens []string
	var events []llm.LogicalOutcomeEvent
	provider := NewGatewayProviderWithOptions("", "mio", server.URL, time.Second)
	response, err := provider.Generate(context.Background(), logicalOutcomeRequest(
		func(token string) { tokens = append(tokens, token) },
		func(event llm.LogicalOutcomeEvent) error {
			events = append(events, event)
			return nil
		},
	))
	if err != nil {
		t.Fatalf("Generate() error = %v", err)
	}
	if response.Content != "" || len(tokens) != 0 {
		t.Fatalf("response content=%q tokens=%#v; retrieval JSON must not become answer text", response.Content, tokens)
	}
	if len(events) != 1 || events[0].Kind != llm.LogicalOutcomeRetrievalRequest {
		t.Fatalf("logical events = %#v, want one retrieval_request", events)
	}
	if string(events[0].RetrievalRequests) != `[{"domain":"news"}]` {
		t.Fatalf("retrieval requests = %s", events[0].RetrievalRequests)
	}
}

func TestGatewayProviderLogicalOutcomeHandoffIsTypedAndNeverBecomesText(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeLogicalSSE(w,
			"event: handoff\n",
			"data: {\"schema_version\":2,\"route\":\"CODE\"}\n\n",
			"data: [DONE]\n\n",
		)
	}))
	defer server.Close()

	var tokens []string
	var events []llm.LogicalOutcomeEvent
	provider := NewGatewayProviderWithOptions("", "mio", server.URL, time.Second)
	response, err := provider.Generate(context.Background(), logicalOutcomeRequest(
		func(token string) { tokens = append(tokens, token) },
		func(event llm.LogicalOutcomeEvent) error {
			events = append(events, event)
			return nil
		},
	))
	if err != nil {
		t.Fatalf("Generate() error = %v", err)
	}
	if response.Content != "" || len(tokens) != 0 {
		t.Fatalf("response content=%q tokens=%#v; handoff must not become answer text", response.Content, tokens)
	}
	if len(events) != 1 || events[0].Kind != llm.LogicalOutcomeHandoff || events[0].SchemaVersion != 2 || events[0].Route != "CODE" {
		t.Fatalf("logical events = %#v, want typed handoff for CODE", events)
	}
}

func TestGatewayProviderLogicalOutcomeRequiresEOFAfterDone(t *testing.T) {
	doneFlushed := make(chan struct{})
	releaseEOF := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, ok := w.(http.Flusher)
		if !ok {
			t.Error("response writer does not support flushing")
			return
		}
		_, _ = fmt.Fprint(w, "event: handoff\ndata: {\"schema_version\":2,\"route\":\"CODE\"}\n\n")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
		flusher.Flush()
		close(doneFlushed)
		select {
		case <-releaseEOF:
		case <-r.Context().Done():
		}
	}))
	defer server.Close()

	provider := NewGatewayProviderWithOptions("", "mio", server.URL, time.Second)
	result := make(chan error, 1)
	go func() {
		_, err := provider.Generate(context.Background(), logicalOutcomeRequest(nil, func(llm.LogicalOutcomeEvent) error { return nil }))
		result <- err
	}()
	select {
	case <-doneFlushed:
	case <-time.After(time.Second):
		t.Fatal("server did not flush the handoff terminal")
	}
	select {
	case err := <-result:
		t.Fatalf("Generate() returned before EOF after [DONE]: %v", err)
	case <-time.After(25 * time.Millisecond):
	}
	close(releaseEOF)
	select {
	case err := <-result:
		if err != nil {
			t.Fatalf("Generate() error after EOF = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("Generate() did not complete after EOF")
	}
}

func TestGatewayProviderLogicalOutcomeRejectsIncompleteOrInvalidStreams(t *testing.T) {
	tests := []struct {
		name   string
		stream string
	}{
		{
			name: "EOF without DONE",
			stream: "event: answer_start\ndata: {\"schema_version\":2,\"route\":\"CHAT\",\"payload_kind\":\"text\"}\n\n" +
				"event: answer_delta\ndata: {\"text\":\"partial\"}\n\n" +
				"event: answer_done\ndata: {\"finish_reason\":\"stop\"}\n\n",
		},
		{
			name: "contradictory answer and retrieval branches",
			stream: "event: answer_start\ndata: {\"schema_version\":2,\"route\":\"CHAT\",\"payload_kind\":\"text\"}\n\n" +
				"event: answer_delta\ndata: {\"text\":\"partial\"}\n\n" +
				"event: retrieval_request\ndata: {\"schema_version\":2,\"route\":\"CHAT\",\"requests\":[]}\n\n" +
				"data: [DONE]\n\n",
		},
		{
			name: "contradictory answer and handoff branches",
			stream: "event: answer_start\ndata: {\"schema_version\":2,\"route\":\"CHAT\",\"payload_kind\":\"text\"}\n\n" +
				"event: answer_delta\ndata: {\"text\":\"partial\"}\n\n" +
				"event: handoff\ndata: {\"schema_version\":2,\"route\":\"CODE\"}\n\n" +
				"data: [DONE]\n\n",
		},
		{
			name:   "handoff without DONE",
			stream: "event: handoff\ndata: {\"schema_version\":2,\"route\":\"CODE\"}\n\n",
		},
		{
			name:   "malformed event payload",
			stream: "event: answer_start\ndata: {not-json}\n\n",
		},
		{
			name: "typed error after delta",
			stream: "event: answer_start\ndata: {\"schema_version\":2,\"route\":\"CHAT\",\"payload_kind\":\"text\"}\n\n" +
				"event: answer_delta\ndata: {\"text\":\"partial\"}\n\n" +
				"data: {\"error\":{\"code\":\"NORMALIZATION_ERROR\",\"message\":\"invalid outcome\",\"retryable\":false}}\n\n" +
				"data: [DONE]\n\n",
		},
	}

	var requestCount atomic.Int32
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				requestCount.Add(1)
				writeLogicalSSE(w, tt.stream)
			}))
			defer server.Close()
			requestCount.Store(0)

			provider := NewGatewayProviderWithOptions("", "mio", server.URL, time.Second)
			var tokens []string
			response, err := provider.Generate(context.Background(), logicalOutcomeRequest(
				func(token string) { tokens = append(tokens, token) },
				func(llm.LogicalOutcomeEvent) error { return nil },
			))
			if err == nil {
				t.Fatalf("Generate() succeeded with response %#v", response)
			}
			if requestCount.Load() != 1 {
				t.Fatalf("request count = %d, want one attempt", requestCount.Load())
			}
			if tt.name == "typed error after delta" {
				var gatewayErr *GatewayError
				if !errors.As(err, &gatewayErr) || gatewayErr.Code != "NORMALIZATION_ERROR" {
					t.Fatalf("error = %T %v, want typed NORMALIZATION_ERROR", err, err)
				}
			}
		})
	}
}

func TestGatewayProviderLogicalOutcomeCancellationDoesNotReturnSuccess(t *testing.T) {
	started := make(chan struct{})
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		flusher, ok := w.(http.Flusher)
		if !ok {
			t.Error("response writer does not support flushing")
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "event: answer_start\ndata: {\"schema_version\":2,\"route\":\"CHAT\",\"payload_kind\":\"text\"}\n\n")
		_, _ = fmt.Fprint(w, "event: answer_delta\ndata: {\"text\":\"partial\"}\n\n")
		flusher.Flush()
		close(started)
		<-r.Context().Done()
	}))
	defer server.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tokens := make(chan string, 1)
	result := make(chan error, 1)
	provider := NewGatewayProviderWithOptions("", "mio", server.URL, 2*time.Second)
	go func() {
		_, err := provider.Generate(ctx, logicalOutcomeRequest(
			func(token string) { tokens <- token },
			func(llm.LogicalOutcomeEvent) error { return nil },
		))
		result <- err
	}()

	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("server did not start the SSE response")
	}
	select {
	case token := <-tokens:
		if token != "partial" {
			t.Fatalf("first token = %q, want partial", token)
		}
	case <-time.After(time.Second):
		t.Fatal("answer delta was not delivered before cancellation")
	}
	cancel()
	select {
	case err := <-result:
		if err == nil {
			t.Fatal("Generate() succeeded after cancellation without DONE")
		}
	case <-time.After(time.Second):
		t.Fatal("Generate() did not stop after context cancellation")
	}
	if requests.Load() != 1 {
		t.Fatalf("request count = %d, want one attempt", requests.Load())
	}
}

func TestGatewayProviderLogicalOutcomeCallbackCanRejectBeforeText(t *testing.T) {
	var requestCount atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requestCount.Add(1)
		writeLogicalSSE(w,
			"event: answer_start\ndata: {\"schema_version\":2,\"route\":\"UNEXPECTED\",\"payload_kind\":\"text\"}\n\n",
			"event: answer_delta\ndata: {\"text\":\"must not leak\"}\n\n",
			"event: answer_done\ndata: {\"finish_reason\":\"stop\"}\n\n",
			"data: [DONE]\n\n",
		)
	}))
	defer server.Close()

	var tokens []string
	provider := NewGatewayProviderWithOptions("", "mio", server.URL, time.Second)
	_, err := provider.Generate(context.Background(), logicalOutcomeRequest(
		func(token string) { tokens = append(tokens, token) },
		func(event llm.LogicalOutcomeEvent) error {
			if event.Kind == llm.LogicalOutcomeAnswerStart && event.Route != "CHAT" {
				return errors.New("unexpected route")
			}
			return nil
		},
	))
	if err == nil || !strings.Contains(err.Error(), "unexpected route") {
		t.Fatalf("Generate() error = %v, want callback rejection", err)
	}
	if len(tokens) != 0 {
		t.Fatalf("OnToken received %#v after callback rejected answer_start", tokens)
	}
	if requestCount.Load() != 1 {
		t.Fatalf("request count = %d, want one attempt", requestCount.Load())
	}
}
