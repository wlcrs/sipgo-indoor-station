package events

import (
	"sync"
	"time"
)

// Event represents an internal SIP or API event.
type Event struct {
	Name      string
	CallID    string
	Data      map[string]any
	Timestamp time.Time
}

// New creates a timestamped event.
func New(name, callID string, data map[string]any) Event {
	if data == nil {
		data = map[string]any{}
	}
	return Event{
		Name:      name,
		CallID:    callID,
		Data:      data,
		Timestamp: time.Now().UTC(),
	}
}

// Handler receives published events.
type Handler func(Event)

// Bus is a simple thread-safe in-process pub/sub bus.
type Bus struct {
	mu       sync.RWMutex
	handlers []Handler
}

// NewBus creates an empty event bus.
func NewBus() *Bus {
	return &Bus{}
}

// Subscribe registers a handler for future events.
func (b *Bus) Subscribe(h Handler) {
	b.mu.Lock()
	b.handlers = append(b.handlers, h)
	b.mu.Unlock()
}

// Publish dispatches an event synchronously to all subscribers in registration order.
func (b *Bus) Publish(e Event) {
	if e.Timestamp.IsZero() {
		e.Timestamp = time.Now().UTC()
	}
	if e.Data == nil {
		e.Data = map[string]any{}
	}
	b.mu.RLock()
	handlers := make([]Handler, len(b.handlers))
	copy(handlers, b.handlers)
	b.mu.RUnlock()

	for _, h := range handlers {
		h(e)
	}
}
