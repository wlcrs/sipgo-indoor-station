package media

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"

	"sipgo-indoor-station/internal/config"
)

// BridgeConfig configures a Pion WebRTC PCMU/PCMA audio (+ optional H.264 video) passthrough bridge.
type BridgeConfig struct {
	CallID               string
	LocalMediaIP         string
	LocalBindIP          string
	LocalRTPPort         int
	RemoteRTPIP          string
	RemoteRTPPort        int
	SelectedCodec        string
	SelectedPayload      uint8
	LocalVideoRTPPort    int
	RemoteVideoIP        string
	RemoteVideoPort      int
	SelectedVideoCodec   string
	SelectedVideoPayload uint8
	SelectedVideoFMTP    string
	SinglePeer           bool
	STUNServers          []string
	TURNServers          []string
	TURNSecret           string
	TURNCredentialTTL    int
	TURNUsername         string
	TURNPassword         string
	ICETransportPolicy   string
	ICECandidates        []string
	ICEUDPPort           int
	IncludeLoopback      bool
}

// PionBridge forwards RTP audio (PCMU/PCMA) and optional H.264 video packets directly between
// the door station UDP sockets and a browser WebRTC PeerConnection (zero transcoding, zero CGo).
type PionBridge struct {
	cfg BridgeConfig

	mu             sync.Mutex
	prepared       bool
	closed         bool
	rtpConn        *net.UDPConn
	videoRTPConn   *net.UDPConn
	remoteUDPAddr  *net.UDPAddr
	iceMuxConn     *net.UDPConn
	pc             *webrtc.PeerConnection
	iceCandidateCB func(map[string]any)
	stopPump       chan struct{}
	pumpWG         sync.WaitGroup
}

// NewPionBridge creates a new WebRTC passthrough bridge.
func NewPionBridge(cfg BridgeConfig) *PionBridge {
	cfg.SelectedCodec = strings.ToUpper(cfg.SelectedCodec)
	cfg.SelectedVideoCodec = strings.ToUpper(cfg.SelectedVideoCodec)
	if cfg.LocalBindIP == "" {
		cfg.LocalBindIP = "0.0.0.0"
	}
	return &PionBridge{cfg: cfg}
}

// Prepare binds the shared UDP sockets used to exchange RTP with the door station.
func (b *PionBridge) Prepare() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.prepared {
		return nil
	}
	if b.closed {
		return errors.New("bridge is closed")
	}

	localAddr, err := net.ResolveUDPAddr("udp", net.JoinHostPort(b.cfg.LocalBindIP, strconv.Itoa(b.cfg.LocalRTPPort)))
	if err != nil {
		return fmt.Errorf("resolve local RTP addr: %w", err)
	}
	remoteAddr, err := net.ResolveUDPAddr("udp", net.JoinHostPort(b.cfg.RemoteRTPIP, strconv.Itoa(b.cfg.RemoteRTPPort)))
	if err != nil {
		return fmt.Errorf("resolve remote RTP addr: %w", err)
	}

	conn, err := net.ListenUDP("udp", localAddr)
	if err != nil {
		return fmt.Errorf("listen local RTP UDP %s: %w", localAddr, err)
	}

	var videoConn *net.UDPConn
	var videoLocalAddrStr string
	if b.cfg.LocalVideoRTPPort > 0 && b.cfg.SelectedVideoCodec == "H264" {
		vAddr, err := net.ResolveUDPAddr("udp", net.JoinHostPort(b.cfg.LocalBindIP, strconv.Itoa(b.cfg.LocalVideoRTPPort)))
		if err != nil {
			slog.Warn("resolve_local_video_rtp_failed", "call_id", b.cfg.CallID, "error", err)
		} else if vc, err := net.ListenUDP("udp", vAddr); err != nil {
			slog.Warn("listen_local_video_rtp_failed", "call_id", b.cfg.CallID, "addr", vAddr.String(), "error", err)
		} else {
			videoConn = vc
			videoLocalAddrStr = vAddr.String()
		}
	}

	b.rtpConn = conn
	b.videoRTPConn = videoConn
	b.remoteUDPAddr = remoteAddr
	b.prepared = true
	slog.Info(
		"media_prepared",
		"call_id", b.cfg.CallID,
		"bind_rtp", localAddr.String(),
		"bind_video_rtp", videoLocalAddrStr,
		"remote_rtp", remoteAddr.String(),
		"codec", b.cfg.SelectedCodec,
		"payload", b.cfg.SelectedPayload,
		"video_codec", b.cfg.SelectedVideoCodec,
		"video_payload", b.cfg.SelectedVideoPayload,
		"fixed_ice_port", b.cfg.ICEUDPPort,
	)
	return nil
}

