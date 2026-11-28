package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	core "github.com/abjelosevic88/pocket-homelab-core/sdk"
)

// Live: what happens in a person's apps reaches their open Hub pages as it
// happens, so a widget refreshes and an app's icon gets a dot without waiting
// for the next poll.
//
// Hub follows Pocket Core's event stream with its own app token (corefollow.go).
// Core already decides what that token may read: Hub's own events, and the
// events of apps that let Hub read them (events:read links), each only while
// the person the event belongs to has that link on. Connector and Core events
// never come to an app token.
//
// Each event then goes to the open pages of exactly one person: the owner the
// event names (user_email, owner_email or user in its payload, the same fields
// Core reads), matched on the email of the Hub account. Live pages are only for
// accounts whose email Pocket Core vouches for (signed in with Core, or a Core
// token), so a password-only account gets nothing. An event that names nobody,
// or two different people, goes to nobody, admins included: Core gives Hub no
// such events to begin with, and nothing about one is personal to badge.

const (
	liveRing    = 256              // recent events kept for a page that reconnects
	liveBuffer  = 64               // per page; a page that falls behind is told to resync
	livePing    = 25 * time.Second // keeps proxies from closing a quiet stream
	liveRecheck = 4                // every 4th ping (100 s) the sign-in is checked again
	livePayload = 16 << 10         // a bigger payload is passed on without it
	liveRetry   = 5000             // ms a browser waits before reconnecting
)

// liveMsg is one thing for one page: an event, or a change in whether Hub is
// following Core right now.
type liveMsg struct {
	event *core.Event
	live  *bool
}

type liveSub struct {
	owner  string
	ch     chan liveMsg
	behind atomic.Bool // a message did not fit: the page refreshes everything once
}

type ownedEvent struct {
	owner string
	event core.Event
}

type liveHub struct {
	mu        sync.Mutex
	subs      map[string]map[*liveSub]struct{} // by owner email
	ring      []ownedEvent                     // oldest first
	connected bool
	done      chan struct{} // closed when Hub shuts down, so open pages let go
	closeOnce sync.Once
}

func newLiveHub() *liveHub {
	return &liveHub{subs: map[string]map[*liveSub]struct{}{}, done: make(chan struct{})}
}

func (h *liveHub) close() { h.closeOnce.Do(func() { close(h.done) }) }

// eventOwner is the one person an event belongs to, or "" when it names
// nobody or two different people (Core reads the same fields the same way).
func eventOwner(e core.Event) string {
	var payload map[string]json.RawMessage
	if json.Unmarshal(e.Payload, &payload) != nil {
		return ""
	}
	owner := ""
	for _, key := range []string{"user_email", "owner_email", "user"} {
		var v string
		if json.Unmarshal(payload[key], &v) != nil {
			continue
		}
		v = strings.ToLower(strings.TrimSpace(v))
		if v == "" {
			continue
		}
		if owner != "" && owner != v {
			return ""
		}
		owner = v
	}
	if !strings.Contains(owner, "@") {
		return ""
	}
	return owner
}

// publish passes one event from Core to its owner's open pages.
func (h *liveHub) publish(e core.Event) {
	owner := eventOwner(e)
	if owner == "" {
		return
	}
	if len(e.Payload) > livePayload {
		e.Payload = nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.ring) >= liveRing {
		copy(h.ring, h.ring[1:])
		h.ring = h.ring[:len(h.ring)-1]
	}
	h.ring = append(h.ring, ownedEvent{owner: owner, event: e})
	for sub := range h.subs[owner] {
		ev := e
		sub.send(liveMsg{event: &ev})
	}
}

func (sub *liveSub) send(m liveMsg) {
	select {
	case sub.ch <- m:
	default:
		sub.behind.Store(true)
	}
}

// setConnected tells every open page whether events come live right now.
func (h *liveHub) setConnected(on bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.connected == on {
		return
	}
	h.connected = on
	for _, subs := range h.subs {
		for sub := range subs {
			v := on
			sub.send(liveMsg{live: &v})
		}
	}
}

func (h *liveHub) isConnected() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.connected
}

