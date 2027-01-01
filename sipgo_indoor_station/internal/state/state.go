package state

import (
	"time"

	"sipgo-indoor-station/internal/config"
	"sipgo-indoor-station/internal/events"
)

// AppState matches the JSON payload returned by /api/state and /api/ws.
type AppState struct {
	Version                   string  `json:"version"`
	Registered                bool    `json:"registered"`
	RegistrationUser          *string `json:"registration_user"`
	RegistrationSource        *string `json:"registration_source"`
	CallState                 string  `json:"call_state"`
	CallID                    *string `json:"call_id"`
	RemoteIP                  *string `json:"remote_ip"`
	SelectedAudioCodec        *string `json:"selected_audio_codec"`
	SelectedAudioPayloadType  *int    `json:"selected_audio_payload_type"`
	LastEvent                 *string `json:"last_event"`
	LastEventAt               *string `json:"last_event_at"`
	Ringing                   bool    `json:"ringing"`
	InCall                    bool    `json:"in_call"`
}

// New creates the initial idle state.
func New() AppState {
	return AppState{
		Version:   config.Version,
		CallState: "idle",
	}
}

// ISOTimestamp formats a time as UTC RFC3339 with trailing Z.
func ISOTimestamp(t time.Time) string {
	return t.UTC().Format(time.RFC3339Nano)
}

// PublicEventName maps internal event names to the API event names.
func PublicEventName(name string) string {
	switch name {
	case "registration_success":
		return "registered"
	case "registration_removed":
		return "unregistered"
	case "call_answered", "call_confirmed":
		return "answered"
	case "call_rejected":
		return "rejected"
	case "call_cancelled":
		return "cancelled"
	case "call_ended":
		return "ended"
	case "call_failed":
		return "failed"
	default:
		return name
	}
}

// ApplyEvent updates s in place for the given event.
func ApplyEvent(s *AppState, e events.Event) {
	pubName := PublicEventName(e.Name)
	ts := ISOTimestamp(e.Timestamp)
	s.LastEvent = &pubName
	s.LastEventAt = &ts
	if e.CallID != "" {
		cid := e.CallID
		s.CallID = &cid
	}

	switch e.Name {
	case "registration_success":
		s.Registered = true
		if u, ok := strField(e.Data, "username"); ok {
			s.RegistrationUser = &u
		}
		if src, ok := strField(e.Data, "source"); ok {
			s.RegistrationSource = &src
		}
	case "registration_removed", "unregistered":
		s.Registered = false
		s.RegistrationUser = nil
		s.RegistrationSource = nil
		unreg := "unregistered"
		s.LastEvent = &unreg
	case "incoming_call":
		s.CallState = "ringing"
		if e.CallID != "" {
			cid := e.CallID
			s.CallID = &cid
		}
		if rip, ok := strField(e.Data, "remote_ip"); ok {
			s.RemoteIP = &rip
		}
		if codec, ok := strField(e.Data, "selected_audio_codec"); ok {
			s.SelectedAudioCodec = &codec
		}
		if pt, ok := intField(e.Data, "selected_audio_payload_type"); ok {
			s.SelectedAudioPayloadType = &pt
		}
	case "call_answered", "call_confirmed":
		s.CallState = "answered"
	case "call_rejected":
		s.CallState = "rejected"
	case "call_cancelled":
		s.CallState = "cancelled"
	case "call_ended":
		s.CallState = "ended"
	case "call_failed":
		s.CallState = "failed"
	}

	s.Ringing = s.CallState == "ringing"
	s.InCall = s.CallState == "answered"
}

// EventPayload formats a public API event message.
func EventPayload(event, callID string, data map[string]any) map[string]any {
	var cid any
	if callID != "" {
		cid = callID
	}
	if data == nil {
		data = map[string]any{}
	}
	return map[string]any{
		"type":      "event",
		"event":     event,
		"call_id":   cid,
		"timestamp": ISOTimestamp(time.Now()),
		"data":      data,
	}
}

// CommandRejectedPayload formats a command_rejected event message.
func CommandRejectedPayload(command, reason string) map[string]any {
	return map[string]any{
		"type":      "event",
		"event":     "command_rejected",
		"command":   command,
		"reason":    reason,
		"timestamp": ISOTimestamp(time.Now()),
	}
}

func strField(m map[string]any, key string) (string, bool) {
	if m == nil {
		return "", false
	}
	v, ok := m[key]
	if !ok || v == nil {
		return "", false
	}
	s, ok := v.(string)
	return s, ok
}

func intField(m map[string]any, key string) (int, bool) {
	if m == nil {
		return 0, false
	}
	v, ok := m[key]
	if !ok || v == nil {
		return 0, false
	}
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case float64:
		return int(n), true
	default:
		return 0, false
	}
}
