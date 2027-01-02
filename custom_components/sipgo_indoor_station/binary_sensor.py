"""Binary sensors for SIPGo Indoor Station."""

from __future__ import annotations

from dataclasses import dataclass

from homeassistant.components.binary_sensor import (
    BinarySensorDeviceClass,
    BinarySensorEntity,
    BinarySensorEntityDescription,
)
from homeassistant.const import EntityCategory
from homeassistant.core import HomeAssistant
from homeassistant.helpers.entity_platform import AddEntitiesCallback

from . import SipGoConfigEntry
from .coordinator import SipGoCoordinator
from .entity import SipGoEntity


@dataclass(frozen=True, kw_only=True)
class SipGoBinarySensorDescription(BinarySensorEntityDescription):
    """Describes a SIPGo binary sensor."""

    field: str


DESCRIPTIONS: tuple[SipGoBinarySensorDescription, ...] = (
    SipGoBinarySensorDescription(
        key="registered",
        translation_key="registered",
        device_class=BinarySensorDeviceClass.CONNECTIVITY,
        entity_category=EntityCategory.DIAGNOSTIC,
        field="registered",
    ),
    SipGoBinarySensorDescription(
        key="ringing",
        translation_key="ringing",
        field="ringing",
    ),
    SipGoBinarySensorDescription(
        key="in_call",
        translation_key="in_call",
        field="in_call",
    ),
)


async def async_setup_entry(
    hass: HomeAssistant,
    entry: SipGoConfigEntry,
    async_add_entities: AddEntitiesCallback,
) -> None:
    """Set up binary sensors."""
    coordinator = entry.runtime_data.coordinator
    async_add_entities(SipGoBinarySensor(coordinator, desc) for desc in DESCRIPTIONS)


class SipGoBinarySensor(SipGoEntity, BinarySensorEntity):
    """SIPGo Indoor Station binary sensor."""

    entity_description: SipGoBinarySensorDescription  # ty: ignore[incompatible-mutable-override]

    def __init__(self, coordinator: SipGoCoordinator, description: SipGoBinarySensorDescription) -> None:
        super().__init__(coordinator, description.key)
        self.entity_description = description

    @property
    def is_on(self) -> bool | None:  # ty: ignore[incompatible-property-override]
        val = self.state_data.get(self.entity_description.field)
        return bool(val) if val is not None else None
