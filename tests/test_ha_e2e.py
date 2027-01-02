"""End-to-end tests wiring a simulated Dahua doorbell -> sipgo-indoor-station -> Home Assistant Core."""

from __future__ import annotations

import asyncio
import hashlib
import os
import re
import socket
import subprocess
import time
from pathlib import Path
from typing import Any

import aiohttp
import pytest
from custom_components.sipgo_indoor_station.const import DOMAIN
from homeassistant.components.camera import WebRTCError
from homeassistant.components.camera.const import DATA_COMPONENT as CAMERA_DATA_COMPONENT
from homeassistant.config_entries import SOURCE_HASSIO
from homeassistant.const import CONF_NAME, CONF_URL
from homeassistant.core import HomeAssistant
from homeassistant.data_entry_flow import FlowResultType
from homeassistant.helpers import device_registry as dr
from homeassistant.helpers.entity_component import EntityComponent
from homeassistant.helpers.service_info.hassio import HassioServiceInfo
from pytest_homeassistant.common import MockConfigEntry

REPO_ROOT = Path(__file__).resolve().parents[1]
DEFAULT_BINARY = REPO_ROOT / "sipgo_indoor_station" / "sipgo-indoor-station"


def _free_port(kind: int) -> int:
    with socket.socket(socket.AF_INET, kind) as sock:
        sock.bind(("127.0.0.1", 0))
        return int(sock.getsockname()[1])


def _md5_hex(value: str) -> str:
    return hashlib.md5(value.encode("utf-8")).hexdigest()


def _parse_digest_nonce(www_auth: str) -> str:
    match = re.search(r'nonce="([^"]+)"', www_auth)
    assert match, f"missing nonce in WWW-Authenticate: {www_auth!r}"
    return match.group(1)


def _calc_digest_auth(
    method: str,
    username: str,
    realm: str,
    password: str,
    uri: str,
    nonce: str,
    qop: str = "auth",
    nc: str = "00000001",
    cnonce: str = "hae2ecnonce",
) -> str:
    ha1 = _md5_hex(f"{username}:{realm}:{password}")
    ha2 = _md5_hex(f"{method}:{uri}")
    resp = _md5_hex(f"{ha1}:{nonce}:{nc}:{cnonce}:{qop}:{ha2}")
    return (
        f'Digest username="{username}", realm="{realm}", nonce="{nonce}", '
        f'uri="{uri}", qop={qop}, nc={nc}, cnonce="{cnonce}", '
        f'response="{resp}", algorithm=MD5'
    )


async def _wait_for_http_ready(base_url: str, timeout: float = 10.0) -> None:
    deadline = time.monotonic() + timeout
    async with aiohttp.ClientSession() as session:
        while time.monotonic() < deadline:
            try:
                async with session.get(f"{base_url}/healthz") as resp:
                    if resp.status == 200:
                        return
            except aiohttp.ClientError:
                pass
            await asyncio.sleep(0.05)
    raise AssertionError(f"sipgo-indoor-station did not become ready at {base_url}")


async def _wait_for_state(
    hass: HomeAssistant,
    entity_id: str,
    expected: str,
    timeout: float = 5.0,
) -> None:
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        st = hass.states.get(entity_id)
        if st is not None and st.state == expected:
            return
        await asyncio.sleep(0.05)
    current = hass.states.get(entity_id)
    raise AssertionError(
        f"Timed out waiting for {entity_id} == {expected!r} (current: {current.state if current else None!r})"
    )


def _recv_sip(sock: socket.socket, timeout: float = 4.0) -> str:
    sock.settimeout(timeout)
    data, _ = sock.recvfrom(8192)
    return data.decode("utf-8", errors="replace")


def _extract_www_authenticate(sip_msg: str) -> str:
    for line in sip_msg.split("\r\n"):
        if line.lower().startswith("www-authenticate:"):
            return line.split(":", 1)[1].strip()
    raise AssertionError(f"No WWW-Authenticate header in:\n{sip_msg}")


