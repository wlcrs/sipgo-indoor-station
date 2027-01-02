package config

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	Version                  = "0.3.0"
	DefaultHAOptionsPath     = "/data/options.json"
	DefaultAPITokenPath      = "/data/api_token"
	DefaultSTUNServer        = "stun:stun.l.google.com:19302"
	DefaultTURNCredentialTTL = 3600
)

// SipUser holds credentials for a SIP account allowed to register.
type SipUser struct {
	Username string
	Password string
	Realm    string
}

// Config holds runtime configuration loaded from /data/options.json (when running
// as a Home Assistant app) and environment variables (which take precedence).
type Config struct {
	ListenAddress            string
	LocalAddress             string
	SIPPort                  int
	SIPRealm                 string
	SIPNonceTTL              int
	SIPRegistrationTTL       int
	SIPRegistrationStorePath string
	SIPUsers                 map[string]SipUser
	SIPRejectResponseCode    int
	SIPRejectResponseReason  string
	RTPPortMin               int
	RTPPortMax               int
	HTTPPort                 int
	APIToken                 string
	APITokenPath             string
	HAMode                   bool
	WebRTCSinglePeer         bool
	WebRTCICECandidates      []string
	WebRTCICEUDPPort         int
	WebRTCSTUNServers        []string
	WebRTCTURNServers        []string
	WebRTCTURNSecret         string
	WebRTCTURNCredentialTTL  int
	WebRTCTURNUsername       string
	WebRTCTURNPassword       string
	WebRTCICETransportPolicy string
	LogLevel                 string
}

// AdvertisedAddress returns LOCAL_ADDRESS when set, otherwise LISTEN_ADDRESS.
func (c Config) AdvertisedAddress() string {
	if c.LocalAddress != "" {
		return c.LocalAddress
	}
	return c.ListenAddress
}

// GenerateTURNCredentials computes Coturn TURN REST API (use-auth-secret)
// ephemeral HMAC-SHA1 credentials expiring at now + ttlSeconds.
func GenerateTURNCredentials(secret string, ttlSeconds int, now time.Time) (username, credential string, expiresAt int64) {
	ttl := ttlSeconds
	if ttl < 60 {
		ttl = DefaultTURNCredentialTTL
	}
	expiresAt = now.Add(time.Duration(ttl) * time.Second).Unix()
	username = fmt.Sprintf("%d:sipgo", expiresAt)
	mac := hmac.New(sha1.New, []byte(secret))
	_, _ = mac.Write([]byte(username))
	credential = base64.StdEncoding.EncodeToString(mac.Sum(nil))
	return username, credential, expiresAt
}

// ResolveTURNCredentials returns ephemeral credentials when WebRTCTURNSecret is
// set, otherwise static username/password credentials (with expiresAt = 0).
func (c Config) ResolveTURNCredentials(now time.Time) (username, credential string, expiresAt int64) {
	if c.WebRTCTURNSecret != "" {
		return GenerateTURNCredentials(c.WebRTCTURNSecret, c.WebRTCTURNCredentialTTL, now)
	}
	return c.WebRTCTURNUsername, c.WebRTCTURNPassword, 0
}

// IsLoopbackListen reports whether ListenAddress binds only to a loopback interface.
func (c Config) IsLoopbackListen() bool {
	addr := strings.Trim(strings.TrimSpace(c.ListenAddress), "[]")
	if strings.EqualFold(addr, "localhost") {
		return true
	}
	ip := net.ParseIP(addr)
	return ip != nil && ip.IsLoopback()
}

