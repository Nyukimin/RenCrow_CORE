package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestViewerTTSPreviewDeniesBeforeWorkAndAfterAuthorityLoss(t *testing.T) {
	for _, tc := range []struct {
		input         string
		authorization []bool
		want, calls   int
	}{
		{`{"text":"テスト"}`, []bool{false}, 403, 0},
		{`{"text":"テスト","voice":"shiro"}`, []bool{true}, 400, 0},
		{`{"text":"テスト"}`, []bool{true, false}, 403, 1},
		{`{"text":"テスト"}`, []bool{true, true}, 200, 1},
	} {
		r := httptest.NewRequest("POST", "/preview", strings.NewReader(tc.input))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		calls := 0
		newViewerTTSPreview(func(*http.Request) bool { v := tc.authorization[0]; tc.authorization = tc.authorization[1:]; return v }, func(_ context.Context, text string) ([]byte, error) {
			calls++
			if text != "テスト" {
				t.Fatalf("unexpected input: %q", text)
			}
			wav := make([]byte, 44)
			copy(wav, "RIFF")
			copy(wav[8:], "WAVE")
			return wav, nil
		})(w, r)
		if w.Code != tc.want || calls != tc.calls {
			t.Fatalf("got status %d, calls %d; want %d, %d", w.Code, calls, tc.want, tc.calls)
		}
		if w.Code == 200 && (w.Header().Get("Content-Type") != "audio/wav" || w.Header().Get("Cache-Control") != "no-store") {
			t.Fatal("unsafe audio headers")
		}
	}
}
