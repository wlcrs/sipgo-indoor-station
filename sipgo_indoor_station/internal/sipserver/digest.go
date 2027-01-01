package sipserver

import (
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strings"
	"sync"
	"time"
)

// DigestValidationResult reports whether digest credentials matched.
type DigestValidationResult struct {
	OK     bool
	Reason string
}

// NonceStore tracks issued digest nonces and their expiry timestamps.
type NonceStore struct {
	mu     sync.Mutex
	ttl    time.Duration
	nonces map[string]time.Time
	nowFn  func() time.Time
}

// NewNonceStore creates a NonceStore with the given TTL.
func NewNonceStore(ttl time.Duration) *NonceStore {
	if ttl <= 0 {
		ttl = 300 * time.Second
	}
	return &NonceStore{
		ttl:    ttl,
		nonces: make(map[string]time.Time),
		nowFn:  time.Now,
	}
}

// Generate creates and stores a new cryptographically random nonce.
func (s *NonceStore) Generate() string {
	raw := make([]byte, 24)
	if _, err := rand.Read(raw); err != nil {
		panic(fmt.Sprintf("failed to generate nonce: %v", err))
	}
	nonce := base64.RawURLEncoding.EncodeToString(raw)
	s.mu.Lock()
	s.pruneLocked()
	s.nonces[nonce] = s.nowFn().Add(s.ttl)
	s.mu.Unlock()
	return nonce
}

// Validate returns true if nonce exists and has not expired.
func (s *NonceStore) Validate(nonce string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked()
	exp, ok := s.nonces[nonce]
	return ok && !exp.Before(s.nowFn())
}

func (s *NonceStore) pruneLocked() {
	now := s.nowFn()
	for nonce, exp := range s.nonces {
		if exp.Before(now) {
			delete(s.nonces, nonce)
		}
	}
}

// BuildWWWAuthenticate builds a Digest WWW-Authenticate challenge header value.
func BuildWWWAuthenticate(realm, nonce string, stale bool) string {
	value := fmt.Sprintf(`Digest realm="%s", nonce="%s", algorithm=MD5, qop="auth"`, realm, nonce)
	if stale {
		value += ", stale=true"
	}
	return value
}

// ParseDigestHeader parses a SIP Authorization/Proxy-Authorization Digest header value.
func ParseDigestHeader(headerValue string) map[string]string {
	value := strings.TrimSpace(headerValue)
	if len(value) >= 7 && strings.EqualFold(value[:7], "digest ") {
		value = strings.TrimSpace(value[7:])
	}

	var parts []string
	var cur strings.Builder
	inQuotes := false
	escaped := false
	for _, ch := range value {
		switch {
		case escaped:
			cur.WriteRune(ch)
			escaped = false
		case ch == '\\' && inQuotes:
			escaped = true
		case ch == '"':
			inQuotes = !inQuotes
			cur.WriteRune(ch)
		case ch == ',' && !inQuotes:
			parts = append(parts, strings.TrimSpace(cur.String()))
			cur.Reset()
		default:
			cur.WriteRune(ch)
		}
	}
	if cur.Len() > 0 {
		parts = append(parts, strings.TrimSpace(cur.String()))
	}

	params := make(map[string]string, len(parts))
	for _, part := range parts {
		k, v, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		if len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' {
			v = v[1 : len(v)-1]
		}
		params[strings.ToLower(strings.TrimSpace(k))] = v
	}
	return params
}

// CalculateDigestResponse computes the RFC 2617 MD5 digest response.
func CalculateDigestResponse(method, username, realm, password, uri, nonce, qop, nc, cnonce string) string {
	ha1 := md5Hex(fmt.Sprintf("%s:%s:%s", username, realm, password))
	ha2 := md5Hex(fmt.Sprintf("%s:%s", method, uri))
	if qop != "" {
		return md5Hex(fmt.Sprintf("%s:%s:%s:%s:%s:%s", ha1, nonce, nc, cnonce, qop, ha2))
	}
	return md5Hex(fmt.Sprintf("%s:%s:%s", ha1, nonce, ha2))
}

// CheckDigestResponse validates parsed Digest Authorization parameters.
func CheckDigestResponse(method string, params map[string]string, username, password, realm string, store *NonceStore, expectedURI string) DigestValidationResult {
	for _, req := range []string{"username", "realm", "nonce", "uri", "response"} {
		if _, ok := params[req]; !ok {
			return DigestValidationResult{OK: false, Reason: "missing_fields"}
		}
	}
	if params["username"] != username || params["realm"] != realm {
		return DigestValidationResult{OK: false, Reason: "invalid_identity"}
	}
	if expectedURI != "" && params["uri"] != expectedURI {
		return DigestValidationResult{OK: false, Reason: "invalid_uri"}
	}
	if alg := params["algorithm"]; alg != "" && !strings.EqualFold(alg, "MD5") {
		return DigestValidationResult{OK: false, Reason: "unsupported_algorithm"}
	}
	nonceValid := store.Validate(params["nonce"])

	qop := params["qop"]
	if qop != "" {
		if qop != "auth" || params["nc"] == "" || params["cnonce"] == "" {
			return DigestValidationResult{OK: false, Reason: "unsupported_qop"}
		}
	}

	expected := CalculateDigestResponse(
		method,
		username,
		realm,
		password,
		params["uri"],
		params["nonce"],
		qop,
		params["nc"],
		params["cnonce"],
	)
	if !hmac.Equal([]byte(strings.ToLower(expected)), []byte(strings.ToLower(params["response"]))) {
		return DigestValidationResult{OK: false, Reason: "bad_response"}
	}
	if !nonceValid {
		return DigestValidationResult{OK: false, Reason: "invalid_nonce"}
	}
	return DigestValidationResult{OK: true}
}

func md5Hex(s string) string {
	sum := md5.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}