// ResolveAPIToken enforces bearer token auth on non-loopback interfaces.
// Loopback binds do not require a token unless explicitly configured.
// Home Assistant apps automatically generate and persist a token in APITokenPath.
func ResolveAPIToken(c Config) (string, error) {
	if token := strings.TrimSpace(c.APIToken); token != "" {
		return token, nil
	}
	if c.IsLoopbackListen() {
		return "", nil
	}
	if !c.HAMode {
		return "", errors.New("API_TOKEN is required when LISTEN_ADDRESS is not loopback")
	}

	if c.APITokenPath != "" {
		if raw, err := os.ReadFile(c.APITokenPath); err == nil {
			if existing := strings.TrimSpace(string(raw)); existing != "" {
				return existing, nil
			}
		}
	}

	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	token := hex.EncodeToString(buf)

	if c.APITokenPath != "" {
		if err := os.MkdirAll(filepath.Dir(c.APITokenPath), 0o700); err != nil {
			return "", err
		}
		if err := os.WriteFile(c.APITokenPath, []byte(token+"\n"), 0o600); err != nil {
			return "", err
		}
	}
	return token, nil
}

// Load reads configuration from /data/options.json (if present) and overlays environment variables.
func Load() Config {
	return LoadFrom(DefaultHAOptionsPath)
}

// LoadFrom reads configuration from optionsPath (if it exists) and overlays environment variables.
func LoadFrom(optionsPath string) Config {
	haOpts, haMode := readHAOptions(optionsPath)
	if !haMode && strings.TrimSpace(os.Getenv("SUPERVISOR_TOKEN")) != "" {
		haMode = true
	}

	defaultRegStore := ""
	defaultAPITokenPath := ""
	defaultRTPMax := 40100
	defaultICEUDPPort := 0
	if haMode {
		defaultRegStore = "/data/sip_registrations.json"
		defaultAPITokenPath = DefaultAPITokenPath
		defaultRTPMax = 40001
		defaultICEUDPPort = 8556
	}

	username := resolveString("SIP_USERNAME", haOpts, "sip_username", "door")
	password := resolveString("SIP_PASSWORD", haOpts, "sip_password", "door")
	realm := resolveString("SIP_REALM", haOpts, "sip_realm", "sip.local")

	stunServers := resolveCSV("WEBRTC_STUN_SERVERS", haOpts, "webrtc_stun_servers")
	if len(stunServers) == 0 {
		stunServers = []string{DefaultSTUNServer}
	}

	return Config{
		ListenAddress:            resolveString("LISTEN_ADDRESS", haOpts, "listen_address", "0.0.0.0"),
		LocalAddress:             strings.TrimSpace(resolveString("LOCAL_ADDRESS", haOpts, "local_address", "")),
		SIPPort:                  resolveInt("SIP_PORT", haOpts, "sip_port", 5060),
		SIPRealm:                 realm,
		SIPNonceTTL:              resolveInt("SIP_NONCE_TTL", haOpts, "sip_nonce_ttl", 300),
		SIPRegistrationTTL:       resolveInt("SIP_REGISTRATION_TTL", haOpts, "sip_registration_ttl", 3600),
		SIPRegistrationStorePath: strings.TrimSpace(resolveString("SIP_REGISTRATION_STORE_PATH", haOpts, "sip_registration_store_path", defaultRegStore)),
		SIPUsers: map[string]SipUser{
			username: {
				Username: username,
				Password: password,
				Realm:    realm,
			},
		},
		SIPRejectResponseCode:    resolveInt("SIP_REJECT_RESPONSE_CODE", haOpts, "sip_reject_response_code", 486),
		SIPRejectResponseReason:  resolveString("SIP_REJECT_RESPONSE_REASON", haOpts, "sip_reject_response_reason", "Busy Here"),
		RTPPortMin:               resolveInt("RTP_PORT_MIN", haOpts, "rtp_port_min", 40000),
		RTPPortMax:               resolveInt("RTP_PORT_MAX", haOpts, "rtp_port_max", defaultRTPMax),
		HTTPPort:                 resolveInt("HTTP_PORT", haOpts, "http_port", 8080),
		APIToken:                 strings.TrimSpace(resolveString("API_TOKEN", haOpts, "api_token", "")),
		APITokenPath:             strings.TrimSpace(resolveString("API_TOKEN_PATH", haOpts, "api_token_path", defaultAPITokenPath)),
		HAMode:                   haMode,
		WebRTCSinglePeer:         resolveBool("WEBRTC_SINGLE_PEER", haOpts, "webrtc_single_peer", true),
		WebRTCICECandidates:      resolveCSV("WEBRTC_ICE_CANDIDATES", haOpts, "webrtc_ice_candidates"),
		WebRTCICEUDPPort:         resolveInt("WEBRTC_ICE_UDP_PORT", haOpts, "webrtc_ice_udp_port", defaultICEUDPPort),
		WebRTCSTUNServers:        stunServers,
		WebRTCTURNServers:        resolveCSV("WEBRTC_TURN_SERVERS", haOpts, "webrtc_turn_servers"),
		WebRTCTURNSecret:         strings.TrimSpace(resolveString("WEBRTC_TURN_SECRET", haOpts, "webrtc_turn_secret", "")),
		WebRTCTURNCredentialTTL:  resolveInt("WEBRTC_TURN_CREDENTIAL_TTL", haOpts, "webrtc_turn_credential_ttl", DefaultTURNCredentialTTL),
		WebRTCTURNUsername:       resolveString("WEBRTC_TURN_USERNAME", haOpts, "webrtc_turn_username", ""),
		WebRTCTURNPassword:       resolveString("WEBRTC_TURN_PASSWORD", haOpts, "webrtc_turn_password", ""),
		WebRTCICETransportPolicy: strings.ToLower(resolveString("WEBRTC_ICE_TRANSPORT_POLICY", haOpts, "webrtc_ice_transport_policy", "all")),
		LogLevel:                 strings.ToLower(resolveString("LOG_LEVEL", haOpts, "log_level", "info")),
	}
}