def _extract_tag(sip_msg: str, header_name: str) -> str:
    prefix = f"{header_name.lower()}:"
    for line in sip_msg.split("\r\n"):
        if line.lower().startswith(prefix) and "tag=" in line.lower():
            idx = line.lower().index("tag=")
            return line[idx + 4 :].split(";", 1)[0].strip()
    return ""


@pytest.mark.usefixtures("socket_enabled")
async def test_doorbell_wired_into_home_assistant(hass: HomeAssistant) -> None:
    """Exercise real UDP Dahua doorbell -> sipgo-indoor-station -> HA Core entities."""
    binary = Path(os.environ.get("SIPGO_BINARY", str(DEFAULT_BINARY)))
    if not binary.exists():
        pytest.fail(f"sipgo-indoor-station binary not found at {binary}; build it or set SIPGO_BINARY")

    sip_port = _free_port(socket.SOCK_DGRAM)
    http_port = _free_port(socket.SOCK_STREAM)
    rtp_base = _free_port(socket.SOCK_DGRAM)
    if rtp_base > 65500:
        rtp_base = 45000

    env = {
        **os.environ,
        "LISTEN_ADDRESS": "127.0.0.1",
        "LOCAL_ADDRESS": "127.0.0.1",
        "SIP_PORT": str(sip_port),
        "SIP_REALM": "127.0.0.1",
        "SIP_USERNAME": "8001",
        "SIP_PASSWORD": "secret",
        "RTP_PORT_MIN": str(rtp_base),
        "RTP_PORT_MAX": str(rtp_base + 20),
        "HTTP_PORT": str(http_port),
        "LOG_LEVEL": "debug",
    }
    proc = subprocess.Popen(
        [str(binary)],
        env=env,
        stdout=subprocess.PIPE,
        stderr=subprocess.STDOUT,
    )

    door_sock = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    door_sock.bind(("127.0.0.1", 0))
    door_sip_port = int(door_sock.getsockname()[1])
    door_audio_port = _free_port(socket.SOCK_DGRAM)
    door_video_port = _free_port(socket.SOCK_DGRAM)
    server_addr = ("127.0.0.1", sip_port)
    base_url = f"http://127.0.0.1:{http_port}"
    req_uri = f"sip:127.0.0.1:{sip_port}"

    entry = MockConfigEntry(
        domain=DOMAIN,
        title="Doorbell",
        data={CONF_URL: base_url, CONF_NAME: "Doorbell"},
        unique_id=base_url,
    )

    try:
        await _wait_for_http_ready(base_url)

        entry.add_to_hass(hass)
        assert await hass.config_entries.async_setup(entry.entry_id)
        await hass.async_block_till_done()

        # Wait until the coordinator's /api/ws task attaches.
        coordinator = entry.runtime_data.coordinator
        deadline = time.monotonic() + 5.0
        while time.monotonic() < deadline:
            if coordinator.data is not None and coordinator._ws_task is not None:
                break
            await asyncio.sleep(0.02)

        # Initial idle entity states.
        await _wait_for_state(hass, "binary_sensor.doorbell_registered", "off")
        await _wait_for_state(hass, "binary_sensor.doorbell_ringing", "off")
        await _wait_for_state(hass, "binary_sensor.doorbell_in_call", "off")
        await _wait_for_state(hass, "sensor.doorbell_call_state", "idle")

        camera_comp: EntityComponent[Any] = hass.data[CAMERA_DATA_COMPONENT]
        camera_entity = camera_comp.get_entity("camera.doorbell")
        assert camera_entity is not None
        assert camera_entity.camera_entity_capabilities.two_way_audio is True

        # Opening WebRTC while idle should emit a clean WebRTCError.
        webrtc_msgs: list[Any] = []
        await camera_entity.async_handle_async_webrtc_offer(
            "v=0\r\n",
            "idle-session",
            webrtc_msgs.append,
        )
        assert len(webrtc_msgs) == 1
        assert isinstance(webrtc_msgs[0], WebRTCError)
        assert webrtc_msgs[0].code == "no_active_call"

        # 1. Dahua REGISTER -> 401 -> Digest REGISTER -> 200 OK
        reg1 = "\r\n".join(
            [
                f"REGISTER {req_uri} SIP/2.0",
                "Call-ID: ha-e2e-reg-1",
                f"Contact: <sip:8001@127.0.0.1:{door_sip_port}>",
                "Content-Length: 0",
                "CSeq: 1 REGISTER",
                "Expires: 60",
                f"From: <sip:8001@127.0.0.1:{sip_port}>;tag=regtag",
                "Max-Forwards: 70",
                "PhoneState: 0",
                f"To: <sip:8001@127.0.0.1:{sip_port}>",
                "User-Agent: Dahua UAC/3.0 VTO2202F-P-S2 V4.511.0.0",
                f"Via: SIP/2.0/UDP 127.0.0.1:{door_sip_port};rport;branch=z9hG4bKreg1",
                "",
                "",
            ]
        )
        door_sock.sendto(reg1.encode(), server_addr)
        resp401 = await asyncio.to_thread(_recv_sip, door_sock)
        assert "401 Unauthorized" in resp401

        nonce = _parse_digest_nonce(_extract_www_authenticate(resp401))
        auth_hdr = _calc_digest_auth("REGISTER", "8001", "127.0.0.1", "secret", req_uri, nonce)
        reg2 = "\r\n".join(
            [
                f"REGISTER {req_uri} SIP/2.0",
                "Call-ID: ha-e2e-reg-1",
                f"Contact: <sip:8001@127.0.0.1:{door_sip_port}>",
                f"Authorization: {auth_hdr}",
                "Content-Length: 0",
                "CSeq: 2 REGISTER",
                "Expires: 60",
                f"From: <sip:8001@127.0.0.1:{sip_port}>;tag=regtag",
                "Max-Forwards: 70",
                "PhoneState: 0",
                f"To: <sip:8001@127.0.0.1:{sip_port}>",
                "User-Agent: Dahua UAC/3.0 VTO2202F-P-S2 V4.511.0.0 SN:8F037BEPAJ9C8FA",
                f"Via: SIP/2.0/UDP 127.0.0.1:{door_sip_port};rport;branch=z9hG4bKreg2",
                "",
                "",
            ]
        )
        door_sock.sendto(reg2.encode(), server_addr)
        resp200 = await asyncio.to_thread(_recv_sip, door_sock)
        assert "200 OK" in resp200

        # State pushes into HA via /api/ws, including parsed device info.
        await _wait_for_state(hass, "binary_sensor.doorbell_registered", "on")
        device_reg = dr.async_get(hass)
        device = device_reg.async_get_device_by_identifier((DOMAIN, entry.entry_id), entry.entry_id)
        assert device is not None
        assert device.manufacturer == "Dahua"
        assert device.model == "VTO2202F-P-S2"
        assert device.sw_version == "V4.511.0.0"
        assert device.serial_number == "8F037BEPAJ9C8FA"
        assert device.configuration_url == "http://127.0.0.1"

        # 2. Doorbell rings (INVITE with PCMA/PCMU + H.264)
        sdp_offer = "\r\n".join(
            [
                "v=0",
                "o=- 1 1 IN IP4 127.0.0.1",
                "s=Dahua",
                "c=IN IP4 127.0.0.1",
                "t=0 0",
                f"m=audio {door_audio_port} RTP/AVP 8 0",
                "a=rtpmap:8 PCMA/8000",
                "a=rtpmap:0 PCMU/8000",
                "a=sendrecv",
                f"m=video {door_video_port} RTP/AVP 96",
                "a=rtpmap:96 H264/90000",
                "a=fmtp:96 profile-level-id=42001f;packetization-mode=1",
                "a=sendonly",
                "",
            ]
        )
        invite1 = "\r\n".join(
            [
                f"INVITE {req_uri} SIP/2.0",
                "Call-ID: ha-e2e-call-1",
                f"Contact: <sip:8001@127.0.0.1:{door_sip_port}>",
                "Content-Type: application/sdp",
                f"Content-Length: {len(sdp_offer)}",
                "CSeq: 1 INVITE",
                f"From: <sip:8001@127.0.0.1:{sip_port}>;tag=inv1",
                "Max-Forwards: 70",
                f"To: <sip:door@127.0.0.1:{sip_port}>",
                f"Via: SIP/2.0/UDP 127.0.0.1:{door_sip_port};rport;branch=z9hG4bKinv1",
                "",
                sdp_offer,
            ]
        )
        door_sock.sendto(invite1.encode(), server_addr)

        got_180 = False
        tag_180 = ""
        while not got_180:
            msg = await asyncio.to_thread(_recv_sip, door_sock)
            if "180 Ringing" in msg:
                got_180 = True
                tag_180 = _extract_tag(msg, "to")
            else:
                assert "100 Trying" in msg, f"unexpected response: {msg}"

        await _wait_for_state(hass, "binary_sensor.doorbell_ringing", "on")
        await _wait_for_state(hass, "sensor.doorbell_call_state", "ringing")
        await _wait_for_state(hass, "sensor.doorbell_audio_codec", "PCMA")
        assert camera_entity.camera_entity_capabilities.two_way_audio is True

        # 3. Answer call from Home Assistant button entity
        await hass.services.async_call(
            "button",
            "press",
            {"entity_id": "button.doorbell_answer"},
            blocking=True,
        )
        inv200 = await asyncio.to_thread(_recv_sip, door_sock)
        assert "200 OK" in inv200
        assert "m=audio " in inv200 and "RTP/AVP 8" in inv200
        assert "m=video " in inv200 and "RTP/AVP 96" in inv200
        to_tag = _extract_tag(inv200, "to")
        assert tag_180 and to_tag == tag_180

        # Doorbell sends ACK -> HA sees in_call=on
        ack = "\r\n".join(
            [
                f"ACK {req_uri} SIP/2.0",
                "Call-ID: ha-e2e-call-1",
                "Content-Length: 0",
                "CSeq: 1 ACK",
                f"From: <sip:8001@127.0.0.1:{sip_port}>;tag=inv1",
                "Max-Forwards: 70",
                f"To: <sip:door@127.0.0.1:{sip_port}>;tag={to_tag}",
                f"Via: SIP/2.0/UDP 127.0.0.1:{door_sip_port};rport;branch=z9hG4bKack1",
                "",
                "",
            ]
        )
        door_sock.sendto(ack.encode(), server_addr)
        await _wait_for_state(hass, "binary_sensor.doorbell_in_call", "on")
        await _wait_for_state(hass, "sensor.doorbell_call_state", "answered")
        assert camera_entity.camera_entity_capabilities.two_way_audio is True

        # 4. Hang up from Home Assistant button entity
        hangup_task = asyncio.create_task(
            hass.services.async_call(
                "button",
                "press",
                {"entity_id": "button.doorbell_hang_up"},
                blocking=True,
            )
        )
        bye_msg = await asyncio.to_thread(_recv_sip, door_sock)
        assert bye_msg.startswith("BYE ")
        assert _extract_tag(bye_msg, "from") == to_tag
        # Reply 200 OK to BYE so Dialog.Bye() completes immediately.
        bye_headers = [
            line
            for line in bye_msg.split("\r\n")
            if line.lower().startswith(("via:", "from:", "to:", "call-id:", "cseq:"))
        ]
        bye_ok = "\r\n".join(["SIP/2.0 200 OK", *bye_headers, "Content-Length: 0", "", ""])
        door_sock.sendto(bye_ok.encode(), server_addr)
        await hangup_task
        await _wait_for_state(hass, "binary_sensor.doorbell_in_call", "off")
        await _wait_for_state(hass, "sensor.doorbell_call_state", "ended")
        assert camera_entity.camera_entity_capabilities.two_way_audio is True

        # 5. Second call rejected from Home Assistant button entity
        invite2 = "\r\n".join(
            [
                f"INVITE {req_uri} SIP/2.0",
                "Call-ID: ha-e2e-call-2",
                f"Contact: <sip:8001@127.0.0.1:{door_sip_port}>",
                "Content-Type: application/sdp",
                f"Content-Length: {len(sdp_offer)}",
                "CSeq: 2 INVITE",
                f"From: <sip:8001@127.0.0.1:{sip_port}>;tag=inv2",
                "Max-Forwards: 70",
                f"To: <sip:door@127.0.0.1:{sip_port}>",
                f"Via: SIP/2.0/UDP 127.0.0.1:{door_sip_port};rport;branch=z9hG4bKinv2",
                "",
                sdp_offer,
            ]
        )
        door_sock.sendto(invite2.encode(), server_addr)
        got_180 = False
        while not got_180:
            msg = await asyncio.to_thread(_recv_sip, door_sock)
            if "180 Ringing" in msg:
                got_180 = True
        await _wait_for_state(hass, "binary_sensor.doorbell_ringing", "on")

        await hass.services.async_call(
            "button",
            "press",
            {"entity_id": "button.doorbell_reject"},
            blocking=True,
        )
        rej_msg = await asyncio.to_thread(_recv_sip, door_sock)
        assert "486 Busy Here" in rej_msg
        await _wait_for_state(hass, "sensor.doorbell_call_state", "rejected")
        await _wait_for_state(hass, "binary_sensor.doorbell_ringing", "off")
    finally:
        await hass.config_entries.async_unload(entry.entry_id)
        await hass.async_block_till_done()
        door_sock.close()
        proc.terminate()
        try:
            proc.wait(timeout=3)
        except subprocess.TimeoutExpired:
            proc.kill()
            proc.wait(timeout=3)


