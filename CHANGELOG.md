# Changelog

## [0.1.3] - 2027-01-01

### App
- Fixed mismatched SIP `To` tags across `180 Ringing`, `200 OK`, `486 Busy Here`, and outbound `BYE` dialogs (fixes doorbells continuing to ring and replying `481 Call/Transaction Does Not Exist` on hangup).
- Added automatic `local_address` detection from Home Assistant Supervisor (`/network/info`) when left empty, plus a warning log if `0.0.0.0` would be advertised.

### Integration
- No integration changes.

## [0.1.2] - 2027-01-01

### App
- Added doorbell `User-Agent` parsing (`device_manufacturer`, `device_model`, `device_sw_version`, `device_serial_number`) in `/api/state` and `/api/ws`.
- Added Home Assistant Supervisor auto-discovery when a doorbell registers.
- Added app icon.

### Integration
- Populated and dynamically synced Home Assistant `DeviceInfo` (manufacturer, model, firmware, serial number, configuration URL) using the modern `async_get_device_by_identifier` API.
- Added state-aware entity icons (`icons.json`) and removed the `OCCUPANCY` device class from `ringing`.
- Added local brand icons (`brand/icon.png`, `brand/icon@2x.png`) and manifest `categories`.
