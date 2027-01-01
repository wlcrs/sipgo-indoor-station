package sipserver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"regexp"
	"slices"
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

// Server wraps a sipgo UserAgent, Server, and DialogUA for door-station SIP signaling.
type Server struct {
	cfg           config.Config
	ua            *sipgo.UserAgent
	srv           *sipgo.Server
	dialogUA      *sipgo.DialogUA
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
	logger := slog.Default()
	uaOpts := []sipgo.UserAgentOption{
		sipgo.WithUserAgent("sipgo-indoor-station/" + config.Version),
		sipgo.WithUserAgentTransportLayerOptions(
			sip.WithTransportLayerLogger(logger.With("caller", "TransportLayer")),
		),
		sipgo.WithUserAgentTransactionLayerOptions(
			sip.WithTransactionLayerLogger(logger.With("caller", "TransactionLayer")),
			sip.WithTransactionLayerUnhandledResponseHandler(func(r *sip.Response) {
				slog.Debug("sip_unhandled_response", "msg", r.Short())
			}),
		),
	}
	if cfg.LocalAddress != "" {
		uaOpts = append(uaOpts, sipgo.WithUserAgentHostname(cfg.LocalAddress))
	}
	ua, err := sipgo.NewUA(uaOpts...)
	if err != nil {
		return nil, fmt.Errorf("create sipgo ua: %w", err)
	}
	srv, err := sipgo.NewServer(ua, sipgo.WithServerLogger(logger.With("caller", "Server")))
	if err != nil {
		_ = ua.Close()
		return nil, fmt.Errorf("create sipgo server: %w", err)
	}
	client, err := sipgo.NewClient(ua, sipgo.WithClientLogger(logger.With("caller", "Client")))
	if err != nil {
		_ = ua.Close()
		return nil, fmt.Errorf("create sipgo client: %w", err)
	}

	dialogUA := &sipgo.DialogUA{
		Client: client,
		ContactHDR: sip.ContactHeader{
			Address: sip.Uri{
				User: "sipgo_indoor_station",
				Host: cfg.AdvertisedAddress(),
				Port: cfg.SIPPort,
			},
		},
		RewriteContact: true,
	}

	s := &Server{
		cfg:           cfg,
		ua:            ua,
		srv:           srv,
		dialogUA:      dialogUA,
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
		res := sip.NewResponseFromRequest(req, sip.StatusMethodNotAllowed, "Method Not Allowed", nil)
		res.AppendHeader(sip.NewHeader("Allow", s.allowHeader()))
		s.respond(tx, res)
	})
}

func (s *Server) allowHeader() string {
	methods := s.srv.RegisteredMethods()
	slices.Sort(methods)
	return strings.Join(methods, ", ")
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
		s.respond(tx, sip.NewResponseFromRequest(req, sip.StatusForbidden, "Forbidden", nil))
		return
	}

	contact := req.Contact()
	if contact == nil {
		s.respond(tx, sip.NewResponseFromRequest(req, sip.StatusBadRequest, "Bad Request", nil))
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

	res := sip.NewResponseFromRequest(req, sip.StatusOK, "OK", nil)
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
	res := sip.NewResponseFromRequest(req, sip.StatusUnauthorized, "Unauthorized", nil)
	res.AppendHeader(sip.NewHeader("WWW-Authenticate", BuildWWWAuthenticate(s.cfg.SIPRealm, nonce, stale)))
	s.respond(tx, res)
}

func (s *Server) handleOptions(req *sip.Request, tx sip.ServerTransaction) {
	res := sip.NewResponseFromRequest(req, sip.StatusOK, "OK", nil)
	res.AppendHeader(sip.NewHeader("Allow", s.allowHeader()))
	s.respond(tx, res)
}

