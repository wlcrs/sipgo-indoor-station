# sipgo-indoor-station

Minimal pure-Go SIP doorbell server + WebRTC audio/video bridge and Home Assistant Core **2026.11+** custom integration in a single repository compatible with both **Home Assistant App Store** and **HACS**.

## Repository Layout

```text
sipgo-indoor-station/
├── repository.yaml                  # Home Assistant App Store metadata
├── hacs.json                        # HACS integration metadata
├── docs/
│   └── dashboard-and-notifications.md
├── custom_components/
│   └── sipgo_indoor_station/        # HACS custom integration (HA 2026.11+ native two-way audio)
└── sipgo_indoor_station/            # Pure-Go Home Assistant App (sipgo + pion/webrtc, zero CGo)
    ├── config.yaml
    ├── Dockerfile
    ├── go.mod
    ├── cmd/
    └── internal/
```

## Components

### 1. Home Assistant App (`sipgo_indoor_station/`)
- [`emiago/sipgo`](https://github.com/emiago/sipgo) — RFC 3261/3581/6026 SIP signaling (`REGISTER`, `OPTIONS`, `INVITE`, `ACK`, `BYE`, `CANCEL`)
- [`pion/webrtc/v4`](https://github.com/pion/webrtc) — browser WebRTC using native **G.711 PCMU/PCMA audio + H.264 video passthrough**
- Multi-arch `FROM scratch` Docker image — no `run.sh`, no `bash`/`jq`, no PyGObject, no GStreamer, no transcoding, zero CGo
- Native `/data/options.json` loading (env vars still override) with automatic HA defaults:
  - Registration persistence: `/data/sip_registrations.json`
  - Mapped RTP ports: `40000/udp` (audio) and `40001/udp` (H.264 video)
  - Fixed WebRTC ICE UDP port: `8556/udp`
  - Default STUN server: `stun:stun.l.google.com:19302`
  - Ingress sidebar panel (`panel_title: Doorbell SIP`) + built-in test website at `/` + `GET /healthz`

### 2. Custom Integration (`custom_components/sipgo_indoor_station/`)
- **Camera** (`camera.<name>`): native async WebRTC camera with dynamic `CameraEntityCapabilities(two_way_audio=True)` while ringing or in call (auto-answers on WebRTC open)
- **Binary sensors**: `Registered`, `Ringing`, `In call`
- **Sensors**: `Call state`, `Audio codec`
- **Buttons**: `Call`, `Answer`, `Reject`, `Hang up`
- **Events**: doorbell `EventEntity` + `sipgo_indoor_station_event` on the HA event bus

## Dashboard Card & Notifications

See [docs/dashboard-and-notifications.md](docs/dashboard-and-notifications.md) for the ready-to-paste Lovelace intercom card YAML and high-priority Android ring notification automation.

## Away-from-Home WebRTC (Coturn)

See [docs/coturn.md](docs/coturn.md) for a hardened Docker Compose Coturn setup and how to configure `sipgo-indoor-station` to use it.

## Requirements

- Home Assistant Core **2026.11+** with **Two-way audio** enabled under *Settings → System → Labs*
- For talking from the HA Android app without HTTPS: companion app **2026.12.1+** (iOS: **2026.10.3+**)
- For away-from-home WebRTC over 4G/5G: configure a TURN server (`webrtc_turn_servers`) in the app options or use WireGuard/Tailscale

## Standalone Development

```bash
cd sipgo_indoor_station
go vet ./...
go test -v ./...
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" ./cmd/sipgo-indoor-station

SIP_USERNAME=8001 \
SIP_PASSWORD=change-me \
SIP_REALM=192.168.1.125 \
LOCAL_ADDRESS=192.168.1.125 \
LOG_LEVEL=debug \
./sipgo-indoor-station
```
