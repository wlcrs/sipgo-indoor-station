package media

import (
	"crypto/rand"
	"fmt"
	"math/big"
	"strconv"
	"strings"
)

// SDPOffer holds the subset of SDP fields needed for SIP door-station audio/video calls.
type SDPOffer struct {
	RemoteIP           string
	AudioPort          int
	PayloadTypes       []int
	VideoOffered       bool
	VideoRemoteIP      string
	VideoPort          int
	VideoPayloadTypes  []int
	VideoCodecMappings map[int]string
	VideoFMTP          map[int]string
	CodecMappings      map[int]string
	Direction          string
}

// VideoSelection describes the negotiated SIP video stream.
type VideoSelection struct {
	Codec       string
	PayloadType int
	FMTP        string
	LocalPort   int
}

// ParseSDP parses a SIP SDP offer into an SDPOffer.
func ParseSDP(body string) SDPOffer {
	offer := SDPOffer{
		VideoCodecMappings: make(map[int]string),
		VideoFMTP:          make(map[int]string),
		CodecMappings:      make(map[int]string),
		Direction:          "sendrecv",
	}

	section := ""
	normalized := strings.ReplaceAll(body, "\r\n", "\n")
	for _, rawLine := range strings.Split(normalized, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		switch {
		case strings.HasPrefix(line, "c="):
			parts := strings.Fields(line[2:])
			if len(parts) >= 3 && strings.EqualFold(parts[1], "IP4") {
				switch section {
				case "video":
					offer.VideoRemoteIP = parts[2]
				case "audio":
					offer.RemoteIP = parts[2]
				default:
					if offer.RemoteIP == "" {
						offer.RemoteIP = parts[2]
					}
					if offer.VideoRemoteIP == "" {
						offer.VideoRemoteIP = parts[2]
					}
				}
			}
		case strings.HasPrefix(line, "m=audio"):
			section = "audio"
			parts := strings.Fields(line[2:])
			if len(parts) >= 4 {
				if port, err := strconv.Atoi(parts[1]); err == nil {
					offer.AudioPort = port
				}
				for _, ptStr := range parts[3:] {
					if pt, err := strconv.Atoi(ptStr); err == nil {
						offer.PayloadTypes = append(offer.PayloadTypes, pt)
					}
				}
			}
		case strings.HasPrefix(line, "m=video"):
			section = "video"
			parts := strings.Fields(line[2:])
			if len(parts) >= 4 {
				offer.VideoOffered = true
				if port, err := strconv.Atoi(parts[1]); err == nil {
					offer.VideoPort = port
				}
				for _, ptStr := range parts[3:] {
					if pt, err := strconv.Atoi(ptStr); err == nil {
						offer.VideoPayloadTypes = append(offer.VideoPayloadTypes, pt)
					}
				}
			}
		case strings.HasPrefix(line, "m="):
			section = "other"
		case strings.HasPrefix(line, "a=rtpmap:"):
			rest := line[len("a=rtpmap:"):]
			fields := strings.SplitN(rest, " ", 2)
			if len(fields) == 2 {
				if pt, err := strconv.Atoi(strings.TrimSpace(fields[0])); err == nil {
					codecFull := strings.TrimSpace(fields[1])
					codecName := strings.ToUpper(strings.SplitN(codecFull, "/", 2)[0])
					if section == "video" {
						offer.VideoCodecMappings[pt] = codecFull
					} else if section == "audio" {
						offer.CodecMappings[pt] = codecName
					}
				}
			}
		case strings.HasPrefix(line, "a=fmtp:"):
			rest := line[len("a=fmtp:"):]
			fields := strings.SplitN(rest, " ", 2)
			if len(fields) == 2 {
				if pt, err := strconv.Atoi(strings.TrimSpace(fields[0])); err == nil && section == "video" {
					offer.VideoFMTP[pt] = strings.ReplaceAll(strings.TrimSpace(fields[1]), "; ", ";")
				}
			}
		case line == "a=sendrecv", line == "a=sendonly", line == "a=recvonly", line == "a=inactive":
			if section == "audio" || section == "" {
				offer.Direction = line[2:]
			}
		}
	}
	if offer.VideoRemoteIP == "" {
		offer.VideoRemoteIP = offer.RemoteIP
	}
	return offer
}

// SelectAudioCodec prefers PCMA (PT 8) and falls back to PCMU (PT 0).
func SelectAudioCodec(offer SDPOffer) (codec string, payloadType int, ok bool) {
	if containsInt(offer.PayloadTypes, 8) {
		return "PCMA", 8, true
	}
	if containsInt(offer.PayloadTypes, 0) {
		return "PCMU", 0, true
	}
	return "", 0, false
}

