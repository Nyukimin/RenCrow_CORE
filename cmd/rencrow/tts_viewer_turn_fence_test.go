package main

import (
	"encoding/json"
	"testing"

	"github.com/Nyukimin/RenCrow_CORE/internal/application/orchestrator"
)

func TestViewerTTSFenceStampsChunksAndCompletion(t *testing.T) {
	for _, typ := range []string{"tts.audio_chunk", "tts.session_completed"} {
		event := orchestrator.OrchestratorEvent{Type: typ, Content: `{"public_playback_ref":"p"}`}
		if !stampViewerTTSFence(&event, viewerTTSTurnFence{viewer: "tab-a", epoch: "runtime-1", generation: 3}) {
			t.Fatal("expected valid stamp")
		}
		if event.RuntimeEpoch != "runtime-1" || event.PlaybackGeneration != 3 {
			t.Fatalf("wrong fence: %+v", event)
		}
		var payload map[string]any
		if err := json.Unmarshal([]byte(event.Content), &payload); err != nil || payload["audio_viewer_client_id"] != "tab-a" || payload["public_playback_ref"] != "p" {
			t.Fatalf("wrong payload: %v %v", payload, err)
		}
	}
}

func TestViewerTTSFenceRejectsInvalidAndConflicting(t *testing.T) {
	valid := viewerTTSTurnFence{viewer: "tab-a", epoch: "epoch", generation: 1}
	for _, ev := range []orchestrator.OrchestratorEvent{
		{Type: "tts.audio_chunk", Content: "null"},
		{Type: "tts.audio_chunk", Content: `{"audio_viewer_client_id":"other"}`},
		{Type: "tts.session_completed", Content: `{}`, RuntimeEpoch: "other"},
		{Type: "tts.session_completed", Content: `{}`, PlaybackGeneration: 2},
		{Type: "agent.response", Content: `{}`},
	} {
		if stampViewerTTSFence(&ev, valid) {
			t.Fatal("invalid event accepted")
		}
	}
}
