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

func TestSIPDialogEdgeCases(t *testing.T) {
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	sipPort := pc.LocalAddr().(*net.UDPAddr).Port
	_ = pc.Close()

	cfg := config.Config{
		ListenAddress:           "127.0.0.1",
		LocalAddress:            "127.0.0.1",
		SIPPort:                 sipPort,
		SIPRealm:                "127.0.0.1",
		SIPNonceTTL:             300,
		SIPRegistrationTTL:      3600,
		SIPRejectResponseCode:   486,
		SIPRejectResponseReason: "Busy Here",
		SIPUsers: map[string]config.SipUser{
			"8001": {Username: "8001", Password: "secret", Realm: "127.0.0.1"},
		},
	}

	bus := events.NewBus()
	regs := registration.NewRegistry(3600, "")
	ports := media.NewPortAllocator(45100, 45110)
	srv, err := New(cfg, regs, bus, ports, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Close() }()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = srv.Start(ctx) }()
	time.Sleep(150 * time.Millisecond)

	conn, err := net.DialUDP("udp", nil, &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: sipPort})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	localPort := conn.LocalAddr().(*net.UDPAddr).Port
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	buf := make([]byte, 4096)

	sendRecv := func(msg string) string {
		t.Helper()
		if _, err := conn.Write([]byte(msg)); err != nil {
			t.Fatal(err)
		}
		n, err := conn.Read(buf)
		if err != nil {
			t.Fatalf("read failed for %q: %v", strings.Split(msg, "\r\n")[0], err)
		}
		return string(buf[:n])
	}

	reqURI := fmt.Sprintf("sip:127.0.0.1:%d", sipPort)

	// OPTIONS returns Allow derived from RegisteredMethods().
	opts := sendRecv(strings.Join([]string{
		"OPTIONS " + reqURI + " SIP/2.0",
		"Call-ID: opts-1",
		"Content-Length: 0",
		"CSeq: 1 OPTIONS",
		fmt.Sprintf("From: <sip:8001@127.0.0.1:%d>;tag=otag1", sipPort),
		"Max-Forwards: 70",
		fmt.Sprintf("To: <sip:8001@127.0.0.1:%d>", sipPort),
		fmt.Sprintf("Via: SIP/2.0/UDP 127.0.0.1:%d;rport;branch=z9hG4bKopt1", localPort),
		"", "",
	}, "\r\n"))
	if !strings.Contains(opts, "200 OK") || !strings.Contains(opts, "Allow: ACK, BYE, CANCEL, INVITE, OPTIONS, REGISTER") {
		t.Fatalf("unexpected OPTIONS response:\n%s", opts)
	}

	// Unmatched BYE returns 481.
	byeUnknown := sendRecv(strings.Join([]string{
		"BYE " + reqURI + " SIP/2.0",
		"Call-ID: no-such-call",
		"Content-Length: 0",
		"CSeq: 2 BYE",
		fmt.Sprintf("From: <sip:8001@127.0.0.1:%d>;tag=ftag", sipPort),
		"Max-Forwards: 70",
		fmt.Sprintf("To: <sip:door@127.0.0.1:%d>;tag=ttag", sipPort),
		fmt.Sprintf("Via: SIP/2.0/UDP 127.0.0.1:%d;rport;branch=z9hG4bKbye0", localPort),
		"", "",
	}, "\r\n"))
	if !strings.Contains(byeUnknown, "481 ") {
		t.Fatalf("expected 481 for unknown BYE, got:\n%s", byeUnknown)
	}

	// Unmatched CANCEL returns 481.
	cancelUnknown := sendRecv(strings.Join([]string{
		"CANCEL " + reqURI + " SIP/2.0",
		"Call-ID: no-such-call",
		"Content-Length: 0",
		"CSeq: 1 CANCEL",
		fmt.Sprintf("From: <sip:8001@127.0.0.1:%d>;tag=ftag", sipPort),
		"Max-Forwards: 70",
		fmt.Sprintf("To: <sip:door@127.0.0.1:%d>", sipPort),
		fmt.Sprintf("Via: SIP/2.0/UDP 127.0.0.1:%d;rport;branch=z9hG4bKcan0", localPort),
		"", "",
	}, "\r\n"))
	if !strings.Contains(cancelUnknown, "481 ") {
		t.Fatalf("expected 481 for unmatched CANCEL, got:\n%s", cancelUnknown)
	}

	// Register caller so INVITE is authorized.
	ttl := 3600
	regs.Register("8001", fmt.Sprintf("sip:8001@127.0.0.1:%d", localPort), "127.0.0.1", localPort, "Dahua", &ttl)

	sdp := strings.Join([]string{
		"v=0",
		"o=- 1 1 IN IP4 127.0.0.1",
		"s=Dahua",
		"c=IN IP4 127.0.0.1",
		"t=0 0",
		"m=audio 20000 RTP/AVP 0",
		"a=rtpmap:0 PCMU/8000",
		"a=sendrecv",
		"",
	}, "\r\n")
	if _, err := conn.Write([]byte(strings.Join([]string{
		"INVITE " + reqURI + " SIP/2.0",
		"Call-ID: edge-call-1",
		fmt.Sprintf("Contact: <sip:8001@127.0.0.1:%d>", localPort),
		"Content-Type: application/sdp",
		fmt.Sprintf("Content-Length: %d", len(sdp)),
		"CSeq: 1 INVITE",
		fmt.Sprintf("From: <sip:8001@127.0.0.1:%d>;tag=invtag1", sipPort),
		"Max-Forwards: 70",
		fmt.Sprintf("To: <sip:door@127.0.0.1:%d>", sipPort),
		fmt.Sprintf("Via: SIP/2.0/UDP 127.0.0.1:%d;rport;branch=z9hG4bKinv1", localPort),
		"",
		sdp,
	}, "\r\n"))); err != nil {
		t.Fatal(err)
	}

	var toTag string
	for toTag == "" {
		n, err := conn.Read(buf)
		if err != nil {
			t.Fatalf("read 180: %v", err)
		}
		msg := string(buf[:n])
		if strings.Contains(msg, "180 Ringing") {
			for _, line := range strings.Split(msg, "\r\n") {
				if strings.HasPrefix(strings.ToLower(line), "to:") && strings.Contains(line, "tag=") {
					toTag = strings.Split(strings.Split(line, "tag=")[1], ";")[0]
				}
			}
		}
	}

	// Wait for the call to be published after 180 Ringing completes.
	callReady := time.Now().Add(2 * time.Second)
	for srv.calls.Current() == nil {
		if time.Now().After(callReady) {
			t.Fatal("timed out waiting for active call in registry")
		}
		time.Sleep(5 * time.Millisecond)
	}

	// BYE with wrong To-tag returns 481 and does NOT remove the active call.
	wrongTagBye := sendRecv(strings.Join([]string{
		"BYE " + reqURI + " SIP/2.0",
		"Call-ID: edge-call-1",
		"Content-Length: 0",
		"CSeq: 2 BYE",
		fmt.Sprintf("From: <sip:8001@127.0.0.1:%d>;tag=invtag1", sipPort),
		"Max-Forwards: 70",
		fmt.Sprintf("To: <sip:door@127.0.0.1:%d>;tag=wrongtag", sipPort),
		fmt.Sprintf("Via: SIP/2.0/UDP 127.0.0.1:%d;rport;branch=z9hG4bKbye1", localPort),
		"", "",
	}, "\r\n"))
	if !strings.Contains(wrongTagBye, "481 ") {
		t.Fatalf("expected 481 for mismatched To-tag BYE, got:\n%s", wrongTagBye)
	}
	if srv.calls.Current() == nil {
		t.Fatal("expected active call to remain after mismatched BYE")
	}

	// Reject call, send ACK for 486, confirm session is removed from registry.
	ok, err := srv.RejectCurrentCall()
	if err != nil || !ok {
		t.Fatalf("RejectCurrentCall failed: ok=%v err=%v", ok, err)
	}
	n, err := conn.Read(buf)
	if err != nil {
		t.Fatalf("read 486: %v", err)
	}
	if !strings.Contains(string(buf[:n]), "486 Busy Here") {
		t.Fatalf("expected 486 Busy Here, got:\n%s", string(buf[:n]))
	}
	if _, err := conn.Write([]byte(strings.Join([]string{
		"ACK " + reqURI + " SIP/2.0",
		"Call-ID: edge-call-1",
		"Content-Length: 0",
		"CSeq: 1 ACK",
		fmt.Sprintf("From: <sip:8001@127.0.0.1:%d>;tag=invtag1", sipPort),
		"Max-Forwards: 70",
		fmt.Sprintf("To: <sip:door@127.0.0.1:%d>;tag=%s", sipPort, toTag),
		fmt.Sprintf("Via: SIP/2.0/UDP 127.0.0.1:%d;rport;branch=z9hG4bKinv1", localPort),
		"", "",
	}, "\r\n"))); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if srv.calls.Current() == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("expected rejected call to be removed from registry")
}

