package server

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	core "github.com/abjelosevic88/pocket-homelab-core/sdk"
	"github.com/abjelosevic88/pocket-homelab-hub/internal/store"
)

func ev(id int64, source string, payload map[string]any) core.Event {
	b, _ := json.Marshal(payload)
	return core.Event{ID: id, Topic: source + ".changed", Source: source, Payload: b}
}

// An event belongs to the one person it names, read the way Core reads it.
func TestEventOwner(t *testing.T) {
	cases := []struct {
		payload map[string]any
		want    string
	}{
		{map[string]any{"user_email": "Ann@Example.com"}, "ann@example.com"},
		{map[string]any{"owner_email": "ann@example.com"}, "ann@example.com"},
		{map[string]any{"user": "ann@example.com"}, "ann@example.com"},
		{map[string]any{"user_email": "ann@example.com", "owner_email": "ANN@example.com"}, "ann@example.com"},
		{map[string]any{"user_email": "ann@example.com", "owner_email": "bob@example.com"}, ""}, // two people: nobody
		{map[string]any{"title": "Dune"}, ""},                                                   // household: nobody
		{map[string]any{"user": "ann"}, ""},                                                     // not an email
		{map[string]any{"user_email": 7, "user": "a@b.c"}, "a@b.c"},                             // a field that is not text is ignored
	}
	for _, c := range cases {
		if got := eventOwner(ev(1, "tasks", c.payload)); got != c.want {
			t.Errorf("%v: got %q, want %q", c.payload, got, c.want)
		}
	}
	if eventOwner(core.Event{Payload: json.RawMessage(`[1]`)}) != "" {
		t.Error("a payload that is not an object names nobody")
	}
}

func drainSub(sub *liveSub) (events []core.Event) {
	for {
		select {
		case m := <-sub.ch:
			if m.event != nil {
				events = append(events, *m.event)
			}
		default:
			return
		}
	}
}

// Each event reaches every open page of its owner and nobody else's; events
// that name nobody reach nobody, admins included.
func TestLiveFanOutIsPerPerson(t *testing.T) {
	h := newLiveHub()
	ann1, _, _, _ := h.subscribe("ann@example.com", 0)
	ann2, _, _, _ := h.subscribe("ANN@example.com", 0)
	bob, _, _, _ := h.subscribe("bob@example.com", 0)
	admin, _, _, _ := h.subscribe("admin@example.com", 0)

	h.publish(ev(1, "tasks", map[string]any{"user_email": "ann@example.com"}))
	h.publish(ev(2, "notes", map[string]any{"owner_email": "bob@example.com"}))
	h.publish(ev(3, "radarr", map[string]any{"title": "Dune"}))
	h.publish(ev(4, "tasks", map[string]any{"user_email": "ann@example.com", "owner_email": "bob@example.com"}))

	for name, sub := range map[string]*liveSub{"ann's first page": ann1, "ann's second page": ann2} {
		if got := drainSub(sub); len(got) != 1 || got[0].ID != 1 {
			t.Errorf("%s: %v", name, got)
		}
	}
	if got := drainSub(bob); len(got) != 1 || got[0].ID != 2 {
		t.Errorf("bob: %v", got)
	}
	if got := drainSub(admin); len(got) != 0 {
		t.Errorf("the admin got events that are not theirs: %v", got)
	}

	h.unsubscribe(ann1)
	h.publish(ev(5, "tasks", map[string]any{"user_email": "ann@example.com"}))
	if drainSub(ann1) != nil || len(drainSub(ann2)) != 1 {
		t.Error("a closed page still gets events, or the open one lost them")
	}
	if h.pages() != 3 {
		t.Errorf("pages: %d", h.pages())
	}
}