func readHAOptions(path string) (map[string]any, bool) {
	if path == "" {
		return nil, false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if !os.IsNotExist(err) {
			slog.Warn("ha_options_read_failed", "path", path, "error", err)
		}
		return nil, false
	}
	var opts map[string]any
	if err := json.Unmarshal(raw, &opts); err != nil {
		slog.Warn("ha_options_parse_failed", "path", path, "error", err)
		return nil, true
	}
	return opts, true
}

func resolveString(envName string, opts map[string]any, optKey, fallback string) string {
	if v, ok := os.LookupEnv(envName); ok && strings.TrimSpace(v) != "" {
		return v
	}
	if opts != nil {
		if raw, ok := opts[optKey]; ok && raw != nil {
			if s, ok := raw.(string); ok && strings.TrimSpace(s) != "" {
				return s
			}
		}
	}
	return fallback
}

func resolveBool(envName string, opts map[string]any, optKey string, fallback bool) bool {
	if v, ok := os.LookupEnv(envName); ok {
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "1", "true", "yes", "on":
			return true
		case "0", "false", "no", "off":
			return false
		}
	}
	if opts != nil {
		if raw, ok := opts[optKey]; ok && raw != nil {
			if b, ok := raw.(bool); ok {
				return b
			}
		}
	}
	return fallback
}

func resolveInt(envName string, opts map[string]any, optKey string, fallback int) int {
	if v := strings.TrimSpace(os.Getenv(envName)); v != "" {
		if parsed, err := strconv.Atoi(v); err == nil {
			return parsed
		}
	}
	if opts != nil {
		if raw, ok := opts[optKey]; ok && raw != nil {
			switch n := raw.(type) {
			case float64:
				return int(n)
			case int:
				return n
			case string:
				if parsed, err := strconv.Atoi(strings.TrimSpace(n)); err == nil {
					return parsed
				}
			}
		}
	}
	return fallback
}

func resolveCSV(envName string, opts map[string]any, optKey string) []string {
	if v := strings.TrimSpace(os.Getenv(envName)); v != "" {
		return splitCSV(v)
	}
	if opts != nil {
		if raw, ok := opts[optKey]; ok && raw != nil {
			switch v := raw.(type) {
			case string:
				return splitCSV(v)
			case []any:
				var out []string
				for _, item := range v {
					if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
						out = append(out, strings.TrimSpace(s))
					}
				}
				return out
			}
		}
	}
	return nil
}

func splitCSV(v string) []string {
	var out []string
	for _, item := range strings.Split(v, ",") {
		item = strings.TrimSpace(item)
		if item != "" {
			out = append(out, item)
		}
	}
	return out
}
