# Changelog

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
