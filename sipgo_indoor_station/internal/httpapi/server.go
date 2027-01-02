package httpapi

import (
	"context"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"sipgo-indoor-station/internal/config"
	"sipgo-indoor-station/internal/events"
	"sipgo-indoor-station/internal/sipserver"
	"sipgo-indoor-station/internal/state"
)

//go:embed static/*
var staticFS embed.FS

// CallController is implemented by sipserver.Server.
type CallController interface {
	DialDoorbell() (bool, error)
	AnswerCurrentCall() (bool, error)
	RejectCurrentCall() (bool, error)
	HangupCurrentCall() (bool, error)
	ActiveMediaSession() sipserver.MediaSession
}

type wsClient struct {
	conn *websocket.Conn
	mu   sync.Mutex
}

func (c *wsClient) writeJSON(v any) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	_ = c.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	return c.conn.WriteJSON(v)
}

func (c *wsClient) close() {
	c.mu.Lock()
	_ = c.conn.Close()
	c.mu.Unlock()
}

const ingressProxyIP = "172.30.32.2"

// Server serves the minimal test website, call control API, state WebSocket, and WebRTC signaling WebSocket.
type Server struct {
	cfg        config.Config
	apiToken   string
	haMode     bool
	eventBus   *events.Bus
	controller CallController
	upgrader   websocket.Upgrader
	httpServer *http.Server

	stateMu  sync.RWMutex
	appState state.AppState

	apiClientsMu sync.Mutex
	apiClients   map[*wsClient]struct{}

	webrtcMu     sync.Mutex
	activeWebRTC *wsClient
}

// New creates an HTTP/WS server wired to eventBus and controller.
func New(cfg config.Config, eventBus *events.Bus, controller CallController) *Server {
	s := &Server{
		cfg:        cfg,
		apiToken:   strings.TrimSpace(cfg.APIToken),
		haMode:     cfg.HAMode,
		eventBus:   eventBus,
		controller: controller,
		appState:   state.New(),
		apiClients: make(map[*wsClient]struct{}),
	}
	s.upgrader = websocket.Upgrader{
		CheckOrigin: s.checkOrigin,
	}

	mux := http.NewServeMux()
	sub, _ := fs.Sub(staticFS, "static")
	fileServer := http.FileServer(http.FS(sub))
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		r.URL.Path = "/"
		fileServer.ServeHTTP(w, r)
	})
	mux.HandleFunc("GET /client.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		fileServer.ServeHTTP(w, r)
	})

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})
	mux.HandleFunc("GET /api/state", s.requireAuth(s.handleGetState))
	mux.HandleFunc("POST /api/call", s.requireAuth(s.handleCall))
	mux.HandleFunc("POST /api/answer", s.requireAuth(s.handleAnswer))
	mux.HandleFunc("POST /api/reject", s.requireAuth(s.handleReject))
	mux.HandleFunc("POST /api/hangup", s.requireAuth(s.handleHangup))
	mux.HandleFunc("GET /api/ws", s.requireAuth(s.handleAPIWS))

	mux.HandleFunc("GET /webrtc/config", s.requireAuth(s.handleWebRTCConfig))
	mux.HandleFunc("GET /webrtc/ws", s.requireAuth(s.handleWebRTCWS))

	s.httpServer = &http.Server{
		Addr:    net.JoinHostPort(cfg.ListenAddress, strconv.Itoa(cfg.HTTPPort)),
		Handler: mux,
	}

	eventBus.Subscribe(s.handleEvent)
	return s
}

// Start begins listening for HTTP/WS requests until Shutdown is called.
func (s *Server) Start() error {
	slog.Info("http_server_started", "addr", s.httpServer.Addr)
	err := s.httpServer.ListenAndServe()
	if err == http.ErrServerClosed {
		return nil
	}
	return err
}

// Shutdown gracefully closes HTTP and WebSocket connections.
func (s *Server) Shutdown(ctx context.Context) error {
	s.apiClientsMu.Lock()
	for c := range s.apiClients {
		c.close()
	}
	s.apiClients = make(map[*wsClient]struct{})
	s.apiClientsMu.Unlock()

	s.webrtcMu.Lock()
	if s.activeWebRTC != nil {
		s.activeWebRTC.close()
		s.activeWebRTC = nil
	}
	s.webrtcMu.Unlock()

	return s.httpServer.Shutdown(ctx)
}

func (s *Server) handleGetState(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.snapshotState())
}

func (s *Server) handleCall(w http.ResponseWriter, _ *http.Request) {
	st := s.snapshotState()
	if !st.Registered {
		s.eventBus.Publish(events.New("command_rejected", "", map[string]any{"command": "call", "reason": "not_registered"}))
		writeJSON(w, http.StatusConflict, map[string]any{"ok": false, "reason": "not_registered"})
		return
	}
	if st.CallState == "ringing" || st.CallState == "answered" {
		s.eventBus.Publish(events.New("command_rejected", "", map[string]any{"command": "call", "reason": "call_already_active"}))
		writeJSON(w, http.StatusConflict, map[string]any{"ok": false, "reason": "call_already_active"})
		return
	}
	s.runCommand(w, "call", "", s.controller.DialDoorbell)
}

