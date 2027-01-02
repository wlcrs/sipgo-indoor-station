"""Constants for the SIPGo Indoor Station integration."""

from __future__ import annotations

from homeassistant.const import Platform

DOMAIN = "sipgo_indoor_station"

CONF_URL = "url"
CONF_NAME = "name"
CONF_API_TOKEN = "api_token"

DEFAULT_URL = "http://sipgo-indoor-station:8080"
DEFAULT_NAME = "Doorbell"

PLATFORMS: list[Platform] = [
    Platform.BINARY_SENSOR,
    Platform.BUTTON,
    Platform.CAMERA,
    Platform.EVENT,
    Platform.SENSOR,
]
