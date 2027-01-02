package media

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/pion/turn/v5"

	"sipgo-indoor-station/internal/config"
	"sipgo-indoor-station/internal/events"
	"sipgo-indoor-station/internal/state"
)

const (
	turnProbeTimeout  = 5 * time.Second
	turnProbeInterval = time.Hour
)

// ParsedTURNURI represents a validated turn: or turns: server URI.
type ParsedTURNURI struct {
	Scheme    string // "turn" or "turns"
	Host      string
	Port      int
	Transport string // "udp" or "tcp"
}

// Address returns host:port formatted for dialing.
func (p ParsedTURNURI) Address() string {
	return net.JoinHostPort(p.Host, strconv.Itoa(p.Port))
}

// ParseTURNURI parses and validates a TURN URI according to RFC 7065 basics.
func ParseTURNURI(raw string) (ParsedTURNURI, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ParsedTURNURI{}, errors.New("empty TURN URI")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return ParsedTURNURI{}, fmt.Errorf("invalid TURN URI %q: %w", trimmed, err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "turn" && scheme != "turns" {
		return ParsedTURNURI{}, fmt.Errorf("unsupported TURN scheme %q (expected turn or turns)", u.Scheme)
	}
	hostPort := u.Host
	if hostPort == "" {
		hostPort = u.Opaque
	}
	if hostPort == "" {
		return ParsedTURNURI{}, fmt.Errorf("missing host in TURN URI %q", trimmed)
	}
	port := 3478
	if scheme == "turns" {
		port = 5349
	}
	var host string
	if strings.Contains(hostPort, ":") {
		h, pStr, err := net.SplitHostPort(hostPort)
		if err != nil {
			// Bare IPv6 literal without port (e.g., turn:[::1] or turn:::1).
			if ip := net.ParseIP(strings.Trim(hostPort, "[]")); ip != nil {
				host = ip.String()
			} else {
				return ParsedTURNURI{}, fmt.Errorf("invalid host:port %q in TURN URI %q: %w", hostPort, trimmed, err)
			}
		} else {
			host = h
			p, err := strconv.Atoi(pStr)
			if err != nil || p < 1 || p > 65535 {
				return ParsedTURNURI{}, fmt.Errorf("invalid port %q in TURN URI %q", pStr, trimmed)
			}
			port = p
		}
	} else {
		host = hostPort
	}
	if host == "" {
		return ParsedTURNURI{}, fmt.Errorf("missing host in TURN URI %q", trimmed)
	}
	transport := strings.ToLower(u.Query().Get("transport"))
	if transport == "" {
		if scheme == "turns" {
			transport = "tcp"
		} else {
			transport = "udp"
		}
	}
	if transport != "udp" && transport != "tcp" {
		return ParsedTURNURI{}, fmt.Errorf("unsupported transport %q in TURN URI %q (expected udp or tcp)", transport, trimmed)
	}
	if scheme == "turns" && transport != "tcp" {
		return ParsedTURNURI{}, fmt.Errorf("turns: URIs require transport=tcp in %q", trimmed)
	}
	return ParsedTURNURI{
		Scheme:    scheme,
		Host:      host,
		Port:      port,
		Transport: transport,
	}, nil
}

// ValidateTURNConfigStatic checks TURN configuration without making network calls.
func ValidateTURNConfigStatic(cfg config.Config) []string {
	var warnings []string

	if strings.EqualFold(cfg.WebRTCICETransportPolicy, "relay") && len(cfg.WebRTCTURNServers) == 0 {
		warnings = append(warnings, `webrtc_ice_transport_policy is "relay" but no webrtc_turn_servers are configured`)
	}
	if len(cfg.WebRTCTURNServers) == 0 {
		return warnings
	}

	hasSecret := cfg.WebRTCTURNSecret != ""
	hasStatic := cfg.WebRTCTURNUsername != "" || cfg.WebRTCTURNPassword != ""
	if hasSecret && hasStatic {
		warnings = append(warnings, "both webrtc_turn_secret and static TURN credentials are set; webrtc_turn_secret takes precedence")
	}
	if !hasSecret && (cfg.WebRTCTURNUsername == "" || cfg.WebRTCTURNPassword == "") {
		warnings = append(warnings, "webrtc_turn_servers is set without webrtc_turn_secret or both webrtc_turn_username and webrtc_turn_password")
	}
	if hasSecret && cfg.WebRTCTURNCredentialTTL < 60 {
		warnings = append(warnings, fmt.Sprintf("webrtc_turn_credential_ttl (%d) is below 60 seconds; defaulting to %d", cfg.WebRTCTURNCredentialTTL, config.DefaultTURNCredentialTTL))
	}

	for _, raw := range cfg.WebRTCTURNServers {
		if _, err := ParseTURNURI(raw); err != nil {
			warnings = append(warnings, err.Error())
		}
	}
	return warnings
}

// ProbeTURNServer attempts a real TURN Allocate request and immediately releases it.
func ProbeTURNServer(ctx context.Context, rawURI, username, password string, timeout time.Duration) (string, error) {
	parsed, err := ParseTURNURI(rawURI)
	if err != nil {
		return "", err
	}
	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	addr := parsed.Address()
	deadline, _ := probeCtx.Deadline()

	var pktConn net.PacketConn
	var cleanupConn func()
	var reqFamily turn.RequestedAddressFamily

	switch {
	case parsed.Scheme == "turn" && parsed.Transport == "udp":
		udpNet := "udp4"
		reqFamily = turn.RequestedAddressFamilyIPv4
		if ip := net.ParseIP(parsed.Host); ip != nil && ip.To4() == nil {
			udpNet = "udp6"
			reqFamily = turn.RequestedAddressFamilyIPv6
		}
		pc, err := net.ListenPacket(udpNet, ":0")
		if err != nil {
			return "", fmt.Errorf("listen UDP: %w", err)
		}
		_ = pc.SetDeadline(deadline)
		pktConn = pc
		cleanupConn = func() { _ = pc.Close() }
	case parsed.Scheme == "turn" && parsed.Transport == "tcp":
		var d net.Dialer
		conn, err := d.DialContext(probeCtx, "tcp", addr)
		if err != nil {
			return "", fmt.Errorf("dial TCP %s: %w", addr, err)
		}
		_ = conn.SetDeadline(deadline)
		pktConn = turn.NewSTUNConn(conn)
		cleanupConn = func() { _ = conn.Close() }
	case parsed.Scheme == "turns" && parsed.Transport == "tcp":
		d := tls.Dialer{
			Config: &tls.Config{
				ServerName: parsed.Host,
				MinVersion: tls.VersionTLS12,
			},
		}
		conn, err := d.DialContext(probeCtx, "tcp", addr)
		if err != nil {
			return "", fmt.Errorf("dial TLS %s: %w", addr, err)
		}
		_ = conn.SetDeadline(deadline)
		pktConn = turn.NewSTUNConn(conn)
		cleanupConn = func() { _ = conn.Close() }
	default:
		return "", fmt.Errorf("unsupported TURN URI %q", rawURI)
	}
	defer cleanupConn()

	client, err := turn.NewClient(&turn.ClientConfig{
		TURNServerAddr:         addr,
		Conn:                   pktConn,
		Username:               username,
		Password:               password,
		RTO:                    500 * time.Millisecond,
		RequestedAddressFamily: reqFamily,
	})
	if err != nil {
		return "", fmt.Errorf("init TURN client: %w", err)
	}
	defer client.Close()

	if err := client.Listen(); err != nil {
		return "", fmt.Errorf("listen TURN client: %w", err)
	}

	relayConn, err := client.Allocate()
	if err != nil {
		return "", fmt.Errorf("TURN allocate failed: %w", err)
	}
	relayAddr := relayConn.LocalAddr().String()
	_ = relayConn.Close()
	return relayAddr, nil
}

// ValidateTURNConfigAsync logs static configuration warnings immediately, probes
// each configured TURN server on startup and periodically thereafter without
// blocking or failing startup, and publishes turn_status events when bus is non-nil.
func ValidateTURNConfigAsync(ctx context.Context, cfg config.Config, bus *events.Bus) {
	ValidateTURNConfigPeriodic(ctx, cfg, bus, turnProbeInterval)
}

// ValidateTURNConfigPeriodic runs static TURN validation and probes configured
// TURN servers immediately and on every interval tick until ctx is cancelled.
// It publishes turn_status events whenever the set of probe errors changes,
// allowing Home Assistant to raise and auto-clear the repair issue live.
func ValidateTURNConfigPeriodic(ctx context.Context, cfg config.Config, bus *events.Bus, interval time.Duration) {
	warnings := ValidateTURNConfigStatic(cfg)
	for _, msg := range warnings {
		slog.Warn("turn_config_warning", "message", msg)
	}
	publish := func(errs []state.TURNServerError) {
		if bus == nil {
			return
		}
		bus.Publish(events.New("turn_status", "", map[string]any{
			"warnings": warnings,
			"errors":   errs,
		}))
	}
	publish(nil)

	if len(cfg.WebRTCTURNServers) == 0 {
		return
	}
	if _, _, _ = cfg.ResolveTURNCredentials(time.Now()); cfg.WebRTCTURNSecret == "" &&
		(cfg.WebRTCTURNUsername == "" || cfg.WebRTCTURNPassword == "") {
		return
	}

	var validServers []string
	for _, raw := range cfg.WebRTCTURNServers {
		if _, err := ParseTURNURI(raw); err == nil {
			validServers = append(validServers, raw)
		}
	}
	if len(validServers) == 0 {
		return
	}

	go func() {
		var prevErrs []state.TURNServerError
		firstRun := true
		prevFailed := make(map[string]bool, len(validServers))

		runOnce := func() {
			username, password, _ := cfg.ResolveTURNCredentials(time.Now())
			if username == "" || password == "" {
				return
			}
			var errs []state.TURNServerError
			for _, raw := range validServers {
				if ctx.Err() != nil {
					return
				}
				relayAddr, err := ProbeTURNServer(ctx, raw, username, password, turnProbeTimeout)
				if err != nil {
					slog.Warn("turn_check_failed", "server", raw, "error", err)
					errs = append(errs, state.TURNServerError{Server: raw, Error: err.Error()})
					prevFailed[raw] = true
					continue
				}
				if firstRun || prevFailed[raw] {
					slog.Info("turn_check_ok", "server", raw, "relay_addr", relayAddr)
				} else {
					slog.Debug("turn_check_ok", "server", raw, "relay_addr", relayAddr)
				}
				prevFailed[raw] = false
			}
			if ctx.Err() != nil {
				return
			}
			if !turnErrorsEqual(prevErrs, errs) || (firstRun && len(errs) > 0) {
				prevErrs = append([]state.TURNServerError(nil), errs...)
				publish(errs)
			}
			firstRun = false
		}

		runOnce()
		if interval <= 0 {
			return
		}
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				runOnce()
			}
		}
	}()
}

func turnErrorsEqual(a, b []state.TURNServerError) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
