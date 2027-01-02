"""Unit tests for coordinator, entities, camera WebRTC, unload, and diagnostics."""

from __future__ import annotations

import asyncio
from collections.abc import Mapping
from typing import Any, cast
from unittest.mock import AsyncMock, MagicMock, patch

import aiohttp
import pytest
from aiohttp import WSMsgType
from custom_components.sipgo_indoor_station import async_unload_entry
from custom_components.sipgo_indoor_station.api import SipGoApiError, SipGoClient
from custom_components.sipgo_indoor_station.camera import SipGoDoorbellCamera, _WebRTCSession
from custom_components.sipgo_indoor_station.const import CONF_API_TOKEN, DOMAIN
from custom_components.sipgo_indoor_station.coordinator import (
    SipGoCoordinator,
    _configuration_url_from_source,
    extract_device_metadata,
)
from custom_components.sipgo_indoor_station.diagnostics import async_get_config_entry_diagnostics
from homeassistant.components.camera import WebRTCError
from homeassistant.components.sensor import SensorDeviceClass
from homeassistant.const import CONF_NAME, CONF_URL, EntityCategory
from homeassistant.core import HomeAssistant
from homeassistant.exceptions import HomeAssistantError
from homeassistant.helpers import entity_registry as er
from homeassistant.helpers import issue_registry as ir
from pytest_homeassistant.common import MockConfigEntry


def test_configuration_url_and_metadata_cache_key() -> None:
    cases = {
        "127.0.0.1:5060": "http://127.0.0.1",
        "127.0.0.1": "http://127.0.0.1",
        "fe80::1": "http://[fe80::1]",
        "[fe80::1]:5060": "http://[fe80::1]",
        "doorbell.local:5060": "http://doorbell.local",
        "": None,
        "   ": None,
        None: None,
    }
    for raw, expected in cases.items():
        assert _configuration_url_from_source(raw) == expected

    meta1 = extract_device_metadata({"version": "0.1.6"})
    meta2 = extract_device_metadata({"version": "0.1.7"})
    assert meta1["sw_version"] == "0.1.6"
    assert meta2["sw_version"] == "0.1.7"
    assert tuple(meta1.values()) != tuple(meta2.values())


async def test_unload_keeps_push_running_when_platform_unload_fails(hass: HomeAssistant) -> None:
    entry = MockConfigEntry(
        domain=DOMAIN,
        title="Doorbell",
        data={CONF_URL: "http://127.0.0.1:8080", CONF_NAME: "Doorbell"},
    )
    entry.add_to_hass(hass)
    client = SipGoClient(hass, "http://127.0.0.1:8080")
    coordinator = SipGoCoordinator(hass, entry, client, "Doorbell")
    coordinator.async_stop_push = AsyncMock()  # type: ignore[method-assign]
    entry.runtime_data = MagicMock(client=client, coordinator=coordinator)

    with patch.object(hass.config_entries, "async_unload_platforms", return_value=False):
        assert await async_unload_entry(hass, entry) is False
    coordinator.async_stop_push.assert_not_awaited()

    with patch.object(hass.config_entries, "async_unload_platforms", return_value=True):
        assert await async_unload_entry(hass, entry) is True
    coordinator.async_stop_push.assert_awaited_once()


