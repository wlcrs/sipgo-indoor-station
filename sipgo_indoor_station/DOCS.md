# SIPGo Indoor Station

Pure-Go SIP doorbell server and WebRTC audio/video bridge (`PCMU`/`PCMA` audio + `H.264` video passthrough) for Home Assistant.

## Quick Start

1. Set a unique **SIP username** and **SIP password** in the **Configuration** tab (and optionally set **Local LAN IP address** if auto-detection picks the wrong interface).
2. Configure your door station (for example, Dahua VTO) to register via **UDP port 5060** to your Home Assistant host IP using the same username, password, and realm.
3. Start this app. Once the door station registers, Home Assistant automatically discovers the app and prompts you to add the **SIPGo Indoor Station** integration (the API bearer token is generated and shared automatically).

## Configuration Guide

### SIP Settings
- **Local LAN IP address:** Leave blank to auto-detect from Supervisor. Set it explicitly (e.g., `192.168.1.125`) if your host has multiple VLANs/NICs.
- **SIP username / SIP password:** Must match the credentials configured on your door station.
- **SIP realm:** Usually your HA host IP or `sip.local`.

### WebRTC & Away-from-Home Calls (STUN/TURN)
- On your **home LAN**, default STUN (`stun:stun.l.google.com:19302`) and port `8556/udp` are usually sufficient.
- Over **4G/5G or strict NAT**, configure a TURN server (such as [Coturn](https://github.com/coturn/coturn)):
  - **Recommended (`use-auth-secret`):** Set **TURN servers** and **TURN shared secret** (matching Coturn's `static-auth-secret`). The app generates short-lived HMAC-SHA1 credentials expiring after **TURN credential lifetime** seconds (default `3600`), and the integration refreshes them automatically before expiry.
  - **Fallback (static credentials):** Leave **TURN shared secret** blank and fill in **Static TURN username** / **Static TURN password** for managed TURN providers that issue fixed credentials.
  - **Testing TURN:** Temporarily switch **WebRTC ICE transport policy** to `relay`, restart the app, and place a test call on mobile data. Switch back to `all` afterward for direct low-latency LAN media.
- See [`docs/coturn.md`](https://github.com/wlcrs/sipgo-indoor-station/blob/main/docs/coturn.md) for a hardened Docker Compose Coturn setup guide.

### Security & API Token
- When running inside Home Assistant, leaving **API bearer token** blank automatically generates and persists a random 256-bit token in `/data/api_token`. It is sent to the integration via Supervisor discovery, and the built-in Ingress sidebar panel works automatically without entering a token.

### Troubleshooting
- Set **Log level** to `debug` and restart the app to inspect SIP `REGISTER` / `INVITE` messages, RTP ports, and WebRTC ICE negotiation.
- If the door station registers successfully but you get **one-way or no audio**, check that **Local LAN IP address** is reachable from the door station and that UDP ports `40000`, `40001`, and `8556` are not blocked by a firewall.
