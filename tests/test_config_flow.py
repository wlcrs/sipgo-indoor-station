"""Unit tests for the SIPGo Indoor Station config flow."""

from __future__ import annotations

from unittest.mock import AsyncMock, patch

from custom_components.sipgo_indoor_station.api import SipGoApiError, SipGoAuthError
from custom_components.sipgo_indoor_station.const import CONF_API_TOKEN, DOMAIN
from homeassistant.config_entries import SOURCE_HASSIO, SOURCE_USER
from homeassistant.const import CONF_NAME, CONF_URL
from homeassistant.core import HomeAssistant
from homeassistant.data_entry_flow import FlowResultType
from homeassistant.helpers.service_info.hassio import HassioServiceInfo
from pytest_homeassistant.common import MockConfigEntry


async def test_user_flow_validation_and_success(hass: HomeAssistant) -> None:
    result = await hass.config_entries.flow.async_init(DOMAIN, context={"source": SOURCE_USER})
    assert result["type"] is FlowResultType.FORM
    assert result["step_id"] == "user"

    # Invalid URL scheme
    result = await hass.config_entries.flow.async_configure(
        result["flow_id"],
        {CONF_URL: "doorbell:8080", CONF_NAME: "Doorbell"},
    )
    assert result["type"] is FlowResultType.FORM
    assert result["errors"] == {"base": "invalid_url"}

    # Auth error
    with patch(
        "custom_components.sipgo_indoor_station.config_flow.SipGoClient.async_get_state",
        side_effect=SipGoAuthError("401"),
    ):
        result = await hass.config_entries.flow.async_configure(
            result["flow_id"],
            {CONF_URL: "http://127.0.0.1:8080", CONF_NAME: "Doorbell", CONF_API_TOKEN: "bad"},
        )
    assert result["errors"] == {"base": "invalid_auth"}

    # Connection error
    with patch(
        "custom_components.sipgo_indoor_station.config_flow.SipGoClient.async_get_state",
        side_effect=SipGoApiError("boom"),
    ):
        result = await hass.config_entries.flow.async_configure(
            result["flow_id"],
            {CONF_URL: "http://127.0.0.1:8080", CONF_NAME: "Doorbell"},
        )
    assert result["errors"] == {"base": "cannot_connect"}

    # Unexpected error
    with patch(
        "custom_components.sipgo_indoor_station.config_flow.SipGoClient.async_get_state",
        side_effect=RuntimeError("boom"),
    ):
        result = await hass.config_entries.flow.async_configure(
            result["flow_id"],
            {CONF_URL: "http://127.0.0.1:8080", CONF_NAME: "Doorbell"},
        )
    assert result["errors"] == {"base": "unknown"}

    # Success with token
    with (
        patch(
            "custom_components.sipgo_indoor_station.config_flow.SipGoClient.async_get_state",
            new=AsyncMock(return_value={"registered": False, "call_state": "idle"}),
        ),
        patch(
            "custom_components.sipgo_indoor_station.async_setup_entry",
            return_value=True,
        ),
    ):
        result = await hass.config_entries.flow.async_configure(
            result["flow_id"],
            {CONF_URL: "http://127.0.0.1:8080/", CONF_NAME: "Front Door", CONF_API_TOKEN: "tok123"},
        )
    assert result["type"] is FlowResultType.CREATE_ENTRY
    assert result["data"] == {
        CONF_URL: "http://127.0.0.1:8080",
        CONF_NAME: "Front Door",
        CONF_API_TOKEN: "tok123",
    }