// SetICECandidateCallback sets the handler invoked when local ICE candidates are gathered.
func (b *PionBridge) SetICECandidateCallback(cb func(map[string]any)) {
	b.mu.Lock()
	b.iceCandidateCB = cb
	b.mu.Unlock()
}

// HandleWebRTCOffer accepts a browser SDP offer and returns an SDP answer negotiating PCMU/PCMA (+ optional H.264).
func (b *PionBridge) HandleWebRTCOffer(sdpOffer string) (string, error) {
	if err := b.Prepare(); err != nil {
		return "", err
	}

	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return "", errors.New("bridge is closed")
	}
	hasExistingPeer := b.pc != nil
	rtpConn := b.rtpConn
	videoConn := b.videoRTPConn
	b.mu.Unlock()

	// Seamlessly replace an existing WebRTC peer (e.g. Lovelace card -> more-info popup,
	// or recvonly preview -> sendrecv talkback) while keeping the SIP call & RTP sockets alive.
	if hasExistingPeer {
		slog.Info("webrtc_replacing_existing_peer", "call_id", b.cfg.CallID)
		_ = b.ClosePeer()
	}

	me := &webrtc.MediaEngine{}
	if err := b.registerCodecs(me); err != nil {
		return "", err
	}

	se := webrtc.SettingEngine{}
	var iceMuxConn *net.UDPConn
	if b.cfg.ICEUDPPort > 0 {
		addr := &net.UDPAddr{IP: net.ParseIP(b.cfg.LocalBindIP), Port: b.cfg.ICEUDPPort}
		conn, err := net.ListenUDP("udp", addr)
		if err != nil {
			return "", fmt.Errorf("listen fixed ICE UDP port %d: %w", b.cfg.ICEUDPPort, err)
		}
		iceMuxConn = conn
		se.SetICEUDPMux(webrtc.NewICEUDPMux(nil, conn))
	}
	if ips := extractHostIPs(b.cfg.ICECandidates); len(ips) > 0 {
		se.SetNAT1To1IPs(ips, webrtc.ICECandidateTypeHost)
	}
	if b.cfg.IncludeLoopback {
		se.SetIncludeLoopbackCandidate(true)
	}

	api := webrtc.NewAPI(webrtc.WithMediaEngine(me), webrtc.WithSettingEngine(se))
	pc, err := api.NewPeerConnection(b.webrtcConfig())
	if err != nil {
		if iceMuxConn != nil {
			_ = iceMuxConn.Close()
		}
		return "", fmt.Errorf("create peer connection: %w", err)
	}

	cleanupOnErr := func() {
		_ = pc.Close()
		if iceMuxConn != nil {
			_ = iceMuxConn.Close()
		}
	}

	mimeType := webrtc.MimeTypePCMU
	if b.cfg.SelectedCodec == "PCMA" {
		mimeType = webrtc.MimeTypePCMA
	}
	localAudioTrack, err := webrtc.NewTrackLocalStaticRTP(
		webrtc.RTPCodecCapability{MimeType: mimeType, ClockRate: 8000},
		"audio",
		"sip-door-station",
	)
	if err != nil {
		cleanupOnErr()
		return "", fmt.Errorf("create local audio track: %w", err)
	}
	audioSender, err := pc.AddTrack(localAudioTrack)
	if err != nil {
		cleanupOnErr()
		return "", fmt.Errorf("add local audio track: %w", err)
	}

	var localVideoTrack *webrtc.TrackLocalStaticRTP
	var videoSender *webrtc.RTPSender
	if videoConn != nil {
		localVideoTrack, err = webrtc.NewTrackLocalStaticRTP(
			webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264, ClockRate: 90000},
			"video",
			"sip-door-station",
		)
		if err != nil {
			cleanupOnErr()
			return "", fmt.Errorf("create local video track: %w", err)
		}
		videoSender, err = pc.AddTrack(localVideoTrack)
		if err != nil {
			cleanupOnErr()
			return "", fmt.Errorf("add local video track: %w", err)
		}
	}

	pc.OnICECandidate(func(c *webrtc.ICECandidate) {
		if c == nil {
			return
		}
		b.mu.Lock()
		cb := b.iceCandidateCB
		b.mu.Unlock()
		if cb == nil {
			return
		}
		init := c.ToJSON()
		payload := map[string]any{
			"candidate": init.Candidate,
		}
		if init.SDPMid != nil {
			payload["sdpMid"] = *init.SDPMid
		}
		if init.SDPMLineIndex != nil {
			payload["sdpMLineIndex"] = *init.SDPMLineIndex
		}
		cb(payload)
	})

	pc.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		slog.Info("webrtc_connection_state", "call_id", b.cfg.CallID, "state", state.String())
	})

	pc.OnTrack(func(remoteTrack *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		if remoteTrack.Kind() != webrtc.RTPCodecTypeAudio {
			return
		}
		slog.Info("webrtc_audio_track_added", "call_id", b.cfg.CallID, "codec", remoteTrack.Codec().MimeType, "pt", remoteTrack.PayloadType())
		b.forwardBrowserToStation(remoteTrack)
	})

	slog.Debug("webrtc_sdp_offer", "call_id", b.cfg.CallID, "sdp", sdpOffer)
	if err := pc.SetRemoteDescription(webrtc.SessionDescription{
		Type: webrtc.SDPTypeOffer,
		SDP:  sdpOffer,
	}); err != nil {
		cleanupOnErr()
		return "", fmt.Errorf("set remote description: %w", err)
	}

	answer, err := pc.CreateAnswer(nil)
	if err != nil {
		cleanupOnErr()
		return "", fmt.Errorf("create answer: %w", err)
	}
	if err := pc.SetLocalDescription(answer); err != nil {
		cleanupOnErr()
		return "", fmt.Errorf("set local description: %w", err)
	}
	slog.Debug("webrtc_sdp_answer", "call_id", b.cfg.CallID, "sdp", answer.SDP)

	for _, t := range pc.GetTransceivers() {
		if t.Kind() == webrtc.RTPCodecTypeAudio || t.Kind() == webrtc.RTPCodecTypeVideo {
			var codecInfo string
			if s := t.Sender(); s != nil {
				if params := s.GetParameters(); len(params.Codecs) > 0 {
					c := params.Codecs[0]
					codecInfo = fmt.Sprintf("%s pt=%d fmtp=%q", c.MimeType, c.PayloadType, c.SDPFmtpLine)
				}
			}
			slog.Debug("webrtc_transceiver_state", "call_id", b.cfg.CallID, "kind", t.Kind().String(), "direction", t.Direction().String(), "sender_codec", codecInfo)
		}
	}

	go func(s *webrtc.RTPSender, kind string) {
		for {
			pkts, _, err := s.ReadRTCP()
			if err != nil {
				return
			}
			for _, p := range pkts {
				slog.Debug("webrtc_rtcp_rx", "call_id", b.cfg.CallID, "kind", kind, "type", fmt.Sprintf("%T", p))
			}
		}
	}(audioSender, "audio")
	if videoSender != nil {
		go func(s *webrtc.RTPSender, kind string) {
			for {
				pkts, _, err := s.ReadRTCP()
				if err != nil {
					return
				}
				for _, p := range pkts {
					slog.Debug("webrtc_rtcp_rx", "call_id", b.cfg.CallID, "kind", kind, "type", fmt.Sprintf("%T", p))
				}
			}
		}(videoSender, "video")
	}

	b.mu.Lock()
	b.pc = pc
	b.iceMuxConn = iceMuxConn
	if b.stopPump == nil {
		stop := make(chan struct{})
		b.stopPump = stop
		b.pumpWG.Add(1)
		go b.forwardStationToBrowser(rtpConn, localAudioTrack, stop, false)
		if videoConn != nil && localVideoTrack != nil {
			b.pumpWG.Add(1)
			go b.forwardStationToBrowser(videoConn, localVideoTrack, stop, true)
		}
	}
	b.mu.Unlock()

	return answer.SDP, nil
}

