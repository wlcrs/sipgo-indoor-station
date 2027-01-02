package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"sipgo-indoor-station/internal/config"
	"sipgo-indoor-station/internal/discovery"
	"sipgo-indoor-station/internal/events"
	"sipgo-indoor-station/internal/httpapi"
	"sipgo-indoor-station/internal/media"
	"sipgo-indoor-station/internal/registration"
	"sipgo-indoor-station/internal/sipserver"
)

func main() {
	cfg := config.Load()
	logLevel := slog.LevelInfo
	if cfg.LogLevel == "debug" {
		logLevel = slog.LevelDebug
	}
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: logLevel})))

	apiToken, err := config.ResolveAPIToken(cfg)
	if err != nil {
		slog.Error("api_token_init_failed", "error", err)
		os.Exit(1)
	}
	cfg.APIToken = apiToken

	if cfg.LocalAddress == "" {
		if detected := discovery.DetectLocalIP(); detected != "" {
			cfg.LocalAddress = detected
			slog.Info("local_address_autodetected", "local_address", detected)
		} else if cfg.ListenAddress == "0.0.0.0" {
			slog.Warn("local_address_not_set_advertising_unspecified", "address", "0.0.0.0")
		}
	}
	eventBus := events.NewBus()
	regs := registration.NewRegistry(cfg.SIPRegistrationTTL, cfg.SIPRegistrationStorePath)
	ports := media.NewPortAllocator(cfg.RTPPortMin, cfg.RTPPortMax)

	iceCandidates := append([]string(nil), cfg.WebRTCICECandidates...)
	if cfg.LocalAddress != "" {
		iceCandidates = append([]string{cfg.LocalAddress}, iceCandidates...)
	}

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
			SinglePeer:           cfg.WebRTCSinglePeer,
			STUNServers:          cfg.WebRTCSTUNServers,
			TURNServers:          cfg.WebRTCTURNServers,
			TURNSecret:           cfg.WebRTCTURNSecret,
			TURNCredentialTTL:    cfg.WebRTCTURNCredentialTTL,
			TURNUsername:         cfg.WebRTCTURNUsername,
			TURNPassword:         cfg.WebRTCTURNPassword,
			ICETransportPolicy:   cfg.WebRTCICETransportPolicy,
			ICECandidates:        iceCandidates,
			ICEUDPPort:           cfg.WebRTCICEUDPPort,
		}), nil
	}

	sipSrv, err := sipserver.New(cfg, regs, eventBus, ports, mediaFactory)
	if err != nil {
		slog.Error("sip_server_init_failed", "error", err)
		os.Exit(1)
	}
	defer func() { _ = sipSrv.Close() }()

	httpSrv := httpapi.New(cfg, eventBus, sipSrv)
	announcer := discovery.NewSupervisorAnnouncer(cfg.HTTPPort, cfg.APIToken)
	eventBus.Subscribe(announcer.HandleEvent)

	for _, reg := range regs.Active() {
		eventBus.Publish(events.New("registration_success", "", map[string]any{
			"username":    reg.Username,
			"contact_uri": reg.ContactURI,
			"source":      fmt.Sprintf("%s:%d", reg.SourceIP, reg.SourcePort),
			"user_agent":  reg.UserAgent,
			"restored":    true,
		}))
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	media.ValidateTURNConfigAsync(ctx, cfg, eventBus)

	errCh := make(chan error, 2)
	go func() { errCh <- sipSrv.Start(ctx) }()
	go func() { errCh <- httpSrv.Start() }()

	select {
	case <-ctx.Done():
		slog.Info("shutdown_requested")
	case err := <-errCh:
		if err != nil {
			slog.Error("server_failed", "error", err)
		}
		stop()
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(shutdownCtx)
}
