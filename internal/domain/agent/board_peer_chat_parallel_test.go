package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/domain/conversation"
	"github.com/Nyukimin/RenCrow_CORE/internal/domain/llm"
	modulecore "github.com/Nyukimin/RenCrow_CORE/modules/core"
)

// Concurrent requests share the actual same reply-only composer and generator,
// but must not share prompt snapshots, contracts, or output state.
type parallelBoardPeerProvider struct {
	a, b    modulecore.SessionID
	entered chan struct{}
	release chan struct{}
}

func (*parallelBoardPeerProvider) Name() string { return "synthetic-reply-only-parallel" }
func (p *parallelBoardPeerProvider) GenerateConversation(ctx context.Context, s conversation.ConversationScope, r llm.GenerateRequest) (llm.GenerateResponse, error) {
	want, unwanted := "THREAD-A-ONLY", "THREAD-B-ONLY"
	if s.SessionID == p.b {
		want, unwanted = unwanted, want
	} else if s.SessionID != p.a {
		return llm.GenerateResponse{}, errors.New("unknown session")
	}
	merged := strings.Join(promptContents(r.Messages), "\n")
	if !strings.Contains(merged, want) || strings.Contains(merged, unwanted) || !strings.Contains(merged, "Do not call tools") || !strings.Contains(merged, "Do not delegate") || r.ResponseFormat != llm.ResponseFormatJSONObject {
		return llm.GenerateResponse{}, errors.New("cross-thread context or reply-only contract violation")
	}
	if s.SessionID == p.a {
		close(p.entered)
		select {
		case <-ctx.Done():
			return llm.GenerateResponse{}, ctx.Err()
		case <-p.release:
		}
	}
	return llm.GenerateResponse{Content: fmt.Sprintf(`{"schema_version":"mio.turn.v1","kind":"reply","user_message":{"to":"external_peer","text":"%s"}}`, want)}, nil
}
func TestBoardPeerChatParallelActualComposerGeneratorKeepsThreadScope(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	a, b := boardPeerChatTestScope(), boardPeerChatTestScope()
	p := &parallelBoardPeerProvider{a: a.SessionID, b: b.SessionID, entered: make(chan struct{}), release: make(chan struct{})}
	runtime, err := NewBoardPeerChatRuntime(BoardPeerChatActorShiro, "Synthetic authored persona", p)
	if err != nil {
		t.Fatal(err)
	}
	type result struct {
		text string
		err  error
	}
	run := func(scope conversation.ConversationScope, marker string) <-chan result {
		done := make(chan result, 1)
		go func() {
			raw := boardPeerChatTestSnapshot()
			raw.Messages[len(raw.Messages)-1].Content = marker
			composed, err := runtime.Composer.ComposeConversationPrompt(ctx, scope, raw)
			if err != nil {
				done <- result{"", err}
				return
			}
			emission, _, err := runtime.Generator.GenerateEmission(ctx, scope, composed, conversation.EmissionAllowlist{AllowedSourceMessageIDs: raw.AllowedSourceMessageIDs})
			if err != nil {
				done <- result{"", err}
				return
			}
			if emission.Kind != conversation.EmissionKindReply || emission.Delegation != nil || raw.Messages[len(raw.Messages)-1].Content != marker {
				done <- result{"", errors.New("reply restriction or input mutation")}
				return
			}
			done <- result{emission.UserMessage.Text, nil}
		}()
		return done
	}
	first := run(a, "THREAD-A-ONLY")
	select {
	case <-p.entered:
	case <-ctx.Done():
		t.Fatal("A did not enter generation")
	}
	second := run(b, "THREAD-B-ONLY")
	select {
	case got := <-second:
		if got.err != nil || got.text != "THREAD-B-ONLY" {
			t.Fatalf("B result: %+v", got)
		}
	case <-ctx.Done():
		t.Fatal("B blocked by A")
	}
	select {
	case <-first:
		t.Fatal("A unexpectedly completed")
	default:
	}
	close(p.release)
	select {
	case got := <-first:
		if got.err != nil || got.text != "THREAD-A-ONLY" {
			t.Fatalf("A result: %+v", got)
		}
	case <-ctx.Done():
		t.Fatal("A did not complete")
	}
}
