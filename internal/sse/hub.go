// Package sse implements the server-sent event hub: bounded per-client
// queues, a replay ring for Last-Event-ID reconnects, and heartbeats.
package sse

import (
	"context"
	"sync"
	"time"
)

type Event struct {
	ID   int64
	Name string
	Data []byte
}

type Client struct {
	ch        chan Event
	done      chan struct{}
	closeOnce sync.Once
}

func (c *Client) Events() <-chan Event  { return c.ch }
func (c *Client) Done() <-chan struct{} { return c.done }

func (c *Client) close() {
	c.closeOnce.Do(func() { close(c.done) })
}

type Hub struct {
	mu       sync.Mutex
	clients  map[*Client]struct{}
	ring     []Event
	ringSize int
	closed   bool
}

func NewHub(ringSize int) *Hub {
	if ringSize <= 0 {
		ringSize = 128
	}
	return &Hub{clients: map[*Client]struct{}{}, ringSize: ringSize}
}

// Broadcast sends to every client. Slow clients whose buffer is full are
// disconnected rather than allowed to block the engine. Events with ID > 0
// are kept in the replay ring; heartbeats (ID 0) are not.
func (h *Hub) Broadcast(ev Event) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	if ev.ID > 0 && ev.Name != "heartbeat" {
		if len(h.ring) >= h.ringSize {
			copy(h.ring, h.ring[1:])
			h.ring[len(h.ring)-1] = ev
		} else {
			h.ring = append(h.ring, ev)
		}
	}
	for c := range h.clients {
		select {
		case c.ch <- ev:
		default:
			delete(h.clients, c)
			c.close()
		}
	}
}

// Subscribe registers a client. If lastID can be resumed from the replay
// ring, replayOK is true and replay holds the missed events (possibly none).
// Otherwise the caller must send a full snapshot.
func (h *Hub) Subscribe(lastID int64, buf int) (c *Client, replay []Event, replayOK bool) {
	if buf <= 0 {
		buf = 32
	}
	c = &Client{ch: make(chan Event, buf), done: make(chan struct{})}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		c.close()
		return c, nil, false
	}
	if lastID > 0 && len(h.ring) > 0 {
		latest := h.ring[len(h.ring)-1].ID
		if lastID == latest {
			replayOK = true
		} else if lastID < latest {
			idx := -1
			for i := len(h.ring) - 1; i >= 0; i-- {
				if h.ring[i].ID == lastID {
					idx = i
					break
				}
				if h.ring[i].ID < lastID {
					break
				}
			}
			if idx >= 0 {
				replayOK = true
				replay = append(replay, h.ring[idx+1:]...)
			}
		}
	}
	h.clients[c] = struct{}{}
	return c, replay, replayOK
}

func (h *Hub) Unsubscribe(c *Client) {
	h.mu.Lock()
	delete(h.clients, c)
	c.close()
	h.mu.Unlock()
}

func (h *Hub) Count() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.clients)
}

// Close disconnects every SSE client; handlers exit promptly.
func (h *Hub) Close() {
	h.mu.Lock()
	h.closed = true
	for c := range h.clients {
		delete(h.clients, c)
		c.close()
	}
	h.mu.Unlock()
}

// Run sends an SSE comment heartbeat every 15 seconds until ctx is done.
func (h *Hub) Run(ctx context.Context) {
	t := time.NewTicker(15 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			h.Broadcast(Event{Name: "heartbeat"})
		}
	}
}
