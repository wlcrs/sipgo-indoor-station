"""Base entity and DeviceInfo helper for SIPGo Indoor Station."""

from __future__ import annotations

from typing import Any

from homeassistant.helpers.device_registry import DeviceInfo
from homeassistant.helpers.update_coordinator import CoordinatorEntity

from .const import DOMAIN
from .coordinator import SipGoCoordinator


def build_device_info(entry_id: str, device_name: str, state_data: dict[str, Any]) -> DeviceInfo:
    """Build Home Assistant DeviceInfo from sipgo-indoor-station state."""
    manufacturer = state_data.get("device_manufacturer") or "SIPGo Indoor Station"
    model = state_data.get("device_model") or "SIP/WebRTC Doorbell Bridge"
    sw_version = state_data.get("device_sw_version") or state_data.get("version")
    serial_number = state_data.get("device_serial_number")

    configuration_url: str | None = None
    source = state_data.get("registration_source")
    if isinstance(source, str) and source:
        host = source.rsplit(":", 1)[0].strip("[]")
        if host:
            configuration_url = f"http://{host}"

    return DeviceInfo(
        identifiers={(DOMAIN, entry_id)},
        name=device_name,
        manufacturer=manufacturer,
        model=model,
        sw_version=sw_version,
        serial_number=serial_number,
        configuration_url=configuration_url,
    )


class SipGoEntity(CoordinatorEntity[SipGoCoordinator]):
    """Base entity sharing device info and coordinator state access."""

    _attr_has_entity_name = True

    def __init__(self, coordinator: SipGoCoordinator, key: str) -> None:
        super().__init__(coordinator)
        self._attr_unique_id = f"{coordinator.entry_id}_{key}"

    @property
    def device_info(self) -> DeviceInfo:
        return build_device_info(self.coordinator.entry_id, self.coordinator.device_name, self.state_data)

    @property
    def state_data(self) -> dict[str, Any]:
        return self.coordinator.data or {}
