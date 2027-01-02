"""Base entity and DeviceInfo helper for SIPGo Indoor Station."""

from __future__ import annotations

from typing import Any

from homeassistant.helpers.device_registry import DeviceInfo
from homeassistant.helpers.update_coordinator import CoordinatorEntity

from .const import DOMAIN
from .coordinator import SipGoCoordinator, extract_device_metadata


def build_device_info(entry_id: str, device_name: str, state_data: dict[str, Any]) -> DeviceInfo:
    """Build Home Assistant DeviceInfo from sipgo-indoor-station state."""
    return DeviceInfo(
        identifiers={(DOMAIN, entry_id)},
        name=device_name,
        **extract_device_metadata(state_data),
    )


class SipGoEntity(CoordinatorEntity[SipGoCoordinator]):
    """Base entity sharing device info and coordinator state access."""

    _attr_has_entity_name = True

    def __init__(self, coordinator: SipGoCoordinator, key: str) -> None:
        super().__init__(coordinator)
        self._attr_unique_id = f"{coordinator.entry_id}_{key}"

    @property
    def device_info(self) -> DeviceInfo:  # ty: ignore[incompatible-property-override]
        return build_device_info(self.coordinator.entry_id, self.coordinator.device_name, self.state_data)

    @property
    def state_data(self) -> dict[str, Any]:
        return self.coordinator.data or {}
