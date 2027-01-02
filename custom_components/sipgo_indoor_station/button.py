"""Buttons for SIPGo Indoor Station call control."""

from __future__ import annotations

from collections.abc import Callable
from dataclasses import dataclass
from typing import Any

from homeassistant.components.button import ButtonEntity, ButtonEntityDescription
from homeassistant.core import HomeAssistant
from homeassistant.exceptions import HomeAssistantError
from homeassistant.helpers.entity_platform import AddEntitiesCallback

from . import SipGoConfigEntry
from .api import SipGoApiError, SipGoCommand
from .const import DOMAIN
from .coordinator import SipGoCoordinator
from .entity import SipGoEntity


@dataclass(frozen=True, kw_only=True)
class SipGoButtonDescription(ButtonEntityDescription):
    """Describes a SIPGo call control button."""

    command: SipGoCommand
    available_fn: Callable[[dict[str, Any]], bool]


DESCRIPTIONS: tuple[SipGoButtonDescription, ...] = (
    SipGoButtonDescription(
        key="call",
        translation_key="call",
        command="call",
        available_fn=lambda state: (
            bool(state.get("registered")) and state.get("call_state") not in {"ringing", "answered"}
        ),
    ),
    SipGoButtonDescription(
        key="answer",
        translation_key="answer",
        command="answer",
        available_fn=lambda state: state.get("call_state") == "ringing",
    ),
    SipGoButtonDescription(
        key="reject",
        translation_key="reject",
        command="reject",
        available_fn=lambda state: state.get("call_state") == "ringing",
    ),
    SipGoButtonDescription(
        key="hangup",
        translation_key="hangup",
        command="hangup",
        available_fn=lambda state: state.get("call_state") == "answered",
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

    entity_description: SipGoButtonDescription  # ty: ignore[incompatible-mutable-override]

    def __init__(self, coordinator: SipGoCoordinator, description: SipGoButtonDescription) -> None:
        super().__init__(coordinator, description.key)
        self.entity_description = description

    @property
    def available(self) -> bool:
        return super().available and self.entity_description.available_fn(self.state_data)

    async def async_press(self) -> None:
        try:
            await self.coordinator.client.async_command(self.entity_description.command)
        except SipGoApiError as err:
            raise HomeAssistantError(
                translation_domain=DOMAIN,
                translation_key="command_failed",
                translation_placeholders={"command": self.entity_description.command},
            ) from err
