# SIPGo Indoor Station

Answer your SIP video doorbell and talk back directly from **Home Assistant** — no wall monitor, no cloud service, and no Asterisk/PBX required.

**SIPGo Indoor Station** turns Home Assistant into a lightweight intercom ("indoor station") for SIP doorbells such as **Dahua VTO** and other outdoor stations that support **G.711 (PCMA/PCMU) audio** and **H.264 video**. Everything stays local on your network.

<p align="center">
  <img src="docs/images/intercom-card.png" alt="Doorbell intercom subview with Talk and Hang up controls (video blurred for privacy)" width="420">
</p>

It ships as two pieces inside this single repository:
1. **Home Assistant App** — receives SIP calls from your doorbell and bridges audio/video to your browser or phone.
2. **Home Assistant Integration (Marketplace)** — adds camera, ringing/call sensors, buttons, and doorbell events to Home Assistant.

---

## Before You Start

Make sure you have:

- **Home Assistant OS or Supervised** running **Core 2026.11+** (needed for native two-way audio).
- **Two-way audio enabled** in Home Assistant under *Settings → System → Labs*.
- A **SIP doorbell / outdoor station** that lets you point it at a custom SIP server (UDP port `5060`) with **PCMA or PCMU** audio (and optionally **H.264** video).
- **Microphone access:** browsers require **HTTPS** (or `localhost`). On the Home Assistant Companion App without HTTPS, use **Android 2026.12.1+** or **iOS 2026.10.3+**.
- *(Optional, for away-from-home calls over 4G/5G)*: a VPN like WireGuard/Tailscale, or a TURN server (see [docs/coturn.md](docs/coturn.md)).

---

## Installation & Setup

### Step 1: Install the App

1. In Home Assistant, go to **Settings → Apps → App Store**.
2. Click the **⋮** menu (top right) → **Repositories**.
3. Add this repository URL:
   ```text
   https://github.com/wlcrs/sipgo-indoor-station
   ```
4. Refresh, find **SIPGo Indoor Station**, and click **Install**.

### Step 2: Configure & Start the App

Open the **Configuration** tab of the **SIPGo Indoor Station** app:

- **SIP username:** Pick a username for your doorbell (for example, `8001`).
- **SIP password:** Choose a strong password (change it from the default!).
- **SIP realm:** Usually your Home Assistant IP address (for example, `192.168.1.125`) or `sip.local`.
- **Local LAN IP address:** Leave blank to auto-detect. Set it explicitly (e.g., `192.168.1.125`) if your server has multiple network interfaces or VLANs.
- **API bearer token:** Leave blank — Home Assistant generates one and shares it with the integration automatically.

Click **Save** and **Start** the app. You can leave the STUN/TURN settings at their defaults for home Wi-Fi use.

<p>
  <img src="docs/images/app-config.png" alt="SIPGo Indoor Station app Configuration tab" width="360">
</p>

### Step 3: Configure Your Doorbell

On your doorbell's own web interface, point its SIP settings at your Home Assistant host:

| Setting | Value |
|---|---|
| **SIP Server / IP** | Your Home Assistant host's LAN IP (e.g., `192.168.1.125`) |
| **Port** | `5060` |
| **Transport** | `UDP` |
| **Username** | Same as **SIP username** in the app (e.g., `8001`) |
| **Password** | Same as **SIP password** in the app |
| **Realm / Domain** | Same as **SIP realm** in the app |
| **Audio codec** | Enable `PCMA` (G.711A) and/or `PCMU` (G.711u) |
| **Video codec** | Enable `H.264` (optional, for video during the call) |
| **Destination / Room number to call** | Any extension (for example, `9901` or `100`) — this app accepts incoming calls regardless of the dialed room number |

#### Dahua VTO example
Menu names vary slightly by firmware, but on Web Service 2.0:
1. Open the VTO web UI and go to **Network → SIP Server**.
2. Leave the top **SIP Server → Enable** checkbox **unchecked** (you are connecting the VTO to Home Assistant, not running a server on the VTO).
3. Set **Server Type** to **`ThirdParty`**, **IP Address** to your Home Assistant host IP, **Port** to `5060`, **Username** to match the app, check the **Enable** box below Username, and set **Password** and **SIP Domain** (realm) to match the app.
4. Set video encoding to **H.264** and audio encoding to **G.711A (PCMA)** or **G.711u (PCMU)**.
5. Under **Call / Room Number** settings, make sure pressing the doorbell button calls a room/extension (e.g., `9901`).

![Dahua VTO Network SIP Server settings](docs/images/vto-sip-settings.png)

#### Verify the doorbell connected
Open the **Doorbell SIP** panel in your Home Assistant sidebar (or check the app logs). Once your doorbell registers, the status will switch to **Registered** — try pressing the doorbell button to verify it changes to **ringing**.

### Step 4: Install the Integration (Marketplace)

