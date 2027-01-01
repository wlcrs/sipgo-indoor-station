package media

import (
	"strings"
	"testing"
)

func TestParseSDPAndBuildAnswerWithH264Video(t *testing.T) {
	offerText := strings.Join([]string{
		"v=0",
		"o=- 12345 1 IN IP4 192.168.1.199",
		"s=Dahua",
		"c=IN IP4 192.168.1.199",
		"t=0 0",
		"m=audio 9654 RTP/AVP 0 8",
		"a=rtpmap:0 PCMU/8000",
		"a=rtpmap:8 PCMA/8000",
		"m=video 9656 RTP/AVP 96",
		"a=rtpmap:96 H264/90000",
		"a=fmtp:96 profile-level-id=42001f;packetization-mode=1",
		"",
	}, "\r\n")

	offer := ParseSDP(offerText)
	if offer.RemoteIP != "192.168.1.199" || offer.AudioPort != 9654 {
		t.Fatalf("unexpected remote audio endpoint: %+v", offer)
	}
	if offer.VideoRemoteIP != "192.168.1.199" || offer.VideoPort != 9656 {
		t.Fatalf("unexpected remote video endpoint: %+v", offer)
	}
	codec, pt, ok := SelectAudioCodec(offer)
	if !ok || codec != "PCMA" || pt != 8 {
		t.Fatalf("expected PCMA/8, got %s/%d ok=%v", codec, pt, ok)
	}
	videoSel, vOk := SelectVideoCodec(offer)
	if !vOk || videoSel.Codec != "H264" || videoSel.PayloadType != 96 {
		t.Fatalf("expected H264/96, got %+v ok=%v", videoSel, vOk)
	}

	// Accepted H.264 answer
	videoSel.LocalPort = 40001
	answer := BuildSDPAnswer("192.168.1.125", 40000, codec, pt, offer, &videoSel)
	if !strings.Contains(answer, "m=audio 40000 RTP/AVP 8") {
		t.Fatalf("missing audio line in answer:\n%s", answer)
	}
	if !strings.Contains(answer, "m=video 40001 RTP/AVP 96") {
		t.Fatalf("expected accepted video line in answer:\n%s", answer)
	}
	if !strings.Contains(answer, "a=recvonly") {
		t.Fatalf("expected recvonly on video answer:\n%s", answer)
	}

	// Fallback video rejection when no local video port is provided
	rejected := BuildSDPAnswer("192.168.1.125", 40000, codec, pt, offer, nil)
	if !strings.Contains(rejected, "m=video 0 RTP/AVP 96") {
		t.Fatalf("expected video rejection in answer:\n%s", rejected)
	}
	if !strings.Contains(rejected, "a=rtpmap:96 H264/90000") {
		t.Fatalf("expected video rtpmap echoed in answer:\n%s", rejected)
	}
}
