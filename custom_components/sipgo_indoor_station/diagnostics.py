"""Diagnostics support for SIPGo Indoor Station."""

from __future__ import annotations

from typing import Any

from homeassistant.components.diagnostics import async_redact_data
from homeassistant.core import HomeAssistant

from . import SipGoConfigEntry
from .const import CONF_API_TOKEN

TO_REDACT = {CONF_API_TOKEN, "device_serial_number"}


async def async_get_config_entry_diagnostics(
    hass: HomeAssistant,
    entry: SipGoConfigEntry,
) -> dict[str, Any]:
    """Return redacted diagnostics for a SIPGo Indoor Station config entry."""
    coordinator = entry.runtime_data.coordinator
    return {
        "entry_data": async_redact_data(dict(entry.data), TO_REDACT),
        "state": async_redact_data(dict(coordinator.data or {}), TO_REDACT),
        "webrtc_ice_servers": [
            {
                "urls": server.urls,
                "has_username": bool(server.username),
                "has_credential": bool(server.credential),
            }
            for server in coordinator.ice_servers
        ],
    }
