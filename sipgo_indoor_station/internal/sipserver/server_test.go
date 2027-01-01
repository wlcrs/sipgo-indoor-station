package sipserver

import (
	"context"
	"fmt"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"sipgo-indoor-station/internal/config"
	"sipgo-indoor-station/internal/events"
	"sipgo-indoor-station/internal/media"
	"sipgo-indoor-station/internal/registration"
)

func TestDigestAuthQopAndLegacyAndStale(t *testing.T) {
	store := NewNonceStore(60 * time.Second)
	nonce := store.Generate()

	// qop=auth
	resp := CalculateDigestResponse("REGISTER", "8001", "sip.local", "secret", "sip:127.0.0.1", nonce, "auth", "00000001", "abc123")
	hdr := fmt.Sprintf(`Digest username="8001", realm="sip.local", nonce="%s", uri="sip:127.0.0.1", qop=auth, nc=00000001, cnonce="abc123", response="%s", algorithm=MD5`, nonce, resp)
	params := ParseDigestHeader(hdr)
	res := CheckDigestResponse("REGISTER", params, "8001", "secret", "sip.local", store, "sip:127.0.0.1")
	if !res.OK {
		t.Fatalf("expected valid qop=auth digest, got reason=%s", res.Reason)
	}

	// Legacy RFC 2069 (no qop)
	legacyResp := CalculateDigestResponse("REGISTER", "8001", "sip.local", "secret", "sip:127.0.0.1", nonce, "", "", "")
	legacyParams := map[string]string{
		"username": "8001",
		"realm":    "sip.local",
		"nonce":    nonce,
		"uri":      "sip:127.0.0.1",
		"response": legacyResp,
	}
	res = CheckDigestResponse("REGISTER", legacyParams, "8001", "secret", "sip.local", store, "sip:127.0.0.1")
	if !res.OK {
		t.Fatalf("expected valid legacy digest, got reason=%s", res.Reason)
	}

	// Stale nonce with valid password
	res = CheckDigestResponse("REGISTER", map[string]string{
		"username": "8001",
		"realm":    "sip.local",
		"nonce":    "expired-nonce",
		"uri":      "sip:127.0.0.1",
		"response": CalculateDigestResponse("REGISTER", "8001", "sip.local", "secret", "sip:127.0.0.1", "expired-nonce", "", "", ""),
	}, "8001", "secret", "sip.local", store, "sip:127.0.0.1")
	if res.OK || res.Reason != "invalid_nonce" {
		t.Fatalf("expected invalid_nonce, got ok=%v reason=%s", res.OK, res.Reason)
	}

	// Wrong password
	params["response"] = "deadbeef"
	res = CheckDigestResponse("REGISTER", params, "8001", "secret", "sip.local", store, "sip:127.0.0.1")
	if res.OK || res.Reason != "bad_response" {
		t.Fatalf("expected bad_response, got ok=%v reason=%s", res.OK, res.Reason)
	}
}

