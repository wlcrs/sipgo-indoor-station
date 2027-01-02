"""Config flow for SIPGo Indoor Station."""

from __future__ import annotations

import logging
from typing import Any

import probatio
from homeassistant.config_entries import ConfigFlow, ConfigFlowResult
from homeassistant.const import CONF_NAME, CONF_URL
from homeassistant.helpers.service_info.hassio import HassioServiceInfo

from .api import SipGoApiError, SipGoAuthError, SipGoClient, normalize_base_url
from .const import CONF_API_TOKEN, DEFAULT_NAME, DEFAULT_URL, DOMAIN

_LOGGER = logging.getLogger(__name__)


class SipGoConfigFlow(ConfigFlow, domain=DOMAIN):
    """Handle a config flow for SIPGo Indoor Station."""

    VERSION = 1

    def __init__(self) -> None:
        self._discovered_url: str | None = None
        self._discovered_username: str = ""
        self._discovered_token: str | None = None

    async def async_step_user(self, user_input: dict[str, Any] | None = None) -> ConfigFlowResult:
        errors: dict[str, str] = {}

        if user_input is not None:
            name = (user_input.get(CONF_NAME) or DEFAULT_NAME).strip() or DEFAULT_NAME
            api_token = (user_input.get(CONF_API_TOKEN) or "").strip() or None
            try:
                url = normalize_base_url(user_input[CONF_URL])
            except ValueError:
                errors["base"] = "invalid_url"
            else:
                client = SipGoClient(self.hass, url, api_token)
                try:
                    await client.async_get_state()
                except SipGoAuthError:
                    errors["base"] = "invalid_auth"
                except SipGoApiError:
                    errors["base"] = "cannot_connect"
                except Exception:
                    _LOGGER.exception("Unexpected error connecting to %s", url)
                    errors["base"] = "unknown"
                else:
                    await self.async_set_unique_id(url)
                    self._abort_if_unique_id_configured()
                    data: dict[str, Any] = {CONF_URL: url, CONF_NAME: name}
                    if api_token:
                        data[CONF_API_TOKEN] = api_token
                    return self.async_create_entry(title=name, data=data)

        schema = probatio.Schema(
            {
                probatio.Required(CONF_URL, default=(user_input or {}).get(CONF_URL, DEFAULT_URL)): str,
                probatio.Optional(CONF_NAME, default=(user_input or {}).get(CONF_NAME, DEFAULT_NAME)): str,
                probatio.Optional(CONF_API_TOKEN, default=(user_input or {}).get(CONF_API_TOKEN, "")): str,
            }
        )
        return self.async_show_form(step_id="user", data_schema=schema, errors=errors)

    async def async_step_hassio(self, discovery_info: HassioServiceInfo) -> ConfigFlowResult:
        """Handle discovery from the SIPGo Indoor Station Home Assistant app."""
        host = discovery_info.config.get("host")
        port = discovery_info.config.get("port", 8080)
        if not host:
            return self.async_abort(reason="invalid_discovery_info")

        url = f"http://{host}:{port}"
        raw_token = discovery_info.config.get("token")
        token = raw_token.strip() if isinstance(raw_token, str) and raw_token.strip() else None
        updates: dict[str, Any] = {CONF_URL: url}
        if token:
            updates[CONF_API_TOKEN] = token

        await self.async_set_unique_id(discovery_info.uuid)
        self._abort_if_unique_id_configured(updates=updates)
        self._async_abort_entries_match({CONF_URL: url})

        self._discovered_url = url
        self._discovered_username = str(discovery_info.config.get("username") or "")
        self._discovered_token = token
        label = f"{DEFAULT_NAME} ({self._discovered_username})" if self._discovered_username else DEFAULT_NAME
        self.context["title_placeholders"] = {"name": label}
        return await self.async_step_hassio_confirm()

    async def async_step_hassio_confirm(self, user_input: dict[str, Any] | None = None) -> ConfigFlowResult:
        """Confirm adding the discovered SIPGo Indoor Station app."""
        assert self._discovered_url is not None
        errors: dict[str, str] = {}

        if user_input is not None:
            name = (user_input.get(CONF_NAME) or DEFAULT_NAME).strip() or DEFAULT_NAME
            client = SipGoClient(self.hass, self._discovered_url, self._discovered_token)
            try:
                await client.async_get_state()
            except SipGoAuthError:
                errors["base"] = "invalid_auth"
            except SipGoApiError:
                errors["base"] = "cannot_connect"
            except Exception:
                _LOGGER.exception("Unexpected error connecting to %s", self._discovered_url)
                errors["base"] = "unknown"
            else:
                data: dict[str, Any] = {CONF_URL: self._discovered_url, CONF_NAME: name}
                if self._discovered_token:
                    data[CONF_API_TOKEN] = self._discovered_token
                return self.async_create_entry(title=name, data=data)

        default_name = (user_input or {}).get(CONF_NAME, DEFAULT_NAME)
        return self.async_show_form(
            step_id="hassio_confirm",
            data_schema=probatio.Schema({probatio.Optional(CONF_NAME, default=default_name): str}),
            description_placeholders={
                "url": self._discovered_url,
                "username_suffix": f" ({self._discovered_username})" if self._discovered_username else "",
            },
            errors=errors,
        )

    async def async_step_reconfigure(
        self,
        user_input: dict[str, Any] | None = None,
    ) -> ConfigFlowResult:
        """Handle reconfiguration of an existing SIPGo Indoor Station entry."""
        entry = self._get_reconfigure_entry()
        errors: dict[str, str] = {}

        if user_input is not None:
            name = (user_input.get(CONF_NAME) or DEFAULT_NAME).strip() or DEFAULT_NAME
            api_token = (user_input.get(CONF_API_TOKEN) or "").strip() or None
            try:
                url = normalize_base_url(user_input[CONF_URL])
            except ValueError:
                errors["base"] = "invalid_url"
            else:
                client = SipGoClient(self.hass, url, api_token)
                try:
                    await client.async_get_state()
                except SipGoAuthError:
                    errors["base"] = "invalid_auth"
                except SipGoApiError:
                    errors["base"] = "cannot_connect"
                except Exception:
                    _LOGGER.exception("Unexpected error connecting to %s", url)
                    errors["base"] = "unknown"
                else:
                    new_data = dict(entry.data)
                    new_data[CONF_URL] = url
                    new_data[CONF_NAME] = name
                    if api_token:
                        new_data[CONF_API_TOKEN] = api_token
                    else:
                        new_data.pop(CONF_API_TOKEN, None)
                    return self.async_update_reload_and_abort(
                        entry,
                        title=name,
                        data=new_data,
                    )

        suggested = user_input or {
            CONF_URL: entry.data.get(CONF_URL, DEFAULT_URL),
            CONF_NAME: entry.data.get(CONF_NAME, DEFAULT_NAME),
            CONF_API_TOKEN: entry.data.get(CONF_API_TOKEN, ""),
        }
        schema = self.add_suggested_values_to_schema(
            probatio.Schema(
                {
                    probatio.Required(CONF_URL): str,
                    probatio.Optional(CONF_NAME): str,
                    probatio.Optional(CONF_API_TOKEN): str,
                }
            ),
            suggested,
        )
        return self.async_show_form(step_id="reconfigure", data_schema=schema, errors=errors)