// AddICECandidate applies a remote trickle ICE candidate from the browser.
func (b *PionBridge) AddICECandidate(candidate map[string]any) error {
	b.mu.Lock()
	pc := b.pc
	b.mu.Unlock()
	if pc == nil {
		return errors.New("no active peer connection")
	}

	raw, err := json.Marshal(candidate)
	if err != nil {
		return err
	}
	var init webrtc.ICECandidateInit
	if err := json.Unmarshal(raw, &init); err != nil {
		return err
	}
	return pc.AddICECandidate(init)
}

// ClosePeer closes only the current browser PeerConnection and stops RTP pumps.
func (b *PionBridge) ClosePeer() error {
	b.mu.Lock()
	pc := b.pc
	iceMuxConn := b.iceMuxConn
	b.pc = nil
	b.iceMuxConn = nil
	stopPump := b.stopPump
	b.stopPump = nil
	b.mu.Unlock()

	if stopPump != nil {
		close(stopPump)
	}
	if pc != nil {
		_ = pc.Close()
	}
	if iceMuxConn != nil {
		_ = iceMuxConn.Close()
	}

	done := make(chan struct{})
	go func() {
		b.pumpWG.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
	}
	return nil
}

// Close shuts down the PeerConnection and releases the shared door-station UDP sockets.
func (b *PionBridge) Close() error {
	b.mu.Lock()
	b.closed = true
	rtpConn := b.rtpConn
	videoConn := b.videoRTPConn
	b.rtpConn = nil
	b.videoRTPConn = nil
	b.mu.Unlock()

	_ = b.ClosePeer()
	if rtpConn != nil {
		_ = rtpConn.Close()
	}
	if videoConn != nil {
		_ = videoConn.Close()
	}
	slog.Info("media_stopped", "call_id", b.cfg.CallID)
	return nil
}

