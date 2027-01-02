# Architecture & Developer Guide

Technical overview, repository layout, API endpoints, and standalone development instructions for `sipgo-indoor-station`.

## Repository Layout

```text
sipgo-indoor-station/
├── repository.yaml                  # Home Assistant App Store metadata
├── hacs.json                        # Marketplace integration metadata
├── pyproject.toml                   # Python test, ruff, and ty configuration
├── prek.toml                        # Pre-commit hook configuration (ruff + ty)
├── docs/
│   ├── architecture.md              # This guide
│   ├── coturn.md                    # Hardened Docker Compose Coturn setup
│   └── dashboard-and-notifications.md
├── custom_components/
│   └── sipgo_indoor_station/        # Marketplace custom integration (HA 2026.11+)
└── sipgo_indoor_station/            # Pure-Go Home Assistant App (zero CGo)
    ├── config.yaml                  # Supervisor app manifest & options schema
    ├── translations/en.yaml         # App configuration UI labels & descriptions
    ├── DOCS.md                      # In-app Documentation tab
    ├── Dockerfile                   # Multi-arch FROM scratch build
    ├── go.mod
    ├── cmd/sipgo-indoor-station/
    └── internal/
```

## Components

### 1. Home Assistant App (`sipgo_indoor_station/`)
- [`emiago/sipgo`](https://github.com/emiago/sipgo) — RFC 3261/3581/6026 SIP signaling (`REGISTER`, `OPTIONS`, `INVITE`, `ACK`, `BYE`, `CANCEL`) using `DialogUA` / `DialogServerSession`.
- [`pion/webrtc/v4`](https://github.com/pion/webrtc) — browser/app WebRTC using native **G.711 PCMU/PCMA audio + H.264 video passthrough** (no transcoding, zero CGo).
- Multi-arch `FROM scratch` Docker image — no `run.sh`, no `bash`/`jq`, no PyGObject, no GStreamer.
- Loads `/data/options.json` automatically in Home Assistant app mode; environment variables override any option.
- Persistence & defaults inside Home Assistant:
  - Registration store: `/data/sip_registrations.json`
  - Auto-generated API bearer token: `/data/api_token`
  - Mapped UDP ports: `5060` (SIP), `40000` (audio RTP), `40001` (H.264 video RTP), `8556` (WebRTC ICE mux)
  - Default STUN server: `stun:stun.l.google.com:19302`
  - Ingress sidebar panel (`panel_title: Doorbell SIP`), test UI at `/`, and unauthenticated healthcheck at `GET /healthz`.

### 2. HTTP / WebSocket API & Auth

All `/api/*` and `/webrtc/*` endpoints (except `GET /healthz`, `/`, and `/client.js`) enforce bearer token authentication when `LISTEN_ADDRESS` is not loopback:
- **Loopback (`127.0.0.1`, `::1`, `localhost`):** no token required unless `API_TOKEN` is set.
- **Home Assistant app mode:** generates and persists a random 256-bit token at `/data/api_token` and shares it automatically via Supervisor discovery (`POST /discovery`). Requests from the Supervisor Ingress proxy (`172.30.32.2` with `X-Ingress-Path`) are allowed without a token.
- **Standalone non-loopback:** `API_TOKEN` is required at startup.
- WebSocket `CheckOrigin` accepts empty `Origin` (non-browser clients such as HA Core), same-origin requests, and verified Ingress `X-Forwarded-Host`.

Endpoints:
- `GET /healthz` — liveness check (`{"ok": true}`)
- `GET /api/state` — current registration, doorbell metadata, and call state
- `POST /api/call`, `POST /api/answer`, `POST /api/reject`, `POST /api/hangup` — call control
- `GET /api/ws` — real-time state updates and call lifecycle events
- `GET /webrtc/config` — STUN/TURN `iceServers`, `iceTransportPolicy`, and optional `expiresAt` (when using `webrtc_turn_secret` / `use-auth-secret` ephemeral HMAC-SHA1 credentials)
- `GET /webrtc/ws` — WebRTC SDP offer/answer and trickle ICE signaling

### 3. Custom Integration (`custom_components/sipgo_indoor_station/`)
- **Camera** (`camera.<name>`): native async WebRTC camera declaring `CameraEntityCapabilities(two_way_audio=True)` (auto-answers a ringing call when opened). Overrides `_async_get_webrtc_client_configuration()` to pass app-configured STUN/TURN servers.
- **Binary sensors**: `Registered` (diagnostic), `Ringing`, `In call`.
- **Sensors**: `Call state` (`ENUM`), `Audio codec` (diagnostic).
- **Buttons**: `Call`, `Answer`, `Reject`, `Hang up` (state-aware availability, translated `HomeAssistantError` exceptions).
- **Event**: doorbell `EventEntity` (`event.<name>`, mapping `incoming_call` → `ring`) plus `sipgo_indoor_station_event` on the HA event bus.
- **Coordinator**: WebSocket push via `/api/ws` with exponential backoff, disconnect availability updates, non-blocking `/webrtc/config` refresh, and proactive refresh before ephemeral TURN credentials expire.
- **Config flow**: Supervisor auto-discovery, manual setup, and `reconfigure` flow (using `probatio` schemas and optional `api_token`).
- **Diagnostics**: redacted config entry diagnostics (`api_token` and `device_serial_number`).

## Standalone Development

### Go App

```bash
cd sipgo_indoor_station
go vet ./...
go test -race -v ./...
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o sipgo-indoor-station ./cmd/sipgo-indoor-station

# Loopback (no API_TOKEN required)
LISTEN_ADDRESS=127.0.0.1 \
LOCAL_ADDRESS=192.168.1.125 \
SIP_USERNAME=8001 \
SIP_PASSWORD=change-me \
SIP_REALM=192.168.1.125 \
LOG_LEVEL=debug \
./sipgo-indoor-station

# Non-loopback (API_TOKEN required)
API_TOKEN=$(openssl rand -hex 32) \
LOCAL_ADDRESS=192.168.1.125 \
SIP_USERNAME=8001 \
SIP_PASSWORD=change-me \
SIP_REALM=192.168.1.125 \
LOG_LEVEL=debug \
./sipgo-indoor-station
```

### Python Integration Tests & Linters

```bash
# Install test and dev dependencies
uv sync --locked --group dev --group test

# Install git pre-commit hooks (ruff check, ruff format, ty check)
uv run --no-sync prek install --hook-command "uv run --no-sync prek"

# Run all hooks manually
uv run --no-sync prek run --all-files

# Run unit + full Go-backed Home Assistant E2E tests
SIPGO_BINARY=$PWD/sipgo_indoor_station/sipgo-indoor-station uv run --no-sync pytest -v
```
