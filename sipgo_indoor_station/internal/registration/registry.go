package registration

import (
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Registration represents an active SIP registration.
type Registration struct {
	Username         string  `json:"username"`
	ContactURI       string  `json:"contact_uri"`
	SourceIP         string  `json:"source_ip"`
	SourcePort       int     `json:"source_port"`
	ExpiresAt        float64 `json:"expires_at"`
	UserAgent        *string `json:"user_agent"`
	LastRegisterTime float64 `json:"last_register_time"`
}

type storePayload struct {
	Version       int            `json:"version"`
	Registrations []Registration `json:"registrations"`
}

// Registry tracks active SIP registrations with optional JSON persistence.
type Registry struct {
	mu            sync.RWMutex
	defaultTTL    int
	storagePath   string
	registrations map[string]Registration
	nowFn         func() time.Time
}

// NewRegistry creates a registration registry and loads unexpired entries from storagePath if configured.
func NewRegistry(defaultTTL int, storagePath string) *Registry {
	if defaultTTL <= 0 {
		defaultTTL = 3600
	}
	r := &Registry{
		defaultTTL:    defaultTTL,
		storagePath:   storagePath,
		registrations: make(map[string]Registration),
		nowFn:         time.Now,
	}
	r.load()
	return r
}

// Register adds or refreshes a registration. An expires <= 0 removes it and returns nil.
func (r *Registry) Register(username, contactURI, sourceIP string, sourcePort int, userAgent string, expires *int) *Registration {
	ttl := r.defaultTTL
	if expires != nil {
		ttl = *expires
	}
	if ttl <= 0 {
		r.Unregister(username)
		return nil
	}

	now := float64(r.nowFn().UnixNano()) / 1e9
	var ua *string
	if userAgent != "" {
		u := userAgent
		ua = &u
	}
	reg := Registration{
		Username:         username,
		ContactURI:       contactURI,
		SourceIP:         sourceIP,
		SourcePort:       sourcePort,
		ExpiresAt:        now + float64(ttl),
		UserAgent:        ua,
		LastRegisterTime: now,
	}

	r.mu.Lock()
	r.registrations[username] = reg
	r.saveLocked()
	r.mu.Unlock()
	return &reg
}

// Unregister removes a registration by username.
func (r *Registry) Unregister(username string) {
	r.mu.Lock()
	if _, exists := r.registrations[username]; exists {
		delete(r.registrations, username)
		r.saveLocked()
	}
	r.mu.Unlock()
}

// Get returns the active registration for username, or nil if missing/expired.
func (r *Registry) Get(username string) *Registration {
	now := float64(r.nowFn().UnixNano()) / 1e9
	r.mu.RLock()
	defer r.mu.RUnlock()

	reg, ok := r.registrations[username]
	if !ok || reg.ExpiresAt < now {
		return nil
	}
	return &reg
}

// FindBySource finds an active registration matching sourceIP and sourcePort.
func (r *Registry) FindBySource(sourceIP string, sourcePort int) *Registration {
	now := float64(r.nowFn().UnixNano()) / 1e9
	r.mu.RLock()
	defer r.mu.RUnlock()

	var match *Registration
	for _, reg := range r.registrations {
		if reg.ExpiresAt < now {
			continue
		}
		if reg.SourceIP == sourceIP && reg.SourcePort == sourcePort {
			cp := reg
			match = &cp
		}
	}
	return match
}

// Active returns all unexpired registrations.
func (r *Registry) Active() []Registration {
	now := float64(r.nowFn().UnixNano()) / 1e9
	r.mu.RLock()
	defer r.mu.RUnlock()

	var out []Registration
	for _, reg := range r.registrations {
		if reg.ExpiresAt < now {
			continue
		}
		out = append(out, reg)
	}
	return out
}

// PruneExpired removes expired registrations, persists the store if changed, and returns the dropped entries.
func (r *Registry) PruneExpired() []Registration {
	now := float64(r.nowFn().UnixNano()) / 1e9
	r.mu.Lock()
	defer r.mu.Unlock()

	var expired []Registration
	for user, reg := range r.registrations {
		if reg.ExpiresAt < now {
			expired = append(expired, reg)
			delete(r.registrations, user)
		}
	}
	if len(expired) > 0 {
		r.saveLocked()
	}
	return expired
}

func (r *Registry) load() {
	if r.storagePath == "" {
		return
	}
	data, err := os.ReadFile(r.storagePath)
	if err != nil {
		if !os.IsNotExist(err) {
			slog.Warn("registration_store_load_failed", "path", r.storagePath, "error", err)
		}
		return
	}

	var payload storePayload
	if err := json.Unmarshal(data, &payload); err != nil {
		slog.Warn("registration_store_load_failed", "path", r.storagePath, "error", err)
		return
	}

	now := float64(r.nowFn().UnixNano()) / 1e9
	restored := 0
	r.mu.Lock()
	for _, reg := range payload.Registrations {
		if reg.Username == "" || reg.ExpiresAt <= now {
			continue
		}
		r.registrations[reg.Username] = reg
		restored++
	}
	r.mu.Unlock()
	slog.Info("registration_store_loaded", "path", r.storagePath, "restored", restored)
}

func (r *Registry) saveLocked() {
	if r.storagePath == "" {
		return
	}
	now := float64(r.nowFn().UnixNano()) / 1e9
	active := make([]Registration, 0, len(r.registrations))
	for _, reg := range r.registrations {
		if reg.ExpiresAt > now {
			active = append(active, reg)
		}
	}
	payload := storePayload{
		Version:       1,
		Registrations: active,
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		slog.Warn("registration_store_save_failed", "path", r.storagePath, "error", err)
		return
	}
	if err := os.MkdirAll(filepath.Dir(r.storagePath), 0o755); err != nil {
		slog.Warn("registration_store_save_failed", "path", r.storagePath, "error", err)
		return
	}
	tmpPath := r.storagePath + ".tmp"
	if err := os.WriteFile(tmpPath, encoded, 0o600); err != nil {
		slog.Warn("registration_store_save_failed", "path", r.storagePath, "error", err)
		return
	}
	if err := os.Rename(tmpPath, r.storagePath); err != nil {
		slog.Warn("registration_store_save_failed", "path", r.storagePath, "error", err)
	}
}
