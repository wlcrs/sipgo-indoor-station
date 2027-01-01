"""Buttons for SIPGo Indoor Station call control."""

from __future__ import annotations

from dataclasses import dataclass

from homeassistant.components.button import ButtonEntity, ButtonEntityDescription
from homeassistant.core import HomeAssistant
from homeassistant.exceptions import HomeAssistantError
from homeassistant.helpers.entity_platform import AddEntitiesCallback

from . import SipGoConfigEntry
from .api import SipGoApiError
from .coordinator import SipGoCoordinator
from .entity import SipGoEntity


@dataclass(frozen=True, kw_only=True)
class SipGoButtonDescription(ButtonEntityDescription):
    """Describes a SIPGo call control button."""

    command: str


DESCRIPTIONS: tuple[SipGoButtonDescription, ...] = (
    SipGoButtonDescription(
        key="call",
        translation_key="call",
        command="call",
    ),
    SipGoButtonDescription(
        key="answer",
        translation_key="answer",
        command="answer",
    ),
    SipGoButtonDescription(
        key="reject",
        translation_key="reject",
        command="reject",
    ),
    SipGoButtonDescription(
        key="hangup",
        translation_key="hangup",
        command="hangup",
    ),
)


async def async_setup_entry(
    hass: HomeAssistant,
    entry: SipGoConfigEntry,
    async_add_entities: AddEntitiesCallback,
) -> None:
    """Set up buttons."""
    coordinator = entry.runtime_data.coordinator
    async_add_entities(SipGoButton(coordinator, desc) for desc in DESCRIPTIONS)


class SipGoButton(SipGoEntity, ButtonEntity):
    """Button that invokes a SIP call control endpoint on sipgo-indoor-station."""

    entity_description: SipGoButtonDescription

    def __init__(self, coordinator: SipGoCoordinator, description: SipGoButtonDescription) -> None:
        super().__init__(coordinator, description.key)
        self.entity_description = description

    async def async_press(self) -> None:
        try:
            await self.coordinator.client.async_command(self.entity_description.command)
        except SipGoApiError as err:
            raise HomeAssistantError(str(err)) from err
