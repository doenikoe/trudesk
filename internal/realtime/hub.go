package realtime

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/doenikoe/trudesk/internal/auth"
)

const (
	defaultSubscriberBuffer = 16
	defaultHeartbeatPeriod  = 25 * time.Second
)

// Event represents a server-sent event delivered to a specific authenticated user.
type Event struct {
	Type      string    `json:"type"`
	Payload   any       `json:"payload"`
	CreatedAt time.Time `json:"created_at"`
}

// Hub manages SSE client subscriptions strictly isolated by user_id.
type Hub struct {
	mu          sync.RWMutex
	subscribers map[string]map[chan Event]struct{}
	heartbeat   time.Duration
}

// NewHub constructs an SSE Hub.
func NewHub() *Hub {
	return &Hub{
		subscribers: make(map[string]map[chan Event]struct{}),
		heartbeat:   defaultHeartbeatPeriod,
	}
}

// Subscribe registers a buffered event channel for userID and returns an unsubscribe func.
func (h *Hub) Subscribe(userID string) (chan Event, func()) {
	ch := make(chan Event, defaultSubscriberBuffer)

	h.mu.Lock()
	if h.subscribers[userID] == nil {
		h.subscribers[userID] = make(map[chan Event]struct{})
	}
	h.subscribers[userID][ch] = struct{}{}
	h.mu.Unlock()

	var once sync.Once
	unsubscribe := func() {
		once.Do(func() {
			h.mu.Lock()
			if set := h.subscribers[userID]; set != nil {
				delete(set, ch)
				if len(set) == 0 {
					delete(h.subscribers, userID)
				}
			}
			close(ch)
			h.mu.Unlock()
		})
	}
	return ch, unsubscribe
}

// Publish delivers an event strictly to subscribers belonging to userID.
// Non-blocking: slow consumers drop events rather than stalling publishers.
func (h *Hub) Publish(userID string, ev Event) {
	if userID == "" {
		return
	}
	if ev.CreatedAt.IsZero() {
		ev.CreatedAt = time.Now().UTC()
	}

	h.mu.RLock()
	set := h.subscribers[userID]
	for ch := range set {
		select {
		case ch <- ev:
		default:
		}
	}
	h.mu.RUnlock()
}

// PublishToUsers fans out an event to each specified userID.
func (h *Hub) PublishToUsers(userIDs []string, ev Event) {
	for _, uid := range userIDs {
		h.Publish(uid, ev)
	}
}

// ServeSSE streams real-time events for the authenticated user over Server-Sent Events.
// Sets retry: 3000 so browsers reconnect cleanly after temporary network interruptions.
func (h *Hub) ServeSSE(w http.ResponseWriter, r *http.Request) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok || !user.IsActive {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "Streaming unsupported", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	ch, unsubscribe := h.Subscribe(user.ID)
	defer unsubscribe()

	// Instruct EventSource clients to reconnect after 3 seconds on drop.
	_, _ = fmt.Fprint(w, "retry: 3000\n\n")
	flusher.Flush()

	ticker := time.NewTicker(h.heartbeat)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case ev, open := <-ch:
			if !open {
				return
			}
			data, err := json.Marshal(ev)
			if err != nil {
				continue
			}
			evType := ev.Type
			if evType == "" {
				evType = "message"
			}
			if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", evType, data); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}