@pytest.mark.usefixtures("socket_enabled")
async def test_hassio_discovery_config_flow(hass: HomeAssistant) -> None:
    """Verify Supervisor discovery triggers hassio_confirm and creates the entry."""
    binary = Path(os.environ.get("SIPGO_BINARY", str(DEFAULT_BINARY)))
    http_port = _free_port(socket.SOCK_STREAM)
    sip_port = _free_port(socket.SOCK_DGRAM)
    proc = subprocess.Popen(
        [str(binary)],
        env={
            **os.environ,
            "LISTEN_ADDRESS": "127.0.0.1",
            "LOCAL_ADDRESS": "127.0.0.1",
            "SIP_PORT": str(sip_port),
            "HTTP_PORT": str(http_port),
        },
        stdout=subprocess.PIPE,
        stderr=subprocess.STDOUT,
    )
    base_url = f"http://127.0.0.1:{http_port}"
    try:
        await _wait_for_http_ready(base_url)

        discovery_info = HassioServiceInfo(
            config={"host": "127.0.0.1", "port": http_port, "username": "8001"},
            name="SIPGo Indoor Station",
            slug="sipgo_indoor_station",
            uuid="test-uuid-1",
        )
        result = await hass.config_entries.flow.async_init(
            DOMAIN,
            context={"source": SOURCE_HASSIO},
            data=discovery_info,
        )
        assert result["type"] is FlowResultType.FORM
        assert result["step_id"] == "hassio_confirm"

        result2 = await hass.config_entries.flow.async_configure(
            result["flow_id"],
            user_input={CONF_NAME: "Front Door"},
        )
        assert result2["type"] is FlowResultType.CREATE_ENTRY
        assert result2["title"] == "Front Door"
        assert result2["data"] == {CONF_URL: base_url, CONF_NAME: "Front Door"}

        await hass.async_block_till_done()
        await hass.config_entries.async_unload(result2["result"].entry_id)
        await hass.async_block_till_done()
    finally:
        proc.terminate()
        try:
            proc.wait(timeout=3)
        except subprocess.TimeoutExpired:
            proc.kill()
            proc.wait(timeout=3)
