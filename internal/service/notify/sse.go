package notify

import "sync"

// SSEHub fans out live in-app Notification frames to connected SSE streams per (tenant, user).
type SSEHub struct {
	mu      sync.RWMutex
	nextID  uint64
	streams map[string]map[uint64]chan Notification
}

// NewSSEHub constructs an empty live notification hub.
func NewSSEHub() *SSEHub {
	return &SSEHub{
		streams: make(map[string]map[uint64]chan Notification),
	}
}

func sseUserKey(tenantID, userID string) string {
	return tenantID + "\x00" + userID
}

// Subscribe registers a buffered live channel for (tenantID, userID) and returns an unsubscribe closure.
func (h *SSEHub) Subscribe(tenantID, userID string) (<-chan Notification, func()) {
	key := sseUserKey(tenantID, userID)
	ch := make(chan Notification, 64)

	h.mu.Lock()
	h.nextID++
	id := h.nextID
	if h.streams[key] == nil {
		h.streams[key] = make(map[uint64]chan Notification)
	}
	h.streams[key][id] = ch
	h.mu.Unlock()

	var once sync.Once
	return ch, func() {
		once.Do(func() {
			h.mu.Lock()
			if m, ok := h.streams[key]; ok {
				delete(m, id)
				if len(m) == 0 {
					delete(h.streams, key)
				}
			}
			h.mu.Unlock()
		})
	}
}

// Publish non-blockingly sends n to every active SSE stream of its recipient.
func (h *SSEHub) Publish(n Notification) {
	if h == nil || n.TenantID == "" || n.UserID == "" {
		return
	}
	key := sseUserKey(n.TenantID, n.UserID)
	h.mu.RLock()
	subs := h.streams[key]
	targets := make([]chan Notification, 0, len(subs))
	for _, ch := range subs {
		targets = append(targets, ch)
	}
	h.mu.RUnlock()

	for _, ch := range targets {
		select {
		case ch <- n:
		default:
			// Slow SSE consumer: drop oldest frame and push latest so live feed never stalls producers.
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- n:
			default:
			}
		}
	}
}

// SubscriberCount reports the current active SSE stream count for a user (useful in tests).
func (h *SSEHub) SubscriberCount(tenantID, userID string) int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.streams[sseUserKey(tenantID, userID)])
}