async def test_coordinator_ice_config_and_malformed_ws_and_event(hass: HomeAssistant) -> None:
    entry = MockConfigEntry(
        domain=DOMAIN,
        title="Doorbell",
        data={CONF_URL: "http://127.0.0.1:8080", CONF_NAME: "Doorbell", CONF_API_TOKEN: "secret"},
    )
    entry.add_to_hass(hass)
    client = SipGoClient(hass, "http://127.0.0.1:8080", "secret")
    client.async_get_webrtc_config = AsyncMock(  # type: ignore[method-assign]
        return_value={
            "iceServers": [
                {"urls": "stun:stun.example.com:3478"},
                {"urls": ["turn:turn.example.com:3478"], "username": "u", "credential": "p"},
                {"urls": ""},
            ]
        }
    )
    coordinator = SipGoCoordinator(hass, entry, client, "Doorbell")
    await coordinator.async_refresh_webrtc_config()
    assert len(coordinator.ice_servers) == 2
    assert coordinator.ice_servers[1].username == "u"
    assert coordinator._ice_servers_refresh_at is None

    # Ephemeral expiresAt schedules proactive refresh before expiry.
    client.async_get_webrtc_config = AsyncMock(  # type: ignore[method-assign]
        return_value={
            "iceServers": [{"urls": "turns:turn.example.com:5349", "username": "e", "credential": "c"}],
            "expiresAt": 4102444800,
        }
    )
    await coordinator.async_refresh_webrtc_config()
    assert coordinator._ice_servers_refresh_at is not None
    assert coordinator._ice_servers_refresh_at < 4102444800

    # Diagnostics redacts token and serial number.
    coordinator.data = {"device_serial_number": "SN123", "call_state": "idle"}
    entry.runtime_data = MagicMock(client=client, coordinator=coordinator)
    diag = await async_get_config_entry_diagnostics(hass, entry)
    assert diag["entry_data"][CONF_API_TOKEN] == "**REDACTED**"
    assert diag["state"]["device_serial_number"] == "**REDACTED**"
    assert diag["webrtc_ice_servers"][0]["has_credential"] is True

    # Malformed JSON frame doesn't abort WS loop; command_rejected keeps command.
    bad_msg = MagicMock(type=WSMsgType.TEXT, data="{bad")
    bad_msg.json.side_effect = ValueError("bad json")
    event_msg = MagicMock(type=WSMsgType.TEXT)
    event_msg.json.return_value = {
        "type": "event",
        "event": "command_rejected",
        "command": "answer",
        "reason": "no_ringing_call",
    }

    class FakeWS:
        async def __aenter__(self) -> FakeWS:
            return self

        async def __aexit__(self, *args: object) -> None:
            return None

        def __aiter__(self) -> FakeWS:
            self._items = iter([bad_msg, event_msg])
            return self

        async def __anext__(self) -> MagicMock:
            try:
                return next(self._items)
            except StopIteration as err:
                raise StopAsyncIteration from err

    fake_session = MagicMock()
    fake_session.ws_connect = AsyncMock(return_value=FakeWS())
    fired: list[Mapping[str, Any]] = []
    hass.bus.async_listen(f"{DOMAIN}_event", lambda ev: fired.append(ev.data))

    async def stop_sleep(_seconds: float) -> None:
        coordinator._stopping = True

    with (
        patch.object(SipGoClient, "session", new=fake_session),
        patch("custom_components.sipgo_indoor_station.coordinator.asyncio.sleep", side_effect=stop_sleep),
    ):
        await coordinator._listen_loop()
        await hass.async_block_till_done()

    assert len(fired) == 1
    assert fired[0]["event"] == "command_rejected"
    assert fired[0]["command"] == "answer"
    assert coordinator.last_update_success is False


async def test_camera_ws_send_failure_closes_ws_and_race_guard(hass: HomeAssistant) -> None:
    entry = MockConfigEntry(
        domain=DOMAIN,
        title="Doorbell",
        data={CONF_URL: "http://127.0.0.1:8080", CONF_NAME: "Doorbell"},
    )
    entry.add_to_hass(hass)
    client = SipGoClient(hass, "http://127.0.0.1:8080")
    client.async_get_webrtc_config = AsyncMock(  # type: ignore[method-assign]
        return_value={"iceServers": [{"urls": "stun:stun.example.com:3478"}]}
    )
    coordinator = SipGoCoordinator(hass, entry, client, "Doorbell")
    coordinator.data = {"call_state": "answered"}
    await coordinator.async_refresh_webrtc_config()

    cam = SipGoDoorbellCamera(coordinator)
    cam.hass = hass
    cfg = cam._async_get_webrtc_client_configuration().to_frontend_dict()
    assert cfg["configuration"]["iceServers"] == [{"urls": "stun:stun.example.com:3478"}]

    # Send failure closes the newly opened WebSocket.
    ws_fail = MagicMock(closed=False)
    ws_fail.send_json = AsyncMock(side_effect=aiohttp.ClientError("write failed"))
    ws_fail.close = AsyncMock()
    fake_session = MagicMock()
    fake_session.ws_connect = AsyncMock(return_value=ws_fail)

    msgs: list[object] = []
    with patch.object(SipGoClient, "session", new=fake_session):
        await cam.async_handle_async_webrtc_offer("v=0\r\n", "s1", msgs.append)
    ws_fail.close.assert_awaited_once()
    assert isinstance(msgs[0], WebRTCError)

    # Relay cleanup does not evict a newer session with the same session_id.
    old_ws = MagicMock(closed=False)
    old_ws.close = AsyncMock()

    class EmptyWS:
        closed = False
        close = AsyncMock()

        def __aiter__(self) -> EmptyWS:
            return self

        async def __anext__(self) -> object:
            raise StopAsyncIteration

    newer_ws = MagicMock(closed=False)
    cam._sessions["s2"] = _WebRTCSession(ws=newer_ws, task=asyncio.create_task(asyncio.sleep(0)))
    await cam._relay_ws_messages("s2", cast(aiohttp.ClientWebSocketResponse, EmptyWS()), lambda _: None)
    assert cam._sessions["s2"].ws is newer_ws
    await cam._sessions["s2"].task


