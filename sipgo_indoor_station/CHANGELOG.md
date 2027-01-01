# Changelog

## [0.1.3] - 2027-01-01

### Fixed
- Keep a single consistent SIP `To` tag across `180 Ringing`, `200 OK`, `486 Busy Here`, and outbound `BYE` dialogs (fixes doorbells continuing to ring and returning `481 Call/Transaction Does Not Exist` on hangup).

### Added
- Auto-detect `local_address` from Home Assistant Supervisor (`/network/info`) when not explicitly configured, and log a warning if `0.0.0.0` would be advertised in SIP `Contact` / SDP `c=`.

## [0.1.2] - 2027-01-01

### Added
- Parse doorbell `User-Agent` headers (Dahua structured parsing + generic vendor/serial fallback) and expose device metadata in `/api/state` and `/api/ws`.
- Add Home Assistant Supervisor auto-discovery on doorbell registration.
