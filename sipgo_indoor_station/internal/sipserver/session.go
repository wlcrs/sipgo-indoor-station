package sipserver

import (
	"context"
	"log/slog"
	"sync"

	"github.com/emiago/sipgo/sip"

	"sipgo-indoor-station/internal/media"
)

// MediaSession abstracts a call's WebRTC audio bridge.
type MediaSession interface {
	Prepare() error
	Close() error
	HandleWebRTCOffer(sdp string) (string, error)
	AddICECandidate(candidate map[string]any) error
	SetICECandidateCallback(cb func(map[string]any))
	ClosePeer() error
}

// CallSession tracks state and handles for one SIP call.
type CallSession struct {
	mu sync.Mutex

	CallID          string
	InviteRequest   *sip.Request
	InviteTx        sip.ServerTransaction
	InviteSource    string
	InviteCSeq      string
	RemoteTargetURI string
	LocalToTag      string
	LocalRTPPort      int
	LocalVideoRTPPort int
	RemoteIP          string
	RemotePort        int
	RemoteVideoIP     string
	RemoteVideoPort   int
	Codec             string
	PayloadType       int
	VideoCodec        string
	VideoPayloadType  int
	VideoFMTP         string
	Offer             media.SDPOffer
	SDPAnswer       string
	LocalCSeq       uint32
	State           string
	Media           MediaSession
	LastFinalResp   *sip.Response

	done     chan struct{}
	doneOnce sync.Once
}

func newCallSession(callID string) *CallSession {
	return &CallSession{
		CallID: callID,
		State:  "ringing",
		done:   make(chan struct{}),
	}
}

// Transition updates the call state under lock and logs the change.
func (s *CallSession) Transition(next string) {
	s.mu.Lock()
	prev := s.State
	s.State = next
	s.mu.Unlock()
	slog.Info("call_state", "call_id", s.CallID, "from", prev, "to", next)
}

// CurrentState returns the current state safely.
func (s *CallSession) CurrentState() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.State
}

// Finish unblocks the OnInvite goroutine so sipgo can terminate the server transaction.
func (s *CallSession) Finish() {
	s.doneOnce.Do(func() {
		close(s.done)
	})
}

// Wait blocks until Finish is called or ctx/tx completes.
func (s *CallSession) Wait(ctx context.Context) {
	select {
	case <-s.done:
	case <-ctx.Done():
	}
}

// CallRegistry stores active SIP calls in insertion order.
type CallRegistry struct {
	mu    sync.RWMutex
	order []string
	calls map[string]*CallSession
}

// NewCallRegistry creates an empty call registry.
func NewCallRegistry() *CallRegistry {
	return &CallRegistry{
		calls: make(map[string]*CallSession),
	}
}

// Add inserts or replaces a call session.
func (r *CallRegistry) Add(s *CallSession) {
	r.mu.Lock()
	if _, exists := r.calls[s.CallID]; !exists {
		r.order = append(r.order, s.CallID)
	}
	r.calls[s.CallID] = s
	r.mu.Unlock()
}

// Get returns a call by SIP Call-ID.
func (r *CallRegistry) Get(callID string) *CallSession {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.calls[callID]
}

// Remove deletes and returns a call by SIP Call-ID.
func (r *CallRegistry) Remove(callID string) *CallSession {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.calls[callID]
	if !ok {
		return nil
	}
	delete(r.calls, callID)
	for i, id := range r.order {
		if id == callID {
			r.order = append(r.order[:i], r.order[i+1:]...)
			break
		}
	}
	return s
}

// Current returns the most recently added call session, or nil.
func (r *CallRegistry) Current() *CallSession {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if len(r.order) == 0 {
		return nil
	}
	return r.calls[r.order[len(r.order)-1]]
}
