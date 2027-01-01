package state

import (
	"testing"

	"sipgo-indoor-station/internal/events"
)

func TestParseUserAgentDahua(t *testing.T) {
	meta := ParseUserAgent("Dahua UAC/3.0 VTO2202F-P-S2 V4.511.0.0 SN:8F037BEPAJ9C8FA")
	if meta.Manufacturer != "Dahua" || meta.Model != "VTO2202F-P-S2" || meta.SWVersion != "V4.511.0.0" || meta.SerialNumber != "8F037BEPAJ9C8FA" {
		t.Fatalf("unexpected Dahua metadata: %+v", meta)
	}
}

func TestApplyEventPopulatesDeviceMetadataFromPointerUA(t *testing.T) {
	ua := "Dahua UAC/3.0 VTO2202F-P-S2 V4.511.0.0 SN:8F037BEPAJ9C8FA"
	st := New()
	ApplyEvent(&st, events.New("registration_success", "", map[string]any{
		"username":   "8001",
		"source":     "192.168.1.199:5060",
		"user_agent": &ua,
	}))
	if st.DeviceManufacturer == nil || *st.DeviceManufacturer != "Dahua" {
		t.Fatalf("expected manufacturer Dahua, got %v", st.DeviceManufacturer)
	}
	if st.DeviceModel == nil || *st.DeviceModel != "VTO2202F-P-S2" {
		t.Fatalf("expected model VTO2202F-P-S2, got %v", st.DeviceModel)
	}
	if st.DeviceSWVersion == nil || *st.DeviceSWVersion != "V4.511.0.0" {
		t.Fatalf("expected sw_version V4.511.0.0, got %v", st.DeviceSWVersion)
	}
	if st.DeviceSerialNumber == nil || *st.DeviceSerialNumber != "8F037BEPAJ9C8FA" {
		t.Fatalf("expected serial_number 8F037BEPAJ9C8FA, got %v", st.DeviceSerialNumber)
	}
}
