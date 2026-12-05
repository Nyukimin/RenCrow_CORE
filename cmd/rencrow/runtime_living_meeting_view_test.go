package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/config"
)

func TestRuntimeLivingMeetingViewRequiresPortalLivingLoopbackRead(t *testing.T) {
	handler := runtimeLivingMeetingViewHandler(&config.Config{}, &Dependencies{})
	tests := []struct {
		name    string
		method  string
		path    string
		client  string
		profile string
		remote  string
		want    int
	}{
		{name: "portal identity is required", method: http.MethodGet, path: runtimeLivingMeetingViewPath, remote: "127.0.0.1:18790", want: http.StatusNotFound},
		{name: "wrong client is rejected", method: http.MethodGet, path: runtimeLivingMeetingViewPath, client: "RenCrow_CMD", profile: "portal-living", remote: "127.0.0.1:18790", want: http.StatusNotFound},
		{name: "wrong profile is rejected", method: http.MethodGet, path: runtimeLivingMeetingViewPath, client: "RenCrow_PORTAL", profile: "portal-board", remote: "127.0.0.1:18790", want: http.StatusNotFound},
		{name: "non-loopback caller is rejected", method: http.MethodGet, path: runtimeLivingMeetingViewPath, client: "RenCrow_PORTAL", profile: "portal-living", remote: "192.0.2.1:18790", want: http.StatusNotFound},
		{name: "unsupported method is rejected", method: http.MethodPut, path: runtimeLivingMeetingViewPath, client: "RenCrow_PORTAL", profile: "portal-living", remote: "127.0.0.1:18790", want: http.StatusMethodNotAllowed},
		{name: "query is rejected", method: http.MethodGet, path: runtimeLivingMeetingViewPath + "?actor=mio", client: "RenCrow_PORTAL", profile: "portal-living", remote: "127.0.0.1:18790", want: http.StatusBadRequest},
		{name: "accepted identity reaches availability check", method: http.MethodGet, path: runtimeLivingMeetingViewPath, client: "RenCrow_PORTAL", profile: "portal-living", remote: "127.0.0.1:18790", want: http.StatusServiceUnavailable},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			req := httptest.NewRequest(test.method, "http://127.0.0.1"+test.path, nil)
			req.RemoteAddr = test.remote
			if test.client != "" {
				req.Header.Set("X-RenCrow-Client", test.client)
			}
			if test.profile != "" {
				req.Header.Set(interactionProfileHeader, test.profile)
			}
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, req)
			if recorder.Code != test.want {
				t.Fatalf("status=%d want=%d body=%s", recorder.Code, test.want, recorder.Body.String())
			}
		})
	}
}
