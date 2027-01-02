package state

import (
	"regexp"
	"strings"
	"time"

	"sipgo-indoor-station/internal/config"
	"sipgo-indoor-station/internal/events"
)

var (
	dahuaUARe = regexp.MustCompile(`^Dahua\s+\S+\s+(\S+)\s+(V\S+)(?:\s+SN:(\S+))?`)
	serialRe  = regexp.MustCompile(`\bSN:(\S+)`)
)

// DeviceMetadata holds parsed hardware/firmware metadata from a SIP User-Agent header.
type DeviceMetadata struct {
	Manufacturer string
	Model        string
	SWVersion    string
	SerialNumber string
}

// ParseUserAgent extracts hardware/firmware info from known doorbell User-Agent strings.
func ParseUserAgent(ua string) DeviceMetadata {
	ua = strings.TrimSpace(ua)
	if ua == "" {
		return DeviceMetadata{}
	}
	if m := dahuaUARe.FindStringSubmatch(ua); m != nil {
		return DeviceMetadata{
			Manufacturer: "Dahua",
			Model:        m[1],
			SWVersion:    m[2],
			SerialNumber: m[3],
		}
	}

	meta := DeviceMetadata{Model: ua}
	if sm := serialRe.FindStringSubmatch(ua); sm != nil {
		meta.SerialNumber = sm[1]
	}
	if fields := strings.Fields(ua); len(fields) > 0 {
		if strings.EqualFold(fields[0], "Dahua") {
			meta.Manufacturer = "Dahua"
		} else if strings.EqualFold(fields[0], "Hikvision") {
			meta.Manufacturer = "Hikvision"
		} else if strings.EqualFold(fields[0], "DNAKE") {
			meta.Manufacturer = "DNAKE"
		}
	}
	return meta
}

// TURNServerError captures a failed startup TURN probe for one server URI.
type TURNServerError struct {
	Server string `json:"server"`
	Error  string `json:"error"`
}

// AppState matches the JSON payload returned by /api/state and /api/ws.
type AppState struct {
	Version                  string            `json:"version"`
	Registered               bool              `json:"registered"`
	RegistrationUser         *string           `json:"registration_user"`
	RegistrationSource       *string           `json:"registration_source"`
	RegistrationUserAgent    *string           `json:"registration_user_agent"`
	DeviceManufacturer       *string           `json:"device_manufacturer"`
	DeviceModel              *string           `json:"device_model"`
	DeviceSWVersion          *string           `json:"device_sw_version"`
	DeviceSerialNumber       *string           `json:"device_serial_number"`
	CallState                string            `json:"call_state"`
	CallID                   *string           `json:"call_id"`
	RemoteIP                 *string           `json:"remote_ip"`
	SelectedAudioCodec       *string           `json:"selected_audio_codec"`
	SelectedAudioPayloadType *int              `json:"selected_audio_payload_type"`
	LastEvent                *string           `json:"last_event"`
	LastEventAt              *string           `json:"last_event_at"`
	Ringing                  bool              `json:"ringing"`
	InCall                   bool              `json:"in_call"`
	TURNWarnings             []string          `json:"turn_warnings,omitempty"`
	TURNErrors               []TURNServerError `json:"turn_errors,omitempty"`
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
	if e.Name == "turn_status" {
		if warnings, ok := e.Data["warnings"].([]string); ok {
			s.TURNWarnings = append([]string(nil), warnings...)
		}
		if errs, ok := e.Data["errors"].([]TURNServerError); ok {
			s.TURNErrors = append([]TURNServerError(nil), errs...)
		}
		return
	}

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
		if ua, ok := strField(e.Data, "user_agent"); ok && ua != "" {
			s.RegistrationUserAgent = &ua
			meta := ParseUserAgent(ua)
			s.DeviceManufacturer = optionalStr(meta.Manufacturer)
			s.DeviceModel = optionalStr(meta.Model)
			s.DeviceSWVersion = optionalStr(meta.SWVersion)
			s.DeviceSerialNumber = optionalStr(meta.SerialNumber)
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
		if rip, ok := strField(e.Data, "remote_ip"); ok {
			s.RemoteIP = &rip
		}
		if codec, ok := strField(e.Data, "selected_audio_codec"); ok {
			s.SelectedAudioCodec = &codec
		}
		if pt, ok := intField(e.Data, "selected_audio_payload_type"); ok {
			s.SelectedAudioPayloadType = &pt
		}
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

func optionalStr(s string) *string {
	if s == "" {
		return nil
	}
	cp := s
	return &cp
}

func strField(m map[string]any, key string) (string, bool) {
	if m == nil {
		return "", false
	}
	v, ok := m[key]
	if !ok || v == nil {
		return "", false
	}
	switch s := v.(type) {
	case string:
		return s, true
	case *string:
		if s == nil {
			return "", false
		}
		return *s, true
	default:
		return "", false
	}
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
