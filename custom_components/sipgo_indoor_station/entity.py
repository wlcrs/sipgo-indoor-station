"""Base entity for SIPGo Indoor Station."""

from __future__ import annotations

from typing import Any

from homeassistant.helpers.device_registry import DeviceInfo
from homeassistant.helpers.update_coordinator import CoordinatorEntity

from .const import DOMAIN
from .coordinator import SipGoCoordinator


class SipGoEntity(CoordinatorEntity[SipGoCoordinator]):
    """Base entity sharing device info and coordinator state access."""

    _attr_has_entity_name = True

    def __init__(self, coordinator: SipGoCoordinator, key: str) -> None:
        super().__init__(coordinator)
        self._attr_unique_id = f"{coordinator.entry_id}_{key}"
        self._attr_device_info = DeviceInfo(
            identifiers={(DOMAIN, coordinator.entry_id)},
            name=coordinator.device_name,
            manufacturer="SIPGo Indoor Station",
            model="SIP/WebRTC Doorbell Bridge",
            sw_version=self.state_data.get("version"),
        )

    @property
    def state_data(self) -> dict[str, Any]:
        return self.coordinator.data or {}
