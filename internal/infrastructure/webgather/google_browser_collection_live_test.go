package webgather

import (
	"context"
	actor "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/browseractor"
	wg "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
	"os"
	"testing"
	"time"
)

// Opt-in single public query, no browser credentials or persistent profile.
// Throttling, consent and challenges are terminal and must not trigger retries.
func TestGoogleBrowserOnePublicQueryLive(t *testing.T) {
	command := os.Getenv("RENCROW_LIVE_GOOGLE_ACTOR")
	if command == "" {
		t.Skip("explicit path to approved browser actor required")
	}
	r := actor.NewRunner(actor.Config{Enabled: true, RunnerPath: command, HeadlessDefault: true, TimeoutMS: 20000, AllowedOrigins: []string{GoogleBrowserSearchOrigin}, MaskSecrets: true})
	p := NewGoogleBrowserSearchProvider(r)
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	resp, err := p.Search(ctx, wg.SearchRequest{Query: "Go language official documentation go.dev", Language: "en", Limit: 5})
	if err != nil {
		if resp.Browser == nil {
			t.Fatalf("live provider failed without observation: %v", err)
		}
		t.Fatalf("live provider status: page=%s http=%d code=%s", resp.Browser.PageState, resp.Browser.HTTPStatus, resp.Browser.ErrorCode)
	}
	for i, result := range resp.Results {
		if result.URL == "https://go.dev/doc/" || result.URL == "https://go.dev/doc" {
			t.Logf("official result rank=%d; result_count=%d", i+1, len(resp.Results))
			return
		}
	}
	t.Fatalf("official Go documentation URL did not appear in top %d results", len(resp.Results))
}
