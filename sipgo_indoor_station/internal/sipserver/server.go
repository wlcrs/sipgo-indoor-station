package sipserver

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"

	"sipgo-indoor-station/internal/config"
	"sipgo-indoor-station/internal/events"
	"sipgo-indoor-station/internal/media"
	"sipgo-indoor-station/internal/registration"
)

var redactResponseRe = regexp.MustCompile(`(response=)(?:"[^"]+"|[^,\s]+)`)

// RedactSIPText masks Digest response values before logging SIP messages.
func RedactSIPText(text string) string {
	return redactResponseRe.ReplaceAllString(text, `${1}"<redacted>"`)
}

// MediaFactory creates a MediaSession for an answered SIP call.
type MediaFactory func(session *CallSession) (MediaSession, error)

// Server wraps a sipgo UserAgent, Server, and Client for door-station SIP signaling.
type Server struct {
	cfg           config.Config
	ua            *sipgo.UserAgent
	srv           *sipgo.Server
	client        *sipgo.Client
	registrations *registration.Registry
	calls         *CallRegistry
	nonces        *NonceStore
	eventBus      *events.Bus
	ports         *media.PortAllocator
	mediaFactory  MediaFactory
}

// New creates and configures a SIP Server backed by emiago/sipgo.
func New(
	cfg config.Config,
	regs *registration.Registry,
	eventBus *events.Bus,
	ports *media.PortAllocator,
	mediaFactory MediaFactory,
) (*Server, error) {
	uaOpts := []sipgo.UserAgentOption{
		sipgo.WithUserAgent("sipgo-indoor-station/" + config.Version),
	}
	if cfg.LocalAddress != "" {
		uaOpts = append(uaOpts, sipgo.WithUserAgentHostname(cfg.LocalAddress))
	}
	ua, err := sipgo.NewUA(uaOpts...)
	if err != nil {
		return nil, fmt.Errorf("create sipgo ua: %w", err)
	}
	srv, err := sipgo.NewServer(ua)
	if err != nil {
		_ = ua.Close()
		return nil, fmt.Errorf("create sipgo server: %w", err)
	}
	client, err := sipgo.NewClient(ua)
	if err != nil {
		_ = ua.Close()
		return nil, fmt.Errorf("create sipgo client: %w", err)
	}

	s := &Server{
		cfg:           cfg,
		ua:            ua,
		srv:           srv,
		client:        client,
		registrations: regs,
		calls:         NewCallRegistry(),
		nonces:        NewNonceStore(time.Duration(cfg.SIPNonceTTL) * time.Second),
		eventBus:      eventBus,
		ports:         ports,
		mediaFactory:  mediaFactory,
	}
	s.registerHandlers()
	return s, nil
}

// Start listens on UDP listen_address:sip_port until ctx is cancelled.
func (s *Server) Start(ctx context.Context) error {
	addr := net.JoinHostPort(s.cfg.ListenAddress, strconv.Itoa(s.cfg.SIPPort))
	slog.Info("sip_server_started", "addr", addr)
	return s.srv.ListenAndServe(ctx, "udp", addr)
}

// Close shuts down the underlying sipgo user agent.
func (s *Server) Close() error {
	return s.ua.Close()
}

// Registrations returns the registration registry.
func (s *Server) Registrations() *registration.Registry {
	return s.registrations
}

// ActiveMediaSession returns the active call's MediaSession, if any.
func (s *Server) ActiveMediaSession() MediaSession {
	session := s.calls.Current()
	if session == nil {
		return nil
	}
	st := session.CurrentState()
	if st != "answered_waiting_ack" && st != "confirmed" {
		return nil
	}
	session.mu.Lock()
	defer session.mu.Unlock()
	return session.Media
}

