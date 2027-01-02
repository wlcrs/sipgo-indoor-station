# Secure Coturn Setup (Docker Compose)

For away-from-home WebRTC calls over 4G/5G or restrictive corporate/guest Wi-Fi, STUN alone is often not enough behind symmetric or carrier-grade NAT. Running your own [Coturn](https://github.com/coturn/coturn) TURN relay lets both Home Assistant clients and the `sipgo-indoor-station` bridge exchange audio and H.264 video reliably.

> **Recommended:** `sipgo-indoor-station` supports Coturn's **ephemeral `use-auth-secret` credentials** (TURN REST API, HMAC-SHA1). Each WebRTC session receives a short-lived username/password that expires automatically, so your secret is never sent to browsers or mobile clients. Static credentials (`webrtc_turn_username` / `webrtc_turn_password`) are still supported as a fallback for managed TURN providers.

---

## 1. Prerequisites & Firewall Ports

1. A DNS record pointing to your Coturn server's public IP (for example, `turn.example.com`).
2. A valid TLS certificate and private key for that hostname (for example, from Let's Encrypt via Certbot or Caddy). Self-signed certificates will be rejected by browsers and the Home Assistant Companion App.
3. Open / forward these ports to the Coturn host:

| Port | Protocol | Purpose |
|---|---|---|
| `3478` | UDP & TCP | STUN / TURN (plain) |
| `5349` | TCP | TURNS (TURN over TLS) — recommended for restrictive networks |
| `49160–49200` | UDP | Relayed media port range (adjust to match `min-port` / `max-port`) |

> **Tip:** Keeping the relay range modest (e.g., `49160–49200`, 41 ports) reduces firewall exposure while still being plenty for a home doorbell bridge. If you share the Coturn server with other apps (Matrix, Nextcloud, etc.), widen the range as needed.

---

## 2. Generate Shared Secret

Generate a strong random secret (do not reuse your SIP or Home Assistant password):

```bash
openssl rand -hex 32
```

---

## 3. Directory Layout

Create a dedicated directory (for example, `/opt/coturn`):

```text
/opt/coturn/
├── docker-compose.yml
└── turnserver.conf
```

---

## 4. `turnserver.conf` (Hardened)

Create `/opt/coturn/turnserver.conf` and replace the placeholders:

```ini
# Network & ports
listening-port=3478
tls-listening-port=5349
min-port=49160
max-port=49200

# Replace with your public IPv4 address.
# If Coturn runs behind NAT (e.g., home router port-forwarding), use:
#   external-ip=YOUR_PUBLIC_IP/YOUR_LAN_IP
external-ip=YOUR_PUBLIC_IP

# Recommended on VPS/multi-interface hosts to avoid binding Docker bridge IPs:
# listening-ip=YOUR_PUBLIC_IP
# relay-ip=YOUR_PUBLIC_IP

# TLS (required for turns:// on port 5349; TLS 1.0/1.1 are disabled by default)
cert=/etc/coturn/certs/fullchain.pem
pkey=/etc/coturn/certs/privkey.pem
cipher-list="ECDHE-ECDSA-AES128-GCM-SHA256:ECDHE-RSA-AES128-GCM-SHA256:ECDHE-ECDSA-AES256-GCM-SHA384:ECDHE-RSA-AES256-GCM-SHA384:ECDHE-ECDSA-CHACHA20-POLY1305:ECDHE-RSA-CHACHA20-POLY1305"

# Authentication (ephemeral HMAC-SHA1 credentials matching webrtc_turn_secret)
realm=turn.example.com
use-auth-secret
static-auth-secret=REPLACE_WITH_STRONG_RANDOM_SECRET
stale-nonce=600
fingerprint

# Disable unnecessary / risky features
# (CLI and loopback peers are already disabled by default in Coturn 4.18+.)
no-multicast-peers
no-tcp-relay

# Prevent SSRF / pivoting into internal networks
denied-peer-ip=0.0.0.0-0.255.255.255
denied-peer-ip=10.0.0.0-10.255.255.255
denied-peer-ip=100.64.0.0-100.127.255.255
denied-peer-ip=127.0.0.0-127.255.255.255
denied-peer-ip=169.254.0.0-169.254.255.255
denied-peer-ip=172.16.0.0-172.31.255.255
denied-peer-ip=192.0.0.0-192.0.0.255
denied-peer-ip=192.0.2.0-192.0.2.255
denied-peer-ip=192.168.0.0-192.168.255.255
denied-peer-ip=198.18.0.0-198.19.255.255
denied-peer-ip=198.51.100.0-198.51.100.255
denied-peer-ip=203.0.113.0-203.0.113.255
denied-peer-ip=240.0.0.0-255.255.255.255
denied-peer-ip=::1
denied-peer-ip=64:ff9b::-64:ff9b::ffff:ffff
denied-peer-ip=::ffff:0.0.0.0-::ffff:255.255.255.255
denied-peer-ip=fc00::-fdff:ffff:ffff:ffff:ffff:ffff:ffff:ffff
denied-peer-ip=fe80::-febf:ffff:ffff:ffff:ffff:ffff:ffff:ffff

# Same-LAN exception (optional):
# Coturn evaluates allowed-peer-ip BEFORE denied-peer-ip.
# If Coturn runs on your home LAN and needs to relay to the Home Assistant
# host's private IP (e.g., 192.168.1.125), uncomment and set that single IP:
# allowed-peer-ip=192.168.1.125

# Abuse / bandwidth limits
user-quota=12
total-quota=100
max-bps=3000000

# Logging, PID file & privacy
pidfile=/tmp/turnserver.pid
log-file=stdout
no-software-attribute
```

Restrict permissions on the config file since it contains your TURN password (match the UID/GID used by your `coturn/coturn` image, e.g., `65534` for `nobody`):

```bash
chmod 600 /opt/coturn/turnserver.conf
# Check container UID if needed: docker run --rm --entrypoint id coturn/coturn:4.6.3
chown 65534:65534 /opt/coturn/turnserver.conf
```

---

## 5. `docker-compose.yml`

Create `/opt/coturn/docker-compose.yml`:

```yaml
services:
  coturn:
    # Pin a specific release tag (e.g., 4.19.2) instead of :latest in production
    image: coturn/coturn:4.19.2
    container_name: coturn
    restart: unless-stopped
    network_mode: host
    read_only: true
    security_opt:
      - no-new-privileges:true
    cap_drop:
      - ALL
    cap_add:
      # Required even on ports > 1024 because /usr/bin/turnserver in the
      # official image carries the cap_net_bind_service file capability.
      - NET_BIND_SERVICE
    tmpfs:
      - /var/lib/coturn:rw,noexec,nosuid,size=16m
      - /tmp:rw,noexec,nosuid,size=16m
    volumes:
      - ./turnserver.conf:/etc/coturn/turnserver.conf:ro
      - ./certs:/etc/coturn/certs:ro
    command: ["-c", "/etc/coturn/turnserver.conf"]
```

Notes:
- **`network_mode: host`** avoids publishing a wide UDP port range through Docker's userland proxy and dramatically reduces memory and conntrack overhead.
- **Certificate mount:** Mounting `./certs:/etc/coturn/certs:ro` avoids Docker auto-creating empty directories if a certificate file does not exist yet on first startup.

### Automatic TLS Certificate Renewal (Let's Encrypt)

Because `cap_drop: [ALL]` drops `CAP_DAC_READ_SEARCH`, the `coturn` container user (`nobody`, UID/GID `65534`) must be able to read `fullchain.pem` and `privkey.pem` directly (not root-only Let's Encrypt symlinks). Create a Certbot deploy hook at `/etc/letsencrypt/renewal-hooks/deploy/coturn.sh`:

```bash
#!/usr/bin/env bash
set -euo pipefail

DOMAIN="turn.example.com"
DEST="/opt/coturn/certs"

mkdir -p "${DEST}"
install -o 65534 -g 65534 -m 0644 "/etc/letsencrypt/live/${DOMAIN}/fullchain.pem" "${DEST}/fullchain.pem"
install -o 65534 -g 65534 -m 0600 "/etc/letsencrypt/live/${DOMAIN}/privkey.pem" "${DEST}/privkey.pem"
chown 65534:65534 "${DEST}"

# Reload TLS certs without dropping active calls if supported by your build;
# otherwise restart the container during low traffic.
docker kill --signal=SIGUSR2 coturn 2>/dev/null || docker compose -f /opt/coturn/docker-compose.yml restart coturn
```

Make it executable and run it once to populate `/opt/coturn/certs/` before starting Coturn:

```bash
chmod +x /etc/letsencrypt/renewal-hooks/deploy/coturn.sh
/etc/letsencrypt/renewal-hooks/deploy/coturn.sh
```

Then start Coturn:

```bash
cd /opt/coturn
docker compose up -d
docker compose logs -f coturn
```

> **Note on `no-tcp-relay`:** WebRTC media uses UDP between peers and relays. Keeping `no-tcp-relay` enabled prevents clients from using your TURN server as a generic TCP proxy, while still allowing clients to *connect* to Coturn over TCP (`turn:...:3478?transport=tcp`) or TLS (`turns:...:5349?transport=tcp`).

---

## 6. Configure `sipgo-indoor-station`

### Option A: Home Assistant App Options

In Home Assistant, open **Settings → Apps → SIPGo Indoor Station → Configuration** (or edit the YAML view) and set:

```yaml
webrtc_stun_servers: "stun:turn.example.com:3478"
webrtc_turn_servers: "turn:turn.example.com:3478?transport=udp,turn:turn.example.com:3478?transport=tcp,turns:turn.example.com:5349?transport=tcp"
webrtc_turn_secret: "REPLACE_WITH_STRONG_RANDOM_SECRET"
webrtc_turn_credential_ttl: 3600
webrtc_turn_username: ""
webrtc_turn_password: ""
webrtc_ice_transport_policy: all
```

Restart the app after saving. The custom integration fetches ephemeral credentials from `GET /webrtc/config` and automatically refreshes them before `expiresAt`.

### Option B: Standalone Environment Variables

If running the binary directly outside Home Assistant:

```bash
WEBRTC_STUN_SERVERS="stun:turn.example.com:3478" \
WEBRTC_TURN_SERVERS="turn:turn.example.com:3478?transport=udp,turn:turn.example.com:3478?transport=tcp,turns:turn.example.com:5349?transport=tcp" \
WEBRTC_TURN_SECRET="REPLACE_WITH_STRONG_RANDOM_SECRET" \
WEBRTC_TURN_CREDENTIAL_TTL="3600" \
WEBRTC_ICE_TRANSPORT_POLICY="all" \
./sipgo-indoor-station
```

### Fallback: Managed TURN Providers (Static Credentials)

If you use a hosted TURN provider that gives you a fixed username and password instead of a Coturn shared secret, leave `webrtc_turn_secret` empty and fill in `webrtc_turn_username` and `webrtc_turn_password` instead. (When `webrtc_turn_secret` is set, it takes precedence over static credentials.)

> **Caveat on `webrtc_ice_transport_policy`:** Setting `relay` forces the Go bridge's Pion WebRTC peer connection to use relay candidates only (great for testing TURN). However, Home Assistant's `webrtc_models.RTCConfiguration` currently forwards only `iceServers`—not `iceTransportPolicy`—to HA's browser/mobile WebRTC frontend. Leave it on `all` for normal operation.

---

## 7. Verify & Troubleshoot

1. **Test TURN allocation from outside your LAN** (for example, using `turnutils_uclient` or the [Trickle ICE](https://webrtc.github.io/samples/src/content/peerconnection/trickle-ice/) page):
   - Fetch temporary credentials from `GET /webrtc/config` (or generate a test pair with `openssl`), then add `turns:turn.example.com:5349?transport=tcp` with the returned `username` and `credential`.
   - Click **Gather candidates** and confirm you receive a **`relay`** candidate.
2. **Test a real doorbell call on 4G/5G:**
   - Temporarily set `webrtc_ice_transport_policy: relay` in `sipgo-indoor-station` and restart the app.
   - Turn off Wi-Fi on your phone, ring the doorbell, and verify two-way audio + video work.
   - Set `webrtc_ice_transport_policy: all` back afterward so LAN calls take the direct low-latency path.
3. **Common issues:**
   - **No relay traffic when Coturn is on the same LAN:** Add `allowed-peer-ip=<HA_HOST_LAN_IP>` in `turnserver.conf` (remember `allowed-peer-ip` takes precedence over `denied-peer-ip`).
   - **Calls connect briefly then drop / one-way audio:** Check `external-ip` (use `PUBLIC_IP/LAN_IP` behind NAT) and verify UDP ports `49160–49200` are forwarded on your router/firewall.
   - **TLS handshake failures on `5349`:** Confirm `turn.example.com` matches the certificate CN/SAN, the certificate is not expired, and the container user can read both PEM files.
   - **App didn't pick up new TURN credentials:** Restart the `sipgo-indoor-station` app after changing options; check `docker compose logs coturn` for `401 Unauthorized` or `403 Forbidden` messages.