// SelectVideoCodec selects H.264 video when offered with a usable RTP port.
func SelectVideoCodec(offer SDPOffer) (VideoSelection, bool) {
	if !offer.VideoOffered || offer.VideoPort <= 0 {
		return VideoSelection{}, false
	}
	for _, pt := range offer.VideoPayloadTypes {
		mapping := offer.VideoCodecMappings[pt]
		name := strings.ToUpper(strings.SplitN(mapping, "/", 2)[0])
		if name == "H264" {
			return VideoSelection{
				Codec:       "H264",
				PayloadType: pt,
				FMTP:        offer.VideoFMTP[pt],
			}, true
		}
	}
	return VideoSelection{}, false
}

// BuildSDPOffer builds an SDP offer for initiating an outbound SIP call to a door station.
func BuildSDPOffer(localIP string, localAudioPort int, localVideoPort int) string {
	sessionID := randomSessionID()
	lines := []string{
		"v=0",
		fmt.Sprintf("o=- %d 1 IN IP4 %s", sessionID, localIP),
		"s=SIP Indoor Station",
		fmt.Sprintf("c=IN IP4 %s", localIP),
		"t=0 0",
		fmt.Sprintf("m=audio %d RTP/AVP 8 0", localAudioPort),
		"a=rtpmap:8 PCMA/8000",
		"a=rtpmap:0 PCMU/8000",
		"a=sendrecv",
	}
	if localVideoPort > 0 {
		lines = append(lines,
			fmt.Sprintf("m=video %d RTP/AVP 96", localVideoPort),
			"a=rtpmap:96 H264/90000",
			"a=fmtp:96 packetization-mode=1;profile-level-id=42001f",
			"a=recvonly",
		)
	}
	return strings.Join(lines, "\r\n") + "\r\n"
}

// BuildSDPAnswer builds an SDP answer with negotiated audio and optional H.264 receive-only video.
// When video is nil and the offer included video, the video m-line is explicitly rejected with port 0.
func BuildSDPAnswer(localIP string, localPort int, codec string, payloadType int, offer SDPOffer, video *VideoSelection) string {
	sessionID := randomSessionID()
	lines := []string{
		"v=0",
		fmt.Sprintf("o=- %d 1 IN IP4 %s", sessionID, localIP),
		"s=SIP Indoor Station",
		fmt.Sprintf("c=IN IP4 %s", localIP),
		"t=0 0",
		fmt.Sprintf("m=audio %d RTP/AVP %d", localPort, payloadType),
		fmt.Sprintf("a=rtpmap:%d %s/8000", payloadType, codec),
		"a=sendrecv",
	}
	if video != nil && video.LocalPort > 0 {
		lines = append(lines,
			fmt.Sprintf("m=video %d RTP/AVP %d", video.LocalPort, video.PayloadType),
			fmt.Sprintf("a=rtpmap:%d %s/90000", video.PayloadType, video.Codec),
		)
		if video.FMTP != "" {
			lines = append(lines, fmt.Sprintf("a=fmtp:%d %s", video.PayloadType, video.FMTP))
		}
		lines = append(lines, "a=recvonly")
	} else if offer.VideoOffered {
		var pts []string
		for _, pt := range offer.VideoPayloadTypes {
			pts = append(pts, strconv.Itoa(pt))
		}
		if len(pts) == 0 {
			pts = []string{"0"}
		}
		lines = append(lines, fmt.Sprintf("m=video 0 RTP/AVP %s", strings.Join(pts, " ")))
		for _, pt := range offer.VideoPayloadTypes {
			if c, ok := offer.VideoCodecMappings[pt]; ok {
				lines = append(lines, fmt.Sprintf("a=rtpmap:%d %s", pt, c))
			}
			if f, ok := offer.VideoFMTP[pt]; ok {
				lines = append(lines, fmt.Sprintf("a=fmtp:%d %s", pt, f))
			}
		}
	}
	return strings.Join(lines, "\r\n") + "\r\n"
}

func containsInt(list []int, target int) bool {
	for _, v := range list {
		if v == target {
			return true
		}
	}
	return false
}

func randomSessionID() int64 {
	n, err := rand.Int(rand.Reader, big.NewInt(10_000_000_000))
	if err != nil {
		return 1
	}
	return n.Int64()
}