async def test_entity_metadata_availability_and_button_error(hass: HomeAssistant) -> None:
    entry = MockConfigEntry(
        domain=DOMAIN,
        title="Doorbell",
        data={CONF_URL: "http://127.0.0.1:8080", CONF_NAME: "Doorbell"},
    )
    entry.add_to_hass(hass)
    client = SipGoClient(hass, "http://127.0.0.1:8080")
    client.async_get_state = AsyncMock(  # type: ignore[method-assign]
        return_value={"registered": False, "call_state": "idle", "ringing": False, "in_call": False}
    )
    client.async_get_webrtc_config = AsyncMock(return_value={"iceServers": []})  # type: ignore[method-assign]
    client.async_command = AsyncMock(side_effect=SipGoApiError("500"))  # type: ignore[method-assign]

    with (
        patch("custom_components.sipgo_indoor_station.SipGoClient", return_value=client),
        patch.object(SipGoCoordinator, "start_push"),
        patch.object(SipGoCoordinator, "async_stop_push", new=AsyncMock()),
    ):
        assert await hass.config_entries.async_setup(entry.entry_id)
        await hass.async_block_till_done()

        ent_reg = er.async_get(hass)
        reg_entry = ent_reg.async_get("binary_sensor.doorbell_registered")
        codec_entry = ent_reg.async_get("sensor.doorbell_audio_codec")
        assert reg_entry is not None and reg_entry.entity_category is EntityCategory.DIAGNOSTIC
        assert codec_entry is not None and codec_entry.entity_category is EntityCategory.DIAGNOSTIC

        call_state = hass.states.get("sensor.doorbell_call_state")
        assert call_state is not None
        assert call_state.attributes["device_class"] == SensorDeviceClass.ENUM
        assert "ringing" in call_state.attributes["options"]

        # Unregistered idle -> call, answer, reject, hang_up all unavailable.
        for btn in ("call", "answer", "reject", "hang_up"):
            state = hass.states.get(f"button.doorbell_{btn}")
            assert state is not None and state.state == "unavailable"

        # Ringing -> answer and reject available; EventEntity maps incoming_call -> ring.
        coordinator = entry.runtime_data.coordinator
        coordinator.async_set_updated_data(
            {"registered": True, "call_state": "ringing", "ringing": True, "in_call": False}
        )
        for listener in list(coordinator._event_listeners):
            listener("incoming_call", {"call_id": "c1", "reason": None})
        await hass.async_block_till_done()
        ev_state = hass.states.get("event.doorbell")
        assert ev_state is not None
        assert ev_state.attributes["event_type"] == "ring"
        assert ev_state.attributes["call_id"] == "c1"
        assert (answer_state := hass.states.get("button.doorbell_answer")) is not None
        assert answer_state.state != "unavailable"
        assert (reject_state := hass.states.get("button.doorbell_reject")) is not None
        assert reject_state.state != "unavailable"
        assert (hang_up_state := hass.states.get("button.doorbell_hang_up")) is not None
        assert hang_up_state.state == "unavailable"
        assert (call_state_btn := hass.states.get("button.doorbell_call")) is not None
        assert call_state_btn.state == "unavailable"

        with pytest.raises(HomeAssistantError):
            await hass.services.async_call(
                "button",
                "press",
                {"entity_id": "button.doorbell_answer"},
                blocking=True,
            )

        assert await hass.config_entries.async_unload(entry.entry_id)


async def test_turn_validation_creates_and_clears_repair_issue(hass: HomeAssistant) -> None:
    entry = MockConfigEntry(
        domain=DOMAIN,
        title="Front Door",
        data={CONF_URL: "http://127.0.0.1:8080", CONF_NAME: "Front Door"},
    )
    entry.add_to_hass(hass)
    client = SipGoClient(hass, "http://127.0.0.1:8080")
    coordinator = SipGoCoordinator(hass, entry, client, "Front Door")
    issue_reg = ir.async_get(hass)
    issue_id = f"turn_config_invalid_{entry.entry_id}"

    # Warnings + probe errors create a repair issue.
    coordinator._sync_turn_issues(
        {
            "turn_warnings": ["missing creds"],
            "turn_errors": [{"server": "turns:turn.example.com:5349", "error": "401 Unauthorized"}],
        }
    )
    issue = issue_reg.async_get_issue(DOMAIN, issue_id)
    assert issue is not None
    assert issue.severity is ir.IssueSeverity.WARNING
    assert issue.translation_key == "turn_config_invalid"
    assert "missing creds" in (issue.translation_placeholders or {})["details"]
    assert "401 Unauthorized" in (issue.translation_placeholders or {})["details"]

    # Clearing warnings & errors deletes the issue automatically.
    coordinator._sync_turn_issues({"turn_warnings": [], "turn_errors": []})
    assert issue_reg.async_get_issue(DOMAIN, issue_id) is None