func (b *PionBridge) registerCodecs(me *webrtc.MediaEngine) error {
	if b.cfg.SelectedCodec == "PCMA" {
		if err := me.RegisterCodec(webrtc.RTPCodecParameters{
			RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypePCMA, ClockRate: 8000},
			PayloadType:        8,
		}, webrtc.RTPCodecTypeAudio); err != nil {
			return err
		}
	} else {
		if err := me.RegisterCodec(webrtc.RTPCodecParameters{
			RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypePCMU, ClockRate: 8000},
			PayloadType:        0,
		}, webrtc.RTPCodecTypeAudio); err != nil {
			return err
		}
	}

	if b.cfg.LocalVideoRTPPort > 0 && b.cfg.SelectedVideoCodec == "H264" {
		h264Codecs := []webrtc.RTPCodecParameters{
			{
				RTPCodecCapability: webrtc.RTPCodecCapability{
					MimeType:    webrtc.MimeTypeH264,
					ClockRate:   90000,
					SDPFmtpLine: "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42001f",
				},
				PayloadType: 96,
			},
			{
				RTPCodecCapability: webrtc.RTPCodecCapability{
					MimeType:    webrtc.MimeTypeH264,
					ClockRate:   90000,
					SDPFmtpLine: "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f",
				},
				PayloadType: 102,
			},
			{
				RTPCodecCapability: webrtc.RTPCodecCapability{
					MimeType:    webrtc.MimeTypeH264,
					ClockRate:   90000,
					SDPFmtpLine: "level-asymmetry-allowed=1;packetization-mode=0;profile-level-id=42001f",
				},
				PayloadType: 104,
			},
		}
		for _, c := range h264Codecs {
			if err := me.RegisterCodec(c, webrtc.RTPCodecTypeVideo); err != nil {
				return err
			}
		}
	}
	return nil
}

func (b *PionBridge) webrtcConfig() webrtc.Configuration {
	var iceServers []webrtc.ICEServer
	if len(b.cfg.STUNServers) > 0 {
		iceServers = append(iceServers, webrtc.ICEServer{URLs: b.cfg.STUNServers})
	}
	if len(b.cfg.TURNServers) > 0 {
		username, credential := b.cfg.TURNUsername, b.cfg.TURNPassword
		if b.cfg.TURNSecret != "" {
			username, credential, _ = config.GenerateTURNCredentials(b.cfg.TURNSecret, b.cfg.TURNCredentialTTL, time.Now())
		}
		iceServers = append(iceServers, webrtc.ICEServer{
			URLs:           b.cfg.TURNServers,
			Username:       username,
			Credential:     credential,
			CredentialType: webrtc.ICECredentialTypePassword,
		})
	}
	policy := webrtc.ICETransportPolicyAll
	if strings.EqualFold(b.cfg.ICETransportPolicy, "relay") {
		policy = webrtc.ICETransportPolicyRelay
	}
	return webrtc.Configuration{
		ICEServers:         iceServers,
		ICETransportPolicy: policy,
	}
}

