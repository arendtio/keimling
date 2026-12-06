package main

import (
	"encoding/json"
	"sync"
)

type hubEvent struct {
	Type string
	Data any
}

// eventHub fans events out to clients. A subscriber may name the chats it
// wants; an empty set means every chat, which keeps older clients working
// while they still filter on their own.
type eventHub struct {
	mu   sync.Mutex
	subs map[chan hubEvent]map[string]struct{}
}

func newEventHub() *eventHub {
	return &eventHub{subs: map[chan hubEvent]map[string]struct{}{}}
}

func (h *eventHub) Subscribe(threads map[string]struct{}, buf int) chan hubEvent {
	if buf < 1 {
		buf = 16
	}
	ch := make(chan hubEvent, buf)
	h.mu.Lock()
	if len(threads) == 0 {
		threads = nil
	}
	h.subs[ch] = threads
	h.mu.Unlock()
	return ch
}

func (h *eventHub) Unsubscribe(ch chan hubEvent) {
	h.mu.Lock()
	if _, ok := h.subs[ch]; ok {
		delete(h.subs, ch)
		close(ch)
	}
	h.mu.Unlock()
}

func (h *eventHub) Broadcast(typ string, data any) {
	ev := hubEvent{Type: typ, Data: data}
	id := eventThread(data)
	h.mu.Lock()
	defer h.mu.Unlock()
	for ch, threads := range h.subs {
		if len(threads) > 0 {
			if id == "" {
				continue
			}
			if _, ok := threads[id]; !ok {
				continue
			}
		}
		select {
		case ch <- ev:
		default:
			// Drop if subscriber is slow; keep producers non-blocking.
		}
	}
}

// eventThread reads the chat an event belongs to. Every payload the server
// broadcasts carries it, so a filtered stream never sees a foreign chat.
func eventThread(data any) string {
	switch v := data.(type) {
	case map[string]any:
		if s, ok := v["thread_id"].(string); ok {
			return s
		}
	case map[string]string:
		return v["thread_id"]
	}
	return ""
}

func (h *eventHub) EmitJSON(typ string, data any) {
	h.Broadcast(typ, data)
}

func marshalEventData(data any) []byte {
	b, err := json.Marshal(data)
	if err != nil {
		return []byte(`{}`)
	}
	return b
}