// A page that reconnects gets its owner's events since the last one it saw;
// one whose last event is gone from memory is told to refresh once.
func TestLiveReplayAndGap(t *testing.T) {
	h := newLiveHub()
	for i := int64(1); i <= 6; i++ {
		who := "ann@example.com"
		if i%2 == 0 {
			who = "bob@example.com"
		}
		h.publish(ev(i, "tasks", map[string]any{"user_email": who}))
	}
	_, replay, gap, _ := h.subscribe("ann@example.com", 3)
	if gap || len(replay) != 1 || replay[0].ID != 5 {
		t.Fatalf("replay after 3: gap=%v %v", gap, replay)
	}
	if _, replay, gap, _ := h.subscribe("ann@example.com", 4); !gap || len(replay) != 0 {
		t.Fatalf("an id that was never Ann's must not replay Bob's events: gap=%v %v", gap, replay)
	}
	if _, _, gap, _ := h.subscribe("ann@example.com", 0); gap {
		t.Fatal("a fresh page has nothing to catch up on")
	}
	// The ring forgets the oldest events.
	for i := int64(7); i < 7+liveRing; i++ {
		h.publish(ev(i, "tasks", map[string]any{"user_email": "bob@example.com"}))
	}
	if _, _, gap, _ := h.subscribe("ann@example.com", 5); !gap {
		t.Fatal("a forgotten id must ask for a refresh")
	}
}

// A page that can't keep up loses events, never blocks the others, and is
// told to refresh once.
func TestLiveSlowPageIsToldToResync(t *testing.T) {
	h := newLiveHub()
	slow, _, _, _ := h.subscribe("ann@example.com", 0)
	done := make(chan struct{})
	go func() {
		for i := int64(1); i <= liveBuffer+10; i++ {
			h.publish(ev(i, "tasks", map[string]any{"user_email": "ann@example.com"}))
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("a slow page blocked publishing")
	}
	if !slow.behind.Load() || len(drainSub(slow)) != liveBuffer {
		t.Fatal("the slow page was not marked behind")
	}
}

// fakeStream is Core's event stream: it records how Hub connects and sends
// whatever the test pushes.
type fakeStream struct {
	mu       sync.Mutex
	auth     []string
	lastIDs  []string
	connects atomic.Int32
	push     chan string // raw SSE text; "close" ends the connection
	status   int
}

func (f *fakeStream) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.auth = append(f.auth, r.Header.Get("Authorization"))
	f.lastIDs = append(f.lastIDs, r.Header.Get("Last-Event-ID"))
	status := f.status
	f.mu.Unlock()
	f.connects.Add(1)
	if status != 0 {
		w.WriteHeader(status)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(200)
	fmt.Fprint(w, ": connected topics=*\n\n")
	w.(http.Flusher).Flush()
	for {
		select {
		case <-r.Context().Done():
			return
		case msg := <-f.push:
			if msg == "close" {
				return
			}
			fmt.Fprint(w, msg)
			w.(http.Flusher).Flush()
		}
	}
}

func (f *fakeStream) lastID(i int) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if i >= len(f.lastIDs) {
		return "?"
	}
	return f.lastIDs[i]
}

func sse(e core.Event) string {
	b, _ := json.Marshal(e)
	return fmt.Sprintf("id: %d\ndata: %s\n\n", e.ID, b)
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for " + what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func quickFollower(s *Server) *coreFollower {
	f := s.newCoreFollower()
	f.stall, f.minWait, f.maxWait, f.refused, f.tokenWait, f.steady = 300*time.Millisecond, 10*time.Millisecond, 40*time.Millisecond, 50*time.Millisecond, 10*time.Millisecond, time.Hour
	return f
}

// Hub follows Core with its own token, resumes after a drop with the last id
// it saw, and treats a connection that goes quiet as dropped.
func TestFollowerReconnectsAndResumes(t *testing.T) {
	stream := &fakeStream{push: make(chan string)}
	cs := httptest.NewServer(stream)
	defer cs.Close()
	dir := t.TempDir()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	st, err := store.Open(dir+"/t.db", log)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s := &Server{log: log, live: newLiveHub(), core: core.New(cs.URL, core.Options{DB: st.DB, Token: "pca_hub"})}
	var got []int64
	var mu sync.Mutex
	f := quickFollower(s)
	f.deliver = func(e core.Event) { mu.Lock(); got = append(got, e.ID); mu.Unlock() }
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go f.run(ctx)

	waitFor(t, "first connection", func() bool { return stream.connects.Load() == 1 && s.live.isConnected() })
	stream.push <- sse(ev(41, "tasks", map[string]any{"user_email": "ann@example.com"}))
	stream.push <- "close"
	waitFor(t, "reconnect", func() bool { return stream.connects.Load() == 2 })
	if stream.lastID(0) != "" || stream.lastID(1) != "41" {
		t.Fatalf("Last-Event-ID: first %q, then %q", stream.lastID(0), stream.lastID(1))
	}
	stream.mu.Lock()
	auth := stream.auth[0]
	stream.mu.Unlock()
	if auth != "Bearer pca_hub" {
		t.Fatalf("followed with %q", auth)
	}
	// Quiet for longer than the stall limit: Hub drops the connection itself.
	waitFor(t, "a reconnect after silence", func() bool { return stream.connects.Load() >= 3 })
	if stream.lastID(2) != "41" {
		t.Fatalf("resume after silence from %q", stream.lastID(2))
	}
	mu.Lock()
	if fmt.Sprint(got) != "[41]" {
		t.Errorf("delivered %v", got)
	}
	mu.Unlock()

	// Core refusing the token: not connected, and asked again later.
	stream.mu.Lock()
	stream.status = 403
	stream.mu.Unlock()
	stream.push <- "close"
	n := stream.connects.Load()
	waitFor(t, "a retry after a refusal", func() bool { return stream.connects.Load() >= n+2 })
	if s.live.isConnected() {
		t.Error("connected while Core refuses")
	}
	cancel()
}

