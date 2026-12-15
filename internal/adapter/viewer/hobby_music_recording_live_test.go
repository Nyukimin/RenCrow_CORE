package viewer

import (
	wg "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/webgather"
	"os"
	"testing"
)

func TestMusicBrainzOptIn(t *testing.T) {
	if os.Getenv("RENCROW_TEST_MUSICBRAINZ") != "1" {
		t.Skip("requires an explicit public provider lookup")
	}
	got, err := wg.FetchMusicBrainzRecording(t.Context(), sampleRecording)
	t.Logf("MusicBrainz recording HTTP %d elapsed %s observed %s", got.StatusCode, got.Elapsed, got.FetchedAt)
	if err != nil {
		t.Fatal(err)
	}
	exerciseRecording(t, string(got.Body), false, got.FetchedAt)
}