func (s *Server) handleInvite(req *sip.Request, tx sip.ServerTransaction) {
	slog.Debug("sip_in", "source", req.Source(), "message", RedactSIPText(req.String()))

	callID := ""
	if h := req.CallID(); h != nil {
		callID = h.Value()
	}
	cseqStr := ""
	if h := req.CSeq(); h != nil {
		cseqStr = h.Value()
	}

	if existing := s.calls.FindByCallID(callID); existing != nil && existing.InviteCSeq == cseqStr && existing.InviteSource == req.Source() {
		slog.Info("invite_retransmission", "call_id", callID, "state", existing.CurrentState())
		return
	}

	srcIP, srcPort := splitHostPort(req.Source())
	if s.registrations.FindBySource(srcIP, srcPort) == nil {
		s.respond(tx, sip.NewResponseFromRequest(req, sip.StatusForbidden, "Forbidden", nil))
		return
	}

	ct := ""
	if h := req.ContentType(); h != nil {
		ct, _, _ = strings.Cut(strings.ToLower(strings.TrimSpace(h.Value())), ";")
		ct = strings.TrimSpace(ct)
	}
	if ct != "application/sdp" {
		s.respond(tx, sip.NewResponseFromRequest(req, sip.StatusNotAcceptableHere, "Not Acceptable Here", nil))
		return
	}

	offer := media.ParseSDP(string(req.Body()))
	codec, pt, ok := media.SelectAudioCodec(offer)
	if !ok || offer.RemoteIP == "" || offer.AudioPort == 0 {
		s.respond(tx, sip.NewResponseFromRequest(req, sip.StatusNotAcceptableHere, "Not Acceptable Here", nil))
		return
	}

	dialog, err := s.dialogUA.ReadInvite(req, tx)
	if err != nil {
		slog.Warn("dialog_read_invite_failed", "call_id", callID, "error", err)
		s.respond(tx, sip.NewResponseFromRequest(req, sip.StatusBadRequest, "Bad Request", nil))
		return
	}

	localPort, err := s.ports.Allocate(s.cfg.ListenAddress)
	if err != nil {
		slog.Error("rtp_port_alloc_failed", "call_id", callID, "error", err)
		_ = dialog.Respond(sip.StatusServiceUnavailable, "Service Unavailable", nil)
		_ = dialog.Close()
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

	session := newCallSession(callID, dialog)
	session.InviteSource = req.Source()
	session.InviteCSeq = cseqStr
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

	if err := dialog.Respond(sip.StatusTrying, "Trying", nil); err != nil {
		slog.Warn("sip_100_failed", "call_id", callID, "error", err)
	}
	if err := dialog.Respond(sip.StatusRinging, "Ringing", nil); err != nil {
		slog.Warn("sip_180_failed", "call_id", callID, "error", err)
	}
	if dialog.Context().Err() != nil {
		s.cleanupMedia(session)
		_ = dialog.Close()
		return
	}

	// Publish the session only after 100/180 finish so no concurrent Respond/RespondSDP
	// races with sipgo writing Dialog.InviteResponse.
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

	s.emit("incoming_call", callID, map[string]any{
		"remote_ip":                   offer.RemoteIP,
		"remote_port":                 offer.AudioPort,
		"selected_audio_codec":        codec,
		"selected_audio_payload_type": pt,
	})

	// Keep the handler alive until the dialog ends, is cancelled, or is explicitly finished
	// so sipgo does not prematurely terminate the INVITE server transaction.
	select {
	case <-session.done:
	case <-dialog.Context().Done():
		if session.TransitionIf("ringing", "cancelled") {
			s.calls.Remove(session.DialogID)
			s.cleanupMedia(session)
			s.emit("call_cancelled", session.CallID, nil)
		}
	}
}

func (s *Server) handleAck(req *sip.Request, tx sip.ServerTransaction) {
	dialogID, err := sip.DialogIDFromRequestUAS(req)
	if err != nil {
		return
	}
	session := s.calls.Get(dialogID)
	if session == nil {
		return
	}
	switch session.CurrentState() {
	case "answered_waiting_ack", "terminating":
		if err := session.Dialog.ReadAck(req, tx); err != nil {
			slog.Warn("dialog_read_ack_failed", "call_id", session.CallID, "error", err)
			return
		}
		if session.TransitionIf("answered_waiting_ack", "confirmed") {
			s.emit("call_confirmed", session.CallID, nil)
		}
	}
}

func (s *Server) handleBye(req *sip.Request, tx sip.ServerTransaction) {
	dialogID, err := sip.DialogIDFromRequestUAS(req)
	if err != nil {
		s.respond(tx, sip.NewResponseFromRequest(req, sip.StatusCallTransactionDoesNotExists, "Call/Transaction Does Not Exist", nil))
		return
	}
	session := s.calls.Get(dialogID)
	if session == nil {
		s.respond(tx, sip.NewResponseFromRequest(req, sip.StatusCallTransactionDoesNotExists, "Call/Transaction Does Not Exist", nil))
		return
	}
	if err := session.Dialog.ReadBye(req, tx); err != nil {
		slog.Warn("dialog_read_bye_failed", "call_id", session.CallID, "error", err)
		if errors.Is(err, sipgo.ErrDialogInvalidCseq) {
			s.respond(tx, sip.NewResponseFromRequest(req, sip.StatusInternalServerError, "Server Internal Error", nil))
		} else {
			s.respond(tx, sip.NewResponseFromRequest(req, sip.StatusCallTransactionDoesNotExists, "Call/Transaction Does Not Exist", nil))
		}
		return
	}
	if s.calls.Remove(dialogID) != nil {
		session.Transition("ended")
		s.cleanupMedia(session)
		session.Finish()
		s.emit("call_ended", session.CallID, nil)
	}
}

func (s *Server) handleCancel(req *sip.Request, tx sip.ServerTransaction) {
	// Matching CANCELs are handled by sipgo's TransactionLayer via tx.OnCancel
	// (200 OK + 487 Request Terminated). Reaching OnCancel means no pending INVITE
	// transaction matched this CANCEL.
	s.respond(tx, sip.NewResponseFromRequest(req, sip.StatusCallTransactionDoesNotExists, "Call/Transaction Does Not Exist", nil))
}

// AnswerCurrentCall answers the active ringing call using DialogServerSession.RespondSDP.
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

	if !session.TransitionIf("ringing", "answered_waiting_ack") {
		s.cleanupMedia(session)
		slog.Info("answer_current_call_ignored", "reason", "call_no_longer_ringing", "call_id", session.CallID)
		s.emit("command_rejected", session.CallID, map[string]any{"command": "answer", "reason": "no_ringing_call"})
		return false, nil
	}
	// RespondSDP retransmits 200 OK per RFC 6026 until ACK is read by Dialog.ReadAck.
	go func() {
		if err := session.Dialog.RespondSDP([]byte(sdpAnswer)); err != nil {
			slog.Warn("dialog_respond_sdp_failed", "call_id", session.CallID, "error", err)
			if s.calls.Remove(session.DialogID) != nil {
				nextState := "ended"
				eventName := "call_ended"
				if errors.Is(err, sip.ErrTransactionCanceled) || session.Dialog.Context().Err() != nil {
					nextState = "cancelled"
					eventName = "call_cancelled"
				}
				session.Transition(nextState)
				s.cleanupMedia(session)
				_ = session.Dialog.Close()
				session.Finish()
				s.emit(eventName, session.CallID, nil)
			}
		}
	}()
	s.emit("call_answered", session.CallID, nil)
	return true, nil
}

