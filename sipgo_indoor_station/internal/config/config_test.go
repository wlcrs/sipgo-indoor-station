package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLoadFromHAOptionsAndEnvOverride(t *testing.T) {
	path := filepath.Join(t.TempDir(), "options.json")
	content := `{
		"local_address": "192.168.1.125",
		"sip_username": "8001",
		"sip_password": "secret",
		"sip_realm": "192.168.1.125",
		"webrtc_ice_candidates": "192.168.1.125, 10.0.0.5",
		"webrtc_stun_servers": "stun:stun.example.com:3478",
		"log_level": "debug"
	}`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	// Override one option via env var to ensure env takes precedence.
	t.Setenv("SIP_REALM", "override.local")

	cfg := LoadFrom(path)
	if cfg.LocalAddress != "192.168.1.125" {
		t.Fatalf("expected local_address=192.168.1.125, got %q", cfg.LocalAddress)
	}
	if cfg.SIPRealm != "override.local" {
		t.Fatalf("expected env override SIP_REALM=override.local, got %q", cfg.SIPRealm)
	}
	user, ok := cfg.SIPUsers["8001"]
	if !ok || user.Password != "secret" || user.Realm != "override.local" {
		t.Fatalf("unexpected SIP user: %+v", cfg.SIPUsers)
	}
	if cfg.SIPRegistrationStorePath != "/data/sip_registrations.json" {
		t.Fatalf("expected HA default reg store path, got %q", cfg.SIPRegistrationStorePath)
	}
	if cfg.RTPPortMin != 40000 || cfg.RTPPortMax != 40001 {
		t.Fatalf("expected HA default RTP ports 40000-40001, got %d-%d", cfg.RTPPortMin, cfg.RTPPortMax)
	}
	if cfg.WebRTCICEUDPPort != 8556 {
		t.Fatalf("expected HA default ICE UDP port 8556, got %d", cfg.WebRTCICEUDPPort)
	}
	if len(cfg.WebRTCICECandidates) != 2 || cfg.WebRTCICECandidates[1] != "10.0.0.5" {
		t.Fatalf("unexpected ice candidates: %+v", cfg.WebRTCICECandidates)
	}
	if cfg.LogLevel != "debug" {
		t.Fatalf("expected log_level=debug, got %q", cfg.LogLevel)
	}
}

func TestLoadFromMissingOptionsUsesStandaloneDefaults(t *testing.T) {
	cfg := LoadFrom(filepath.Join(t.TempDir(), "does-not-exist.json"))
	if cfg.SIPRegistrationStorePath != "" {
		t.Fatalf("expected empty reg store path outside HA, got %q", cfg.SIPRegistrationStorePath)
	}
	if cfg.RTPPortMin != 40000 || cfg.RTPPortMax != 40100 {
		t.Fatalf("expected standalone RTP range 40000-40100, got %d-%d", cfg.RTPPortMin, cfg.RTPPortMax)
	}
	if cfg.WebRTCICEUDPPort != 0 {
		t.Fatalf("expected standalone ICE UDP port 0, got %d", cfg.WebRTCICEUDPPort)
	}
	if len(cfg.WebRTCSTUNServers) != 1 || cfg.WebRTCSTUNServers[0] != DefaultSTUNServer {
		t.Fatalf("expected default STUN server %q, got %+v", DefaultSTUNServer, cfg.WebRTCSTUNServers)
	}
}

func TestResolveAPITokenPolicy(t *testing.T) {
	// Loopback does not require a token.
	tok, err := ResolveAPIToken(Config{ListenAddress: "127.0.0.1"})
	if err != nil || tok != "" {
		t.Fatalf("expected empty token for loopback, got %q err=%v", tok, err)
	}
	tok, err = ResolveAPIToken(Config{ListenAddress: "localhost"})
	if err != nil || tok != "" {
		t.Fatalf("expected empty token for localhost, got %q err=%v", tok, err)
	}

	// Non-loopback standalone requires explicit API_TOKEN.
	if _, err := ResolveAPIToken(Config{ListenAddress: "0.0.0.0"}); err == nil {
		t.Fatal("expected error for non-loopback standalone without API_TOKEN")
	}
	tok, err = ResolveAPIToken(Config{ListenAddress: "0.0.0.0", APIToken: "my-secret"})
	if err != nil || tok != "my-secret" {
		t.Fatalf("expected explicit token, got %q err=%v", tok, err)
	}

	// HA mode auto-generates and persists token across calls.
	tokenPath := filepath.Join(t.TempDir(), "api_token")
	cfg := Config{ListenAddress: "0.0.0.0", HAMode: true, APITokenPath: tokenPath}
	first, err := ResolveAPIToken(cfg)
	if err != nil || len(first) != 64 {
		t.Fatalf("expected 64-hex auto-generated token, got %q err=%v", first, err)
	}
	second, err := ResolveAPIToken(cfg)
	if err != nil || second != first {
		t.Fatalf("expected persisted token %q, got %q err=%v", first, second, err)
	}
}

func TestGenerateAndResolveTURNCredentials(t *testing.T) {
	now := time.Unix(1700000000, 0)
	username, cred, exp := GenerateTURNCredentials("shared-secret", 3600, now)
	if exp != 1700003600 {
		t.Fatalf("expected exp=1700003600, got %d", exp)
	}
	if username != "1700003600:sipgo" {
		t.Fatalf("unexpected username: %q", username)
	}
	if cred == "" {
		t.Fatal("expected non-empty HMAC credential")
	}
	// Secret takes precedence over static creds.
	cfg := Config{
		WebRTCTURNSecret:        "shared-secret",
		WebRTCTURNCredentialTTL: 1800,
		WebRTCTURNUsername:      "static-user",
		WebRTCTURNPassword:      "static-pass",
	}
	u, p, e := cfg.ResolveTURNCredentials(now)
	if u != "1700001800:sipgo" || p == "static-pass" || e != 1700001800 {
		t.Fatalf("expected ephemeral creds, got u=%q e=%d", u, e)
	}
	// Without secret, static creds are returned with expiresAt=0.
	cfg.WebRTCTURNSecret = ""
	u, p, e = cfg.ResolveTURNCredentials(now)
	if u != "static-user" || p != "static-pass" || e != 0 {
		t.Fatalf("expected static creds, got u=%q p=%q e=%d", u, p, e)
	}
}