func (s *Server) handleAnswer(w http.ResponseWriter, _ *http.Request) {
	s.runCommand(w, "answer", "ringing", s.controller.AnswerCurrentCall)
}

func (s *Server) handleReject(w http.ResponseWriter, _ *http.Request) {
	s.runCommand(w, "reject", "ringing", s.controller.RejectCurrentCall)
}

func (s *Server) handleHangup(w http.ResponseWriter, _ *http.Request) {
	s.runCommand(w, "hangup", "answered", s.controller.HangupCurrentCall)
}

func (s *Server) runCommand(w http.ResponseWriter, command, requiredState string, fn func() (bool, error)) {
	if requiredState != "" {
		st := s.snapshotState()
		if st.CallState != requiredState {
			reason := "no_active_call"
			if requiredState == "ringing" {
				reason = "no_ringing_call"
			}
			s.eventBus.Publish(events.New("command_rejected", "", map[string]any{"command": command, "reason": reason}))
			writeJSON(w, http.StatusConflict, map[string]any{"ok": false, "reason": reason})
			return
		}
	}

	ok, err := fn()
	if err != nil {
		slog.Warn("api_command_failed", "command", command, "error", err)
		s.eventBus.Publish(events.New("command_rejected", "", map[string]any{"command": command, "reason": "command_failed"}))
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "reason": "command_failed"})
		return
	}
	if !ok {
		writeJSON(w, http.StatusConflict, map[string]any{"ok": false, "reason": "command_rejected"})
		return
	}
	st := s.snapshotState()
	callID := ""
	if st.CallID != nil {
		callID = *st.CallID
	}
	s.broadcastAPI(state.EventPayload(command+"_requested", callID, nil))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleAPIWS(w http.ResponseWriter, r *http.Request) {
	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	client := &wsClient{conn: conn}
	s.apiClientsMu.Lock()
	s.apiClients[client] = struct{}{}
	count := len(s.apiClients)
	s.apiClientsMu.Unlock()
	slog.Info("api_state_ws_connected", "peers", count)

	defer func() {
		s.apiClientsMu.Lock()
		delete(s.apiClients, client)
		count := len(s.apiClients)
		s.apiClientsMu.Unlock()
		client.close()
		slog.Info("api_state_ws_disconnected", "peers", count)
	}()

	_ = client.writeJSON(map[string]any{
		"type":  "state",
		"state": s.snapshotState(),
	})

	for {
		msgType, data, err := conn.ReadMessage()
		if err != nil {
			return
		}
		if msgType == websocket.TextMessage && string(data) == "ping" {
			_ = client.writeJSON(map[string]any{"type": "pong"})
		}
	}
}

