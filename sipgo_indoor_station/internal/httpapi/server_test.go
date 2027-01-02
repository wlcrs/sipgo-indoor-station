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

func TestBearerAuthAndIngressAndCheckOrigin(t *testing.T) {
	srv := New(config.Config{
		ListenAddress: "0.0.0.0",
		HTTPPort:      8080,
		APIToken:      "top-secret",
		HAMode:        true,
	}, events.NewBus(), stubController{})
	handler := srv.httpServer.Handler

	// /healthz stays unauthenticated.
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 from /healthz, got %d", rec.Code)
	}

	// /api/state requires bearer token.
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/state", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %d", rec.Code)
	}

	// Wrong token rejected.
	req := httptest.NewRequest(http.MethodGet, "/api/state", nil)
	req.Header.Set("Authorization", "Bearer wrong")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 with wrong token, got %d", rec.Code)
	}

	// Valid bearer token accepted.
	req = httptest.NewRequest(http.MethodGet, "/api/state", nil)
	req.Header.Set("Authorization", "Bearer top-secret")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 with valid bearer token, got %d", rec.Code)
	}

	// Spoofed X-Ingress-Path from non-Ingress IP rejected.
	req = httptest.NewRequest(http.MethodGet, "/api/state", nil)
	req.RemoteAddr = "192.168.1.50:12345"
	req.Header.Set("X-Ingress-Path", "/api/hassio_ingress/abc")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for spoofed ingress header, got %d", rec.Code)
	}

	// Real HA Ingress proxy request allowed without token.
	req = httptest.NewRequest(http.MethodGet, "/api/state", nil)
	req.RemoteAddr = "172.30.32.2:45678"
	req.Header.Set("X-Ingress-Path", "/api/hassio_ingress/abc")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for HA Ingress proxy request, got %d", rec.Code)
	}

	// Query token only accepted on WebSocket endpoints.
	req = httptest.NewRequest(http.MethodGet, "/api/state?token=top-secret", nil)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for query token on HTTP endpoint, got %d", rec.Code)
	}
	req = httptest.NewRequest(http.MethodGet, "/api/ws?token=top-secret", nil)
	if !srv.isAuthorized(req) {
		t.Fatal("expected query token to be accepted on /api/ws")
	}

	// WebSocket Origin validation.
	noOrigin := httptest.NewRequest(http.MethodGet, "/api/ws", nil)
	noOrigin.Host = "doorbell:8080"
	if !srv.checkOrigin(noOrigin) {
		t.Fatal("expected empty Origin to be allowed")
	}
	sameOrigin := httptest.NewRequest(http.MethodGet, "/api/ws", nil)
	sameOrigin.Host = "doorbell:8080"
	sameOrigin.Header.Set("Origin", "http://doorbell:8080")
	if !srv.checkOrigin(sameOrigin) {
		t.Fatal("expected same-origin request to be allowed")
	}
	crossOrigin := httptest.NewRequest(http.MethodGet, "/api/ws", nil)
	crossOrigin.Host = "doorbell:8080"
	crossOrigin.Header.Set("Origin", "https://evil.example")
	if srv.checkOrigin(crossOrigin) {
		t.Fatal("expected cross-origin request to be rejected")
	}
	ingressOrigin := httptest.NewRequest(http.MethodGet, "/api/ws", nil)
	ingressOrigin.RemoteAddr = "172.30.32.2:45678"
	ingressOrigin.Host = "doorbell:8080"
	ingressOrigin.Header.Set("X-Ingress-Path", "/api/hassio_ingress/abc")
	ingressOrigin.Header.Set("X-Forwarded-Host", "ha.local:8123")
	ingressOrigin.Header.Set("Origin", "http://ha.local:8123")
	if !srv.checkOrigin(ingressOrigin) {
		t.Fatal("expected Ingress forwarded-host origin to be allowed")
	}
}

func TestWebRTCConfigUsesEphemeralTURNSecret(t *testing.T) {
	srv := New(config.Config{
		ListenAddress:            "127.0.0.1",
		HTTPPort:                 8080,
		WebRTCTURNServers:        []string{"turns:turn.example.com:5349?transport=tcp"},
		WebRTCTURNSecret:         "coturn-secret",
		WebRTCTURNCredentialTTL:  3600,
		WebRTCTURNUsername:       "ignored-static",
		WebRTCTURNPassword:       "ignored-pass",
		WebRTCICETransportPolicy: "all",
	}, events.NewBus(), stubController{})
	rec := httptest.NewRecorder()
	srv.httpServer.Handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/webrtc/config", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	var payload struct {
		ICEServers []map[string]any `json:"iceServers"`
		ExpiresAt  int64            `json:"expiresAt"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.ExpiresAt == 0 {
		t.Fatal("expected non-zero expiresAt for ephemeral credentials")
	}
	if len(payload.ICEServers) != 1 {
		t.Fatalf("expected 1 ICE server, got %+v", payload.ICEServers)
	}
	user, _ := payload.ICEServers[0]["username"].(string)
	cred, _ := payload.ICEServers[0]["credential"].(string)
	if !strings.HasSuffix(user, ":sipgo") || cred == "" || cred == "ignored-pass" {
		t.Fatalf("unexpected ephemeral TURN creds: user=%q cred=%q", user, cred)
	}
}
