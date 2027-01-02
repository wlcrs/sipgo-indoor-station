package discovery

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestSupervisorAnnouncerPostsOnceAndValidatesToken(t *testing.T) {
	var calls atomic.Int32
	var gotAuth string
	var gotPayload map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		gotAuth = r.Header.Get("Authorization")
		if r.URL.Path != "/discovery" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&gotPayload); err != nil {
			t.Errorf("decode body: %v", err)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	a := &SupervisorAnnouncer{
		baseURL:    srv.URL,
		token:      "test-token",
		hostname:   "abc123-sipgo-indoor-station",
		httpPort:   8080,
		apiToken:   "bridge-api-token",
		httpClient: srv.Client(),
		announced:  make(map[string]struct{}),
	}

	a.Announce("8001")
	a.Announce("8001") // duplicate should be skipped

	if calls.Load() != 1 {
		t.Fatalf("expected 1 discovery POST, got %d", calls.Load())
	}
	if gotAuth != "Bearer test-token" {
		t.Fatalf("unexpected Authorization header: %q", gotAuth)
	}
	if gotPayload["service"] != ServiceName {
		t.Fatalf("unexpected service: %v", gotPayload["service"])
	}
	cfg := gotPayload["config"].(map[string]any)
	if cfg["host"] != "abc123-sipgo-indoor-station" || cfg["username"] != "8001" || cfg["port"] != float64(8080) || cfg["token"] != "bridge-api-token" {
		t.Fatalf("unexpected discovery config: %+v", cfg)
	}
}

func TestSupervisorAnnouncerNoopWithoutToken(t *testing.T) {
	a := &SupervisorAnnouncer{
		baseURL:   "http://127.0.0.1:1",
		token:     "",
		hostname:  "host",
		httpPort:  8080,
		announced: make(map[string]struct{}),
	}
	a.Announce("8001") // must not panic or attempt HTTP call
}

func TestDetectLocalIPFromSupervisorNetworkInfo(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/network/info" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("unexpected auth header: %q", r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"data": {
				"interfaces": [
					{"primary": false, "enabled": true, "ipv4": {"address": ["172.30.32.1/23"]}},
					{"primary": true, "enabled": true, "ipv4": {"address": ["192.168.1.125/24"]}}
				]
			}
		}`))
	}))
	defer srv.Close()

	ip := detectLocalIPFrom(srv.URL, "tok", srv.Client())
	if ip != "192.168.1.125" {
		t.Fatalf("expected 192.168.1.125, got %q", ip)
	}
}
