"""Push coordinator for SIPGo Indoor Station."""

from __future__ import annotations

import asyncio
import contextlib
import ipaddress
import logging
import random
import time
from collections.abc import Callable
from datetime import timedelta
from typing import Any
from urllib.parse import urlsplit

import aiohttp
from aiohttp import WSMsgType
from homeassistant.config_entries import ConfigEntry
from homeassistant.core import HomeAssistant
from homeassistant.helpers import device_registry as dr
from homeassistant.helpers import issue_registry as ir
from homeassistant.helpers.update_coordinator import DataUpdateCoordinator, UpdateFailed
from webrtc_models import RTCIceServer

from .api import SipGoApiError, SipGoClient
from .const import DOMAIN

_LOGGER = logging.getLogger(__name__)
RECONNECT_DELAY_SECONDS = 3.0
RECONNECT_MAX_DELAY_SECONDS = 60.0
WS_TIMEOUT_SECONDS = 10.0
WS_TIMEOUT = aiohttp.ClientWSTimeout(ws_close=WS_TIMEOUT_SECONDS)  # ty: ignore[unknown-argument]


def _configuration_url_from_source(source: Any) -> str | None:
    """Build a configuration URL from a SIP registration source address."""
    if not isinstance(source, str):
        return None
    raw = source.strip()
    if not raw:
        return None
    try:
        ip = ipaddress.ip_address(raw)
        host = f"[{ip}]" if ip.version == 6 else str(ip)
        return f"http://{host}"
    except ValueError:
        pass
    try:
        hostname = urlsplit(f"//{raw}").hostname
    except ValueError:
        return None
    if not hostname:
        return None
    try:
        ip = ipaddress.ip_address(hostname)
        host = f"[{ip}]" if ip.version == 6 else str(ip)
    except ValueError:
        host = hostname
    return f"http://{host}"


def extract_device_metadata(state_data: dict[str, Any]) -> dict[str, Any]:
    """Extract normalized device registry metadata from bridge state."""
    return {
        "manufacturer": state_data.get("device_manufacturer") or "SIPGo Indoor Station",
        "model": state_data.get("device_model") or "SIP/WebRTC Doorbell Bridge",
        "sw_version": state_data.get("device_sw_version") or state_data.get("version"),
        "serial_number": state_data.get("device_serial_number"),
        "configuration_url": _configuration_url_from_source(state_data.get("registration_source")),
    }