func (s *Server) registerHandlers() {
	s.srv.OnRegister(s.handleRegister)
	s.srv.OnOptions(s.handleOptions)
	s.srv.OnInvite(s.handleInvite)
	s.srv.OnAck(s.handleAck)
	s.srv.OnBye(s.handleBye)
	s.srv.OnCancel(s.handleCancel)
	s.srv.OnNoRoute(func(req *sip.Request, tx sip.ServerTransaction) {
		res := sip.NewResponseFromRequest(req, 405, "Method Not Allowed", nil)
		res.AppendHeader(sip.NewHeader("Allow", "REGISTER, OPTIONS, INVITE, ACK, BYE, CANCEL"))
		s.respond(tx, res)
	})
}

func (s *Server) handleRegister(req *sip.Request, tx sip.ServerTransaction) {
	slog.Debug("sip_in", "source", req.Source(), "message", RedactSIPText(req.String()))

	authHdr := req.GetHeader("Authorization")
	if authHdr == nil {
		s.sendUnauthorized(req, tx, false)
		return
	}

	params := ParseDigestHeader(authHdr.Value())
	username := params["username"]
	user, ok := s.cfg.SIPUsers[username]
	if !ok {
		slog.Info("registration_failed", "reason", "unknown_user", "source", req.Source(), "username", username)
		s.sendUnauthorized(req, tx, false)
		return
	}

	result := CheckDigestResponse(
		string(req.Method),
		params,
		user.Username,
		user.Password,
		user.Realm,
		s.nonces,
		req.Recipient.String(),
	)
	if !result.OK {
		if result.Reason == "invalid_nonce" {
			slog.Info("registration_failed", "reason", "stale_nonce", "source", req.Source(), "username", user.Username)
			s.sendUnauthorized(req, tx, true)
			return
		}
		slog.Info(
			"registration_failed",
			"reason", result.Reason,
			"source", req.Source(),
			"username", user.Username,
			"auth_uri", params["uri"],
			"request_uri", req.Recipient.String(),
		)
		s.respond(tx, sip.NewResponseFromRequest(req, 403, "Forbidden", nil))
		return
	}

	contact := req.Contact()
	if contact == nil {
		s.respond(tx, sip.NewResponseFromRequest(req, 400, "Bad Request", nil))
		return
	}
	contactURI := contact.Address.String()
	expires := expiresFromRegister(req, s.cfg.SIPRegistrationTTL)
	srcIP, srcPort := splitHostPort(req.Source())
	userAgent := headerValue(req, "User-Agent")

	reg := s.registrations.Register(user.Username, contactURI, srcIP, srcPort, userAgent, &expires)
	if reg != nil {
		slog.Info(
			"registration_success",
			"username", user.Username,
			"contact", contactURI,
			"source", req.Source(),
			"expires_at", reg.ExpiresAt,
		)
		s.emit("registration_success", "", map[string]any{
			"username":    user.Username,
			"contact_uri": contactURI,
			"source":      req.Source(),
			"user_agent":  userAgent,
		})
	} else {
		slog.Info("registration_removed", "username", user.Username, "source", req.Source())
		s.emit("registration_removed", "", map[string]any{
			"username": user.Username,
			"source":   req.Source(),
		})
	}

	res := sip.NewResponseFromRequest(req, 200, "OK", nil)
	replyContact := contact.Clone()
	if replyContact.Params == nil {
		replyContact.Params = sip.NewParams()
	}
	replyContact.Params.Remove("expires")
	replyContact.Params.Add("expires", strconv.Itoa(expires))
	res.AppendHeader(replyContact)
	res.AppendHeader(sip.NewHeader("Expires", strconv.Itoa(expires)))
	s.respond(tx, res)
}

func (s *Server) sendUnauthorized(req *sip.Request, tx sip.ServerTransaction, stale bool) {
	nonce := s.nonces.Generate()
	res := sip.NewResponseFromRequest(req, 401, "Unauthorized", nil)
	res.AppendHeader(sip.NewHeader("WWW-Authenticate", BuildWWWAuthenticate(s.cfg.SIPRealm, nonce, stale)))
	s.respond(tx, res)
}

