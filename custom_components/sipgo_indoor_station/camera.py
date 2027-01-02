"""Native WebRTC two-way audio camera entity for SIPGo Indoor Station (HA 2026.11+)."""

from __future__ import annotations

import asyncio
from dataclasses import dataclass
import logging

import aiohttp
from aiohttp import WSMsgType
from webrtc_models import RTCConfiguration, RTCIceCandidateInit

from homeassistant.components.camera import (
    Camera,
    CameraEntityCapabilities,
    CameraEntityFeature,
    WebRTCAnswer,
    WebRTCCandidate,
    WebRTCClientConfiguration,
    WebRTCError,
    WebRTCSendMessage,
)
from homeassistant.core import HomeAssistant, callback
from homeassistant.helpers.entity_platform import AddEntitiesCallback

from . import SipGoConfigEntry
from .api import SipGoApiError
from .coordinator import SipGoCoordinator
from .entity import SipGoEntity

LOGGER = logging.getLogger(__name__)
WS_TIMEOUT_SECONDS = 10.0
WS_TIMEOUT = aiohttp.ClientWSTimeout(ws_close=WS_TIMEOUT_SECONDS)


@dataclass
class _WebRTCSession:
    ws: aiohttp.ClientWebSocketResponse
    task: asyncio.Task[None]


async def async_setup_entry(
    hass: HomeAssistant,
    entry: SipGoConfigEntry,
    async_add_entities: AddEntitiesCallback,
) -> None:
    """Set up the SIPGo WebRTC camera entity."""
    async_add_entities([SipGoDoorbellCamera(entry.runtime_data.coordinator)])