async def test_hassio_discovery_uuid_updates_and_dedup(hass: HomeAssistant) -> None:
    # Missing host aborts with invalid_discovery_info.
    bad = await hass.config_entries.flow.async_init(
        DOMAIN,
        context={"source": SOURCE_HASSIO},
        data=HassioServiceInfo(config={}, name="SIPGo", slug="sipgo", uuid="u-bad"),
    )
    assert bad["type"] is FlowResultType.ABORT
    assert bad["reason"] == "invalid_discovery_info"

    # Discovery without username omits awkward "(-)" suffix.
    disc = await hass.config_entries.flow.async_init(
        DOMAIN,
        context={"source": SOURCE_HASSIO},
        data=HassioServiceInfo(
            config={"host": "app-host", "port": 8080, "token": "app-token"},
            name="SIPGo",
            slug="sipgo",
            uuid="disc-uuid-1",
        ),
    )
    assert disc["type"] is FlowResultType.FORM
    assert disc["description_placeholders"] is not None
    assert disc["description_placeholders"]["username_suffix"] == ""

    with (
        patch(
            "custom_components.sipgo_indoor_station.config_flow.SipGoClient.async_get_state",
            new=AsyncMock(return_value={"registered": True, "call_state": "idle"}),
        ),
        patch("custom_components.sipgo_indoor_station.async_setup_entry", return_value=True),
    ):
        created = await hass.config_entries.flow.async_configure(
            disc["flow_id"],
            {CONF_NAME: "Gate"},
        )
    assert created["type"] is FlowResultType.CREATE_ENTRY
    entry = created["result"]
    assert entry.unique_id == "disc-uuid-1"
    assert entry.data == {
        CONF_URL: "http://app-host:8080",
        CONF_NAME: "Gate",
        CONF_API_TOKEN: "app-token",
    }

    # Rediscovery with same UUID updates URL and token.
    redisc = await hass.config_entries.flow.async_init(
        DOMAIN,
        context={"source": SOURCE_HASSIO},
        data=HassioServiceInfo(
            config={"host": "app-host-new", "port": 8081, "token": "app-token-2"},
            name="SIPGo",
            slug="sipgo",
            uuid="disc-uuid-1",
        ),
    )
    assert redisc["type"] is FlowResultType.ABORT
    assert redisc["reason"] == "already_configured"
    assert entry.data[CONF_URL] == "http://app-host-new:8081"
    assert entry.data[CONF_API_TOKEN] == "app-token-2"

    # Discovery with different UUID but matching URL deduplicates.
    dup = await hass.config_entries.flow.async_init(
        DOMAIN,
        context={"source": SOURCE_HASSIO},
        data=HassioServiceInfo(
            config={"host": "app-host-new", "port": 8081},
            name="SIPGo",
            slug="sipgo",
            uuid="disc-uuid-2",
        ),
    )
    assert dup["type"] is FlowResultType.ABORT
    assert dup["reason"] == "already_configured"


async def test_reconfigure_flow_updates_and_clears_token(hass: HomeAssistant) -> None:
    entry = MockConfigEntry(
        domain=DOMAIN,
        title="Doorbell",
        data={CONF_URL: "http://old:8080", CONF_NAME: "Doorbell", CONF_API_TOKEN: "old-tok"},
        unique_id="http://old:8080",
    )
    entry.add_to_hass(hass)

    result = await entry.start_reconfigure_flow(hass)
    assert result["type"] is FlowResultType.FORM
    assert result["step_id"] == "reconfigure"

    result = await hass.config_entries.flow.async_configure(
        result["flow_id"],
        {CONF_URL: "bad-url", CONF_NAME: "Doorbell", CONF_API_TOKEN: ""},
    )
    assert result["errors"] == {"base": "invalid_url"}

    with (
        patch(
            "custom_components.sipgo_indoor_station.config_flow.SipGoClient.async_get_state",
            new=AsyncMock(return_value={"registered": False, "call_state": "idle"}),
        ),
        patch("custom_components.sipgo_indoor_station.async_setup_entry", return_value=True),
    ):
        result = await hass.config_entries.flow.async_configure(
            result["flow_id"],
            {CONF_URL: "http://new:8080/", CONF_NAME: "Side Door", CONF_API_TOKEN: ""},
        )
    assert result["type"] is FlowResultType.ABORT
    assert result["reason"] == "reconfigure_successful"
    assert entry.title == "Side Door"
    assert entry.data == {CONF_URL: "http://new:8080", CONF_NAME: "Side Door"}
