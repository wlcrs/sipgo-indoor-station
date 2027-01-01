package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"sipgo-indoor-station/internal/config"
	"sipgo-indoor-station/internal/events"
	"sipgo-indoor-station/internal/sipserver"
)

type stubController struct{}

func (stubController) DialDoorbell() (bool, error)             { return false, nil }
func (stubController) AnswerCurrentCall() (bool, error)        { return false, nil }
func (stubController) RejectCurrentCall() (bool, error)        { return false, nil }
func (stubController) HangupCurrentCall() (bool, error)        { return false, nil }
func (stubController) ActiveMediaSession() sipserver.MediaSession { return nil }

func TestHealthAndStateAndStaticIngressAssets(t *testing.T) {
	srv := New(config.Config{ListenAddress: "127.0.0.1", HTTPPort: 8080}, events.NewBus(), stubController{})
	handler := srv.httpServer.Handler

	// /healthz
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 from /healthz, got %d", rec.Code)
	}

	// /api/state
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/state", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 from /api/state, got %d", rec.Code)
	}
	var st map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if st["call_state"] != "idle" {
		t.Fatalf("expected call_state=idle, got %v", st["call_state"])
	}

	// / uses relative script src so HA Ingress works cleanly
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 from /, got %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `src="client.js"`) {
		t.Fatalf("expected relative client.js include for Ingress compatibility")
	}
	if rec.Header().Get("Cache-Control") != "no-cache" {
		t.Fatalf("expected Cache-Control: no-cache, got %q", rec.Header().Get("Cache-Control"))
	}
}