class SipGoDoorbellCamera(SipGoEntity, Camera):
    """Doorbell camera bridging HA native WebRTC two-way audio to sipgo-indoor-station."""

    _attr_name = None
    _attr_supported_features = CameraEntityFeature.STREAM
    _attr_translation_key = "doorbell"

    def __init__(self, coordinator: SipGoCoordinator) -> None:
        SipGoEntity.__init__(self, coordinator, "camera")
        Camera.__init__(self)
        self._sessions: dict[str, _WebRTCSession] = {}
        self._update_capabilities()

    def _update_capabilities(self) -> None:
        call_state = self.state_data.get("call_state")
        two_way = call_state in {"ringing", "answered"}
        self._attr_camera_entity_capabilities = CameraEntityCapabilities(two_way_audio=two_way)

    @callback
    def _handle_coordinator_update(self) -> None:
        self._update_capabilities()
        super()._handle_coordinator_update()

    @callback
    def _async_get_webrtc_client_configuration(self) -> WebRTCClientConfiguration:
        """Return app-configured STUN/TURN servers for HA's WebRTC client."""
        if not self.coordinator.ice_servers:
            return WebRTCClientConfiguration()
        return WebRTCClientConfiguration(
            configuration=RTCConfiguration(ice_servers=list(self.coordinator.ice_servers))
        )

    async def async_camera_image(self, width: int | None = None, height: int | None = None) -> bytes | None:
        """Return no still image; pair with the existing security camera for previews."""
        return None

    async def async_handle_async_webrtc_offer(
        self,
        offer_sdp: str,
        session_id: str,
        send_message: WebRTCSendMessage,
    ) -> None:
        """Forward a Home Assistant WebRTC offer to sipgo-indoor-station."""
        call_state = self.state_data.get("call_state")
        if call_state == "ringing":
            try:
                await self.coordinator.client.async_command("answer")
            except SipGoApiError as err:
                send_message(WebRTCError("answer_failed", str(err)))
                return
        elif call_state != "answered":
            send_message(WebRTCError("no_active_call", "No ringing or active SIP call"))
            return

        # Close any stale session with the same ID.
        await self._async_close_session(session_id)

        ws_url = self.coordinator.client.ws_url("/webrtc/ws")
        try:
            async with asyncio.timeout(WS_TIMEOUT_SECONDS):
                ws = await self.coordinator.client.session.ws_connect(
                    ws_url,
                    heartbeat=30.0,
                    timeout=WS_TIMEOUT,
                )
        except (aiohttp.ClientError, TimeoutError) as err:
            send_message(WebRTCError("webrtc_connect_failed", str(err)))
            return

        try:
            async with asyncio.timeout(WS_TIMEOUT_SECONDS):
                await ws.send_json({"type": "offer", "sdp": offer_sdp})
        except (aiohttp.ClientError, TimeoutError) as err:
            if not ws.closed:
                await ws.close()
            send_message(WebRTCError("webrtc_connect_failed", str(err)))
            return

        task = self.hass.async_create_background_task(
            self._relay_ws_messages(session_id, ws, send_message),
            name=f"sipgo_webrtc_{session_id}",
        )
        self._sessions[session_id] = _WebRTCSession(ws=ws, task=task)

    async def async_on_webrtc_candidate(self, session_id: str, candidate: RTCIceCandidateInit) -> None:
        """Forward a trickle ICE candidate from Home Assistant to sipgo-indoor-station."""
        session = self._sessions.get(session_id)
        if session is None or session.ws.closed:
            return
        payload = {
            "type": "ice",
            "candidate": {
                "candidate": candidate.candidate,
                "sdpMid": candidate.sdp_mid,
                "sdpMLineIndex": candidate.sdp_m_line_index,
            },
        }
        try:
            async with asyncio.timeout(WS_TIMEOUT_SECONDS):
                await session.ws.send_json(payload)
        except (aiohttp.ClientError, TimeoutError) as err:
            LOGGER.debug("Failed to forward ICE candidate for session %s: %s", session_id, err)

    @callback
    def close_webrtc_session(self, session_id: str) -> None:
        """Close the WebRTC signaling session."""
        if session_id in self._sessions:
            self.hass.async_create_background_task(
                self._async_close_session(session_id),
                name=f"sipgo_webrtc_close_{session_id}",
            )

    async def async_will_remove_from_hass(self) -> None:
        """Close all open WebRTC sessions when unloading."""
        for session_id in list(self._sessions):
            await self._async_close_session(session_id)
        await super().async_will_remove_from_hass()

    async def _async_close_session(self, session_id: str) -> None:
        session = self._sessions.pop(session_id, None)
        if session is None:
            return
        session.task.cancel()
        if not session.ws.closed:
            try:
                async with asyncio.timeout(WS_TIMEOUT_SECONDS):
                    await session.ws.send_json({"type": "close"})
            except (aiohttp.ClientError, TimeoutError):
                pass
            await session.ws.close()
        try:
            await session.task
        except asyncio.CancelledError:
            pass

    async def _relay_ws_messages(
        self,
        session_id: str,
        ws: aiohttp.ClientWebSocketResponse,
        send_message: WebRTCSendMessage,
    ) -> None:
        try:
            async for msg in ws:
                if msg.type is not WSMsgType.TEXT:
                    continue
                try:
                    payload = msg.json()
                except ValueError:
                    LOGGER.debug("Ignoring malformed JSON on WebRTC WebSocket for session %s", session_id)
                    continue
                if not isinstance(payload, dict):
                    continue
                kind = payload.get("type")
                if kind == "answer" and isinstance(payload.get("sdp"), str):
                    send_message(WebRTCAnswer(answer=payload["sdp"]))
                elif kind == "ice" and isinstance(payload.get("candidate"), dict):
                    cand = payload["candidate"]
                    cand_str = cand.get("candidate")
                    if isinstance(cand_str, str):
                        send_message(
                            WebRTCCandidate(
                                candidate=RTCIceCandidateInit(
                                    candidate=cand_str,
                                    sdp_mid=cand.get("sdpMid"),
                                    sdp_m_line_index=cand.get("sdpMLineIndex"),
                                )
                            )
                        )
                elif kind == "error":
                    send_message(WebRTCError("sipgo_error", str(payload.get("message", "WebRTC error"))))
        except asyncio.CancelledError:
            raise
        except (aiohttp.ClientError, ValueError) as err:
            LOGGER.debug("WebRTC relay closed for session %s: %s", session_id, err)
            send_message(WebRTCError("webrtc_relay_failed", str(err)))
        finally:
            if (current := self._sessions.get(session_id)) is not None and current.ws is ws:
                self._sessions.pop(session_id, None)
            if not ws.closed:
                await ws.close()
