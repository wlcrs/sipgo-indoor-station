"""Event entities for SIPGo Indoor Station."""

from __future__ import annotations

from typing import Any

from homeassistant.components.event import EventDeviceClass, EventEntity
from homeassistant.core import HomeAssistant, callback
from homeassistant.helpers.entity_platform import AddEntitiesCallback

from . import SipGoConfigEntry
from .coordinator import SipGoCoordinator
from .entity import SipGoEntity

EVENT_TYPES = [
    "ring",
    "answered",
    "rejected",
    "cancelled",
    "ended",
    "failed",
]

EVENT_NAME_MAP = {
    "incoming_call": "ring",
}


async def async_setup_entry(
    hass: HomeAssistant,
    entry: SipGoConfigEntry,
    async_add_entities: AddEntitiesCallback,
) -> None:
    """Set up event entities."""
    async_add_entities([SipGoDoorbellEventEntity(entry.runtime_data.coordinator)])


class SipGoDoorbellEventEntity(SipGoEntity, EventEntity):
    """Doorbell call lifecycle event entity."""

    _attr_device_class = EventDeviceClass.DOORBELL
    _attr_event_types = EVENT_TYPES
    _attr_name = None
    # Kept for icons.json lookup; _attr_name = None intentionally uses the device name.
    _attr_translation_key = "doorbell"

    def __init__(self, coordinator: SipGoCoordinator) -> None:
        super().__init__(coordinator, "event")

    async def async_added_to_hass(self) -> None:
        """Subscribe to coordinator events when added."""
        await super().async_added_to_hass()
        self.async_on_remove(self.coordinator.register_event_listener(self._handle_event))

    @callback
    def _handle_event(self, event_name: str, event_data: dict[str, Any]) -> None:
        mapped = EVENT_NAME_MAP.get(event_name, event_name)
        if mapped not in EVENT_TYPES:
            return
        self._trigger_event(
            mapped,
            {
                "call_id": event_data.get("call_id"),
                "reason": event_data.get("reason"),
            },
        )
        self.async_write_ha_state()
