"""Unit tests for the SIPGo Indoor Station API client."""

from __future__ import annotations

import aiohttp
from aiohttp import web
import pytest

from homeassistant.core import HomeAssistant

from custom_components.sipgo_indoor_station.api import (
    SipGoApiError,
    SipGoAuthError,
    SipGoClient,
    normalize_base_url,
)


def test_normalize_base_url() -> None:
    assert normalize_base_url(" http://127.0.0.1:8080/ ") == "http://127.0.0.1:8080"
    assert normalize_base_url("https://doorbell.local/") == "https://doorbell.local"
    for invalid in ("127.0.0.1:8080", "ftp://doorbell.local", "http://", ""):
        with pytest.raises(ValueError):
            normalize_base_url(invalid)


def test_ws_url_and_auth_headers(hass: HomeAssistant) -> None:
    client = SipGoClient(hass, "https://doorbell.local:8443/", " secret-token ")
    assert client.ws_url("/api/ws") == "wss://doorbell.local:8443/api/ws"
    assert client.auth_headers == {"Authorization": "Bearer secret-token"}

    plain = SipGoClient(hass, "http://127.0.0.1:8080")
    assert plain.ws_url("/webrtc/ws") == "ws://127.0.0.1:8080/webrtc/ws"
    assert plain.auth_headers == {}

    bad = SipGoClient(hass, "ftp://127.0.0.1:8080")
    with pytest.raises(ValueError):
        bad.ws_url("/api/ws")


MODE_KEY: web.AppKey[str] = web.AppKey("mode", str)


@pytest.mark.usefixtures("socket_enabled")
async def test_http_client_errors_and_auth(
    hass: HomeAssistant,
    aiohttp_client: object,
) -> None:
    seen_auth: list[str | None] = []

    async def state_handler(request: web.Request) -> web.Response:
        seen_auth.append(request.headers.get("Authorization"))
        mode = request.app[MODE_KEY]
        if mode == "ok":
            return web.json_response({"registered": True, "call_state": "idle"})
        if mode == "401":
            return web.json_response({"ok": False}, status=401)
        if mode == "500":
            return web.Response(text="internal-secret-traceback", status=500)
        if mode == "bad_json":
            return web.Response(text="not-json", content_type="application/json")
        return web.json_response(["not", "a", "dict"])

    async def command_handler(request: web.Request) -> web.Response:
        seen_auth.append(request.headers.get("Authorization"))
        mode = request.app[MODE_KEY]
        if mode == "bad_json":
            return web.Response(text="not-json", content_type="application/json", status=200)
        if mode == "401":
            return web.json_response({"ok": False}, status=401)
        return web.json_response({"ok": True})

    async def webrtc_config_handler(request: web.Request) -> web.Response:
        seen_auth.append(request.headers.get("Authorization"))
        return web.json_response({"iceServers": [{"urls": "stun:stun.example.com:3478"}]})

    app = web.Application()
    app[MODE_KEY] = "ok"
    app.router.add_get("/api/state", state_handler)
    app.router.add_get("/webrtc/config", webrtc_config_handler)
    app.router.add_post("/api/answer", command_handler)

    server = await aiohttp_client(app)  # type: ignore[operator]
    base_url = str(server.make_url("")).rstrip("/")
    client = SipGoClient(hass, base_url, "my-token")

    assert await client.async_get_state() == {"registered": True, "call_state": "idle"}
    assert await client.async_get_webrtc_config() == {
        "iceServers": [{"urls": "stun:stun.example.com:3478"}]
    }
    assert await client.async_command("answer") == {"ok": True}
    assert seen_auth == ["Bearer my-token", "Bearer my-token", "Bearer my-token"]

    app[MODE_KEY] = "401"
    with pytest.raises(SipGoAuthError):
        await client.async_get_state()
    with pytest.raises(SipGoAuthError):
        await client.async_command("answer")

    app[MODE_KEY] = "500"
    with pytest.raises(SipGoApiError) as err:
        await client.async_get_state()
    assert "internal-secret-traceback" not in str(err.value)
    assert "500" in str(err.value)

    app[MODE_KEY] = "bad_json"
    with pytest.raises(SipGoApiError):
        await client.async_get_state()
    assert await client.async_command("answer") == {"ok": True}

    app[MODE_KEY] = "list"
    with pytest.raises(SipGoApiError):
        await client.async_get_state()
