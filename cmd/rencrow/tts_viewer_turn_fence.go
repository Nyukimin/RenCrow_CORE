package main

import (
	"encoding/json"
	"strings"

	"github.com/Nyukimin/RenCrow_CORE/internal/application/orchestrator"
)

type viewerTTSTurnFence struct {
	viewer     string
	epoch      string
	generation uint64
}

func isViewerTTSPlaybackEvent(event orchestrator.OrchestratorEvent) bool {
	return event.Type == "tts.audio_chunk" || event.Type == "tts.session_completed"
}

func stampViewerTTSFence(event *orchestrator.OrchestratorEvent, fence viewerTTSTurnFence) bool {
	if event == nil || !isViewerTTSPlaybackEvent(*event) || fence.viewer == "" || fence.epoch == "" || fence.generation == 0 {
		return false
	}
	if event.RuntimeEpoch != "" && event.RuntimeEpoch != fence.epoch || event.PlaybackGeneration != 0 && event.PlaybackGeneration != fence.generation {
		return false
	}
	var payload map[string]json.RawMessage
	if json.Unmarshal([]byte(event.Content), &payload) != nil || payload == nil {
		return false
	}
	encoded, _ := json.Marshal(fence.viewer)
	if previous, ok := payload["audio_viewer_client_id"]; ok && string(previous) != string(encoded) {
		return false
	}
	payload["audio_viewer_client_id"] = encoded
	data, err := json.Marshal(payload)
	if err != nil {
		return false
	}
	event.Content = string(data)
	event.RuntimeEpoch = fence.epoch
	event.PlaybackGeneration = fence.generation
	return true
}

func (d *Dependencies) captureViewerTTSTurn(trace, viewerID string) func() {
	if d == nil || d.surfacePresence == nil || strings.TrimSpace(trace) == "" || !activeViewerControl.IsActiveAudio(viewerID) {
		return func() {}
	}
	snapshot, ok := d.surfacePresence.idleChatControlSnapshot()
	if !ok || snapshot.RuntimeEpoch == "" || snapshot.PlaybackGeneration == 0 || snapshot.CleanupPending {
		return func() {}
	}
	fence := viewerTTSTurnFence{viewer: viewerID, epoch: snapshot.RuntimeEpoch, generation: snapshot.PlaybackGeneration}
	if _, loaded := d.viewerTTSTurns.LoadOrStore(trace, fence); loaded {
		return func() {}
	}
	return func() { d.viewerTTSTurns.CompareAndDelete(trace, fence) }
}

func (d *Dependencies) applyViewerTTSTurn(event *orchestrator.OrchestratorEvent) bool {
	if !isViewerTTSPlaybackEvent(*event) {
		return true
	}
	value, ok := d.viewerTTSTurns.Load(string(event.TraceID))
	if !ok {
		return true
	}
	fence := value.(viewerTTSTurnFence)
	return activeViewerControl.IsActiveAudio(fence.viewer) && stampViewerTTSFence(event, fence)
}