// liveReader reads one page's live stream.
type liveReader struct {
	res   *http.Response
	lines chan string
}

func openLive(t *testing.T, ts *httptest.Server, cookie, lastID string) *liveReader {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/v1/live", nil)
	req.Header.Set("Accept-Encoding", "gzip") // must not buffer the stream
	if cookie != "" {
		req.AddCookie(&http.Cookie{Name: sessionCookie, Value: cookie})
	}
	if lastID != "" {
		req.Header.Set("Last-Event-ID", lastID)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	lr := &liveReader{res: res, lines: make(chan string, 100)}
	go func() {
		sc := bufio.NewScanner(res.Body)
		for sc.Scan() {
			lr.lines <- sc.Text()
		}
		close(lr.lines)
	}()
	t.Cleanup(func() { res.Body.Close() })
	return lr
}

// next returns the next data/event line, skipping blanks and retry.
func (lr *liveReader) next(t *testing.T) string {
	t.Helper()
	for {
		select {
		case l, ok := <-lr.lines:
			if !ok {
				return "<closed>"
			}
			if l == "" || strings.HasPrefix(l, "retry:") || strings.HasPrefix(l, "id:") {
				continue
			}
			return l
		case <-time.After(2 * time.Second):
			return "<nothing>"
		}
	}
}

func (lr *liveReader) quiet(t *testing.T) bool {
	select {
	case l := <-lr.lines:
		if l == "" {
			return lr.quiet(t)
		}
		t.Logf("unexpected: %s", l)
		return false
	case <-time.After(200 * time.Millisecond):
		return true
	}
}

// End to end: Core's stream reaches each person's own pages through Hub; a
// person signed in without Pocket Core gets no live stream (204), so the page
// keeps polling.
func TestLiveEndToEnd(t *testing.T) {
	var asked []string
	rest := fakeCore(t, &asked)
	target, _ := url.Parse(rest.URL)
	stream := &fakeStream{push: make(chan string, 4)}
	mux := http.NewServeMux()
	mux.Handle("/api/v1/events/stream", stream)
	mux.Handle("/", httputil.NewSingleHostReverseProxy(target))
	cs := httptest.NewServer(mux)
	defer cs.Close()

	s, ts := newHub(t, cs.URL)
	ctx := context.Background()
	session := func(email string, grant bool) string {
		u := &store.User{Email: email, Name: email, Role: "member"}
		_ = s.store.CreateUser(ctx, u)
		sess, _ := s.store.CreateSession(ctx, u.ID, time.Hour)
		if grant {
			_ = s.store.SaveGrant(ctx, sess, "pcu_"+email, "", time.Now().Add(time.Hour))
		}
		return sess
	}
	ann, bob, local := session("ann@example.com", true), session("bob@example.com", true), session("local@example.com", false)

	// Not following Core yet: pages are told so.
	annPage := openLive(t, ts, ann, "")
	if annPage.res.StatusCode != 200 || !strings.HasPrefix(annPage.res.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("ann: %d %s", annPage.res.StatusCode, annPage.res.Header.Get("Content-Type"))
	}
	if l := annPage.next(t); l != "event: status" || annPage.next(t) != `data: {"live":false}` {
		t.Fatalf("first message: %s", l)
	}
	bobPage := openLive(t, ts, bob, "")
	bobPage.next(t)
	bobPage.next(t)

	if res := openLive(t, ts, local, "").res; res.StatusCode != http.StatusNoContent {
		t.Fatalf("an account without Pocket Core: %d", res.StatusCode)
	}
	if res := openLive(t, ts, "", "").res; res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("nobody: %d", res.StatusCode)
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	follower := quickFollower(s)
	follower.stall = 10 * time.Second // the fake sends no pings
	go follower.run(runCtx)
	if l := annPage.next(t); l != "event: status" || annPage.next(t) != `data: {"live":true}` {
		t.Fatalf("live not announced: %s", l)
	}
	bobPage.next(t)
	bobPage.next(t)

	stream.push <- sse(ev(7, "tasks", map[string]any{"user_email": "ann@example.com", "title": "Dentist"}))
	stream.push <- sse(ev(8, "radarr", map[string]any{"title": "Dune"}))
	stream.push <- sse(ev(9, "notes", map[string]any{"user_email": "bob@example.com"}))

	l := annPage.next(t)
	var got core.Event
	if !strings.HasPrefix(l, "data: ") || json.Unmarshal([]byte(l[6:]), &got) != nil || got.ID != 7 || got.Source != "tasks" || !strings.Contains(string(got.Payload), "Dentist") {
		t.Fatalf("ann's event: %s", l)
	}
	if l := bobPage.next(t); !strings.Contains(l, `"id":9`) {
		t.Fatalf("bob's event: %s", l)
	}
	if !annPage.quiet(t) || !bobPage.quiet(t) {
		t.Fatal("someone got an event that is not theirs")
	}

	// Ann's page comes back after event 7: nothing missed. After an id Hub
	// never gave her: refresh once.
	again := openLive(t, ts, ann, "7")
	again.next(t)
	again.next(t)
	if !again.quiet(t) {
		t.Fatal("a page that missed nothing got something")
	}
	gap := openLive(t, ts, ann, "3")
	gap.next(t)
	gap.next(t)
	if l := gap.next(t); l != "event: resync" {
		t.Fatalf("gap: %s", l)
	}

	// Signing out ends the stream at the next check.
	annUser, _ := s.store.GetUserByEmail(ctx, "ann@example.com")
	check := httptest.NewRequest(http.MethodGet, "/api/v1/live", nil)
	check.AddCookie(&http.Cookie{Name: sessionCookie, Value: ann})
	if !s.stillSignedIn(check, &principal{user: annUser, session: ann}) {
		t.Fatal("a signed-in session does not count")
	}
	_ = s.store.DeleteSession(ctx, ann)
	if s.stillSignedIn(check, &principal{user: annUser, session: ann}) {
		t.Fatal("a signed-out session still counts")
	}
	// Shutting down lets every page go.
	s.live.close()
	if l := bobPage.next(t); l != "<closed>" {
		t.Fatalf("after shutdown: %s", l)
	}
}

// After an event, Hub asks just that app's widget again.
func TestDailyOnlyAsksTheAppThatChanged(t *testing.T) {
	f := dailySetup(t, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"items": []map[string]any{{"id": "1", "title": "Something"}}})
	})
	before := f.tokens("tasks", core.ScopeWidget) + f.tokens("notes", core.ScopeWidget) + f.tokens("habits", core.ScopeWidget)
	code, out := get(t, f.hub, "/api/v1/daily?date=2026-10-21&only=notes", "", f.ann)
	if code != 200 || out["partial"] != true {
		t.Fatal(code, out)
	}
	sources := out["sources"].([]any)
	if len(sources) != 1 || sources[0].(map[string]any)["kind"] != "notes" {
		t.Fatalf("sources: %v", sources)
	}
	if len(out["more"].([]any)) != 0 {
		t.Error("a partial answer lists no other apps", out["more"])
	}
	after := f.tokens("tasks", core.ScopeWidget) + f.tokens("notes", core.ScopeWidget) + f.tokens("habits", core.ScopeWidget)
	if after-before != 1 {
		t.Errorf("asked %d widgets for one app", after-before)
	}
	if _, out := get(t, f.hub, "/api/v1/daily?date=2026-10-21&only=nothing-here", "", f.ann); len(out["sources"].([]any)) != 0 {
		t.Error("an app the person doesn't have was asked", out["sources"])
	}
}