// RejectCurrentCall rejects the active ringing call.
func (s *Server) RejectCurrentCall() (bool, error) {
	session := s.calls.Current()
	if session == nil || !session.TransitionIf("ringing", "rejected") {
		slog.Info("reject_current_call_ignored", "reason", "no_ringing_call")
		s.emit("command_rejected", "", map[string]any{"command": "reject", "reason": "no_ringing_call"})
		return false, nil
	}

	s.cleanupMedia(session)
	go func() {
		if err := session.Dialog.Respond(s.cfg.SIPRejectResponseCode, s.cfg.SIPRejectResponseReason, nil); err != nil {
			slog.Warn("dialog_reject_failed", "call_id", session.CallID, "error", err)
		}
		s.calls.Remove(session.DialogID)
		_ = session.Dialog.Close()
		session.Finish()
	}()
	s.emit("call_rejected", session.CallID, nil)
	return true, nil
}

// HangupCurrentCall terminates the active call via DialogServerSession.Bye.
func (s *Server) HangupCurrentCall() (bool, error) {
	session := s.calls.Current()
	if session == nil || (!session.TransitionIf("answered_waiting_ack", "terminating") && !session.TransitionIf("confirmed", "terminating")) {
		slog.Info("hangup_current_call_ignored", "reason", "no_active_call")
		s.emit("command_rejected", "", map[string]any{"command": "hangup", "reason": "no_active_call"})
		return false, nil
	}

	byeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := session.Dialog.Bye(byeCtx); err != nil {
		slog.Warn("dialog_bye_failed", "call_id", session.CallID, "error", err)
	}
	if s.calls.Remove(session.DialogID) != nil {
		s.cleanupMedia(session)
		_ = session.Dialog.Close()
		session.Finish()
		s.emit("call_ended", session.CallID, nil)
	}
	return true, nil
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