class SipGoCoordinator(DataUpdateCoordinator[dict[str, Any]]):
    """Tracks sipgo-indoor-station state via /api/ws with /api/state fallback polling."""

    config_entry: ConfigEntry

    def __init__(
        self,
        hass: HomeAssistant,
        config_entry: ConfigEntry,
        client: SipGoClient,
        device_name: str,
    ) -> None:
        super().__init__(
            hass,
            _LOGGER,
            config_entry=config_entry,
            name=f"{DOMAIN}_{config_entry.entry_id}",
            update_interval=timedelta(seconds=60),
        )
        self.client = client
        self.device_name = device_name
        self.entry_id = config_entry.entry_id
        self._ws_task: asyncio.Task[None] | None = None
        self._stopping = False
        self._last_device_meta: tuple[Any, ...] | None = None
        self._last_turn_issues: tuple[str, ...] | None = None
        self._event_listeners: list[Callable[[str, dict[str, Any]], None]] = []
        self.ice_servers: list[RTCIceServer] = []
        self._ice_servers_refresh_at: float | None = None

    def register_event_listener(
        self,
        listener: Callable[[str, dict[str, Any]], None],
    ) -> Callable[[], None]:
        """Register a callback invoked for bridge WebSocket events."""
        self._event_listeners.append(listener)

        def _remove() -> None:
            if listener in self._event_listeners:
                self._event_listeners.remove(listener)

        return _remove

    async def async_refresh_webrtc_config(self) -> None:
        """Fetch app-configured STUN/TURN servers for HA's WebRTC client."""
        try:
            payload = await self.client.async_get_webrtc_config()
        except SipGoApiError as err:
            _LOGGER.debug("Failed to fetch /webrtc/config: %s", err)
            return

        raw_servers = payload.get("iceServers")
        if not isinstance(raw_servers, list):
            return

        servers: list[RTCIceServer] = []
        for entry in raw_servers:
            if not isinstance(entry, dict):
                continue
            urls = entry.get("urls")
            if isinstance(urls, str) and urls:
                parsed_urls: str | list[str] = urls
            elif isinstance(urls, list) and urls and all(isinstance(u, str) and u for u in urls):
                parsed_urls = urls
            else:
                continue
            username = entry.get("username")
            credential = entry.get("credential")
            servers.append(
                RTCIceServer(
                    urls=parsed_urls,
                    username=username if isinstance(username, str) and username else None,
                    credential=credential if isinstance(credential, str) and credential else None,
                )
            )
        self.ice_servers = servers
        expires_at = payload.get("expiresAt")
        if isinstance(expires_at, (int, float)) and expires_at > 0:
            now = time.time()
            remaining = float(expires_at) - now
            # Refresh well before expiry (5 minutes early, or at 75% of short TTLs).
            lead = min(300.0, max(10.0, remaining * 0.25))
            self._ice_servers_refresh_at = now + max(10.0, remaining - lead)
        else:
            self._ice_servers_refresh_at = None

    def _maybe_schedule_ice_refresh(self) -> None:
        if self._ice_servers_refresh_at is not None and time.time() >= self._ice_servers_refresh_at:
            self._ice_servers_refresh_at = time.time() + 60.0
            self.config_entry.async_create_background_task(
                self.hass,
                self.async_refresh_webrtc_config(),
                name=f"{DOMAIN}_webrtc_cfg_{self.entry_id}",
            )

    def _sync_device_registry(self, state_data: dict[str, Any]) -> None:
        """Keep the HA device registry entry updated when doorbell metadata arrives."""
        metadata = extract_device_metadata(state_data)
        meta_key = tuple(metadata.values())
        if meta_key == self._last_device_meta:
            return
        self._last_device_meta = meta_key

        device_reg = dr.async_get(self.hass)
        device = device_reg.async_get_device_by_identifier((DOMAIN, self.entry_id), self.entry_id)
        if device is None:
            return

        device_reg.async_update_device(device.id, **metadata)

    def _sync_turn_issues(self, state_data: dict[str, Any]) -> None:
        """Create or clear a repair issue based on app-reported TURN validation status."""
        lines: list[str] = []
        raw_warnings = state_data.get("turn_warnings")
        if isinstance(raw_warnings, list):
            lines.extend(str(w) for w in raw_warnings if isinstance(w, str) and w)
        raw_errors = state_data.get("turn_errors")
        if isinstance(raw_errors, list):
            for item in raw_errors:
                if isinstance(item, dict) and item.get("server") and item.get("error"):
                    lines.append(f"{item['server']}: {item['error']}")

        key = tuple(lines)
        if key == self._last_turn_issues:
            return
        self._last_turn_issues = key

        issue_id = f"turn_config_invalid_{self.entry_id}"
        if not lines:
            ir.async_delete_issue(self.hass, DOMAIN, issue_id)
            return

        details = "\n".join(f"- {line}" for line in lines)
        ir.async_create_issue(
            self.hass,
            DOMAIN,
            issue_id,
            is_fixable=False,
            severity=ir.IssueSeverity.WARNING,
            translation_key="turn_config_invalid",
            translation_placeholders={
                "name": self.device_name,
                "details": details,
            },
        )

    async def _async_update_data(self) -> dict[str, Any]:
        if self._ice_servers_refresh_at is not None and time.time() >= self._ice_servers_refresh_at:
            await self.async_refresh_webrtc_config()
        try:
            state_data = await self.client.async_get_state()
        except SipGoApiError as err:
            raise UpdateFailed(str(err)) from err
        self._sync_turn_issues(state_data)
        return state_data

    def start_push(self) -> None:
        """Start the background WebSocket listener."""
        if self._ws_task is None or self._ws_task.done():
            self._stopping = False
            self._ws_task = self.config_entry.async_create_background_task(
                self.hass,
                self._listen_loop(),
                name=f"{DOMAIN}_ws_{self.entry_id}",
            )

    async def async_stop_push(self) -> None:
        """Stop the background WebSocket listener."""
        self._stopping = True
        if self._ws_task is not None:
            self._ws_task.cancel()
            with contextlib.suppress(asyncio.CancelledError):
                await self._ws_task
            self._ws_task = None

    async def _listen_loop(self) -> None:
        ws_url = self.client.ws_url("/api/ws")
        delay = RECONNECT_DELAY_SECONDS
        while not self._stopping:
            try:
                async with asyncio.timeout(WS_TIMEOUT_SECONDS):
                    ws = await self.client.session.ws_connect(
                        ws_url,
                        headers=self.client.auth_headers,
                        heartbeat=30.0,
                        timeout=WS_TIMEOUT,
                    )
                delay = RECONNECT_DELAY_SECONDS
                async with ws:
                    _LOGGER.debug("Connected to sipgo state WebSocket at %s", ws_url)
                    self.config_entry.async_create_background_task(
                        self.hass,
                        self.async_refresh_webrtc_config(),
                        name=f"{DOMAIN}_webrtc_cfg_{self.entry_id}",
                    )
                    async for msg in ws:
                        if msg.type is not WSMsgType.TEXT:
                            continue
                        try:
                            payload = msg.json()
                        except ValueError:
                            _LOGGER.debug("Ignoring malformed JSON on sipgo state WebSocket: %s", msg.data)
                            continue
                        if not isinstance(payload, dict):
                            continue
                        if payload.get("type") == "state" and isinstance(payload.get("state"), dict):
                            self.async_set_updated_data(payload["state"])
                            self._sync_device_registry(payload["state"])
                            self._sync_turn_issues(payload["state"])
                            self._maybe_schedule_ice_refresh()
                        elif payload.get("type") == "event":
                            event_name = payload.get("event")
                            if isinstance(event_name, str):
                                event_data: dict[str, Any] = {
                                    "entry_id": self.entry_id,
                                    "event": event_name,
                                    "call_id": payload.get("call_id"),
                                    "reason": payload.get("reason"),
                                    "data": payload.get("data", {}),
                                }
                                if "command" in payload:
                                    event_data["command"] = payload.get("command")
                                self.hass.bus.async_fire(f"{DOMAIN}_event", event_data)
                                for listener in list(self._event_listeners):
                                    listener(event_name, event_data)
                if not self._stopping:
                    self.async_set_update_error(SipGoApiError("State WebSocket connection closed"))
            except asyncio.CancelledError:
                raise
            except (aiohttp.ClientError, TimeoutError, ValueError) as err:
                _LOGGER.debug("sipgo state WebSocket disconnected (%s): %s", ws_url, err)
                if not self._stopping:
                    self.async_set_update_error(err)

            if not self._stopping:
                await asyncio.sleep(delay * random.uniform(0.8, 1.2))
                delay = min(delay * 2, RECONNECT_MAX_DELAY_SECONDS)
