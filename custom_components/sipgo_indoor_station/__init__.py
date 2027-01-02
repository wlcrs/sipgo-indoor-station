"""The SIPGo Indoor Station integration."""

from __future__ import annotations

from dataclasses import dataclass

from homeassistant.config_entries import ConfigEntry
from homeassistant.const import CONF_NAME, CONF_URL
from homeassistant.core import HomeAssistant

from .api import SipGoClient
from .const import CONF_API_TOKEN, DEFAULT_NAME, PLATFORMS
from .coordinator import SipGoCoordinator


@dataclass
class SipGoRuntimeData:
    """Runtime objects stored on the config entry."""

    client: SipGoClient
    coordinator: SipGoCoordinator


type SipGoConfigEntry = ConfigEntry[SipGoRuntimeData]


async def async_setup_entry(hass: HomeAssistant, entry: SipGoConfigEntry) -> bool:
    """Set up SIPGo Indoor Station from a config entry."""
    client = SipGoClient(hass, entry.data[CONF_URL], entry.data.get(CONF_API_TOKEN))
    coordinator = SipGoCoordinator(
        hass,
        entry,
        client,
        entry.data.get(CONF_NAME, DEFAULT_NAME),
    )
    await coordinator.async_config_entry_first_refresh()
    await coordinator.async_refresh_webrtc_config()
    coordinator.start_push()

    entry.runtime_data = SipGoRuntimeData(client=client, coordinator=coordinator)
    await hass.config_entries.async_forward_entry_setups(entry, PLATFORMS)
    return True


async def async_unload_entry(hass: HomeAssistant, entry: SipGoConfigEntry) -> bool:
    """Unload a config entry."""
    unload_ok = await hass.config_entries.async_unload_platforms(entry, PLATFORMS)
    if unload_ok:
        await entry.runtime_data.coordinator.async_stop_push()
    return unload_ok
