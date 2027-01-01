"""Config flow for SIPGo Indoor Station."""

from __future__ import annotations

from typing import Any

import voluptuous as vol

from homeassistant.config_entries import ConfigFlow, ConfigFlowResult

from .api import SipGoApiError, SipGoClient
from .const import CONF_NAME, CONF_URL, DEFAULT_NAME, DEFAULT_URL, DOMAIN


class SipGoConfigFlow(ConfigFlow, domain=DOMAIN):
    """Handle a config flow for SIPGo Indoor Station."""

    VERSION = 1

    async def async_step_user(self, user_input: dict[str, Any] | None = None) -> ConfigFlowResult:
        errors: dict[str, str] = {}

        if user_input is not None:
            url = user_input[CONF_URL].strip().rstrip("/")
            name = user_input[CONF_NAME].strip() or DEFAULT_NAME

            client = SipGoClient(self.hass, url)
            try:
                await client.async_get_state()
            except SipGoApiError:
                errors["base"] = "cannot_connect"
            else:
                await self.async_set_unique_id(url)
                self._abort_if_unique_id_configured()
                return self.async_create_entry(
                    title=name,
                    data={CONF_URL: url, CONF_NAME: name},
                )

        schema = vol.Schema(
            {
                vol.Required(CONF_URL, default=(user_input or {}).get(CONF_URL, DEFAULT_URL)): str,
                vol.Optional(CONF_NAME, default=(user_input or {}).get(CONF_NAME, DEFAULT_NAME)): str,
            }
        )
        return self.async_show_form(step_id="user", data_schema=schema, errors=errors)
