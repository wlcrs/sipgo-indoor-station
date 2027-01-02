# Doorbell Intercom Subview & Android Notification

Ready-to-paste Home Assistant **subview** YAML and Android notification automation designed to feel like a real indoor SIP station when you tap **Answer** on a ring notification.

Replace these placeholders with your own values:

- `camera.front_door_rtsp` — your existing 24/7 RTSP doorbell camera entity
- `notify.mobile_app_your_phone` — your HA Android app notify service
- `/dashboard-doorbell/intercom` — the path to your doorbell subview

> **Why a subview?** Marking the view `subview: true` hides the dashboard tab bar and gives you a clean full-width intercom screen with a single back arrow — ideal when launched directly from a ring notification.

## 1. Indoor SIP Station Subview (Lovelace YAML)

<p align="center">
  <img src="images/intercom-card.png" alt="Doorbell intercom subview with Talk and Hang up controls (video blurred for privacy)" width="420">
</p>

Design goals:
- **Live video first** — full-width RTSP stream with no technical status clutter above it.
- **Only show problems** — the connection warning stays hidden unless the doorbell actually goes offline.
- **Contextual, thumb-friendly controls** — shows **Answer & Talk / Reject** while ringing, **Talk / Hang up** during a call, and **Call doorbell** + last ring time when idle.
- **Optional unlock button** — uncomment the `lock` / `button` slot below if you have a smart lock or door strike.

Create a new view in your dashboard (YAML mode / **Raw configuration editor**):

```yaml
title: Front Door
path: intercom
subview: true
cards:
  # Only visible if the doorbell loses SIP registration (0 px when healthy)
  - type: conditional
    conditions:
      - condition: state
        entity: binary_sensor.doorbell_registered
        state: "off"
    card:
      type: markdown
      content: >
        **Doorbell offline** — SIP registration is down. Check power/network or
        the **Doorbell SIP** app logs.

  # Hero video feed — uses your always-on RTSP camera so you see the visitor
  # immediately without opening a competing WebRTC peer on camera.doorbell.
  - type: picture-entity
    entity: camera.front_door_rtsp
    camera_view: live
    show_name: false
    show_state: false

  # Ringing: big primary controls (1 tap auto-answers and opens Talk dialog)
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
          icon_height: 36px
          show_state: false
          tap_action:
            action: more-info
        - type: button
          entity: button.doorbell_reject
          name: Reject
          icon: mdi:phone-hangup
          icon_height: 36px
          show_state: false
          tap_action:
            action: perform-action
            perform_action: button.press
            target:
              entity_id: button.doorbell_reject

  # Active call: reopen Talk popup or hang up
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
          name: Talk
          icon: mdi:microphone
          icon_height: 36px
          show_state: false
          tap_action:
            action: more-info
        - type: button
          entity: button.doorbell_hang_up
          name: Hang up
          icon: mdi:phone-hangup
          icon_height: 36px
          show_state: false
          tap_action:
            action: perform-action
            perform_action: button.press
            target:
              entity_id: button.doorbell_hang_up

  # Idle: let users check when the last ring happened or dial out to the door
  - type: conditional
    conditions:
      - condition: state
        entity: binary_sensor.doorbell_ringing
        state: "off"
      - condition: state
        entity: binary_sensor.doorbell_in_call
        state: "off"
    card:
      type: horizontal-stack
      cards:
        - type: tile
          entity: event.doorbell
          name: Last activity
          vertical: false
        - type: button
          entity: button.doorbell_call
          name: Call doorbell
          icon: mdi:phone-outgoing
          icon_height: 28px
          show_state: false
          tap_action:
            action: perform-action
            perform_action: button.press
            target:
              entity_id: button.doorbell_call

  # Optional: door lock / strike / gate release button
  # - type: button
  #   entity: lock.front_door
  #   name: Unlock door
  #   icon: mdi:lock-open-outline
  #   icon_height: 28px
  #   show_state: true
  #   tap_action:
  #     action: perform-action
  #     perform_action: lock.unlock
  #     target:
  #       entity_id: lock.front_door
```

> **If you paste this inside an existing view** instead of creating a subview, wrap the `cards:` list inside a `type: vertical-stack` card.

## 2. High-Priority Android Ring Notification

Uses `ttl: 0` and `priority: high` so Android wakes up immediately before the doorbell's ring timeout expires, attaches a snapshot from your RTSP camera, and adds an **Answer** button that opens the intercom subview directly.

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
      title: Front Door
      message: Someone is at the front door
      data:
        tag: doorbell-ring
        ttl: 0
        priority: high
        channel: Doorbell
        importance: max
        image: /local/doorbell_latest.jpg
        clickAction: /dashboard-doorbell/intercom
        actions:
          - action: URI
            title: Answer
            uri: /dashboard-doorbell/intercom
          - action: DOORBELL_REJECT
            title: Reject
```

To make the **Reject** notification button work from the lockscreen, add a tiny companion automation:

```yaml
alias: Doorbell reject from notification
mode: single
triggers:
  - trigger: event
    event_type: mobile_app_notification_action
    event_data:
      action: DOORBELL_REJECT
actions:
  - action: button.press
    target:
      entity_id: button.doorbell_reject
```

## Notes

- Enable **Two-way audio** under *Settings → System → Labs* in Home Assistant Core **2026.11+**.
- Access Home Assistant over **HTTPS** (or `localhost`) for browser microphones; without HTTPS, use Companion App **2026.12.1+** (Android) or **2026.10.3+** (iOS).
- Keep `button.doorbell_answer` for automations or listen-only answering; **Answer & Talk** bypasses it because opening `camera.doorbell`'s `more-info` dialog auto-answers when ringing.
- Closing the `more-info` popup leaves the SIP call connected so you can reopen it with **Talk**, or end it with **Hang up**.
- For away-from-home WebRTC over 4G/5G, see [docs/coturn.md](coturn.md) or connect via WireGuard/Tailscale.