func (s *Server) handleOptions(req *sip.Request, tx sip.ServerTransaction) {
	res := sip.NewResponseFromRequest(req, 200, "OK", nil)
	res.AppendHeader(sip.NewHeader("Allow", "REGISTER, OPTIONS, INVITE, ACK, BYE, CANCEL"))
	s.respond(tx, res)
}

func (s *Server) handleInvite(req *sip.Request, tx sip.ServerTransaction) {
	slog.Debug("sip_in", "source", req.Source(), "message", RedactSIPText(req.String()))

	callID := ""
	if h := req.CallID(); h != nil {
		callID = h.Value()
	}
	cseqStr := ""
	var cseqNum uint32
	if h := req.CSeq(); h != nil {
		cseqStr = h.Value()
		cseqNum = h.SeqNo
	}

	if existing := s.calls.Get(callID); existing != nil && existing.InviteCSeq == cseqStr && existing.InviteSource == req.Source() {
		slog.Info("invite_retransmission", "call_id", callID, "state", existing.CurrentState())
		existing.mu.Lock()
		lastResp := existing.LastFinalResp
		existing.mu.Unlock()
		if lastResp != nil {
			s.respond(tx, lastResp)
		} else if existing.CurrentState() == "ringing" {
			s.respond(tx, s.responseForCall(existing, 180, "Ringing", nil, ""))
		}
		return
	}

	srcIP, srcPort := splitHostPort(req.Source())
	if s.registrations.FindBySource(srcIP, srcPort) == nil {
		s.respond(tx, sip.NewResponseFromRequest(req, 403, "Forbidden", nil))
		return
	}

	ct := strings.ToLower(strings.TrimSpace(headerValue(req, "Content-Type")))
	if ct != "application/sdp" {
		s.respond(tx, sip.NewResponseFromRequest(req, 488, "Not Acceptable Here", nil))
		return
	}

	offer := media.ParseSDP(string(req.Body()))
	codec, pt, ok := media.SelectAudioCodec(offer)
	if !ok || offer.RemoteIP == "" || offer.AudioPort == 0 {
		s.respond(tx, sip.NewResponseFromRequest(req, 488, "Not Acceptable Here", nil))
		return
	}

	localPort, err := s.ports.Allocate(s.cfg.ListenAddress)
	if err != nil {
		slog.Error("rtp_port_alloc_failed", "call_id", callID, "error", err)
		s.respond(tx, sip.NewResponseFromRequest(req, 503, "Service Unavailable", nil))
		return
	}

	var videoSel *media.VideoSelection
	if sel, ok := media.SelectVideoCodec(offer); ok {
		videoPort, err := s.ports.Allocate(s.cfg.ListenAddress)
		if err != nil {
			slog.Warn("video_rtp_port_alloc_failed", "call_id", callID, "error", err)
		} else {
			sel.LocalPort = videoPort
			videoSel = &sel
		}
	}

	remoteTarget := req.Recipient.String()
	if c := req.Contact(); c != nil {
		remoteTarget = c.Address.String()
	}

	session := newCallSession(callID)
	session.InviteRequest = req
	session.InviteTx = tx
	session.InviteSource = req.Source()
	session.InviteCSeq = cseqStr
	session.RemoteTargetURI = remoteTarget
	session.LocalToTag = randomHex(8)
	session.LocalRTPPort = localPort
	session.RemoteIP = offer.RemoteIP
	session.RemotePort = offer.AudioPort
	session.Codec = codec
	session.PayloadType = pt
	if videoSel != nil {
		session.LocalVideoRTPPort = videoSel.LocalPort
		session.RemoteVideoIP = offer.VideoRemoteIP
		session.RemoteVideoPort = offer.VideoPort
		session.VideoCodec = videoSel.Codec
		session.VideoPayloadType = videoSel.PayloadType
		session.VideoFMTP = videoSel.FMTP
	}
	session.Offer = offer
	session.LocalCSeq = cseqNum + 1

	s.calls.Add(session)
	slog.Info(
		"call_media_selected",
		"call_id", callID,
		"codec", codec,
		"payload_type", pt,
		"video_codec", session.VideoCodec,
		"video_payload_type", session.VideoPayloadType,
		"advertised_rtp", fmt.Sprintf("%s:%d", s.cfg.AdvertisedAddress(), localPort),
		"advertised_video_rtp", session.LocalVideoRTPPort,
		"bind_rtp", fmt.Sprintf("%s:%d", s.cfg.ListenAddress, localPort),
		"remote_rtp", fmt.Sprintf("%s:%d", offer.RemoteIP, offer.AudioPort),
		"remote_video_rtp", fmt.Sprintf("%s:%d", offer.VideoRemoteIP, offer.VideoPort),
	)

	tx.OnCancel(func(_ *sip.Request) {
		if session.CurrentState() == "ringing" {
			session.Transition("cancelled")
			s.calls.Remove(session.CallID)
			s.cleanupMedia(session)
			s.emit("call_cancelled", session.CallID, nil)
			session.Finish()
		}
	})

	s.respond(tx, sip.NewResponseFromRequest(req, 100, "Trying", nil))
	s.respond(tx, s.responseForCall(session, 180, "Ringing", nil, ""))

	s.emit("incoming_call", callID, map[string]any{
		"remote_ip":                   offer.RemoteIP,
		"remote_port":                 offer.AudioPort,
		"selected_audio_codec":        codec,
		"selected_audio_payload_type": pt,
	})

	// Keep the handler alive until the call is answered, rejected, or cancelled
	// so sipgo does not prematurely terminate the server transaction.
	select {
	case <-session.done:
	case <-tx.Done():
		if session.CurrentState() == "ringing" {
			session.Transition("cancelled")
			s.calls.Remove(session.CallID)
			s.cleanupMedia(session)
			s.emit("call_cancelled", session.CallID, nil)
		}
	}
}