func (s *Server) handleWebRTCConfig(w http.ResponseWriter, _ *http.Request) {
	var iceServers []map[string]any
	for _, stun := range s.cfg.WebRTCSTUNServers {
		iceServers = append(iceServers, map[string]any{"urls": stun})
	}
	turnUsername, turnCredential, expiresAt := s.cfg.ResolveTURNCredentials(time.Now())
	for _, turn := range s.cfg.WebRTCTURNServers {
		entry := map[string]any{"urls": turn}
		if turnUsername != "" {
			entry["username"] = turnUsername
		}
		if turnCredential != "" {
			entry["credential"] = turnCredential
		}
		iceServers = append(iceServers, entry)
	}
	if iceServers == nil {
		iceServers = []map[string]any{}
	}
	resp := map[string]any{
		"iceServers":         iceServers,
		"iceTransportPolicy": s.cfg.WebRTCICETransportPolicy,
	}
	if expiresAt > 0 {
		resp["expiresAt"] = expiresAt
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleWebRTCWS(w http.ResponseWriter, r *http.Request) {
	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	client := &wsClient{conn: conn}

	s.webrtcMu.Lock()
	prev := s.activeWebRTC
	s.activeWebRTC = client
	s.webrtcMu.Unlock()

	if prev != nil {
		slog.Info("webrtc_peer_replacing_existing")
		prev.close()
	}

	slog.Info("webrtc_peer_connected")
	if ms := s.controller.ActiveMediaSession(); ms != nil {
		ms.SetICECandidateCallback(func(candidate map[string]any) {
			_ = client.writeJSON(map[string]any{"type": "ice", "candidate": candidate})
		})
	}
	_ = client.writeJSON(s.webrtcStateMessage())

	defer func() {
		s.webrtcMu.Lock()
		isOwner := s.activeWebRTC == client
		if isOwner {
			s.activeWebRTC = nil
		}
		s.webrtcMu.Unlock()
		if isOwner {
			if ms := s.controller.ActiveMediaSession(); ms != nil {
				_ = ms.ClosePeer()
			}
		}
		client.close()
		slog.Info("webrtc_peer_disconnected", "owner", isOwner)
	}()

	for {
		msgType, raw, err := conn.ReadMessage()
		if err != nil {
			return
		}
		if msgType != websocket.TextMessage {
			continue
		}
		var payload map[string]any
		if err := json.Unmarshal(raw, &payload); err != nil {
			_ = client.writeJSON(map[string]any{"type": "error", "message": err.Error()})
			continue
		}
		kind, _ := payload["type"].(string)
		ms := s.controller.ActiveMediaSession()
		switch kind {
		case "offer":
			if ms == nil {
				_ = client.writeJSON(map[string]any{"type": "error", "message": "no active SIP call with prepared media"})
				continue
			}
			sdp, _ := payload["sdp"].(string)
			answerSDP, err := ms.HandleWebRTCOffer(sdp)
			if err != nil {
				slog.Warn("webrtc_offer_failed", "error", err)
				_ = client.writeJSON(map[string]any{"type": "error", "message": err.Error()})
				continue
			}
			_ = client.writeJSON(map[string]any{"type": "answer", "sdp": answerSDP})
		case "ice":
			if ms == nil {
				_ = client.writeJSON(map[string]any{"type": "error", "message": "no active SIP call with prepared media"})
				continue
			}
			cand, _ := payload["candidate"].(map[string]any)
			if err := ms.AddICECandidate(cand); err != nil {
				slog.Warn("webrtc_ice_failed", "error", err)
				_ = client.writeJSON(map[string]any{"type": "error", "message": err.Error()})
			}
		case "close":
			return
		default:
			_ = client.writeJSON(map[string]any{"type": "error", "message": "unsupported message type: " + kind})
		}
	}
}

func (s *Server) handleEvent(e events.Event) {
	if e.Name == "command_rejected" {
		cmd, _ := e.Data["command"].(string)
		reason, _ := e.Data["reason"].(string)
		s.broadcastAPI(state.CommandRejectedPayload(cmd, reason))
		return
	}

	s.stateMu.Lock()
	state.ApplyEvent(&s.appState, e)
	snap := s.appState
	s.stateMu.Unlock()

	s.broadcastAPI(map[string]any{"type": "state", "state": snap})
	if e.Name == "turn_status" {
		return
	}
	s.broadcastAPI(state.EventPayload(state.PublicEventName(e.Name), e.CallID, e.Data))

	switch e.Name {
	case "call_ended", "call_rejected", "call_cancelled", "call_failed":
		s.webrtcMu.Lock()
		wc := s.activeWebRTC
		s.webrtcMu.Unlock()
		if wc != nil {
			_ = wc.writeJSON(s.webrtcStateMessage())
			wc.close()
		}
	}
}

func (s *Server) webrtcStateMessage() map[string]any {
	st := s.snapshotState()
	s.webrtcMu.Lock()
	connected := s.activeWebRTC != nil
	s.webrtcMu.Unlock()
	return map[string]any{
		"type":             "state",
		"call_state":       st.CallState,
		"media_ready":      s.controller.ActiveMediaSession() != nil,
		"webrtc_connected": connected,
	}
}

func (s *Server) snapshotState() state.AppState {
	s.stateMu.RLock()
	defer s.stateMu.RUnlock()
	return s.appState
}

func (s *Server) broadcastAPI(payload any) {
	s.apiClientsMu.Lock()
	clients := make([]*wsClient, 0, len(s.apiClients))
	for c := range s.apiClients {
		clients = append(clients, c)
	}
	s.apiClientsMu.Unlock()

	for _, c := range clients {
		if err := c.writeJSON(payload); err != nil {
			s.apiClientsMu.Lock()
			delete(s.apiClients, c)
			s.apiClientsMu.Unlock()
			c.close()
		}
	}
}

func (s *Server) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.isAuthorized(r) {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "reason": "unauthorized"})
			return
		}
		next(w, r)
	}
}

func (s *Server) isIngressProxy(r *http.Request) bool {
	if !s.haMode || r.Header.Get("X-Ingress-Path") == "" {
		return false
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	return host == ingressProxyIP
}

func (s *Server) isAuthorized(r *http.Request) bool {
	if s.apiToken == "" || s.isIngressProxy(r) {
		return true
	}
	if auth := r.Header.Get("Authorization"); auth != "" {
		parts := strings.SplitN(auth, " ", 2)
		if len(parts) == 2 && strings.EqualFold(parts[0], "Bearer") {
			provided := strings.TrimSpace(parts[1])
			if subtle.ConstantTimeCompare([]byte(provided), []byte(s.apiToken)) == 1 {
				return true
			}
		}
	}
	if r.Method == http.MethodGet && (r.URL.Path == "/api/ws" || r.URL.Path == "/webrtc/ws") {
		if provided := strings.TrimSpace(r.URL.Query().Get("token")); provided != "" {
			if subtle.ConstantTimeCompare([]byte(provided), []byte(s.apiToken)) == 1 {
				return true
			}
		}
	}
	return false
}

func (s *Server) checkOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	if strings.EqualFold(u.Host, r.Host) {
		return true
	}
	if s.isIngressProxy(r) {
		if fwdHost := r.Header.Get("X-Forwarded-Host"); fwdHost != "" && strings.EqualFold(u.Host, fwdHost) {
			return true
		}
	}
	return false
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
