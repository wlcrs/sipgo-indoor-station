"""Async HTTP/WebSocket client for the sipgo-indoor-station app."""

from __future__ import annotations

from typing import Any
from urllib.parse import urljoin, urlsplit

import aiohttp

from homeassistant.core import HomeAssistant
from homeassistant.helpers.aiohttp_client import async_get_clientsession


class SipGoApiError(Exception):
    """Raised when a request to sipgo-indoor-station fails."""


class SipGoAuthError(SipGoApiError):
    """Raised when authentication with sipgo-indoor-station fails."""


REQUEST_TIMEOUT = aiohttp.ClientTimeout(total=10)


def normalize_base_url(raw_url: str) -> str:
    """Validate and normalize an HTTP(S) base URL."""
    url = raw_url.strip().rstrip("/")
    parsed = urlsplit(url)
    if parsed.scheme not in {"http", "https"} or not parsed.netloc:
        raise ValueError(f"Expected an http:// or https:// URL, got {raw_url!r}")
    return url


class SipGoClient:
    """Thin async client for the sipgo-indoor-station HTTP and WebSocket API."""

    def __init__(self, hass: HomeAssistant, base_url: str, api_token: str | None = None) -> None:
        self.hass = hass
        self.base_url = base_url.rstrip("/")
        self.api_token = api_token.strip() if api_token else None

    @property
    def auth_headers(self) -> dict[str, str]:
        """Return HTTP/WebSocket authorization headers when a bearer token is configured."""
        if not self.api_token:
            return {}
        return {"Authorization": f"Bearer {self.api_token}"}

    @property
    def session(self) -> aiohttp.ClientSession:
        return async_get_clientsession(self.hass)

    def http_url(self, path: str) -> str:
        return urljoin(f"{self.base_url}/", path.lstrip("/"))

    def ws_url(self, path: str) -> str:
        url = self.http_url(path)
        parsed = urlsplit(url)
        if parsed.scheme == "https":
            return f"wss://{url.removeprefix('https://')}"
        if parsed.scheme == "http":
            return f"ws://{url.removeprefix('http://')}"
        raise ValueError(f"Unsupported URL scheme for WebSocket: {parsed.scheme!r}")

    async def async_get_state(self) -> dict[str, Any]:
        """Fetch current registration and call state."""
        url = self.http_url("/api/state")
        try:
            async with self.session.get(url, headers=self.auth_headers, timeout=REQUEST_TIMEOUT) as response:
                if response.status in (401, 403):
                    raise SipGoAuthError(f"GET /api/state unauthorized: {response.status}")
                if response.status >= 400:
                    body = await response.text()
                    raise SipGoApiError(f"GET /api/state failed: {response.status} {body}")
                payload = await response.json()
        except (aiohttp.ClientError, TimeoutError, ValueError) as err:
            raise SipGoApiError(f"GET /api/state failed: {err}") from err
        if not isinstance(payload, dict):
            raise SipGoApiError("GET /api/state returned non-object JSON")
        return payload

    async def async_get_webrtc_config(self) -> dict[str, Any]:
        """Fetch WebRTC ICE server configuration from the app."""
        url = self.http_url("/webrtc/config")
        try:
            async with self.session.get(url, headers=self.auth_headers, timeout=REQUEST_TIMEOUT) as response:
                if response.status in (401, 403):
                    raise SipGoAuthError(f"GET /webrtc/config unauthorized: {response.status}")
                if response.status >= 400:
                    body = await response.text()
                    raise SipGoApiError(f"GET /webrtc/config failed: {response.status} {body}")
                payload = await response.json()
        except (aiohttp.ClientError, TimeoutError, ValueError) as err:
            raise SipGoApiError(f"GET /webrtc/config failed: {err}") from err
        if not isinstance(payload, dict):
            raise SipGoApiError("GET /webrtc/config returned non-object JSON")
        return payload

    async def async_command(self, command: str) -> dict[str, Any]:
        """Send a call control command (answer, reject, hangup)."""
        url = self.http_url(f"/api/{command}")
        try:
            async with self.session.post(url, headers=self.auth_headers, timeout=REQUEST_TIMEOUT) as response:
                if response.status in (401, 403):
                    raise SipGoAuthError(f"POST /api/{command} unauthorized: {response.status}")
                try:
                    payload = await response.json()
                except (aiohttp.ContentTypeError, ValueError):
                    payload = {"ok": response.status < 400}
                if response.status >= 400:
                    reason = payload.get("reason") if isinstance(payload, dict) else ""
                    raise SipGoApiError(f"POST /api/{command} failed: {response.status} {reason}".strip())
        except (aiohttp.ClientError, TimeoutError) as err:
            raise SipGoApiError(f"POST /api/{command} failed: {err}") from err
        return payload if isinstance(payload, dict) else {"ok": True}
