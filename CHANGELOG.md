# Changelog

## [0.3.1] - 2027-01-02

### App
- Re-probe configured TURN servers **hourly** after startup (using fresh ephemeral credentials each time), broadcasting `turn_status` changes so Home Assistant raises the Repair issue on outage and auto-clears it on recovery without restarting the app.
- Quiet unchanged healthy periodic TURN checks (`DEBUG` instead of `INFO`).
- Updated `docs/coturn.md` for Coturn 4.19+: added `cap_add: [NET_BIND_SERVICE]` (required by `/usr/bin/turnserver` file capabilities), removed deprecated options (`no-tlsv1`, `no-tlsv1_1`, `no-cli`, `no-loopback-peers`), added `pidfile=/tmp/turnserver.pid` + `/tmp` tmpfs, switched to `./certs:/etc/coturn/certs:ro`, and documented a Let's Encrypt deploy hook.

### Integration
- No integration changes.

## [0.3.0] - 2027-01-02

### App
- Added static TURN configuration validation on startup (URI syntax, missing credentials, `relay` without TURN servers, secret overriding static credentials, TTL `< 60`).
- Added a non-blocking live TURN `Allocate` probe on startup (UDP, TCP, and TLS/`turns:` via `pion/turn/v5`) logging `turn_check_ok` or `turn_check_failed` without blocking or failing startup.
- Exposed `turn_warnings` and `turn_errors` in `/api/state` and broadcast updates over `/api/ws` via `turn_status` events without affecting `call_state` or `last_event`.

### Integration
- Automatically creates a warning **Repair issue** (`turn_config_invalid`) in Home Assistant when the app reports TURN warnings or failed server probes, and clears it automatically once resolved.
- Redesigned `docs/dashboard-and-notifications.md` as a clean indoor SIP station subview (video-first, conditional offline alert, contextual controls, Android **Answer** / **Reject** notification actions) and added anonymized screenshots across `README.md` and `docs/dashboard-and-notifications.md`.

## [0.2.1] - 2027-01-02

### App
- Fixed Home Assistant Supervisor rejecting `translations/en.yaml` (plain string descriptions required under `network:`), so friendly labels and descriptions now appear in the **Configuration** tab.
- Marked optional fields in `config.yaml` (`str?` / `password?`) so they no longer display as required (`*`).

### Integration
- Rewrote `README.md` for new users (including doorbell setup instructions and Marketplace terminology) and moved technical/developer docs to `docs/architecture.md`.

## [0.2.0] - 2027-01-02

### App
- Added bearer token authentication on HTTP and WebSocket API endpoints when binding outside localhost (not required on loopback; auto-generated and persisted to `/data/api_token` in Home Assistant app mode and shared automatically via Supervisor discovery).
- Allowed verified Home Assistant Ingress proxy requests (`172.30.32.2` with `X-Ingress-Path`) and restricted WebSocket `CheckOrigin` to same-origin (or Ingress `X-Forwarded-Host`).
- Added Coturn `use-auth-secret` ephemeral HMAC-SHA1 TURN credential support via `webrtc_turn_secret` / `webrtc_turn_credential_ttl` (env: `WEBRTC_TURN_SECRET` / `WEBRTC_TURN_CREDENTIAL_TTL`), returning `expiresAt` from `/webrtc/config` while keeping static `webrtc_turn_username` / `webrtc_turn_password` as a fallback.
- Added friendly Home Assistant app configuration UI labels/descriptions (`translations/en.yaml`) and an in-app **Documentation** tab (`DOCS.md`), plus a hardened Docker Compose Coturn setup guide (`docs/coturn.md`).

### Integration
- Added optional bearer token support (`api_token`) with automatic handoff and updates from Supervisor discovery.
- Forwarded app-configured STUN/TURN servers from `/webrtc/config` to Home Assistant's WebRTC client and proactively refreshed ephemeral credentials before `expiresAt`.
- Added doorbell `EventEntity` (`event.doorbell`, mapping `incoming_call` → `ring` for HA 2027.4 compatibility) alongside the existing `sipgo_indoor_station_event` bus event, and preserved `command` on `command_rejected` events.
- Added a reconfigure flow (`async_step_reconfigure`) and redacted config entry diagnostics (`diagnostics.py`).
- Added state-aware button availability with translated `HomeAssistantError` exceptions, `ENUM` device class + translated options on `sensor.call_state`, and `EntityCategory.DIAGNOSTIC` on `binary_sensor.registered` and `sensor.audio_codec`.
- Fixed WebSocket offer-send leak, session cleanup race condition, missing 10s HTTP/WS timeouts, unload stop ordering, malformed JSON handling on HTTP/WS, Supervisor discovery `unique_id` matching (`discovery_info.uuid` + URL dedup), device registry `sw_version` cache staleness, and IPv6 `registration_source` parsing.
- Improved WebSocket reconnects with exponential backoff, jitter, disconnect availability updates, and non-blocking ICE config refresh.
- Switched `manifest.json` `integration_type` to `"device"`, always declared `two_way_audio=True` to avoid entity registry churn, scoped background tasks to `config_entry`, migrated `config_flow.py` schemas to `probatio`, added URL scheme validation and `flow_title`/translation polish, and added unit tests plus `ruff`, `ty`, and `prek` hooks running in CI.

### Upgrade Notes
- Standalone deployments binding `LISTEN_ADDRESS` to a non-loopback address (such as `0.0.0.0`) must now set `API_TOKEN`. Loopback binds require no token, and Home Assistant app installs auto-generate and share `/data/api_token` automatically.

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