func (b *PionBridge) forwardStationToBrowser(conn *net.UDPConn, track *webrtc.TrackLocalStaticRTP, stop <-chan struct{}, isVideo bool) {
	defer b.pumpWG.Done()
	buf := make([]byte, 2048)
	if isVideo {
		buf = make([]byte, 65536)
	}
	var pkt rtp.Packet
	loggedRx := false
	loggedFwd := false
	loggedWriteErr := false
	loggedNAL := 0

	for {
		select {
		case <-stop:
			return
		default:
		}
		_ = conn.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
		n, srcAddr, err := conn.ReadFromUDP(buf)
		if err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				continue
			}
			return
		}
		if !isVideo && srcAddr != nil {
			b.mu.Lock()
			if b.remoteUDPAddr != nil && b.remoteUDPAddr.IP.Equal(srcAddr.IP) && b.remoteUDPAddr.Port != srcAddr.Port {
				slog.Info("rtp_symmetric_latch", "call_id", b.cfg.CallID, "from", b.remoteUDPAddr.String(), "to", srcAddr.String())
				b.remoteUDPAddr = srcAddr
			}
			b.mu.Unlock()
		}
		if err := pkt.Unmarshal(buf[:n]); err != nil {
			continue
		}
		if !loggedRx {
			loggedRx = true
			eventName := "rtp_rx_started"
			if isVideo {
				eventName = "video_rtp_rx_started"
			}
			slog.Info(eventName, "call_id", b.cfg.CallID, "from", srcAddr, "pt", pkt.PayloadType, "bytes", n, "ext", pkt.Extension, "pad", pkt.Padding, "marker", pkt.Marker)
		}
		if isVideo && loggedNAL < 5 && len(pkt.Payload) > 0 {
			loggedNAL++
			nalType := pkt.Payload[0] & 0x1F
			fuType := -1
			if nalType == 28 && len(pkt.Payload) > 1 {
				fuType = int(pkt.Payload[1] & 0x1F)
			}
			slog.Debug("video_rtp_nal", "call_id", b.cfg.CallID, "bytes", n, "nal_type", nalType, "fu_type", fuType, "marker", pkt.Marker, "ts", pkt.Timestamp)
		}
		if err := track.WriteRTP(&pkt); err != nil {
			if errors.Is(err, io.ErrClosedPipe) {
				continue
			}
			if !loggedWriteErr {
				loggedWriteErr = true
				slog.Warn("rtp_fwd_write_failed", "call_id", b.cfg.CallID, "video", isVideo, "error", err)
			}
			return
		}
		if !loggedFwd {
			loggedFwd = true
			slog.Info("rtp_fwd_started", "call_id", b.cfg.CallID, "video", isVideo, "pt", pkt.PayloadType, "bytes", n)
		}
	}
}

func (b *PionBridge) forwardBrowserToStation(remoteTrack *webrtc.TrackRemote) {
	loggedTx := false
	for {
		pkt, _, err := remoteTrack.ReadRTP()
		if err != nil {
			return
		}
		b.mu.Lock()
		conn := b.rtpConn
		remoteAddr := b.remoteUDPAddr
		b.mu.Unlock()
		if conn == nil || remoteAddr == nil {
			return
		}
		pkt.PayloadType = b.cfg.SelectedPayload
		raw, err := pkt.Marshal()
		if err != nil {
			continue
		}
		if _, err := conn.WriteToUDP(raw, remoteAddr); err == nil && !loggedTx {
			loggedTx = true
			slog.Info("rtp_tx_started", "call_id", b.cfg.CallID, "to", remoteAddr.String(), "pt", pkt.PayloadType, "bytes", len(raw))
		}
	}
}

func extractHostIPs(candidates []string) []string {
	var ips []string
	for _, entry := range candidates {
		host := strings.TrimSpace(entry)
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		if ip := net.ParseIP(host); ip != nil {
			ips = append(ips, ip.String())
		}
	}
	return ips
}
