package main

import (
	"context"
	"crypto/subtle"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/config"
	ttsinfra "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/tts"
)

func registerOptInViewerTTSPreview(mux *http.ServeMux, cfg *config.Config) {
	if cfg == nil || !cfg.TTS.Enabled {
		return
	}
	ingressSecret := strings.TrimSpace(os.Getenv("RENCROW_TTS_PREVIEW_PROXY_TOKEN"))
	raw := strings.TrimSpace(os.Getenv("RENCROW_TTS_PREVIEW_GATEWAY_URL"))
	u, err := url.Parse(raw)
	if len(ingressSecret) < 32 || err != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || u.Port() == "" || u.Port() == "7870" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return
	}
	regular, _ := url.Parse(cfg.TTS.GatewayURL())
	if regular != nil && regular.Port() == u.Port() {
		return
	}
	provider := ttsinfra.NewGatewayProvider(ttsinfra.GatewayProviderConfig{
		BaseURL: u.String(), VoiceID: chooseTTSVoiceID(cfg), Speed: cfg.TTS.Speed, Timeout: 14 * time.Second,
	})
	allowed := func(r *http.Request) bool {
		host, _, err := net.SplitHostPort(r.RemoteAddr)
		actor := headerValuesCaseInsensitive(r.Header, "X-RenCrow-Authenticated-Actor")
		token := headerValuesCaseInsensitive(r.Header, "X-RenCrow-TTS-Preview-Token")
		return err == nil && net.ParseIP(host) != nil && net.ParseIP(host).IsLoopback() &&
			len(actor) == 1 && validTailscaleAuthenticatedActor(actor[0]) && len(token) == 1 &&
			subtle.ConstantTimeCompare([]byte(token[0]), []byte(ingressSecret)) == 1 && r.Header.Get("X-RenCrow-Client") == "RenCrow_PORTAL" &&
			r.Header.Get("Tailscale-Funnel-Request") == ""
	}
	mux.Handle("/viewer/tts/preview", newViewerTTSPreview(allowed, func(ctx context.Context, text string) ([]byte, error) {
		// Only this call owns the newly created file and directory. Production
		// output roots, cache, and unrelated artifacts are not touched.
		output, err := os.MkdirTemp("", "rencrow-tts-preview-")
		if err != nil {
			return nil, err
		}
		defer os.Remove(output)
		result, err := provider.Synthesize(ctx, ttsinfra.SynthesisInput{Text: text, OutputDir: output, FilePrefix: "preview"})
		if err != nil {
			return nil, err
		}
		f := filepath.Clean(result.AudioFilePath)
		if filepath.Dir(f) != output {
			return nil, errors.New("preview audio escaped its output root")
		}
		defer os.Remove(f)
		file, err := os.Open(f)
		if err != nil {
			return nil, err
		}
		defer file.Close()
		return io.ReadAll(io.LimitReader(file, viewerPreviewReadLimit))
	}))
}

const viewerPreviewReadLimit = (2 << 20) + 1
