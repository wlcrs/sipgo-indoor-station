let ws = null;
let apiWs = null;
let pc = null;
let localStream = null;
let remoteStream = null;
let pendingIce = [];
let remoteDescSet = false;
let micMuted = false;

const registeredEl = document.getElementById("registered");
const callStateEl = document.getElementById("callState");
const audioStatusEl = document.getElementById("audioStatus");
const metaEl = document.getElementById("meta");
const logEl = document.getElementById("log");
const remoteAudio = document.getElementById("remoteAudio");
const remoteVideo = document.getElementById("remoteVideo");
const micWarningEl = document.getElementById("micWarning");

const callTalkBtn = document.getElementById("callTalk");
const answerTalkBtn = document.getElementById("answerTalk");
const rejectBtn = document.getElementById("reject");
const hangupBtn = document.getElementById("hangup");
const muteBtn = document.getElementById("mute");
const reconnectBtn = document.getElementById("reconnect");

const scriptUrl = document.currentScript ? document.currentScript.src : window.location.href;
const baseUrl = new URL(".", scriptUrl);

if (!window.isSecureContext) {
  micWarningEl.style.display = "block";
}

function httpUrl(path) {
  return new URL(path.replace(/^\/+/, ""), baseUrl).toString();
}

function websocketUrl(path) {
  const url = new URL(httpUrl(path));
  url.protocol = url.protocol === "https:" ? "wss:" : "ws:";
  return url.toString();
}

function log(message) {
  const ts = new Date().toLocaleTimeString();
  logEl.textContent += `[${ts}] ${message}\n`;
  logEl.scrollTop = logEl.scrollHeight;
}

function updateButtons(state) {
  const registered = Boolean(state.registered);
  const ringing = state.call_state === "ringing";
  const inCall = state.call_state === "answered";
  callTalkBtn.disabled = !registered || ringing || inCall;
  answerTalkBtn.disabled = !ringing;
  rejectBtn.disabled = !ringing;
  hangupBtn.disabled = !inCall;
  reconnectBtn.disabled = !inCall;
  muteBtn.disabled = !localStream;
}

function updateApiState(state) {
  if (state.registered) {
    registeredEl.textContent = state.registration_user ? `Registered (${state.registration_user})` : "Registered";
    registeredEl.className = "value ok";
  } else {
    registeredEl.textContent = "Waiting…";
    registeredEl.className = "value";
  }

  callStateEl.textContent = state.call_state || "idle";
  callStateEl.className = state.call_state === "ringing"
    ? "value ring"
    : state.call_state === "answered"
      ? "value ok"
      : "value";

  const codec = state.selected_audio_codec
    ? `${state.selected_audio_codec}/${state.selected_audio_payload_type}`
    : "-";
  metaEl.textContent = `Codec: ${codec} | Remote: ${state.remote_ip || "-"} | Call ID: ${state.call_id || "-"}`;
  updateButtons(state);
}

async function loadApiState() {
  const response = await fetch(httpUrl("api/state"), { cache: "no-store" });
  if (!response.ok) throw new Error(`GET /api/state failed: ${response.status}`);
  updateApiState(await response.json());
}

function connectApi() {
  if (apiWs) return;
  apiWs = new WebSocket(websocketUrl("api/ws"));
  apiWs.onopen = () => log("SIP state stream connected");
  apiWs.onclose = () => {
    apiWs = null;
    log("SIP state stream disconnected, retrying…");
    window.setTimeout(connectApi, 2000);
  };
  apiWs.onmessage = event => {
    const message = JSON.parse(event.data);
    if (message.type === "state") {
      updateApiState(message.state);
    } else if (message.type === "event") {
      log(`event: ${message.event}${message.reason ? ` (${message.reason})` : ""}`);
    }
  };
}

async function postCommand(path) {
  const response = await fetch(httpUrl(path), { method: "POST" });
  let payload = {};
  try { payload = await response.json(); } catch (_err) {}
  if (!response.ok) {
    throw new Error(`${path}: ${response.status} ${payload.reason || ""}`.trim());
  }
  return payload;
}

function waitForIceGatheringComplete(peerConnection, timeoutMs = 1500) {
  if (peerConnection.iceGatheringState === "complete") return Promise.resolve();
  return new Promise(resolve => {
    const timeout = window.setTimeout(done, timeoutMs);
    function done() {
      window.clearTimeout(timeout);
      peerConnection.removeEventListener("icegatheringstatechange", onStateChange);
      resolve();
    }
    function onStateChange() {
      if (peerConnection.iceGatheringState === "complete") done();
    }
    peerConnection.addEventListener("icegatheringstatechange", onStateChange);
  });
}

async function flushPendingIce() {
  if (!pc || !remoteDescSet) return;
  const queued = pendingIce;
  pendingIce = [];
  for (const candidate of queued) {
    try {
      await pc.addIceCandidate(candidate);
    } catch (err) {
      log(`addIceCandidate failed: ${err.message}`);
    }
  }
}