func TestDahuaRegisterOverUDP(t *testing.T) {
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	sipPort := pc.LocalAddr().(*net.UDPAddr).Port
	_ = pc.Close()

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
	}

	bus := events.NewBus()
	var registered atomic.Bool
	bus.Subscribe(func(e events.Event) {
		if e.Name == "registration_success" {
			registered.Store(true)
		}
	})
	regs := registration.NewRegistry(3600, "")
	ports := media.NewPortAllocator(45000, 45010)
	srv, err := New(cfg, regs, bus, ports, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Close() }()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = srv.Start(ctx) }()
	time.Sleep(150 * time.Millisecond)

	clientConn, err := net.DialUDP("udp", nil, &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: sipPort})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = clientConn.Close() }()
	localPort := clientConn.LocalAddr().(*net.UDPAddr).Port

	reqURI := fmt.Sprintf("sip:127.0.0.1:%d", sipPort)
	register1 := strings.Join([]string{
		"REGISTER " + reqURI + " SIP/2.0",
		"Call-ID: 52c626bebca7b75ec9ae1335a3d8fc28",
		fmt.Sprintf("Contact: <sip:8001@127.0.0.1:%d>", localPort),
		"Content-Length: 0",
		"CSeq: 591 REGISTER",
		"Expires: 60",
		fmt.Sprintf("From: <sip:8001@127.0.0.1:%d>;tag=6997c075e49221f36c1133e273ae508d", sipPort),
		"Max-Forwards: 70",
		"PhoneState: 0",
		fmt.Sprintf("To: <sip:8001@127.0.0.1:%d>", sipPort),
		"User-Agent: Dahua UAC/3.0 VTO2202F-P-S2 V4.511.0.0 SN:8F037BEPAJ9C8FA",
		fmt.Sprintf("Via: SIP/2.0/UDP 127.0.0.1:%d;rport;branch=z9hG4bK5f162d5f39a486b8f1d66c8ef0dcbb2b", localPort),
		"",
		"",
	}, "\r\n")

	if _, err := clientConn.Write([]byte(register1)); err != nil {
		t.Fatal(err)
	}
	_ = clientConn.SetReadDeadline(time.Now().Add(3 * time.Second))
	buf := make([]byte, 4096)
	n, err := clientConn.Read(buf)
	if err != nil {
		t.Fatalf("read 401: %v", err)
	}
	resp1 := string(buf[:n])
	if !strings.Contains(resp1, "401 Unauthorized") {
		t.Fatalf("expected 401 Unauthorized, got:\n%s", resp1)
	}

	var wwwAuth string
	for _, line := range strings.Split(resp1, "\r\n") {
		if strings.HasPrefix(strings.ToLower(line), "www-authenticate:") {
			wwwAuth = strings.TrimSpace(line[len("www-authenticate:"):])
			break
		}
	}
	challenge := ParseDigestHeader(wwwAuth)
	nonce := challenge["nonce"]
	if nonce == "" {
		t.Fatalf("missing nonce in WWW-Authenticate: %q", wwwAuth)
	}

	digestResp := CalculateDigestResponse("REGISTER", "8001", "127.0.0.1", "secret", reqURI, nonce, "auth", "00000001", "deadbeef")
	authHeader := fmt.Sprintf(`Digest username="8001", realm="127.0.0.1", nonce="%s", uri="%s", qop=auth, nc=00000001, cnonce="deadbeef", response="%s", algorithm=MD5`, nonce, reqURI, digestResp)

	register2 := strings.Join([]string{
		"REGISTER " + reqURI + " SIP/2.0",
		"Call-ID: 52c626bebca7b75ec9ae1335a3d8fc28",
		fmt.Sprintf("Contact: <sip:8001@127.0.0.1:%d>", localPort),
		"Authorization: " + authHeader,
		"Content-Length: 0",
		"CSeq: 592 REGISTER",
		"Expires: 60",
		fmt.Sprintf("From: <sip:8001@127.0.0.1:%d>;tag=6997c075e49221f36c1133e273ae508d", sipPort),
		"Max-Forwards: 70",
		"PhoneState: 0",
		fmt.Sprintf("To: <sip:8001@127.0.0.1:%d>", sipPort),
		"User-Agent: Dahua UAC/3.0 VTO2202F-P-S2 V4.511.0.0 SN:8F037BEPAJ9C8FA",
		fmt.Sprintf("Via: SIP/2.0/UDP 127.0.0.1:%d;rport;branch=z9hG4bK5f162d5f39a486b8f1d66c8ef0dcbb2c", localPort),
		"",
		"",
	}, "\r\n")

	if _, err := clientConn.Write([]byte(register2)); err != nil {
		t.Fatal(err)
	}
	n, err = clientConn.Read(buf)
	if err != nil {
		t.Fatalf("read 200: %v", err)
	}
	resp2 := string(buf[:n])
	if !strings.Contains(resp2, "200 OK") {
		t.Fatalf("expected 200 OK, got:\n%s", resp2)
	}
	if !strings.Contains(strings.ToLower(resp2), "expires=60") {
		t.Fatalf("expected contact expires=60 in 200 OK, got:\n%s", resp2)
	}
	if !registered.Load() {
		t.Fatal("expected registration_success event")
	}
	if regs.Get("8001") == nil {
		t.Fatal("expected user 8001 to be stored in registry")
	}
}
