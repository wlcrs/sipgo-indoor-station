"""Sensors for SIPGo Indoor Station."""

from __future__ import annotations

from dataclasses import dataclass
from typing import Any

from homeassistant.components.sensor import SensorDeviceClass, SensorEntity, SensorEntityDescription
from homeassistant.const import EntityCategory
from homeassistant.core import HomeAssistant
from homeassistant.helpers.entity_platform import AddEntitiesCallback

from . import SipGoConfigEntry
from .coordinator import SipGoCoordinator
from .entity import SipGoEntity

CALL_STATES = [
    "idle",
    "ringing",
    "answered",
    "rejected",
    "cancelled",
    "ended",
    "failed",
]


@dataclass(frozen=True, kw_only=True)
class SipGoSensorDescription(SensorEntityDescription):
    """Describes a SIPGo sensor."""

    field: str


DESCRIPTIONS: tuple[SipGoSensorDescription, ...] = (
    SipGoSensorDescription(
        key="call_state",
        translation_key="call_state",
        device_class=SensorDeviceClass.ENUM,
        options=CALL_STATES,
        field="call_state",
    ),
    SipGoSensorDescription(
        key="audio_codec",
        translation_key="audio_codec",
        entity_category=EntityCategory.DIAGNOSTIC,
        field="selected_audio_codec",
    ),
)


async def async_setup_entry(
    hass: HomeAssistant,
    entry: SipGoConfigEntry,
    async_add_entities: AddEntitiesCallback,
) -> None:
    """Set up sensors."""
    coordinator = entry.runtime_data.coordinator
    async_add_entities(SipGoSensor(coordinator, desc) for desc in DESCRIPTIONS)


class SipGoSensor(SipGoEntity, SensorEntity):
    """SIPGo Indoor Station sensor."""

    entity_description: SipGoSensorDescription  # ty: ignore[incompatible-mutable-override]

    def __init__(self, coordinator: SipGoCoordinator, description: SipGoSensorDescription) -> None:
        super().__init__(coordinator, description.key)
        self.entity_description = description

    @property
    def native_value(self) -> Any:  # ty: ignore[incompatible-property-override]
        return self.state_data.get(self.entity_description.field)
