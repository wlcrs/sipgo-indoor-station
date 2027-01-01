# Doorbell Dashboard Card & Android Notification

Ready-to-paste Lovelace YAML and automation for using `sipgo-indoor-station-integration` with your existing RTSP security camera.

Replace these placeholders with your own values:

- `camera.front_door_rtsp` — your existing 24/7 RTSP doorbell camera entity
- `notify.mobile_app_your_phone` — your HA Android app notify service
- `/dashboard-doorbell/0` — the path to your doorbell dashboard view

## 1. Doorbell Intercom Card (Lovelace YAML)

Keeps your existing RTSP camera inline for instant preview before, during, and after a call — without opening a competing receive-only WebRTC stream on `camera.doorbell`. Because Home Assistant 2026.11+'s native **Start talking** button lives in the camera's `more-info` dialog, **Answer & Talk** opens `camera.doorbell`'s `more-info` popup directly (which automatically answers a ringing SIP call and starts a single WebRTC two-way audio + H.264 video session).

```yaml
type: vertical-stack
cards:
  # Compact status row
  - type: entities
    show_header_toggle: false
    entities:
      - entity: binary_sensor.doorbell_registered
        name: SIP Registered
      - entity: sensor.doorbell_call_state
        name: Call State
      - entity: sensor.doorbell_audio_codec
        name: Codec

  # Always-on RTSP preview — avoids swapping streams and never opens a
  # competing recvonly WebRTC peer on camera.doorbell.
  - type: picture-entity
    entity: camera.front_door_rtsp
    name: Front Door
    camera_view: live
    show_state: false

  # Ringing: 1 tap opens camera.doorbell more-info (auto-answers the SIP call)
  - type: conditional
    conditions:
      - condition: state
        entity: binary_sensor.doorbell_ringing
        state: "on"
    card:
      type: horizontal-stack
      cards:
        - type: button
          entity: camera.doorbell
          name: Answer & Talk
          icon: mdi:phone
          tap_action:
            action: more-info
        - type: button
          entity: button.doorbell_reject
          name: Reject
          icon: mdi:phone-hangup
          tap_action:
            action: perform-action
            perform_action: button.press
            target:
              entity_id: button.doorbell_reject

  # Active call: reopen popup to talk, or hang up
  - type: conditional
    conditions:
      - condition: state
        entity: binary_sensor.doorbell_in_call
        state: "on"
    card:
      type: horizontal-stack
      cards:
        - type: button
          entity: camera.doorbell
          name: Open Call / Talk
          icon: mdi:microphone
          tap_action:
            action: more-info
        - type: button
          entity: button.doorbell_hang_up
          name: Hang up
          icon: mdi:phone-hangup
          tap_action:
            action: perform-action
            perform_action: button.press
            target:
              entity_id: button.doorbell_hang_up
```

## 2. Away-from-Home Android Notification Automation

Uses `ttl: 0` and `priority: high` so Android wakes up immediately before the doorbell's ring timeout expires, attaches a snapshot from your existing RTSP camera, and opens your doorbell view when tapped.

```yaml
alias: Doorbell ring notification
mode: single
triggers:
  - trigger: state
    entity_id: binary_sensor.doorbell_ringing
    to: "on"
actions:
  - action: camera.snapshot
    target:
      entity_id: camera.front_door_rtsp
    data:
      filename: /config/www/doorbell_latest.jpg
  - action: notify.mobile_app_your_phone
    data:
      title: Doorbell
      message: Someone is at the front door
      data:
        ttl: 0
        priority: high
        channel: Doorbell
        importance: max
        image: /local/doorbell_latest.jpg
        clickAction: /dashboard-doorbell/0
```

## Notes

- Enable **Two-way audio** under *Settings → System → Labs* in Home Assistant Core **2026.11+**.
- Access Home Assistant over **HTTPS** (or `localhost`) — browsers and the Companion App block microphone access on plain HTTP.
- Keep `button.doorbell_answer` for automations or listen-only answering; **Answer & Talk** bypasses it because opening `camera.doorbell`'s `more-info` dialog auto-answers when ringing.
- Closing the `more-info` popup leaves the SIP call connected so you can reopen it with **Open Call / Talk**, or end it with **Hang up**.
- For away-from-home WebRTC over 4G/5G, STUN alone may fail behind carrier-grade/symmetric NAT; configure a TURN server (`webrtc_turn_servers`) in `sipgo-indoor-station` or connect via WireGuard/Tailscale.
