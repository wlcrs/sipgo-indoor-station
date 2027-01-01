"""Push coordinator for SIPGo Indoor Station."""

from __future__ import annotations

import asyncio
import logging
from datetime import timedelta
from typing import Any

import aiohttp
from aiohttp import WSMsgType

from homeassistant.core import HomeAssistant
from homeassistant.helpers.update_coordinator import DataUpdateCoordinator, UpdateFailed

from .api import SipGoApiError, SipGoClient
from .const import DOMAIN

LOGGER = logging.getLogger(__name__)
RECONNECT_DELAY_SECONDS = 3.0


class SipGoCoordinator(DataUpdateCoordinator[dict[str, Any]]):
    """Tracks sipgo-indoor-station state via /api/ws with /api/state fallback polling."""

    def __init__(self, hass: HomeAssistant, client: SipGoClient, device_name: str, entry_id: str) -> None:
        super().__init__(
            hass,
            LOGGER,
            name=f"{DOMAIN}_{entry_id}",
            update_interval=timedelta(seconds=60),
        )
        self.client = client
        self.device_name = device_name
        self.entry_id = entry_id
        self._ws_task: asyncio.Task[None] | None = None
        self._stopping = False

    async def _async_update_data(self) -> dict[str, Any]:
        try:
            return await self.client.async_get_state()
        except SipGoApiError as err:
            raise UpdateFailed(str(err)) from err

    def start_push(self) -> None:
        """Start the background WebSocket listener."""
        if self._ws_task is None or self._ws_task.done():
            self._stopping = False
            self._ws_task = self.hass.async_create_background_task(
                self._listen_loop(),
                name=f"{DOMAIN}_ws_{self.entry_id}",
            )

    async def async_stop_push(self) -> None:
        """Stop the background WebSocket listener."""
        self._stopping = True
        if self._ws_task is not None:
            self._ws_task.cancel()
            try:
                await self._ws_task
            except asyncio.CancelledError:
                pass
            self._ws_task = None

    async def _listen_loop(self) -> None:
        ws_url = self.client.ws_url("/api/ws")
        while not self._stopping:
            try:
                async with self.client.session.ws_connect(ws_url, heartbeat=30.0) as ws:
                    LOGGER.debug("Connected to sipgo state WebSocket at %s", ws_url)
                    async for msg in ws:
                        if msg.type is not WSMsgType.TEXT:
                            continue
                        payload = msg.json()
                        if not isinstance(payload, dict):
                            continue
                        if payload.get("type") == "state" and isinstance(payload.get("state"), dict):
                            self.async_set_updated_data(payload["state"])
                        elif payload.get("type") == "event":
                            event_name = payload.get("event")
                            if isinstance(event_name, str):
                                self.hass.bus.async_fire(
                                    f"{DOMAIN}_event",
                                    {
                                        "entry_id": self.entry_id,
                                        "event": event_name,
                                        "call_id": payload.get("call_id"),
                                        "reason": payload.get("reason"),
                                        "data": payload.get("data", {}),
                                    },
                                )
            except asyncio.CancelledError:
                raise
            except (aiohttp.ClientError, TimeoutError, ValueError) as err:
                LOGGER.debug("sipgo state WebSocket disconnected (%s): %s", ws_url, err)

            if not self._stopping:
                await asyncio.sleep(RECONNECT_DELAY_SECONDS)
