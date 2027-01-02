# Changelog

## [0.3.1] - 2027-01-02

### Added
- Periodically re-probe configured TURN servers every hour (with fresh ephemeral credentials) and broadcast `turn_status` changes so Home Assistant raises and auto-clears the Repair issue live without restarting the app.

### Changed
- Log unchanged healthy periodic TURN checks at `DEBUG` instead of `INFO`.

## [0.3.0] - 2027-01-02

### Added
- Static TURN configuration validation on startup (checks URI syntax, missing credentials, `relay` policy without TURN servers, secret overriding static credentials, and TTL `< 60`).
- Non-blocking live TURN `Allocate` probe on startup for UDP, TCP, and TLS (`turns:`) endpoints using `pion/turn/v5`.
- Expose `turn_warnings` and `turn_errors` in `/api/state` and broadcast updates over `/api/ws` so the Home Assistant integration can surface and auto-clear a Repair issue.

## [0.2.1] - 2027-01-02

### Fixed
- Fix `translations/en.yaml` schema (`network:` entries must be plain strings) so Supervisor displays friendly labels and descriptions on the **Configuration** tab.
- Mark optional options in `config.yaml` with `str?` / `password?` so they are no longer shown as required (`*`).

## [0.2.0] - 2027-01-02

### Added
- Bearer token authentication on HTTP and WebSocket API endpoints when binding outside localhost (auto-generated and persisted to `/data/api_token` in Home Assistant app mode and shared automatically via Supervisor discovery; loopback binds require no token).
- Support for Coturn `use-auth-secret` ephemeral HMAC-SHA1 TURN credentials via `webrtc_turn_secret` and `webrtc_turn_credential_ttl` (default `3600`s), returning `expiresAt` from `/webrtc/config` while keeping static credentials as a fallback.
- Friendly Home Assistant configuration labels/descriptions (`translations/en.yaml`) and in-app documentation (`DOCS.md`).

### Changed
- Restrict WebSocket `CheckOrigin` to same-origin requests (and verified Home Assistant Ingress `X-Forwarded-Host`), while allowing unauthenticated access for HA Ingress proxy requests (`172.30.32.2` with `X-Ingress-Path`).
- **Breaking (standalone only):** non-loopback standalone deployments must now configure `API_TOKEN`.

## [0.1.6] - 2027-01-02

### Changed
- Format registration `expires_at` / `expired_at` timestamps as RFC3339 UTC instead of floats.
- Log unchanged keepalive renewals at `DEBUG` (`registration_renewed`) instead of `INFO`, keeping initial registrations and contact/IP/port/User-Agent changes at `INFO`.

### Added
- Actively prune expired registrations every 5 seconds, logging `WARN registration_expired` and emitting `registration_removed` (`reason: "expired"`) when a doorbell drops offline.

## [0.1.5] - 2027-01-01

### Added
- Outbound doorbell calling (`POST /api/call` via `sipgo.DialogUA.WriteInvite` / `DialogClientSession`) and **Call & Talk** button in the test UI.
- Debug WebRTC/RTP media diagnostics (SDP offer/answer, bound transceiver codecs, RTCP feedback, first 5 H.264 NAL types, `rtp_fwd_started`, and `rtp_fwd_write_failed` warnings).

### Fixed
- Remove duplicate `caller=` attributes in `sipgo` log output.

## [0.1.4] - 2027-01-01

### Fixed
- Allow seamless WebRTC peer takeover when moving from a Lovelace preview to the camera popup / two-way talk (fixes `"another WebRTC peer is already connected"`).
- Prevent racing on `Dialog.InviteResponse` during fast answer/reject, clean up rejected calls after `486` completes, prevent duplicate `BYE`s on concurrent hangup, and clean up media/state when `RespondSDP` fails.
- Return `481 Call/Transaction Does Not Exist` for unknown/mismatched `BYE` dialogs and unmatched `CANCEL`s (`500` for invalid `BYE` CSeq).

### Changed
- Migrate SIP call signaling to `sipgo.DialogUA` and `sipgo.DialogServerSession`, key active calls by full RFC 3261 dialog ID, use typed `Content-Type` / `sip.Status*` / `RegisteredMethods()` helpers, and wire `slog` and debug unhandled-response handling into `sipgo`.

## [0.1.3] - 2027-01-01

### Fixed
- Keep a single consistent SIP `To` tag across `180 Ringing`, `200 OK`, `486 Busy Here`, and outbound `BYE` dialogs (fixes doorbells continuing to ring and returning `481 Call/Transaction Does Not Exist` on hangup).

### Added
- Auto-detect `local_address` from Home Assistant Supervisor (`/network/info`) when not explicitly configured, and log a warning if `0.0.0.0` would be advertised in SIP `Contact` / SDP `c=`.

## [0.1.2] - 2027-01-01

### Added
- Parse doorbell `User-Agent` headers (Dahua structured parsing + generic vendor/serial fallback) and expose device metadata in `/api/state` and `/api/ws`.
- Add Home Assistant Supervisor auto-discovery on doorbell registration.
