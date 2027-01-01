# Doorbell Dashboard Card & Android Notification

Ready-to-paste Lovelace YAML and automation for using `sipgo-indoor-station-integration` with your existing RTSP security camera.

Replace these placeholders with your own values:

- `camera.front_door_rtsp` — your existing 24/7 RTSP doorbell camera entity
- `notify.mobile_app_your_phone` — your HA Android app notify service
- `/dashboard-doorbell/0` — the path to your doorbell dashboard view

## 1. Doorbell Intercom Card (Lovelace YAML)

Shows your existing RTSP camera for instant live preview *before* answering, then switches to `camera.doorbell` (native HA 2026.11+ two-way WebRTC audio + SIP H.264 video) once answered.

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

  # Pre-answer preview: always-on RTSP camera (idle or ringing)
  - type: conditional
    conditions:
      - condition: state
        entity: binary_sensor.doorbell_in_call
        state: "off"
    card:
      type: picture-entity
      entity: camera.front_door_rtsp
      name: Front Door (Preview)
      camera_view: live
      show_state: false

  # Active call: native WebRTC two-way audio + SIP H.264 video
  - type: conditional
    conditions:
      - condition: state
        entity: binary_sensor.doorbell_in_call
        state: "on"
    card:
      type: picture-entity
      entity: camera.doorbell
      name: Front Door (Live Call)
      camera_view: live
      show_state: false

  # Ringing actions
  - type: conditional
    conditions:
      - condition: state
        entity: binary_sensor.doorbell_ringing
        state: "on"
    card:
      type: horizontal-stack
      cards:
        - type: button
          entity: button.doorbell_answer
          name: Answer
          icon: mdi:phone
          tap_action:
            action: perform-action
            perform_action: button.press
            target:
              entity_id: button.doorbell_answer
        - type: button
          entity: button.doorbell_reject
          name: Reject
          icon: mdi:phone-hangup
          tap_action:
            action: perform-action
            perform_action: button.press
            target:
              entity_id: button.doorbell_reject

  # Active call action
  - type: conditional
    conditions:
      - condition: state
        entity: binary_sensor.doorbell_in_call
        state: "on"
    card:
      type: button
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
- For away-from-home WebRTC over 4G/5G, STUN alone may fail behind carrier-grade/symmetric NAT; configure a TURN server (`webrtc_turn_servers`) in `sipgo-indoor-station` or connect via WireGuard/Tailscale.
