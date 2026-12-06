package main

import (
	"encoding/json"
	"sort"
	"sync"
)

// eventRingMax bounds the per-chat frames kept for a reconnecting client. A
// cursor older than the ring asks for a reload instead of silently skipping.
const eventRingMax = 64

type hubEvent struct {
	Type string
	Data any
	Seq  uint64
}

// eventHub fans events out to clients. A subscriber may name the chats it
// wants; an empty set means every chat, which keeps older clients working
// while they still filter on their own. Every frame carries its chat and a
// per-chat sequence, so a reconnect can resume from a cursor.
type eventHub struct {
	mu   sync.Mutex
	subs map[chan hubEvent]map[string]struct{}
	seq  map[string]uint64
	ring map[string][]hubEvent
}

func newEventHub() *eventHub {
	return &eventHub{
		subs: map[chan hubEvent]map[string]struct{}{},
		seq:  map[string]uint64{},
		ring: map[string][]hubEvent{},
	}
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
	h.mu.Lock()
	defer h.mu.Unlock()
	h.broadcastLocked(typ, data)
}

func (h *eventHub) broadcastLocked(typ string, data any) {
	id := eventThread(data)
	var seq uint64
	if id != "" {
		seq = h.seq[id] + 1
		h.seq[id] = seq
		data = stampEvent(data, id, seq)
		ring := append(h.ring[id], hubEvent{Type: typ, Data: data, Seq: seq})
		if len(ring) > eventRingMax {
			ring = append([]hubEvent(nil), ring[len(ring)-eventRingMax:]...)
		}
		h.ring[id] = ring
	}
	ev := hubEvent{Type: typ, Data: data, Seq: seq}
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

// Replay returns the frames after the client's cursors. A chat whose cursor is
// older than the ring is reported as stale, so the caller can ask for a reload.
func (h *eventHub) Replay(threads map[string]struct{}, since map[string]uint64) (frames []hubEvent, stale []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	ids := make([]string, 0, len(h.seq))
	if len(threads) == 0 {
		for id := range h.seq {
			ids = append(ids, id)
		}
	} else {
		for id := range threads {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	for _, id := range ids {
		from, ok := since[id]
		if !ok {
			continue
		}
		ring := h.ring[id]
		if len(ring) > 0 && from+1 < ring[0].Seq {
			stale = append(stale, id)
			continue
		}
		for _, ev := range ring {
			if ev.Seq > from {
				frames = append(frames, ev)
			}
		}
	}
	return frames, stale
}

// stampEvent adds the chat and its sequence to a payload. Every event the
// server broadcasts carries both, so a client never has to guess.
func stampEvent(data any, chat string, seq uint64) any {
	switch m := data.(type) {
	case map[string]any:
		m["chat"] = chat
		m["seq"] = seq
		return m
	case map[string]string:
		out := make(map[string]any, len(m)+2)
		for k, v := range m {
			out[k] = v
		}
		out["chat"] = chat
		out["seq"] = seq
		return out
	}
	return data
}

// eventThread reads the chat an event belongs to.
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
