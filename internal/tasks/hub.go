package tasks

import "sync"

// Hub wakes event streams when a task gets new events or changes state.
// It works inside one console process; streams also poll, so instances
// behind a load balancer still see each other's tasks.
type Hub struct {
	mu sync.Mutex
	ch map[string]chan struct{}
}

// NewHub returns an empty hub.
func NewHub() *Hub { return &Hub{ch: map[string]chan struct{}{}} }

// Wait returns a channel closed at the task's next Notify.
func (h *Hub) Wait(id string) <-chan struct{} {
	h.mu.Lock()
	defer h.mu.Unlock()
	c, ok := h.ch[id]
	if !ok {
		c = make(chan struct{})
		h.ch[id] = c
	}
	return c
}

// Notify wakes everyone waiting on the task.
func (h *Hub) Notify(id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if c, ok := h.ch[id]; ok {
		close(c)
		delete(h.ch, id)
	}
}