func (s *Server) handleAck(req *sip.Request, _ sip.ServerTransaction) {
	callID := ""
	if h := req.CallID(); h != nil {
		callID = h.Value()
	}
	session := s.calls.Get(callID)
	if session == nil {
		return
	}
	switch session.CurrentState() {
	case "answered_waiting_ack":
		session.Transition("confirmed")
		s.emit("call_confirmed", session.CallID, nil)
	case "rejected":
		session.Transition("ended")
		s.calls.Remove(session.CallID)
		session.Finish()
		slog.Info("rejected_call_ack", "call_id", session.CallID)
	}
}

func (s *Server) handleBye(req *sip.Request, tx sip.ServerTransaction) {
	callID := ""
	if h := req.CallID(); h != nil {
		callID = h.Value()
	}
	if session := s.calls.Remove(callID); session != nil {
		session.Transition("ended")
		s.cleanupMedia(session)
		s.emit("call_ended", session.CallID, nil)
		session.Finish()
	}
	s.respond(tx, sip.NewResponseFromRequest(req, 200, "OK", nil))
}

func (s *Server) handleCancel(req *sip.Request, tx sip.ServerTransaction) {
	callID := ""
	if h := req.CallID(); h != nil {
		callID = h.Value()
	}
	if session := s.calls.Get(callID); session != nil && session.CurrentState() == "ringing" {
		session.Transition("cancelled")
		s.calls.Remove(session.CallID)
		s.cleanupMedia(session)
		s.emit("call_cancelled", session.CallID, nil)
		session.Finish()
	}
	s.respond(tx, sip.NewResponseFromRequest(req, 200, "OK", nil))
}