1. Open **Marketplace** in Home Assistant.
2. Click the **⋮** menu (top right) → **Custom repositories**.
3. Add `https://github.com/wlcrs/sipgo-indoor-station` with type **Integration**.
4. Install **SIPGo Indoor Station** and **restart Home Assistant**.

### Step 5: Add the Discovered Doorbell

1. Go to **Settings → Devices & Services**.
2. If your doorbell has already registered with the app, Home Assistant will show a discovered **SIPGo Indoor Station** card — click **Add**, give it a name (e.g., `Front Door`), and confirm.
   - The app URL and security token are filled in automatically.

<p>
  <img src="docs/images/discovery-card.png" alt="Auto-discovered SIPGo Indoor Station card in Home Assistant" width="420">
</p>

> **Don't see a discovered card yet?** Make sure the app is running and your doorbell shows **Registered** in the **Doorbell SIP** sidebar panel first — discovery fires once the doorbell registers.

---

## Using It in Home Assistant

Once set up, your device provides:

| Entity | Purpose |
|---|---|
| `camera.<name>` | Two-way audio + H.264 video stream during calls (**auto-answers** a ringing call when opened) |
| `binary_sensor.<name>_ringing` | Turns `on` while someone is ringing the doorbell |
| `binary_sensor.<name>_in_call` | Turns `on` while a call is active |
| `binary_sensor.<name>_registered` | *(Diagnostic)* `on` while your doorbell is registered with the app |
| `sensor.<name>_call_state` | Current call state (`idle`, `ringing`, `answered`, `rejected`, `cancelled`, `ended`, `failed`) |
| `sensor.<name>_audio_codec` | *(Diagnostic)* Negotiated audio codec (`PCMA` / `PCMU`) |
| `button.<name>_call` | Start an outbound call to the doorbell without someone ringing |
| `button.<name>_answer` | Answer a ringing call (useful for listen-only or automations) |
| `button.<name>_reject` | Reject a ringing call |
| `button.<name>_hang_up` | End an active call |
| `event.<name>` | Doorbell event entity (`ring`, `answered`, `rejected`, `cancelled`, `ended`, `failed`) |

For a ready-to-paste Lovelace intercom card and high-priority Android ring notification automation, see **[docs/dashboard-and-notifications.md](docs/dashboard-and-notifications.md)**.

<p>
  <img src="docs/images/device-entities.png" alt="SIPGo Indoor Station device page showing controls, sensors, events, and diagnostics" width="420">
</p>

> **Tip:** `camera.<name>` does not provide a 24/7 preview or still snapshots on its own — it only carries audio/video during a SIP call. Pair it with your doorbell's existing RTSP camera for instant live previews and notification snapshots.

---

## Answering Calls Away From Home (4G/5G)

On your home Wi-Fi, calls work out of the box. Over mobile data or restrictive guest/work networks, you have two options:

1. **Use a VPN (easiest):** Connect your phone via WireGuard or Tailscale.
2. **Run a TURN server:** Follow **[docs/coturn.md](docs/coturn.md)** for a hardened Docker Compose Coturn setup using short-lived `use-auth-secret` credentials.

---

## Troubleshooting

- **Doorbell never shows "Registered":**
  - Double-check the **Server IP**, port (`5060`), transport (`UDP`), **SIP username**, **SIP password**, and **SIP realm** match on both the doorbell and the app.
  - Set **Log level** to `debug` in the app configuration, restart, and check the app logs for incoming `REGISTER` messages.
  - Confirm no firewall or VLAN rule blocks UDP `5060` from the doorbell to Home Assistant.
- **Calls connect, but there is no audio (or one-way audio):**
  - Set **Local LAN IP address** explicitly to your Home Assistant host's LAN IP so the doorbell can reach it.
  - Make sure UDP ports `40000` (audio), `40001` (video), and `8556` (WebRTC) are not blocked between the doorbell, Home Assistant, and your phone/browser.
  - Ensure **G.711 (PCMA or PCMU)** is enabled on your doorbell (other codecs like Opus or G.722 are not supported).
- **No "Start talking" button or microphone is blocked:**
  - Verify **Two-way audio** is enabled under *Settings → System → Labs*.
  - Browsers block microphone access on plain HTTP — use **HTTPS** (or Companion App **2026.12.1+** on Android / **2026.10.3+** on iOS).
- **Can I use the app without the Marketplace integration?**
  - Yes — the built-in **Doorbell SIP** sidebar panel lets you test and answer calls directly, though you won't get Home Assistant entities, automations, or ring notifications.
- **Do I need to keep my existing RTSP camera?**
  - Yes, keep it for 24/7 preview, recording, and snapshots. Use this integration alongside it for ringing detection and two-way talk.

---

## Documentation

- [Dashboard card & Android notification](docs/dashboard-and-notifications.md)
- [Away-from-home WebRTC with Coturn](docs/coturn.md)
- [Architecture, API & developer guide](docs/architecture.md)