async function connectAudio() {
  if (ws || pc) return;
  audioStatusEl.textContent = "Connecting…";
  audioStatusEl.className = "value";
  pendingIce = [];
  remoteDescSet = false;

  const cfgRes = await fetch(httpUrl("webrtc/config"), { cache: "no-store" });
  if (!cfgRes.ok) throw new Error(`GET /webrtc/config failed: ${cfgRes.status}`);
  const webrtcConfig = await cfgRes.json();

  if (!navigator.mediaDevices || !navigator.mediaDevices.getUserMedia) {
    throw new Error("Microphone API unavailable (use http://localhost or https://)");
  }
  localStream = await navigator.mediaDevices.getUserMedia({ audio: true, video: false });
  micMuted = false;
  muteBtn.textContent = "Mute Mic";
  muteBtn.disabled = false;

  ws = new WebSocket(websocketUrl("webrtc/ws"));
  pc = new RTCPeerConnection({
    iceServers: webrtcConfig.iceServers,
    iceTransportPolicy: webrtcConfig.iceTransportPolicy || "all",
  });
  remoteStream = new MediaStream();
  remoteAudio.srcObject = remoteStream;

  let wsReady = false;
  async function maybeSendOffer() {
    if (!wsReady || !ws || ws.readyState !== WebSocket.OPEN || !pc || pc.localDescription) return;
    const offer = await pc.createOffer();
    await pc.setLocalDescription(offer);
    await waitForIceGatheringComplete(pc);
    ws.send(JSON.stringify({ type: "offer", sdp: pc.localDescription.sdp }));
    log("WebRTC offer sent");
  }

  ws.onopen = () => {
    wsReady = true;
    maybeSendOffer().catch(err => log(`offer failed: ${err.message}`));
  };
  ws.onclose = () => disconnectAudio();
  ws.onerror = () => log("WebRTC WebSocket error");
  ws.onmessage = async event => {
    const message = JSON.parse(event.data);
    if (message.type === "answer") {
      await pc.setRemoteDescription({ type: "answer", sdp: message.sdp });
      remoteDescSet = true;
      await flushPendingIce();
      log("WebRTC answer applied");
    } else if (message.type === "ice" && message.candidate) {
      if (remoteDescSet) {
        await pc.addIceCandidate(message.candidate);
      } else {
        pendingIce.push(message.candidate);
      }
    } else if (message.type === "error") {
      log(`WebRTC error: ${message.message}`);
    }
  };

  pc.onconnectionstatechange = () => {
    const st = pc.connectionState;
    audioStatusEl.textContent = st;
    audioStatusEl.className = st === "connected" ? "value ok" : "value";
    log(`WebRTC connectionState=${st}`);
  };
  const [audioTrack] = localStream.getAudioTracks();
  pc.addTransceiver(audioTrack, { direction: "sendrecv", streams: [localStream] });
  pc.addTransceiver("video", { direction: "recvonly" });
  pc.ontrack = event => {
    if (event.track.kind === "video") {
      const videoStream = event.streams[0] || new MediaStream([event.track]);
      remoteVideo.srcObject = videoStream;
      remoteVideo.play().catch(err => log(`video playback blocked: ${err.message}`));
      log("Video track attached");
      return;
    }
    if (event.streams[0]) {
      remoteAudio.srcObject = event.streams[0];
    } else if (!remoteStream.getTracks().includes(event.track)) {
      remoteStream.addTrack(event.track);
    }
    remoteAudio.play().catch(err => log(`audio playback blocked: ${err.message}`));
  };
  pc.onicecandidate = event => {
    if (event.candidate && ws && ws.readyState === WebSocket.OPEN) {
      ws.send(JSON.stringify({ type: "ice", candidate: event.candidate.toJSON() }));
    }
  };

  await maybeSendOffer();
}

function disconnectAudio() {
  if (ws && ws.readyState === WebSocket.OPEN) {
    ws.send(JSON.stringify({ type: "close" }));
  }
  if (ws) ws.close();
  ws = null;
  if (pc) pc.close();
  pc = null;
  if (localStream) for (const track of localStream.getTracks()) track.stop();
  localStream = null;
  if (remoteStream) for (const track of remoteStream.getTracks()) track.stop();
  remoteStream = null;
  remoteAudio.srcObject = null;
  remoteVideo.srcObject = null;
  pendingIce = [];
  remoteDescSet = false;
  muteBtn.disabled = true;
  audioStatusEl.textContent = "Disconnected";
  audioStatusEl.className = "value";
}

callTalkBtn.addEventListener("click", async () => {
  try {
    log("Calling doorbell…");
    await postCommand("api/call");
    log("Outbound call connected, starting WebRTC audio/video…");
    await connectAudio();
  } catch (err) {
    log(err.message);
  }
});

answerTalkBtn.addEventListener("click", async () => {
  try {
    await postCommand("api/answer");
    log("Call answered, starting WebRTC audio…");
    await connectAudio();
  } catch (err) {
    log(err.message);
  }
});

rejectBtn.addEventListener("click", () => {
  postCommand("api/reject").catch(err => log(err.message));
});

hangupBtn.addEventListener("click", () => {
  disconnectAudio();
  postCommand("api/hangup").catch(err => log(err.message));
});

muteBtn.addEventListener("click", () => {
  if (!localStream) return;
  micMuted = !micMuted;
  for (const track of localStream.getAudioTracks()) {
    track.enabled = !micMuted;
  }
  muteBtn.textContent = micMuted ? "Unmute Mic" : "Mute Mic";
  log(micMuted ? "Microphone muted" : "Microphone unmuted");
});

reconnectBtn.addEventListener("click", () => {
  disconnectAudio();
  connectAudio().catch(err => log(err.message));
});

loadApiState().catch(err => log(err.message));
connectApi();