// AnswerCurrentCall answers the active ringing call with an SDP offer/answer and prepares WebRTC media.
func (s *Server) AnswerCurrentCall() (bool, error) {
	session := s.calls.Current()
	if session == nil || session.CurrentState() != "ringing" {
		slog.Info("answer_current_call_ignored", "reason", "no_ringing_call")
		s.emit("command_rejected", "", map[string]any{"command": "answer", "reason": "no_ringing_call"})
		return false, nil
	}

	if s.mediaFactory != nil {
		session.mu.Lock()
		ms := session.Media
		session.mu.Unlock()
		if ms == nil {
			created, err := s.mediaFactory(session)
			if err != nil {
				return false, fmt.Errorf("create media session: %w", err)
			}
			if err := created.Prepare(); err != nil {
				_ = created.Close()
				return false, fmt.Errorf("prepare media session: %w", err)
			}
			session.mu.Lock()
			session.Media = created
			session.mu.Unlock()
		}
	}

	var videoAnswer *media.VideoSelection
	if session.LocalVideoRTPPort > 0 && session.VideoCodec != "" {
		videoAnswer = &media.VideoSelection{
			Codec:       session.VideoCodec,
			PayloadType: session.VideoPayloadType,
			FMTP:        session.VideoFMTP,
			LocalPort:   session.LocalVideoRTPPort,
		}
	}
	sdpAnswer := media.BuildSDPAnswer(
		s.cfg.AdvertisedAddress(),
		session.LocalRTPPort,
		session.Codec,
		session.PayloadType,
		session.Offer,
		videoAnswer,
	)
	session.mu.Lock()
	session.SDPAnswer = sdpAnswer
	session.mu.Unlock()

	res := s.responseForCall(session, 200, "OK", []byte(sdpAnswer), "application/sdp")
	res.AppendHeader(sip.NewHeader("Contact", s.serverContactHeader()))
	session.mu.Lock()
	session.LastFinalResp = res
	session.mu.Unlock()

	s.respond(session.InviteTx, res)
	session.Transition("answered_waiting_ack")
	session.Finish()
	s.emit("call_answered", session.CallID, nil)
	return true, nil
}

// RejectCurrentCall rejects the active ringing call.
func (s *Server) RejectCurrentCall() (bool, error) {
	session := s.calls.Current()
	if session == nil || session.CurrentState() != "ringing" {
		slog.Info("reject_current_call_ignored", "reason", "no_ringing_call")
		s.emit("command_rejected", "", map[string]any{"command": "reject", "reason": "no_ringing_call"})
		return false, nil
	}
	res := s.responseForCall(session, s.cfg.SIPRejectResponseCode, s.cfg.SIPRejectResponseReason, nil, "")
	session.mu.Lock()
	session.LastFinalResp = res
	session.mu.Unlock()

	s.respond(session.InviteTx, res)
	session.Transition("rejected")
	s.cleanupMedia(session)
	session.Finish()
	s.emit("call_rejected", session.CallID, nil)
	return true, nil
}

// HangupCurrentCall terminates the active call with a SIP BYE.
func (s *Server) HangupCurrentCall() (bool, error) {
	session := s.calls.Current()
	if session == nil {
		slog.Info("hangup_current_call_ignored", "reason", "no_active_call")
		s.emit("command_rejected", "", map[string]any{"command": "hangup", "reason": "no_active_call"})
		return false, nil
	}
	st := session.CurrentState()
	if st != "answered_waiting_ack" && st != "confirmed" {
		slog.Info("hangup_current_call_ignored", "reason", "no_active_call")
		s.emit("command_rejected", "", map[string]any{"command": "hangup", "reason": "no_active_call"})
		return false, nil
	}

	if err := s.sendBye(session); err != nil {
		slog.Warn("send_bye_failed", "call_id", session.CallID, "error", err)
	}
	session.Transition("terminating")
	s.calls.Remove(session.CallID)
	s.cleanupMedia(session)
	session.Finish()
	s.emit("call_ended", session.CallID, nil)
	return true, nil
}

