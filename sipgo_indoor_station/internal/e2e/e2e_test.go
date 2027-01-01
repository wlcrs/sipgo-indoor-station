package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"

	"sipgo-indoor-station/internal/config"
	"sipgo-indoor-station/internal/events"
	"sipgo-indoor-station/internal/httpapi"
	"sipgo-indoor-station/internal/media"
	"sipgo-indoor-station/internal/registration"
	"sipgo-indoor-station/internal/sipserver"
)

func freeUDPPort(t *testing.T) int {
	t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := pc.LocalAddr().(*net.UDPAddr).Port
	_ = pc.Close()
	return port
}

func freeTCPPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func waitForState(t *testing.T, baseURL string, pred func(map[string]any) bool) map[string]any {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := http.Get(baseURL + "/api/state")
		if err == nil {
			var st map[string]any
			_ = json.NewDecoder(resp.Body).Decode(&st)
			_ = resp.Body.Close()
			if pred(st) {
				return st
			}
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for expected state from %s/api/state", baseURL)
	return nil
}

func TestFullDoorbellCallEndToEnd(t *testing.T) {
	sipPort := freeUDPPort(t)
	httpPort := freeTCPPort(t)
	rtpStart := freeUDPPort(t)
	// Ensure a small non-overlapping RTP port range for audio + video allocation.
	if rtpStart > 65500 {
		rtpStart = 45000
	}

	cfg := config.Config{
		ListenAddress:      "127.0.0.1",
		LocalAddress:       "127.0.0.1",
		SIPPort:            sipPort,
		SIPRealm:           "127.0.0.1",
		SIPNonceTTL:        300,
		SIPRegistrationTTL: 3600,
		SIPUsers: map[string]config.SipUser{
			"8001": {Username: "8001", Password: "secret", Realm: "127.0.0.1"},
		},
		SIPRejectResponseCode:   486,
		SIPRejectResponseReason: "Busy Here",
		RTPPortMin:              rtpStart,
		RTPPortMax:              rtpStart + 20,
		HTTPPort:                httpPort,
		WebRTCSinglePeer:        true,
		WebRTCICETransportPolicy: "all",
	}

	bus := events.NewBus()
	regs := registration.NewRegistry(3600, "")
	ports := media.NewPortAllocator(cfg.RTPPortMin, cfg.RTPPortMax)
	mediaFactory := func(session *sipserver.CallSession) (sipserver.MediaSession, error) {
		return media.NewPionBridge(media.BridgeConfig{
			CallID:               session.CallID,
			LocalMediaIP:         cfg.AdvertisedAddress(),
			LocalBindIP:          cfg.ListenAddress,
			LocalRTPPort:         session.LocalRTPPort,
			RemoteRTPIP:          session.RemoteIP,
			RemoteRTPPort:        session.RemotePort,
			SelectedCodec:        session.Codec,
			SelectedPayload:      uint8(session.PayloadType),
			LocalVideoRTPPort:    session.LocalVideoRTPPort,
			RemoteVideoIP:        session.RemoteVideoIP,
			RemoteVideoPort:      session.RemoteVideoPort,
			SelectedVideoCodec:   session.VideoCodec,
			SelectedVideoPayload: uint8(session.VideoPayloadType),
			SelectedVideoFMTP:    session.VideoFMTP,
			SinglePeer:           true,
			ICETransportPolicy:   "all",
			IncludeLoopback:      true,
		}), nil
	}

	sipSrv, err := sipserver.New(cfg, regs, bus, ports, mediaFactory)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sipSrv.Close() }()

	httpSrv := httpapi.New(cfg, bus, sipSrv)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = sipSrv.Start(ctx) }()
	go func() { _ = httpSrv.Start() }()
	defer func() {
		shCtx, shCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer shCancel()
		_ = httpSrv.Shutdown(shCtx)
	}()

	baseURL := fmt.Sprintf("http://127.0.0.1:%d", httpPort)
	waitForState(t, baseURL, func(st map[string]any) bool {
		return st["call_state"] == "idle"
	})

	// --- Simulated Dahua doorbell sockets (SIP + audio RTP + video RTP) ---
	sipConn, err := net.DialUDP("udp", nil, &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: sipPort})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sipConn.Close() }()
	doorSIPPort := sipConn.LocalAddr().(*net.UDPAddr).Port

	doorAudioConn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = doorAudioConn.Close() }()
	doorAudioPort := doorAudioConn.LocalAddr().(*net.UDPAddr).Port

	doorVideoConn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = doorVideoConn.Close() }()
	doorVideoPort := doorVideoConn.LocalAddr().(*net.UDPAddr).Port

	readSIP := func() string {
		t.Helper()
		_ = sipConn.SetReadDeadline(time.Now().Add(4 * time.Second))
		buf := make([]byte, 8192)
		n, err := sipConn.Read(buf)
		if err != nil {
			t.Fatalf("read SIP failed: %v", err)
		}
		return string(buf[:n])
	}

	// 1. REGISTER -> 401 -> Digest REGISTER -> 200
	reqURI := fmt.Sprintf("sip:127.0.0.1:%d", sipPort)
	reg1 := strings.Join([]string{
		"REGISTER " + reqURI + " SIP/2.0",
		"Call-ID: e2e-reg-1",
		fmt.Sprintf("Contact: <sip:8001@127.0.0.1:%d>", doorSIPPort),
		"Content-Length: 0",
		"CSeq: 1 REGISTER",
		"Expires: 60",
		fmt.Sprintf("From: <sip:8001@127.0.0.1:%d>;tag=regtag", sipPort),
		"Max-Forwards: 70",
		"PhoneState: 0",
		fmt.Sprintf("To: <sip:8001@127.0.0.1:%d>", sipPort),
		"User-Agent: Dahua UAC/3.0 VTO2202F-P-S2 V4.511.0.0",
		fmt.Sprintf("Via: SIP/2.0/UDP 127.0.0.1:%d;rport;branch=z9hG4bKreg1", doorSIPPort),
		"", "",
	}, "\r\n")
	if _, err := sipConn.Write([]byte(reg1)); err != nil {
		t.Fatal(err)
	}
	resp401 := readSIP()
	if !strings.Contains(resp401, "401 Unauthorized") {
		t.Fatalf("expected 401, got:\n%s", resp401)
	}
	var wwwAuth string
	for _, line := range strings.Split(resp401, "\r\n") {
		if strings.HasPrefix(strings.ToLower(line), "www-authenticate:") {
			wwwAuth = strings.TrimSpace(line[len("www-authenticate:"):])
			break
		}
	}
	nonce := sipserver.ParseDigestHeader(wwwAuth)["nonce"]
	digestResp := sipserver.CalculateDigestResponse("REGISTER", "8001", "127.0.0.1", "secret", reqURI, nonce, "auth", "00000001", "e2ecnonce")
	authHdr := fmt.Sprintf(`Digest username="8001", realm="127.0.0.1", nonce="%s", uri="%s", qop=auth, nc=00000001, cnonce="e2ecnonce", response="%s", algorithm=MD5`, nonce, reqURI, digestResp)
	reg2 := strings.Join([]string{
		"REGISTER " + reqURI + " SIP/2.0",
		"Call-ID: e2e-reg-1",
		fmt.Sprintf("Contact: <sip:8001@127.0.0.1:%d>", doorSIPPort),
		"Authorization: " + authHdr,
		"Content-Length: 0",
		"CSeq: 2 REGISTER",
		"Expires: 60",
		fmt.Sprintf("From: <sip:8001@127.0.0.1:%d>;tag=regtag", sipPort),
		"Max-Forwards: 70",
		"PhoneState: 0",
		fmt.Sprintf("To: <sip:8001@127.0.0.1:%d>", sipPort),
		"User-Agent: Dahua UAC/3.0 VTO2202F-P-S2 V4.511.0.0",
		fmt.Sprintf("Via: SIP/2.0/UDP 127.0.0.1:%d;rport;branch=z9hG4bKreg2", doorSIPPort),
		"", "",
	}, "\r\n")
	if _, err := sipConn.Write([]byte(reg2)); err != nil {
		t.Fatal(err)
	}
	if resp200 := readSIP(); !strings.Contains(resp200, "200 OK") {
		t.Fatalf("expected 200 OK on REGISTER, got:\n%s", resp200)
	}
	waitForState(t, baseURL, func(st map[string]any) bool {
		return st["registered"] == true
	})

	// 2. Doorbell sends INVITE with PCMA/PCMU audio + H.264 video
	callID := "e2e-call-1"
	offerSDP := strings.Join([]string{
		"v=0",
		"o=- 1 1 IN IP4 127.0.0.1",
		"s=Dahua",
		"c=IN IP4 127.0.0.1",
		"t=0 0",
		fmt.Sprintf("m=audio %d RTP/AVP 8 0", doorAudioPort),
		"a=rtpmap:8 PCMA/8000",
		"a=rtpmap:0 PCMU/8000",
		"a=sendrecv",
		fmt.Sprintf("m=video %d RTP/AVP 96", doorVideoPort),
		"a=rtpmap:96 H264/90000",
		"a=fmtp:96 profile-level-id=42001f;packetization-mode=1",
		"a=sendonly",
		"",
	}, "\r\n")
	invite := strings.Join([]string{
		"INVITE " + reqURI + " SIP/2.0",
		"Call-ID: " + callID,
		fmt.Sprintf("Contact: <sip:8001@127.0.0.1:%d>", doorSIPPort),
		"Content-Type: application/sdp",
		fmt.Sprintf("Content-Length: %d", len(offerSDP)),
		"CSeq: 1 INVITE",
		fmt.Sprintf("From: <sip:8001@127.0.0.1:%d>;tag=invtag", sipPort),
		"Max-Forwards: 70",
		fmt.Sprintf("To: <sip:door@127.0.0.1:%d>", sipPort),
		fmt.Sprintf("Via: SIP/2.0/UDP 127.0.0.1:%d;rport;branch=z9hG4bKinv1", doorSIPPort),
		"",
		offerSDP,
	}, "\r\n")
	if _, err := sipConn.Write([]byte(invite)); err != nil {
		t.Fatal(err)
	}

	got180 := false
	tag180 := ""
	for !got180 {
		msg := readSIP()
		if strings.Contains(msg, "180 Ringing") {
			got180 = true
			for _, line := range strings.Split(msg, "\r\n") {
				if strings.HasPrefix(strings.ToLower(line), "to:") {
					if idx := strings.Index(strings.ToLower(line), "tag="); idx >= 0 {
						tag180 = strings.TrimSpace(line[idx+4:])
					}
				}
			}
		} else if !strings.Contains(msg, "100 Trying") {
			t.Fatalf("unexpected INVITE provisional response:\n%s", msg)
		}
	}
	waitForState(t, baseURL, func(st map[string]any) bool {
		return st["ringing"] == true && st["selected_audio_codec"] == "PCMA"
	})

	// 3. Answer via HTTP API -> SIP 200 OK with audio + H.264 video answer
	ansResp, err := http.Post(baseURL+"/api/answer", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = ansResp.Body.Close()
	if ansResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from POST /api/answer, got %d", ansResp.StatusCode)
	}

	var resp200Inv string
	for {
		msg := readSIP()
		if strings.Contains(msg, "200 OK") {
			resp200Inv = msg
			break
		}
	}
	_, answerBody, _ := strings.Cut(resp200Inv, "\r\n\r\n")
	parsedAns := media.ParseSDP(answerBody)
	if parsedAns.AudioPort == 0 || parsedAns.VideoPort == 0 {
		t.Fatalf("expected both audio and video ports in SIP 200 OK SDP, got:\n%s", answerBody)
	}
	toTag := ""
	for _, line := range strings.Split(resp200Inv, "\r\n") {
		if strings.HasPrefix(strings.ToLower(line), "to:") {
			if idx := strings.Index(strings.ToLower(line), "tag="); idx >= 0 {
				toTag = strings.TrimSpace(line[idx+4:])
			}
		}
	}
	if tag180 == "" || toTag == "" || tag180 != toTag {
		t.Fatalf("To tag mismatch between 180 Ringing (%q) and 200 OK (%q)", tag180, toTag)
	}

	// Send SIP ACK
	ack := strings.Join([]string{
		"ACK " + reqURI + " SIP/2.0",
		"Call-ID: " + callID,
		"Content-Length: 0",
		"CSeq: 1 ACK",
		fmt.Sprintf("From: <sip:8001@127.0.0.1:%d>;tag=invtag", sipPort),
		"Max-Forwards: 70",
		fmt.Sprintf("To: <sip:door@127.0.0.1:%d>;tag=%s", sipPort, toTag),
		fmt.Sprintf("Via: SIP/2.0/UDP 127.0.0.1:%d;rport;branch=z9hG4bKack1", doorSIPPort),
		"", "",
	}, "\r\n")
	if _, err := sipConn.Write([]byte(ack)); err != nil {
		t.Fatal(err)
	}
	waitForState(t, baseURL, func(st map[string]any) bool {
		return st["in_call"] == true
	})

	// 4. Simulated browser / HA WebRTC client connects via /webrtc/ws
	wsURL := fmt.Sprintf("ws://127.0.0.1:%d/webrtc/ws", httpPort)
	wsConn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = wsConn.Close() }()

	me := &webrtc.MediaEngine{}
	if err := me.RegisterCodec(webrtc.RTPCodecParameters{
		RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypePCMA, ClockRate: 8000},
		PayloadType:        8,
	}, webrtc.RTPCodecTypeAudio); err != nil {
		t.Fatal(err)
	}
	if err := me.RegisterCodec(webrtc.RTPCodecParameters{
		RTPCodecCapability: webrtc.RTPCodecCapability{
			MimeType:    webrtc.MimeTypeH264,
			ClockRate:   90000,
			SDPFmtpLine: "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42001f",
		},
		PayloadType: 96,
	}, webrtc.RTPCodecTypeVideo); err != nil {
		t.Fatal(err)
	}
	browserSE := webrtc.SettingEngine{}
	browserSE.SetIncludeLoopbackCandidate(true)
	browserPC, err := webrtc.NewAPI(webrtc.WithMediaEngine(me), webrtc.WithSettingEngine(browserSE)).NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = browserPC.Close() }()

	micTrack, err := webrtc.NewTrackLocalStaticRTP(
		webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypePCMA, ClockRate: 8000},
		"audio",
		"browser-mic",
	)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := browserPC.AddTrack(micTrack); err != nil {
		t.Fatal(err)
	}
	if _, err := browserPC.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{
		Direction: webrtc.RTPTransceiverDirectionRecvonly,
	}); err != nil {
		t.Fatal(err)
	}

	gotAudioFromDoor := make(chan struct{}, 1)
	gotVideoFromDoor := make(chan struct{}, 1)
	pcConnected := make(chan struct{}, 1)

	browserPC.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		if state == webrtc.PeerConnectionStateConnected {
			select {
			case pcConnected <- struct{}{}:
			default:
			}
		}
	})
	browserPC.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		_, _, err := track.ReadRTP()
		if err != nil {
			return
		}
		if track.Kind() == webrtc.RTPCodecTypeAudio {
			select {
			case gotAudioFromDoor <- struct{}{}:
			default:
			}
		} else if track.Kind() == webrtc.RTPCodecTypeVideo {
			select {
			case gotVideoFromDoor <- struct{}{}:
			default:
			}
		}
	})

	wsWriteCh := make(chan map[string]any, 16)
	go func() {
		for msg := range wsWriteCh {
			_ = wsConn.WriteJSON(msg)
		}
	}()
	defer close(wsWriteCh)

	browserPC.OnICECandidate(func(c *webrtc.ICECandidate) {
		if c == nil {
			return
		}
		init := c.ToJSON()
		wsWriteCh <- map[string]any{
			"type": "ice",
			"candidate": map[string]any{
				"candidate":     init.Candidate,
				"sdpMid":        init.SDPMid,
				"sdpMLineIndex": init.SDPMLineIndex,
			},
		}
	})

	offer, err := browserPC.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gatherDone := webrtc.GatheringCompletePromise(browserPC)
	if err := browserPC.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}
	<-gatherDone
	wsWriteCh <- map[string]any{"type": "offer", "sdp": browserPC.LocalDescription().SDP}

	answerApplied := make(chan struct{}, 1)
	go func() {
		var pending []webrtc.ICECandidateInit
		applied := false
		for {
			var msg map[string]any
			if err := wsConn.ReadJSON(&msg); err != nil {
				return
			}
			switch msg["type"] {
			case "answer":
				sdp, _ := msg["sdp"].(string)
				if err := browserPC.SetRemoteDescription(webrtc.SessionDescription{
					Type: webrtc.SDPTypeAnswer,
					SDP:  sdp,
				}); err == nil {
					applied = true
					for _, c := range pending {
						_ = browserPC.AddICECandidate(c)
					}
					pending = nil
					select {
					case answerApplied <- struct{}{}:
					default:
					}
				}
			case "ice":
				candMap, _ := msg["candidate"].(map[string]any)
				raw, _ := json.Marshal(candMap)
				var init webrtc.ICECandidateInit
				if json.Unmarshal(raw, &init) == nil {
					if applied {
						_ = browserPC.AddICECandidate(init)
					} else {
						pending = append(pending, init)
					}
				}
			}
		}
	}()

	select {
	case <-answerApplied:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for WebRTC answer")
	}
	select {
	case <-pcConnected:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for WebRTC PeerConnection to connect")
	}

	// 5. Verify bidirectional RTP (Door audio -> Browser, Browser audio -> Door, Door H.264 -> Browser)
	serverAudioAddr := &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: parsedAns.AudioPort}
	serverVideoAddr := &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: parsedAns.VideoPort}

	gotAudioFromBrowser := make(chan uint8, 1)
	go func() {
		_ = doorAudioConn.SetReadDeadline(time.Now().Add(5 * time.Second))
		buf := make([]byte, 2048)
		n, _, err := doorAudioConn.ReadFromUDP(buf)
		if err != nil {
			return
		}
		var pkt rtp.Packet
		if pkt.Unmarshal(buf[:n]) == nil {
			gotAudioFromBrowser <- pkt.PayloadType
		}
	}()

	stopSend := make(chan struct{})
	go func() {
		var seq uint16
		var ts uint32
		for {
			select {
			case <-stopSend:
				return
			default:
			}
			seq++
			ts += 160
			aPkt := &rtp.Packet{
				Header:  rtp.Header{Version: 2, PayloadType: 8, SequenceNumber: seq, Timestamp: ts, SSRC: 1111},
				Payload: make([]byte, 160),
			}
			if raw, err := aPkt.Marshal(); err == nil {
				_, _ = doorAudioConn.WriteToUDP(raw, serverAudioAddr)
			}
			vPkt := &rtp.Packet{
				Header:  rtp.Header{Version: 2, PayloadType: 96, Marker: true, SequenceNumber: seq, Timestamp: ts * 11, SSRC: 2222},
				Payload: []byte{0x65, 0x88, 0x84, 0x00, 0x10}, // Minimal H.264 single-NAL IDR payload
			}
			if raw, err := vPkt.Marshal(); err == nil {
				_, _ = doorVideoConn.WriteToUDP(raw, serverVideoAddr)
			}
			_ = micTrack.WriteRTP(&rtp.Packet{
				Header:  rtp.Header{Version: 2, PayloadType: 8, SequenceNumber: seq, Timestamp: ts, SSRC: 3333},
				Payload: make([]byte, 160),
			})
			time.Sleep(20 * time.Millisecond)
		}
	}()
	defer close(stopSend)

	select {
	case <-gotAudioFromDoor:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for doorbell->browser PCMA audio RTP")
	}
	select {
	case <-gotVideoFromDoor:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for doorbell->browser H.264 video RTP")
	}
	select {
	case pt := <-gotAudioFromBrowser:
		if pt != 8 {
			t.Fatalf("expected browser->doorbell RTP PT=8 (PCMA), got %d", pt)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for browser->doorbell PCMA audio RTP")
	}

	// 5b. Verify a second WebRTC peer (e.g. more-info popup / Start talking) seamlessly takes over
	// without "another WebRTC peer is already connected" errors.
	wsConn2, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("second /webrtc/ws dial failed: %v", err)
	}
	defer func() { _ = wsConn2.Close() }()

	// Drain initial state frame.
	var initState map[string]any
	if err := wsConn2.ReadJSON(&initState); err != nil {
		t.Fatalf("second ws initial state read failed: %v", err)
	}
	pc2, err := webrtc.NewAPI(webrtc.WithMediaEngine(me), webrtc.WithSettingEngine(browserSE)).NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = pc2.Close() }()
	if _, err := pc2.AddTransceiverFromKind(webrtc.RTPCodecTypeAudio, webrtc.RTPTransceiverInit{
		Direction: webrtc.RTPTransceiverDirectionSendrecv,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := pc2.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{
		Direction: webrtc.RTPTransceiverDirectionRecvonly,
	}); err != nil {
		t.Fatal(err)
	}
	offer2, err := pc2.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gather2 := webrtc.GatheringCompletePromise(pc2)
	if err := pc2.SetLocalDescription(offer2); err != nil {
		t.Fatal(err)
	}
	<-gather2
	if err := wsConn2.WriteJSON(map[string]any{"type": "offer", "sdp": pc2.LocalDescription().SDP}); err != nil {
		t.Fatal(err)
	}
	gotAnswer2 := false
	for !gotAnswer2 {
		var msg map[string]any
		if err := wsConn2.ReadJSON(&msg); err != nil {
			t.Fatalf("second ws read failed waiting for answer: %v", err)
		}
		if msg["type"] == "error" {
			t.Fatalf("second peer rejected instead of taking over: %+v", msg)
		}
		if msg["type"] == "answer" {
			gotAnswer2 = true
		}
	}

	// 6. Doorbell sends BYE -> 200 OK -> state becomes ended
	bye := strings.Join([]string{
		"BYE sip:sipgo_indoor_station@127.0.0.1:" + strconv.Itoa(sipPort) + " SIP/2.0",
		"Call-ID: " + callID,
		"Content-Length: 0",
		"CSeq: 2 BYE",
		fmt.Sprintf("From: <sip:8001@127.0.0.1:%d>;tag=invtag", sipPort),
		"Max-Forwards: 70",
		fmt.Sprintf("To: <sip:door@127.0.0.1:%d>;tag=%s", sipPort, toTag),
		fmt.Sprintf("Via: SIP/2.0/UDP 127.0.0.1:%d;rport;branch=z9hG4bKbye1", doorSIPPort),
		"", "",
	}, "\r\n")
	if _, err := sipConn.Write([]byte(bye)); err != nil {
		t.Fatal(err)
	}
	if respBye := readSIP(); !strings.Contains(respBye, "200 OK") {
		t.Fatalf("expected 200 OK for BYE, got:\n%s", respBye)
	}
	waitForState(t, baseURL, func(st map[string]any) bool {
		return st["call_state"] == "ended" && st["in_call"] == false
	})
}