func TestOutboundCallDoorbell(t *testing.T) {
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	sipPort := pc.LocalAddr().(*net.UDPAddr).Port
	_ = pc.Close()

	doorConn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = doorConn.Close() }()
	doorPort := doorConn.LocalAddr().(*net.UDPAddr).Port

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
	regs := registration.NewRegistry(3600, "")
	ttl := 3600
	regs.Register("8001", fmt.Sprintf("sip:8001@127.0.0.1:%d", doorPort), "127.0.0.1", doorPort, "Dahua UAC/3.0 VTO2202F-P-S2 V4.511.0.0", &ttl)

	ports := media.NewPortAllocator(45200, 45210)
	srv, err := New(cfg, regs, bus, ports, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Close() }()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = srv.Start(ctx) }()
	time.Sleep(150 * time.Millisecond)

	errCh := make(chan error, 1)
	go func() {
		buf := make([]byte, 4096)
		_ = doorConn.SetReadDeadline(time.Now().Add(3 * time.Second))
		n, remote, err := doorConn.ReadFromUDP(buf)
		if err != nil {
			errCh <- fmt.Errorf("read INVITE: %w", err)
			return
		}
		inv := string(buf[:n])
		if !strings.HasPrefix(inv, "INVITE ") || !strings.Contains(inv, "m=audio ") || !strings.Contains(inv, "m=video ") {
			errCh <- fmt.Errorf("unexpected INVITE:\n%s", inv)
			return
		}
		var headers []string
		for _, line := range strings.Split(inv, "\r\n") {
			lower := strings.ToLower(line)
			if strings.HasPrefix(lower, "via:") || strings.HasPrefix(lower, "from:") || strings.HasPrefix(lower, "call-id:") || strings.HasPrefix(lower, "cseq:") {
				headers = append(headers, line)
			} else if strings.HasPrefix(lower, "to:") {
				headers = append(headers, line+";tag=doortag1")
			}
		}
		answerSDP := strings.Join([]string{
			"v=0",
			"o=- 1 1 IN IP4 127.0.0.1",
			"s=Dahua",
			"c=IN IP4 127.0.0.1",
			"t=0 0",
			"m=audio 20000 RTP/AVP 0",
			"a=rtpmap:0 PCMU/8000",
			"a=sendrecv",
			"m=video 20001 RTP/AVP 96",
			"a=rtpmap:96 H264/90000",
			"a=sendonly",
			"",
		}, "\r\n")
		resp := append([]string{
			"SIP/2.0 200 OK",
		}, headers...)
		resp = append(resp,
			fmt.Sprintf("Contact: <sip:8001@127.0.0.1:%d>", doorPort),
			"Content-Type: application/sdp",
			fmt.Sprintf("Content-Length: %d", len(answerSDP)),
			"",
			answerSDP,
		)
		if _, err := doorConn.WriteToUDP([]byte(strings.Join(resp, "\r\n")), remote); err != nil {
			errCh <- fmt.Errorf("write 200 OK: %w", err)
			return
		}
		// Expect ACK
		n, _, err = doorConn.ReadFromUDP(buf)
		if err != nil {
			errCh <- fmt.Errorf("read ACK: %w", err)
			return
		}
		if !strings.HasPrefix(string(buf[:n]), "ACK ") {
			errCh <- fmt.Errorf("expected ACK, got:\n%s", string(buf[:n]))
			return
		}
		// Expect BYE and reply 200 OK
		n, remote, err = doorConn.ReadFromUDP(buf)
		if err != nil {
			errCh <- fmt.Errorf("read BYE: %w", err)
			return
		}
		bye := string(buf[:n])
		if !strings.HasPrefix(bye, "BYE ") {
			errCh <- fmt.Errorf("expected BYE, got:\n%s", bye)
			return
		}
		var byeHeaders []string
		for _, line := range strings.Split(bye, "\r\n") {
			lower := strings.ToLower(line)
			if strings.HasPrefix(lower, "via:") || strings.HasPrefix(lower, "from:") || strings.HasPrefix(lower, "to:") || strings.HasPrefix(lower, "call-id:") || strings.HasPrefix(lower, "cseq:") {
				byeHeaders = append(byeHeaders, line)
			}
		}
		byeOK := append([]string{"SIP/2.0 200 OK"}, byeHeaders...)
		byeOK = append(byeOK, "Content-Length: 0", "", "")
		_, err = doorConn.WriteToUDP([]byte(strings.Join(byeOK, "\r\n")), remote)
		errCh <- err
	}()

	ok, err := srv.DialDoorbell()
	if err != nil || !ok {
		t.Fatalf("DialDoorbell failed: ok=%v err=%v", ok, err)
	}
	sess := srv.calls.Current()
	if sess == nil || !sess.IsOutbound() || sess.Codec != "PCMU" || sess.VideoCodec != "H264" {
		t.Fatalf("unexpected outbound session: %+v", sess)
	}
	ok, err = srv.HangupCurrentCall()
	if err != nil || !ok {
		t.Fatalf("HangupCurrentCall failed: ok=%v err=%v", ok, err)
	}
	if srv.calls.Current() != nil {
		t.Fatal("expected outbound call to be removed after hangup")
	}
	if err := <-errCh; err != nil {
		t.Fatalf("simulated doorbell error: %v", err)
	}
}