// subscribe opens a page for one person. after is the last event id the page
// saw (its Last-Event-ID): the page gets that person's events since then from
// the ring, and gap says it may have missed more (the id is no longer in the
// ring, or Hub restarted since), so it refreshes everything once.
func (h *liveHub) subscribe(owner string, after int64) (sub *liveSub, replay []core.Event, gap, live bool) {
	owner = strings.ToLower(strings.TrimSpace(owner))
	sub = &liveSub{owner: owner, ch: make(chan liveMsg, liveBuffer)}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.subs[owner] == nil {
		h.subs[owner] = map[*liveSub]struct{}{}
	}
	h.subs[owner][sub] = struct{}{}
	if after > 0 {
		found := false
		for _, oe := range h.ring {
			if oe.owner != owner {
				continue
			}
			if found {
				replay = append(replay, oe.event)
			} else if oe.event.ID == after {
				found = true
			}
		}
		gap = !found
	}
	return sub, replay, gap, h.connected
}

func (h *liveHub) unsubscribe(sub *liveSub) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if subs := h.subs[sub.owner]; subs != nil {
		delete(subs, sub)
		if len(subs) == 0 {
			delete(h.subs, sub.owner)
		}
	}
}

// pages is how many pages are open (for /system).
func (h *liveHub) pages() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for _, subs := range h.subs {
		n += len(subs)
	}
	return n
}

// handleLive is a person's live stream (Server-Sent Events):
//
//	event: status   data: {"live":true}   whether Hub follows Core right now
//	id: 42          data: {event}         one of the person's own events
//	event: resync                         something may have been missed: refresh once
//
// 204 means no live stream for this account (not signed in with Pocket Core,
// or no Core): browsers stop asking and the page keeps polling as before.
func (s *Server) handleLive(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	p := principalFrom(ctx)
	fl, ok := w.(http.Flusher)
	if !ok || !s.core.Configured() {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if _, err := s.userCoreToken(ctx, p); err != nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	after, _ := strconv.ParseInt(r.Header.Get("Last-Event-ID"), 10, 64)
	sub, replay, gap, live := s.live.subscribe(p.user.Email, after)
	defer s.live.unsubscribe(sub)

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	write := func(format string, args ...any) bool {
		if _, err := fmt.Fprintf(w, format, args...); err != nil {
			return false
		}
		fl.Flush()
		return true
	}
	sendEvent := func(e *core.Event) bool {
		b, _ := json.Marshal(e)
		return write("id: %d\ndata: %s\n\n", e.ID, b)
	}
	sendStatus := func(on bool) bool { return write("event: status\ndata: {\"live\":%t}\n\n", on) }

	if !write("retry: %d\n\n", liveRetry) || !sendStatus(live) {
		return
	}
	if gap && !write("event: resync\ndata: {}\n\n") {
		return
	}
	for i := range replay {
		if !sendEvent(&replay[i]) {
			return
		}
	}
	ping := time.NewTicker(livePing)
	defer ping.Stop()
	pings := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.live.done:
			return
		case m := <-sub.ch:
			okSent := true
			if m.event != nil {
				okSent = sendEvent(m.event)
			} else if m.live != nil {
				okSent = sendStatus(*m.live)
			}
			if !okSent {
				return
			}
		case <-ping.C:
			// The sign-in is rechecked every few pings (it asks Core).
			if pings++; pings%liveRecheck == 0 && !s.stillSignedIn(r, p) {
				return
			}
			if !write(": ping\n\n") {
				return
			}
		}
		if sub.behind.Swap(false) && !write("event: resync\ndata: {}\n\n") {
			return
		}
	}
}

// stillSignedIn rechecks a long-lived stream: the same person, the session not
// signed out, and (for a session) its Core grant still there.
func (s *Server) stillSignedIn(r *http.Request, p *principal) bool {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	now, err := s.resolve(r.WithContext(ctx))
	if err != nil || now == nil || now.user == nil || now.user.ID != p.user.ID {
		return false
	}
	if p.session != "" {
		if _, err := s.store.GetGrant(ctx, p.session); err != nil {
			return false
		}
	}
	return true
}
