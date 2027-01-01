package discovery

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"sipgo-indoor-station/internal/events"
)

const (
	DefaultSupervisorURL = "http://supervisor"
	ServiceName          = "sipgo_indoor_station"
)

// SupervisorAnnouncer posts Home Assistant Supervisor discovery messages once
// a doorbell has registered, allowing the custom integration to auto-discover the app.
type SupervisorAnnouncer struct {
	baseURL    string
	token      string
	hostname   string
	httpPort   int
	httpClient *http.Client

	mu        sync.Mutex
	announced map[string]struct{}
}

// NewSupervisorAnnouncer creates an announcer using SUPERVISOR_TOKEN from the environment.
// Outside Home Assistant (when SUPERVISOR_TOKEN is empty), Announce is a safe no-op.
func NewSupervisorAnnouncer(httpPort int) *SupervisorAnnouncer {
	hostname, _ := os.Hostname()
	return &SupervisorAnnouncer{
		baseURL:    DefaultSupervisorURL,
		token:      strings.TrimSpace(os.Getenv("SUPERVISOR_TOKEN")),
		hostname:   hostname,
		httpPort:   httpPort,
		httpClient: &http.Client{Timeout: 5 * time.Second},
		announced:  make(map[string]struct{}),
	}
}

// HandleEvent reacts to registration_success events by announcing once per username.
func (a *SupervisorAnnouncer) HandleEvent(e events.Event) {
	if e.Name != "registration_success" {
		return
	}
	username, _ := e.Data["username"].(string)
	go a.Announce(username)
}

// Announce posts discovery metadata to Supervisor if configured and not yet sent for username.
func (a *SupervisorAnnouncer) Announce(username string) {
	if a.token == "" || a.hostname == "" {
		return
	}

	a.mu.Lock()
	if _, already := a.announced[username]; already {
		a.mu.Unlock()
		return
	}
	a.announced[username] = struct{}{}
	a.mu.Unlock()

	payload := map[string]any{
		"service": ServiceName,
		"config": map[string]any{
			"host":     a.hostname,
			"port":     a.httpPort,
			"username": username,
		},
	}
	body, err := json.Marshal(payload)
	if err != nil {
		slog.Warn("supervisor_discovery_marshal_failed", "error", err)
		a.clearAnnounced(username)
		return
	}

	req, err := http.NewRequest(http.MethodPost, strings.TrimRight(a.baseURL, "/")+"/discovery", bytes.NewReader(body))
	if err != nil {
		slog.Warn("supervisor_discovery_request_failed", "error", err)
		a.clearAnnounced(username)
		return
	}
	req.Header.Set("Authorization", "Bearer "+a.token)
	req.Header.Set("Content-Type", "application/json")

	resp, err := a.httpClient.Do(req)
	if err != nil {
		slog.Warn("supervisor_discovery_post_failed", "error", err)
		a.clearAnnounced(username)
		return
	}
	defer func() {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}()

	if resp.StatusCode >= 300 {
		slog.Warn("supervisor_discovery_rejected", "status", resp.StatusCode)
		a.clearAnnounced(username)
		return
	}
	slog.Info("supervisor_discovery_sent", "service", ServiceName, "host", a.hostname, "port", a.httpPort, "username", username)
}

func (a *SupervisorAnnouncer) clearAnnounced(username string) {
	a.mu.Lock()
	delete(a.announced, username)
	a.mu.Unlock()
}
