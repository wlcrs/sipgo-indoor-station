# Changelog

## [0.1.6] - 2027-01-02

### App
- Formatted registration `expires_at` / `expired_at` log timestamps as RFC3339 UTC instead of scientific-notation floats.
- Downgraded unchanged keepalive `REGISTER` renewals from `INFO` to `DEBUG` (`registration_renewed`) and stopped re-emitting redundant events every minute; initial registrations, re-registrations after expiry, and contact/IP/port/User-Agent changes still log at `INFO`.
- Added active registration expiry detection (5s check) that logs `WARN registration_expired` and emits `registration_removed` (`reason: "expired"`) when a doorbell stops renewing, updating `binary_sensor.doorbell_registered` to `off`.

### Integration
- No integration changes.

## [0.1.5] - 2027-01-01

### App
- Added outbound doorbell calling (`POST /api/call` using `sipgo.DialogUA.WriteInvite` / `DialogClientSession`) so you can connect to a registered doorbell without ringing it first, plus a **Call & Talk** button in the test UI.
- Added targeted WebRTC/RTP debug diagnostics (SDP offer/answer, bound transceiver codecs, RTCP feedback, first 5 H.264 NAL types, `rtp_fwd_started`, `rtp_fwd_write_failed`).
- Fixed duplicate `caller=` attributes in `sipgo` log lines.

### Integration
- Added `button.doorbell_call` (`mdi:phone-outgoing`) to initiate an outbound call to the doorbell.
- Updated `docs/dashboard-and-notifications.md` to keep the RTSP preview inline and open `camera.doorbell` `more-info` directly from **Answer & Talk**.

## [0.1.4] - 2027-01-01

### App
- Fixed `"another WebRTC peer is already connected"` when switching from a Lovelace live preview to the camera popup / two-way talk by allowing seamless WebRTC peer takeover while keeping doorbell RTP sockets alive.
- Migrated SIP call signaling to `sipgo.DialogUA` and `sipgo.DialogServerSession` (`Respond`, `RespondSDP`, `ReadAck`, `ReadBye`, `Bye`), keyed active calls by full RFC 3261 dialog ID, and wired `slog` and unhandled-response logging directly into `sipgo`.
- Fixed SIP dialog edge cases: prevent racing on `Dialog.InviteResponse` during fast answer/reject, remove rejected calls from the registry after `486` completes, prevent duplicate `BYE`s on concurrent hangup, clean up media/state on `RespondSDP` failure, and return `481` for unknown/mismatched `BYE` dialogs and unmatched `CANCEL`s (`500` for invalid `BYE` CSeq).

### Integration
- No integration changes.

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
