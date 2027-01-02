package media

import (
	"context"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pion/turn/v5"

	"sipgo-indoor-station/internal/config"
	"sipgo-indoor-station/internal/events"
	"sipgo-indoor-station/internal/state"
)

func TestParseTURNURI(t *testing.T) {
	cases := []struct {
		raw       string
		scheme    string
		host      string
		port      int
		transport string
		wantErr   bool
	}{
		{"turn:turn.example.com", "turn", "turn.example.com", 3478, "udp", false},
		{"turn:turn.example.com:3479?transport=tcp", "turn", "turn.example.com", 3479, "tcp", false},
		{"turns:turn.example.com:5349?transport=tcp", "turns", "turn.example.com", 5349, "tcp", false},
		{"turns:turn.example.com", "turns", "turn.example.com", 5349, "tcp", false},
		{"turns:turn.example.com:5349?transport=udp", "", "", 0, "", true},
		{"turn:turn.example.com?transport=sctp", "", "", 0, "", true},
		{"stun:stun.example.com:3478", "", "", 0, "", true},
		{"turn://", "", "", 0, "", true},
		{"turn:turn.example.com:99999", "", "", 0, "", true},
		{"", "", "", 0, "", true},
	}
	for _, tc := range cases {
		got, err := ParseTURNURI(tc.raw)
		if tc.wantErr {
			if err == nil {
				t.Errorf("ParseTURNURI(%q): expected error, got %+v", tc.raw, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("ParseTURNURI(%q): unexpected error: %v", tc.raw, err)
			continue
		}
		if got.Scheme != tc.scheme || got.Host != tc.host || got.Port != tc.port || got.Transport != tc.transport {
			t.Errorf("ParseTURNURI(%q): got %+v", tc.raw, got)
		}
	}
}

func TestValidateTURNConfigStatic(t *testing.T) {
	// Relay without TURN servers.
	w := ValidateTURNConfigStatic(config.Config{WebRTCICETransportPolicy: "relay"})
	if len(w) != 1 || !strings.Contains(w[0], "no webrtc_turn_servers") {
		t.Fatalf("expected relay warning, got %+v", w)
	}

	// Missing credentials.
	w = ValidateTURNConfigStatic(config.Config{WebRTCTURNServers: []string{"turn:turn.example.com:3478"}})
	if len(w) != 1 || !strings.Contains(w[0], "without webrtc_turn_secret") {
		t.Fatalf("expected missing-credentials warning, got %+v", w)
	}

	// Secret + static creds + low TTL + bad URI.
	w = ValidateTURNConfigStatic(config.Config{
		WebRTCTURNServers:       []string{"http://bad"},
		WebRTCTURNSecret:        "secret",
		WebRTCTURNCredentialTTL: 10,
		WebRTCTURNUsername:      "u",
		WebRTCTURNPassword:      "p",
	})
	if len(w) != 3 {
		t.Fatalf("expected 3 warnings, got %+v", w)
	}

	// Valid ephemeral secret config.
	w = ValidateTURNConfigStatic(config.Config{
		WebRTCTURNServers:        []string{"turns:turn.example.com:5349?transport=tcp"},
		WebRTCTURNSecret:         "secret",
		WebRTCTURNCredentialTTL:  3600,
		WebRTCICETransportPolicy: "all",
	})
	if len(w) != 0 {
		t.Fatalf("expected no warnings, got %+v", w)
	}
}

func TestProbeTURNServerUDP(t *testing.T) {
	udpListener, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := udpListener.LocalAddr().(*net.UDPAddr).Port

	secret := "test-turn-secret"
	srv, err := turn.NewServer(turn.ServerConfig{
		Realm:       "test.local",
		AuthHandler: turn.LongTermTURNRESTAuthHandler(secret, nil),
		PacketConnConfigs: []turn.PacketConnConfig{
			{
				PacketConn: udpListener,
				RelayAddressGenerator: &turn.RelayAddressGeneratorStatic{
					RelayAddress: net.ParseIP("127.0.0.1"),
					Address:      "127.0.0.1",
				},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Close() }()

	user, pass, _ := config.GenerateTURNCredentials(secret, 3600, time.Now())
	uri := "turn:" + net.JoinHostPort("127.0.0.1", strconv.Itoa(port)) + "?transport=udp"

	relayAddr, err := ProbeTURNServer(context.Background(), uri, user, pass, 3*time.Second)
	if err != nil {
		t.Fatalf("expected successful TURN allocate probe, got error: %v", err)
	}
	if !strings.HasPrefix(relayAddr, "127.0.0.1:") {
		t.Fatalf("unexpected relay address: %q", relayAddr)
	}

	// Wrong password should fail cleanly.
	if _, err := ProbeTURNServer(context.Background(), uri, user, "wrong-pass", 2*time.Second); err == nil {
		t.Fatal("expected auth failure for wrong TURN password")
	}
}

func TestValidateTURNConfigAsyncPublishesStatus(t *testing.T) {
	bus := events.NewBus()
	appState := state.New()
	appState.CallState = "ringing"
	bus.Subscribe(func(e events.Event) {
		state.ApplyEvent(&appState, e)
	})

	ValidateTURNConfigAsync(context.Background(), config.Config{
		WebRTCICETransportPolicy: "relay",
	}, bus)

	if len(appState.TURNWarnings) != 1 {
		t.Fatalf("expected 1 TURN warning in state, got %+v", appState.TURNWarnings)
	}
	if appState.CallState != "ringing" || appState.LastEvent != nil {
		t.Fatalf("turn_status should not clobber call state or last event: %+v", appState)
	}
}

func TestValidateTURNConfigPeriodicRecoversAndClearsError(t *testing.T) {
	// Reserve a UDP port, close it so the first probe fails, then start a TURN server on it.
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := pc.LocalAddr().(*net.UDPAddr).Port
	_ = pc.Close()

	secret := "periodic-secret"
	uri := "turn:" + net.JoinHostPort("127.0.0.1", strconv.Itoa(port)) + "?transport=udp"
	bus := events.NewBus()
	updates := make(chan []state.TURNServerError, 8)
	bus.Subscribe(func(e events.Event) {
		if e.Name != "turn_status" {
			return
		}
		errs, _ := e.Data["errors"].([]state.TURNServerError)
		cp := append([]state.TURNServerError(nil), errs...)
		updates <- cp
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Start with wrong secret so initial probe deterministically fails once server is up.
	udpListener, err := net.ListenPacket("udp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		t.Fatal(err)
	}
	badSrv, err := turn.NewServer(turn.ServerConfig{
		Realm:       "test.local",
		AuthHandler: turn.LongTermTURNRESTAuthHandler("other-secret", nil),
		PacketConnConfigs: []turn.PacketConnConfig{
			{
				PacketConn: udpListener,
				RelayAddressGenerator: &turn.RelayAddressGeneratorStatic{
					RelayAddress: net.ParseIP("127.0.0.1"),
					Address:      "127.0.0.1",
				},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	ValidateTURNConfigPeriodic(ctx, config.Config{
		WebRTCTURNServers:       []string{uri},
		WebRTCTURNSecret:        secret,
		WebRTCTURNCredentialTTL: 3600,
	}, bus, 50*time.Millisecond)

	// Drain initial empty publish from static check, wait for probe failure.
	deadline := time.After(3 * time.Second)
	gotFail := false
	for !gotFail {
		select {
		case errs := <-updates:
			if len(errs) == 1 {
				gotFail = true
			}
		case <-deadline:
			_ = badSrv.Close()
			t.Fatal("timed out waiting for periodic TURN probe failure")
		}
	}

	// Swap in server with matching secret and verify the next periodic probe clears errors.
	_ = badSrv.Close()
	udpListener2, err := net.ListenPacket("udp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		t.Fatal(err)
	}
	goodSrv, err := turn.NewServer(turn.ServerConfig{
		Realm:       "test.local",
		AuthHandler: turn.LongTermTURNRESTAuthHandler(secret, nil),
		PacketConnConfigs: []turn.PacketConnConfig{
			{
				PacketConn: udpListener2,
				RelayAddressGenerator: &turn.RelayAddressGeneratorStatic{
					RelayAddress: net.ParseIP("127.0.0.1"),
					Address:      "127.0.0.1",
				},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = goodSrv.Close() }()

	deadline = time.After(3 * time.Second)
	for {
		select {
		case errs := <-updates:
			if len(errs) == 0 {
				return
			}
		case <-deadline:
			t.Fatal("timed out waiting for periodic TURN probe recovery")
		}
	}
}