func (s *Server) sendBye(session *CallSession) error {
	var recipient sip.Uri
	if err := sip.ParseUri(session.RemoteTargetURI, &recipient); err != nil {
		return fmt.Errorf("parse remote target uri: %w", err)
	}
	bye := sip.NewRequest(sip.BYE, recipient)
	bye.SetDestination(session.InviteSource)
	bye.AppendHeader(sip.NewHeader("Max-Forwards", "70"))

	// Local dialog identity becomes From in the outbound BYE.
	if origTo := session.InviteRequest.To(); origTo != nil {
		from := origTo.AsFrom()
		if from.Params == nil {
			from.Params = sip.NewParams()
		}
		if !from.Params.Has("tag") {
			from.Params.Add("tag", session.LocalToTag)
		}
		bye.AppendHeader(&from)
	}
	if origFrom := session.InviteRequest.From(); origFrom != nil {
		to := sip.ToHeader{
			DisplayName: origFrom.DisplayName,
			Address:     origFrom.Address,
			Params:      origFrom.Params.Clone(),
		}
		bye.AppendHeader(&to)
	}
	if cid := session.InviteRequest.CallID(); cid != nil {
		bye.AppendHeader(cid)
	}
	bye.AppendHeader(&sip.CSeqHeader{SeqNo: session.LocalCSeq, MethodName: sip.BYE})
	bye.AppendHeader(sip.NewHeader("Contact", s.serverContactHeader()))
	slog.Debug("sip_out", "dest", session.InviteSource, "message", RedactSIPText(bye.String()))
	return s.client.WriteRequest(bye)
}

func (s *Server) responseForCall(session *CallSession, statusCode int, reason string, body []byte, contentType string) *sip.Response {
	res := sip.NewResponseFromRequest(session.InviteRequest, statusCode, reason, body)
	if to := res.To(); to != nil {
		if to.Params == nil {
			to.Params = sip.NewParams()
		}
		// sip.NewResponseFromRequest generates a random To tag per call;
		// replace it so 180 Ringing, 200 OK, and outbound BYE share one dialog tag.
		to.Params.Remove("tag")
		to.Params.Add("tag", session.LocalToTag)
	}
	if contentType != "" {
		ct := sip.ContentTypeHeader(contentType)
		res.AppendHeader(&ct)
	}
	return res
}

func (s *Server) serverContactHeader() string {
	return fmt.Sprintf("<sip:sipgo_indoor_station@%s:%d>", s.cfg.AdvertisedAddress(), s.cfg.SIPPort)
}

func (s *Server) cleanupMedia(session *CallSession) {
	session.mu.Lock()
	ms := session.Media
	session.Media = nil
	session.mu.Unlock()
	if ms != nil {
		if err := ms.Close(); err != nil {
			slog.Warn("media_close_failed", "call_id", session.CallID, "error", err)
		}
	}
	s.ports.Release(session.LocalRTPPort)
	s.ports.Release(session.LocalVideoRTPPort)
}

func (s *Server) respond(tx sip.ServerTransaction, res *sip.Response) {
	slog.Debug("sip_out", "dest", res.Destination(), "message", RedactSIPText(res.String()))
	if err := tx.Respond(res); err != nil {
		slog.Warn("sip_respond_failed", "status", res.StatusCode, "error", err)
	}
}

func (s *Server) emit(name, callID string, data map[string]any) {
	if s.eventBus != nil {
		s.eventBus.Publish(events.New(name, callID, data))
	}
}

func expiresFromRegister(req *sip.Request, defaultTTL int) int {
	if contact := req.Contact(); contact != nil && contact.Params != nil {
		if raw, ok := contact.Params.Get("expires"); ok {
			if val, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil {
				return val
			}
		}
	}
	if raw := headerValue(req, "Expires"); raw != "" {
		if val, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil {
			return val
		}
	}
	return defaultTTL
}

func headerValue(req *sip.Request, name string) string {
	h := req.GetHeader(strings.ToLower(name))
	if h == nil {
		return ""
	}
	return h.Value()
}

func splitHostPort(addr string) (string, int) {
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return addr, 0
	}
	port, _ := strconv.Atoi(portStr)
	return host, port
}

func randomHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
