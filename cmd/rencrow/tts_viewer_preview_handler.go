package main

import (
	"context"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

// Supply an authenticated, live preview authority and isolated synthesizer
// through composition. Never infer permission from the request's origin alone.
func newViewerTTSPreview(authorized func(*http.Request) bool, synthesize func(context.Context, string) ([]byte, error)) http.HandlerFunc {
	slot := make(chan struct{}, 1)
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "method not allowed", 405)
			return
		}
		if authorized == nil || synthesize == nil || !authorized(r) {
			http.Error(w, "not authorized", 403)
			return
		}
		media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || media != "application/json" {
			http.Error(w, "JSON required", 415)
			return
		}
		defer r.Body.Close()
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
		decoder.DisallowUnknownFields()
		var input struct{ Text string }
		if decoder.Decode(&input) != nil || decoder.Decode(new(any)) != io.EOF {
			http.Error(w, "invalid request", 400)
			return
		}
		text := strings.TrimSpace(input.Text)
		if !utf8.ValidString(text) || text == "" || utf8.RuneCountInString(text) > 120 {
			http.Error(w, "invalid text", 400)
			return
		}
		select {
		case slot <- struct{}{}:
			defer func() { <-slot }()
		default:
			http.Error(w, "synthesis busy", 429)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		wav, err := synthesize(ctx, text)
		if err != nil || len(wav) < 44 || len(wav) > 2<<20 || string(wav[:4]) != "RIFF" || string(wav[8:12]) != "WAVE" {
			http.Error(w, "synthesis unavailable", 502)
			return
		}
		if !authorized(r) {
			http.Error(w, "not authorized", 403)
			return
		}
		w.Header().Set("Content-Type", "audio/wav")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_, _ = w.Write(wav)
	}
}
