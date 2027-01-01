package sipserver

import (
	"log/slog"
	"sync"

	"github.com/emiago/sipgo"

	"sipgo-indoor-station/internal/media"
)

// MediaSession abstracts a call's WebRTC audio/video bridge.
type MediaSession interface {
	Prepare() error
	Close() error
	HandleWebRTCOffer(sdp string) (string, error)
	AddICECandidate(candidate map[string]any) error
	SetICECandidateCallback(cb func(map[string]any))
	ClosePeer() error
}

// CallSession tracks state and media for one active sipgo dialog (inbound or outbound).
type CallSession struct {
	mu sync.Mutex

	CallID            string
	DialogID          string
	Dialog            *sipgo.DialogServerSession
	ClientDialog      *sipgo.DialogClientSession
	InviteSource      string
	InviteCSeq        string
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
	SDPAnswer         string
	State             string
	Media             MediaSession

	done     chan struct{}
	doneOnce sync.Once
}

func newCallSession(callID string, dialog *sipgo.DialogServerSession) *CallSession {
	dialogID := callID
	if dialog != nil && dialog.ID != "" {
		dialogID = dialog.ID
	}
	return &CallSession{
		CallID:   callID,
		DialogID: dialogID,
		Dialog:   dialog,
		State:    "ringing",
		done:     make(chan struct{}),
	}
}

func newOutboundCallSession(callID string, dialog *sipgo.DialogClientSession) *CallSession {
	dialogID := callID
	if dialog != nil && dialog.ID != "" {
		dialogID = dialog.ID
	}
	return &CallSession{
		CallID:       callID,
		DialogID:     dialogID,
		ClientDialog: dialog,
		State:        "confirmed",
		done:         make(chan struct{}),
	}
}

// IsOutbound reports whether this session was initiated by sipgo-indoor-station.
func (s *CallSession) IsOutbound() bool {
	return s.ClientDialog != nil
}

// Transition updates the call state under lock and logs the change.
func (s *CallSession) Transition(next string) {
	s.mu.Lock()
	prev := s.State
	s.State = next
	s.mu.Unlock()
	slog.Info("call_state", "call_id", s.CallID, "from", prev, "to", next)
}

// TransitionIf updates the call state only when the current state matches expected.
func (s *CallSession) TransitionIf(expected, next string) bool {
	s.mu.Lock()
	if s.State != expected {
		s.mu.Unlock()
		return false
	}
	s.State = next
	s.mu.Unlock()
	slog.Info("call_state", "call_id", s.CallID, "from", expected, "to", next)
	return true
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

// CallRegistry stores active SIP calls keyed by RFC 3261 dialog ID in insertion order.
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

func (r *CallRegistry) keyFor(s *CallSession) string {
	if s.DialogID != "" {
		return s.DialogID
	}
	return s.CallID
}

// Add inserts or replaces a call session.
func (r *CallRegistry) Add(s *CallSession) {
	key := r.keyFor(s)
	r.mu.Lock()
	if _, exists := r.calls[key]; !exists {
		r.order = append(r.order, key)
	}
	r.calls[key] = s
	r.mu.Unlock()
}

// Get returns a call by SIP dialog ID.
func (r *CallRegistry) Get(dialogID string) *CallSession {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.calls[dialogID]
}

// FindByCallID returns the most recent call matching a SIP Call-ID.
func (r *CallRegistry) FindByCallID(callID string) *CallSession {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for i := len(r.order) - 1; i >= 0; i-- {
		s := r.calls[r.order[i]]
		if s != nil && s.CallID == callID {
			return s
		}
	}
	return nil
}

// Remove deletes and returns a call by SIP dialog ID.
func (r *CallRegistry) Remove(dialogID string) *CallSession {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.calls[dialogID]
	if !ok {
		return nil
	}
	delete(r.calls, dialogID)
	for i, id := range r.order {
		if id == dialogID {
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
