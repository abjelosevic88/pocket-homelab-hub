package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	core "github.com/abjelosevic88/pocket-homelab-core/sdk"
	"github.com/abjelosevic88/pocket-homelab-hub/internal/store"
)

// waitingCall makes one request to Hub and returns the status, the answer and
// the answer as it was sent.
func waitingCall(t *testing.T, f *dailyFixture, method, path, cookie, contentType, body string) (int, map[string]any, string) {
	t.Helper()
	req, _ := http.NewRequest(method, f.hub.URL+path, strings.NewReader(body))
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if cookie != "" {
		req.AddCookie(&http.Cookie{Name: sessionCookie, Value: cookie})
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	if cc := res.Header.Get("Cache-Control"); res.StatusCode != 401 && cc != "no-store" {
		t.Errorf("%s %s answered Cache-Control %q", method, path, cc)
	}
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return res.StatusCode, out, strings.TrimSpace(string(raw))
}

func waitingList(t *testing.T, f *dailyFixture, query, cookie string) (int, map[string]any, string) {
	t.Helper()
	return waitingCall(t, f, "GET", "/api/v1/waiting"+query, cookie, "", "")
}

func decideCall(t *testing.T, f *dailyFixture, cookie, body string) (int, map[string]any, string) {
	t.Helper()
	return waitingCall(t, f, "POST", "/api/v1/waiting/decide", cookie, "application/json", body)
}

// waitingKeys are the app keys of a list of a /waiting answer, in order.
func waitingKeys(out map[string]any, list string) string {
	keys := []string{}
	for _, raw := range out[list].([]any) {
		keys = append(keys, fmt.Sprint(raw.(map[string]any)["app_key"]))
	}
	return strings.Join(keys, " ")
}

// waitingOf finds one app in a list of a /waiting answer.
func waitingOf(out map[string]any, list, key string) map[string]any {
	for _, raw := range out[list].([]any) {
		if src := raw.(map[string]any); src["app_key"] == key {
			return src
		}
	}
	return nil
}

// actionWords are the words of an item's actions, in order.
func actionWords(item map[string]any) string {
	words := []string{}
	for _, raw := range item["actions"].([]any) {
		words = append(words, fmt.Sprint(raw.(map[string]any)["action"]))
	}
	return strings.Join(words, " ")
}

// nobodyElse fails the test when one of the five first-party apps is called:
// none of them says anything waits in it.
func nobodyElse(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		t.Error("an app that offers no list was called", r.Method, r.URL.Path)
	}
}

// The manifest of an app with voice memos to sort, as Core has it. "decide" is
// how the fixture's Core knows the app offers pocket:decide.
var voiceManifest = map[string]any{"decide": true, "waiting": map[string]any{"what": "Voice memos you have   not sorted yet", "kinds": []map[string]any{
	{"kind": "memo", "one": "voice memo", "many": "voice memos", "actions": []map[string]any{
		{"action": "archive", "label": "Archive", "what": "Keeps the memo and takes it out of the inbox", "style": "primary"},
		{"action": "delete", "label": "Delete", "what": "Moves the memo to the bin", "style": "danger"},
	}},
	{"kind": "note"},
}}}

// What that app answers: more than Hub may pass on. The kinds carry actions
// Hub cannot draw, the items an address outside the app and kinds of their own.
var voiceAnswer = map[string]any{
	"total": 27, "url": "/inbox",
	"items": []map[string]any{
		{"id": "31", "kind": "memo", "title": "Call the plumber   about the boiler", "detail": "2 min, Tuesday", "text": "  Call the plumber.\nThe boiler leaks again.  ",
			"since": "2026-12-08T18:02:00+01:00", "url": "/memo/31", "actions": []string{"delete", "archive", "colour", "nope", "delete"}},
		{"id": "32", "kind": "memo", "title": "Shopping list", "since": "last week", "url": "https://elsewhere.example/steal"},
		{"id": "33", "kind": "note", "title": "A typed note"},
		{"id": "34", "kind": "memo", "title": "   "},
		{"id": "", "kind": "memo", "title": "No id"},
		{"id": "35", "kind": "bad kind", "title": "A kind that is no word"},
		{"id": "36", "kind": "letter", "title": "A kind the app never declared"},
	},
	"kinds": []map[string]any{
		{"kind": "memo", "one": "voice memo", "many": "voice memos", "actions": []map[string]any{
			{"action": "archive", "label": "Archive", "what": "Keeps the memo and takes it out of the inbox", "style": "primary"},
			{"action": "delete", "label": "Delete", "what": "Moves the memo to the bin", "style": "danger"},
			{"action": "rate", "label": "Rate", "style": "loud", "input": "rating"},
			{"action": "colour", "label": "Colour", "input": "colour"},
			{"action": "bad word!", "label": "Bad"},
			{"action": "tag_later"},
			{"action": "archive", "label": "Archive again"},
		}},
		{"kind": "note"},
		{"kind": "bad kind", "one": "nothing"},
	},
	"secret": "must not be passed on",
}

var visitKinds = []map[string]any{{"kind": "visit", "one": "visit", "many": "visits", "actions": []map[string]any{{"action": "rate", "label": "Rate", "style": "primary", "input": "rating"}}}}

// One list of what waits in every app that says so: each app is read with a
// link token, an app whose link is off is listed with the reason and not
// asked, one app failing leaves the others alone, and nothing an app sends is
// passed on unchecked.
func TestWaitingGathersWhatWaitsInEveryApp(t *testing.T) {
	f := dailySetup(t, nobodyElse(t))
	var voiceLimit atomic.Value
	voice := f.add(t, "voice", voiceManifest, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/api/v1/pocket/waiting" {
			t.Error("unexpected call to the voice app", r.Method, r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer pcx_ann_voice" {
			t.Error("the list was not read with Ann's link token for voice", r.Header.Get("Authorization"))
		}
		voiceLimit.Store(r.URL.Query().Get("limit"))
		writeJSON(w, 200, voiceAnswer)
	})
	// Places has an action, but Ann switched its decide link off.
	places := f.add(t, "places", map[string]any{"decide": true, "waiting": map[string]any{"what": "Visits you have not rated", "kinds": visitKinds}}, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"total": 3, "items": []map[string]any{{"id": "v1", "title": "Cafe Central", "url": "/visit/v1"}}, "kinds": visitKinds})
	})
	f.setLink("places", core.ScopeDecide, "off_person")
	// Shed has a list, but the box does not let Hub read it.
	var shedCalls, hubCalls, plainCalls atomic.Int32
	f.add(t, "shed", map[string]any{"waiting": map[string]any{"what": "Tools that are not back", "kinds": []map[string]any{{"kind": "tool"}}}}, func(w http.ResponseWriter, r *http.Request) { shedCalls.Add(1) })
	f.setLink("shed", core.ScopeWaiting, "off_admin")
	f.add(t, "barn", map[string]any{"waiting": map[string]any{"what": "Animals to feed", "kinds": []map[string]any{{"kind": "animal"}}}}, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 500, map[string]any{"error": "private backend detail"})
	})
	// Nothing waits in the attic, and it declares no actions.
	f.add(t, "attic", map[string]any{"waiting": map[string]any{"what": "Boxes to label", "kinds": []map[string]any{{"kind": "box"}}}}, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"total": 0, "items": []any{}, "kinds": []map[string]any{{"kind": "box"}}})
	})
	// Hub is never its own source, and an app without a list is left alone.
	f.add(t, "hub", map[string]any{"waiting": map[string]any{"what": "Hub's own", "kinds": []map[string]any{{"kind": "thing"}}}}, func(w http.ResponseWriter, r *http.Request) { hubCalls.Add(1) })
	f.add(t, "plain", map[string]any{"category": "Tools"}, func(w http.ResponseWriter, r *http.Request) { plainCalls.Add(1) })

	code, out, raw := waitingList(t, f, "", f.ann)
	if code != 200 {
		t.Fatal(code, raw)
	}
	// First the apps where something waits, most first; then by name.
	if got := waitingKeys(out, "sources"); got != "voice-6 places-7 attic-10 barn-9" {
		t.Fatal("sources", got)
	}
	if out["total"] != float64(30) {
		t.Error("the total is the sum of what waits in the apps that answered", out["total"])
	}
	if _, err := time.Parse(time.RFC3339, fmt.Sprint(out["refreshed_at"])); err != nil {
		t.Error("refreshed_at", out["refreshed_at"])
	}
	if strings.Contains(raw, "must not be passed on") || strings.Contains(raw, "private backend") || strings.Contains(raw, "elsewhere.example") || strings.Contains(raw, "null") {
		t.Error("something of an app leaked, or a list is null", raw)
	}
	if voiceLimit.Load() != "10" {
		t.Error("an app is asked for ten items unless the caller says otherwise", voiceLimit.Load())
	}

	src := waitingOf(out, "sources", "voice-6")
	want := map[string]any{"app_key": "voice-6", "kind": "voice", "name": "Pocket voice", "icon": voice.URL + "/favicon.svg", "app_url": "", "what": "Voice memos you have not sorted yet",
		"state": "ready", "message": "", "total": float64(27), "url": voice.URL + "/inbox", "can_decide": true, "decide_off": ""}
	for k, v := range want {
		if src[k] != v {
			t.Errorf("voice %s = %v, want %v", k, src[k], v)
		}
	}
	items := src["items"].([]any)
	if len(items) != 4 {
		t.Fatal("a row without an id, a title or a usable kind must be dropped", items)
	}
	first, second, third, fourth := items[0].(map[string]any), items[1].(map[string]any), items[2].(map[string]any), items[3].(map[string]any)
	wantFirst := map[string]any{"id": "31", "kind": "memo", "kind_name": "voice memo", "title": "Call the plumber about the boiler", "detail": "2 min, Tuesday",
		"text": "Call the plumber.\nThe boiler leaks again.", "since": "2026-12-08T17:02:00Z", "url": voice.URL + "/memo/31"}
	for k, v := range wantFirst {
		if first[k] != v {
			t.Errorf("first item %s = %q, want %q", k, first[k], v)
		}
	}
	// The item's own actions, in its order, of the ones Hub passes on.
	if got := actionWords(first); got != "delete archive" {
		t.Error("the item's own actions", got)
	}
	if got := fmt.Sprint(first["actions"].([]any)[0]); got != "map[action:delete input: label:Delete style:danger what:Moves the memo to the bin]" {
		t.Error("an action as the app described it", got)
	}
	// An item that names none takes all of its kind's: without the one whose
	// input Hub has no field for, the one whose word cannot be sent back, and
	// the one that was there already.
	if got := actionWords(second); got != "archive delete rate tag_later" {
		t.Error("the kind's actions", got)
	}
	rate, tag := second["actions"].([]any)[2].(map[string]any), second["actions"].([]any)[3].(map[string]any)
	if rate["style"] != "" || rate["input"] != "rating" || rate["label"] != "Rate" {
		t.Error("a style Hub does not know is plain", rate)
	}
	if tag["label"] != "Tag later" || tag["what"] != "" || tag["style"] != "" || tag["input"] != "" {
		t.Error("an action without a label is called by its word", tag)
	}
	if second["url"] != "" || second["since"] != "" || second["detail"] != "" || second["text"] != "" {
		t.Error("an address outside the app or a date that is none was kept", second)
	}
	if third["kind"] != "note" || third["kind_name"] != "" || actionWords(third) != "" {
		t.Error("a kind without actions", third)
	}
	if fourth["id"] != "36" || fourth["kind"] != "letter" || fourth["kind_name"] != "" || actionWords(fourth) != "" {
		t.Error("an item of a kind the app did not declare is only shown", fourth)
	}

	// The decide link is off: the same rows, no actions, and the reason.
	src = waitingOf(out, "sources", "places-7")
	if src["state"] != "ready" || src["total"] != float64(3) || src["can_decide"] != false || !strings.Contains(fmt.Sprint(src["decide_off"]), "You switched this off in Pocket Core") {
		t.Error("an app whose decide link is off", src)
	}
	if src["url"] != "" {
		t.Error("the app's front door is not a place of its own", src["url"])
	}
	visit := src["items"].([]any)[0].(map[string]any)
	if visit["kind"] != "visit" || visit["kind_name"] != "visit" || visit["url"] != places.URL+"/visit/v1" || actionWords(visit) != "" {
		t.Error("an item of the only kind, with the decide link off", visit)
	}
	if f.tokens("places", core.ScopeDecide) != 0 {
		t.Error("reading the list asked for a token to decide")
	}

	// One app failing stays with that app.
	src = waitingOf(out, "sources", "barn-9")
	if src["state"] != "unavailable" || src["message"] != "This app couldn’t be refreshed. Open it or try again shortly." || src["total"] != float64(0) || len(src["items"].([]any)) != 0 || src["can_decide"] != false || src["decide_off"] != "" {
		t.Error("a failed app must read as unavailable", src)
	}
	src = waitingOf(out, "sources", "attic-10")
	if src["state"] != "ready" || src["total"] != float64(0) || src["can_decide"] != false || src["decide_off"] != "" {
		t.Error("an app where nothing waits and nothing can be decided", src)
	}

	// The link to read the list is off: not asked, listed with the reason.
	if got := waitingKeys(out, "off"); got != "shed-8" {
		t.Fatal("off", got)
	}
	off := waitingOf(out, "off", "shed-8")
	if got := fmt.Sprint(off); got != fmt.Sprint(map[string]any{"app_key": "shed-8", "kind": "shed", "name": "Pocket shed", "icon": off["icon"], "app_url": "", "what": "Tools that are not back",
		"off": "Not allowed in Pocket Core yet. The person who looks after your box can switch it on there, under Links."}) {
		t.Error("an app whose list is off", got)
	}
	if shedCalls.Load() != 0 || f.tokens("shed", core.ScopeWaiting) != 0 || hubCalls.Load() != 0 || f.tokens("hub", core.ScopeWaiting) != 0 || plainCalls.Load() != 0 {
		t.Error("an app that is off, Hub itself or an app without a list was asked")
	}

	// The caller chooses how many items per app, up to the contract's fifty.
	for query, asked := range map[string]string{"?limit=2": "2", "?limit=99": "50", "?limit=0": "10", "?limit=many": "10"} {
		_, out, _ = waitingList(t, f, query, f.ann)
		if voiceLimit.Load() != asked {
			t.Errorf("%s asked the app for %v items, want %s", query, voiceLimit.Load(), asked)
		}
		if query == "?limit=2" {
			if src = waitingOf(out, "sources", "voice-6"); len(src["items"].([]any)) != 2 || src["total"] != float64(27) {
				t.Error("two items of the whole pile", src)
			}
		}
	}

	// Bob may use none of these apps: nothing, and nothing to say. Lists are never null.
	code, _, raw = waitingList(t, f, "", f.bob)
	if code != 200 || !strings.Contains(raw, `"sources":[]`) || !strings.Contains(raw, `"off":[]`) || !strings.Contains(raw, `"total":0`) || strings.Contains(raw, "voice") {
		t.Fatal("Bob received an app outside his list", code, raw)
	}

	// Switched off while Hub still remembers the link as on: Core refuses the
	// token, the app is not called, and the person reads why.
	f.mu.Lock()
	f.links["voice "+core.ScopeWaiting] = "off_admin"
	f.mu.Unlock()
	voiceLimit.Store("")
	_, out, _ = waitingList(t, f, "", f.ann)
	src = waitingOf(out, "sources", "voice-6")
	if src == nil || src["state"] != "unavailable" || !strings.Contains(fmt.Sprint(src["message"]), "Not allowed in Pocket Core yet") || src["total"] != float64(0) || voiceLimit.Load() != "" {
		t.Fatal("a link Core has just switched off", src)
	}
	if out["total"] != float64(3) {
		t.Error("an app that did not answer still counted", out["total"])
	}
	// And Hub has dropped what it remembered: the next read lists it as off.
	_, out, _ = waitingList(t, f, "", f.ann)
	if waitingOf(out, "sources", "voice-6") != nil || waitingOf(out, "off", "voice-6") == nil {
		t.Fatal("Hub kept asking a link that is off", out)
	}

	if code, _, _ = waitingList(t, f, "", ""); code != 401 {
		t.Fatal("anonymous read allowed", code)
	}
}

// An app that is linked for the person but not on their launcher list is a
// source under its slug, with its own address.
func TestWaitingAppOutsideTheLauncherList(t *testing.T) {
	f := dailySetup(t, nobodyElse(t))
	f.unlisted["voice"] = true
	voice := f.add(t, "voice", voiceManifest, func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, voiceAnswer) })
	_, out, _ := waitingList(t, f, "", f.ann)
	src := waitingOf(out, "sources", "voice")
	if src == nil || src["app_url"] != voice.URL || src["name"] != "Pocket voice" || src["icon"] != voice.URL+"/favicon.svg" || src["total"] != float64(27) {
		t.Fatal("an app outside the launcher list", out["sources"])
	}
}

// An app that does not send its kinds with the answer is read by what it
// declared to Core.
func TestWaitingKindsFallBackToTheManifest(t *testing.T) {
	f := dailySetup(t, nobodyElse(t))
	f.add(t, "voice", voiceManifest, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"total": 1, "items": []map[string]any{{"id": "31", "kind": "memo", "title": "Call the plumber"}}})
	})
	_, out, _ := waitingList(t, f, "", f.ann)
	item := waitingOf(out, "sources", "voice-6")["items"].([]any)[0].(map[string]any)
	if item["kind_name"] != "voice memo" || actionWords(item) != "archive delete" {
		t.Fatal("the declared kinds were not used", item)
	}
}

// One request asks a bounded number of apps, by name.
func TestWaitingAsksABoundedNumberOfApps(t *testing.T) {
	f := dailySetup(t, nobodyElse(t))
	var mu sync.Mutex
	called := map[string]bool{}
	for i := maxWaitingSources + 1; i >= 0; i-- {
		slug := fmt.Sprintf("app%02d", i)
		f.add(t, slug, map[string]any{"waiting": map[string]any{"kinds": []map[string]any{{"kind": "thing"}}}}, func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			called[slug] = true
			mu.Unlock()
			writeJSON(w, 200, map[string]any{"total": 0, "items": []any{}})
		})
	}
	code, out, _ := waitingList(t, f, "", f.ann)
	sources := out["sources"].([]any)
	if code != 200 || len(sources) != maxWaitingSources || len(called) != maxWaitingSources {
		t.Fatalf("asked %d apps, listed %d", len(called), len(sources))
	}
	if called[fmt.Sprintf("app%02d", maxWaitingSources)] || called[fmt.Sprintf("app%02d", maxWaitingSources+1)] || !called["app00"] {
		t.Error("the apps asked are not the first by name")
	}
	if first, last := sources[0].(map[string]any)["kind"], sources[len(sources)-1].(map[string]any)["kind"]; first != "app00" || last != fmt.Sprintf("app%02d", maxWaitingSources-1) {
		t.Error("apps where nothing waits come by name", first, last)
	}
}

// Without the person's apps there is no list to show.
func TestWaitingNeedsThePersonsApps(t *testing.T) {
	f := dailySetup(t, nobodyElse(t))
	f.add(t, "voice", voiceManifest, func(w http.ResponseWriter, r *http.Request) { t.Error("the app was called") })
	// Signed in to Hub, but not through Pocket Core.
	user := &store.User{Email: "cat@example.com", Name: "cat", Role: "member"}
	if err := f.s.store.CreateUser(context.Background(), user); err != nil {
		t.Fatal(err)
	}
	session, err := f.s.store.CreateSession(context.Background(), user.ID, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	code, out, _ := waitingList(t, f, "", session)
	if code != 503 || out["error"] != "Your apps could not be connected. Try refreshing or signing in again." {
		t.Fatal(code, out)
	}
	code, out, _ = decideCall(t, f, session, `{"request_id":"decide-request-0900","app_key":"voice-6","id":"31","kind":"memo","action":"archive"}`)
	if code != 503 || out["status"] != "failed" || out["error"] == "" {
		t.Fatal(code, out)
	}
}

// voiceList is what the deciding tests' app declares; its routes are the
// SDK's own handlers, so Hub is tested against what a real app answers.
var voiceList = &core.WaitingList{What: "Voice memos you have not sorted yet", Kinds: []core.WaitingKind{{Kind: "memo", One: "voice memo", Many: "voice memos", Actions: []core.WaitingAction{
	{Action: "archive", Label: "Archive", What: "Keeps the memo and takes it out of the inbox", Style: "primary"},
	{Action: "rate", Label: "Rate", Input: "rating"},
}}}}

// A tap on the list is done in the app with a link token and the caller's
// request id, and what the app says comes back in one of five ways: done, no
// longer waiting, refused in the app's own words, not allowed, or unconfirmed.
func TestDecideDoesOneThingInTheApp(t *testing.T) {
	f := dailySetup(t, nobodyElse(t))
	var mu sync.Mutex
	var decided []core.DecideInput
	decide := voiceList.DecideHandler(func(r *http.Request, in core.DecideInput) (*core.DecideResult, error) {
		mu.Lock()
		decided = append(decided, in)
		mu.Unlock()
		switch in.ID {
		case "31":
			return &core.DecideResult{Line: "Archived", URL: "/memo/31"}, nil
		case "32":
			return &core.DecideResult{Line: "Rated   4 of 5", Waiting: true, URL: "https://elsewhere.example/steal"}, nil
		case "gone":
			return nil, core.ErrNotWaiting
		case "full":
			return nil, fmt.Errorf("%w: the archive is full", core.ErrDecide)
		}
		return nil, errors.New("private backend detail")
	})
	list := voiceList.WaitingHandler(func(r *http.Request, limit int) (*core.WaitingData, error) {
		return &core.WaitingData{Total: 1, Items: []core.WaitingItem{{ID: "31", Title: "Call the plumber"}}}, nil
	})
	sent := func() int {
		mu.Lock()
		defer mu.Unlock()
		return len(decided)
	}
	voice := f.add(t, "voice", map[string]any{"decide": true, "waiting": voiceList}, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/pocket/waiting" || r.Header.Get("Authorization") != "Bearer pcx_ann_voice" {
			t.Error("unexpected call to the voice app", r.Method, r.URL.Path, r.Header.Get("Authorization"))
		}
		if r.Method == "POST" {
			if r.Header.Get("Content-Type") != "application/json" {
				t.Error("the decision was not sent as JSON")
			}
			decide(w, r)
			return
		}
		list(w, r)
	})
	// Places has an action too, but the box does not let Hub decide there.
	var placesCalls atomic.Int32
	f.add(t, "places", map[string]any{"decide": true, "waiting": map[string]any{"what": "Visits you have not rated", "kinds": visitKinds}}, func(w http.ResponseWriter, r *http.Request) { placesCalls.Add(1) })
	f.setLink("places", core.ScopeDecide, "off_admin")
	// The attic only shows what waits: it has no actions and offers no deciding.
	var atticCalls atomic.Int32
	f.add(t, "attic", map[string]any{"waiting": map[string]any{"kinds": []map[string]any{{"kind": "box"}}}}, func(w http.ResponseWriter, r *http.Request) { atticCalls.Add(1) })

	// Done: the app's line, whether it still waits, and where it is now.
	code, out, _ := decideCall(t, f, f.ann, `{"request_id":"decide-request-0001","app_key":"voice-6","id":" 31 ","kind":"memo","action":"archive","value":""}`)
	want := map[string]any{"status": "done", "app_key": "voice-6", "id": "31", "line": "Archived", "waiting": false, "url": voice.URL + "/memo/31"}
	if code != 200 || fmt.Sprint(out) != fmt.Sprint(want) {
		t.Fatal("done", code, out)
	}
	if got := fmt.Sprint(decided); got != "[{decide-request-0001 31 memo archive }]" {
		t.Fatal("what reached the app", got)
	}
	// A value goes with the action that asks for one; an address outside the app is dropped.
	code, out, _ = decideCall(t, f, f.ann, `{"request_id":"decide-request-0002","app_key":"voice-6","id":"32","kind":"memo","action":"rate","value":"4"}`)
	want = map[string]any{"status": "done", "app_key": "voice-6", "id": "32", "line": "Rated 4 of 5", "waiting": true, "url": ""}
	if code != 200 || fmt.Sprint(out) != fmt.Sprint(want) || decided[1].Value != "4" {
		t.Fatal("done with a value", code, out, decided)
	}
	// Gone: decided elsewhere or deleted.
	code, out, _ = decideCall(t, f, f.ann, `{"request_id":"decide-request-0003","app_key":"voice-6","id":"gone","kind":"memo","action":"archive"}`)
	want = map[string]any{"status": "gone", "app_key": "voice-6", "id": "gone", "error": "This was already taken care of."}
	if code != 404 || fmt.Sprint(out) != fmt.Sprint(want) {
		t.Fatal("gone", code, out)
	}
	// Failed: what the person can fix, in the app's own words.
	code, out, _ = decideCall(t, f, f.ann, `{"request_id":"decide-request-0004","app_key":"voice-6","id":"full","kind":"memo","action":"archive"}`)
	if code != 400 || fmt.Sprint(out) != fmt.Sprint(map[string]any{"status": "failed", "error": "the archive is full"}) {
		t.Fatal("failed", code, out)
	}
	// So is an action the app does not have, and a value that does not fit.
	before := sent()
	code, out, _ = decideCall(t, f, f.ann, `{"request_id":"decide-request-0005","app_key":"voice-6","id":"31","kind":"memo","action":"delete"}`)
	if code != 400 || out["status"] != "failed" || out["error"] != "this cannot be done to it here" {
		t.Fatal("an action the app does not have", code, out)
	}
	code, out, _ = decideCall(t, f, f.ann, `{"request_id":"decide-request-0006","app_key":"voice-6","id":"32","kind":"memo","action":"rate","value":"9"}`)
	if code != 400 || out["status"] != "failed" || out["error"] != "give a rating from 1 to 5" || sent() != before {
		t.Fatal("a value that does not fit", code, out)
	}
	// Unknown: the app failed, so nobody knows. The same request may be sent again.
	code, out, raw := decideCall(t, f, f.ann, `{"request_id":"decide-request-0007","app_key":"voice-6","id":"boom","kind":"memo","action":"archive"}`)
	want = map[string]any{"status": "unknown", "app_key": "voice-6", "id": "boom", "error": "The app did not confirm this. Check it there before trying again.", "retry": true}
	if code != 502 || fmt.Sprint(out) != fmt.Sprint(want) || strings.Contains(raw, "private backend") {
		t.Fatal("unknown", code, raw)
	}

	// Malformed: nothing is asked of Core or of the app.
	before, tokens := sent(), f.tokens("voice", core.ScopeDecide)
	long := strings.Repeat("x", 201)
	for name, body := range map[string]string{
		"no json":            `{"request_id":`,
		"a short request id": `{"request_id":"short","app_key":"voice-6","id":"31","kind":"memo","action":"archive"}`,
		"a bad request id":   `{"request_id":"decide request 0008!","app_key":"voice-6","id":"31","kind":"memo","action":"archive"}`,
		"no id":              `{"request_id":"decide-request-0008","app_key":"voice-6","id":" ","kind":"memo","action":"archive"}`,
		"a long id":          `{"request_id":"decide-request-0008","app_key":"voice-6","id":"` + long + `","kind":"memo","action":"archive"}`,
		"a bad kind":         `{"request_id":"decide-request-0008","app_key":"voice-6","id":"31","kind":"bad kind","action":"archive"}`,
		"a bad action":       `{"request_id":"decide-request-0008","app_key":"voice-6","id":"31","kind":"memo","action":"archive it!"}`,
		"no action":          `{"request_id":"decide-request-0008","app_key":"voice-6","id":"31","kind":"memo"}`,
		"a long value":       `{"request_id":"decide-request-0008","app_key":"voice-6","id":"32","kind":"memo","action":"rate","value":"` + strings.Repeat("é", 2001) + `"}`,
		"an id as a number":  `{"request_id":"decide-request-0008","app_key":"voice-6","id":31,"kind":"memo","action":"archive"}`,
	} {
		code, out, _ := decideCall(t, f, f.ann, body)
		if code != 400 || out["status"] != "failed" || out["error"] == nil || out["error"] == "" {
			t.Error("accepted:", name, code, out)
		}
	}
	// As long as the contract allows is fine.
	if code, out, _ = decideCall(t, f, f.ann, `{"request_id":"decide-request-0009","app_key":"voice-6","id":"`+long[1:]+`","kind":"memo","action":"archive"}`); code != 502 || sent() != before+1 {
		t.Fatal("an id of 200 characters", code, out)
	}
	before, tokens = sent(), tokens+1
	// Anything but JSON is refused, as for a capture: a form on another site cannot decide for the person.
	for _, contentType := range []string{"text/plain", "application/x-www-form-urlencoded", ""} {
		code, out, _ := waitingCall(t, f, "POST", "/api/v1/waiting/decide", f.ann, contentType, `{"request_id":"decide-request-0010","app_key":"voice-6","id":"31","kind":"memo","action":"archive"}`)
		if code != 415 || out["status"] != "failed" || out["error"] == "" {
			t.Error("accepted as", contentType, code, out)
		}
	}
	// An app that is not among the person's apps: not Ann's, not Bob's.
	notListed := "This app is not on your list in Pocket Core."
	if code, out, _ = decideCall(t, f, f.ann, `{"request_id":"decide-request-0011","app_key":"garden-99","id":"31","kind":"memo","action":"archive"}`); code != 403 || fmt.Sprint(out) != fmt.Sprint(map[string]any{"status": "failed", "error": notListed}) {
		t.Fatal("an app Ann does not have", code, out)
	}
	if code, out, _ = decideCall(t, f, f.bob, `{"request_id":"decide-request-0012","app_key":"voice-6","id":"31","kind":"memo","action":"archive"}`); code != 403 || out["error"] != notListed {
		t.Fatal("Bob decided in an app outside his list", code, out)
	}
	if code, out, _ = decideCall(t, f, "", `{"request_id":"decide-request-0013","app_key":"voice-6","id":"31","kind":"memo","action":"archive"}`); code != 401 {
		t.Fatal("anonymous decision allowed", code, out)
	}
	// The decide link is off: refused with the reason, nothing sent.
	code, out, _ = decideCall(t, f, f.ann, `{"request_id":"decide-request-0014","app_key":"places-7","id":"v1","kind":"visit","action":"rate","value":"4"}`)
	if code != 403 || out["status"] != "failed" || !strings.Contains(fmt.Sprint(out["error"]), "Not allowed in Pocket Core yet") {
		t.Fatal("link off", code, out)
	}
	// An app that offers no deciding at all.
	if code, out, _ = decideCall(t, f, f.ann, `{"request_id":"decide-request-0015","app_key":"attic-8","id":"b1","kind":"box","action":"label"}`); code != 403 || out["status"] != "failed" || out["error"] == "" {
		t.Fatal("an app without actions", code, out)
	}
	if sent() != before || f.tokens("voice", core.ScopeDecide) != tokens || placesCalls.Load() != 0 || f.tokens("places", core.ScopeDecide) != 0 || atticCalls.Load() != 0 || f.tokens("attic", core.ScopeDecide) != 0 {
		t.Fatal("a refused decision reached Core or an app")
	}

	// Switched off while Hub still remembers the link as on: Core gives no
	// token, nothing reaches the app, and Hub forgets what it remembered.
	f.mu.Lock()
	f.links["voice "+core.ScopeDecide] = "off_person"
	f.mu.Unlock()
	code, out, _ = decideCall(t, f, f.ann, `{"request_id":"decide-request-0016","app_key":"voice-6","id":"31","kind":"memo","action":"archive"}`)
	if code != 403 || out["status"] != "failed" || !strings.Contains(fmt.Sprint(out["error"]), "You switched this off in Pocket Core") || sent() != before {
		t.Fatal("a link Core has just switched off", code, out)
	}
	_, listed, _ := waitingList(t, f, "", f.ann)
	if src := waitingOf(listed, "sources", "voice-6"); src == nil || src["can_decide"] != false || !strings.Contains(fmt.Sprint(src["decide_off"]), "You switched this off in Pocket Core") || actionWords(src["items"].([]any)[0].(map[string]any)) != "" {
		t.Fatal("the list still offers actions through a link that is off", src)
	}
	f.setLink("voice", core.ScopeDecide, "on")

	// No answer at all: unknown, and safe to send again.
	voice.Close()
	code, out, _ = decideCall(t, f, f.ann, `{"request_id":"decide-request-0017","app_key":"voice-6","id":"31","kind":"memo","action":"archive"}`)
	if code != 502 || out["status"] != "unknown" || out["retry"] != true || out["app_key"] != "voice-6" || out["id"] != "31" {
		t.Fatal("no answer", code, out)
	}
}

// A refusal that is not the app's own sentence is not passed on.
func TestDecideKeepsAnAppsOtherRefusalsToItself(t *testing.T) {
	f := dailySetup(t, nobodyElse(t))
	status := atomic.Int32{}
	f.add(t, "voice", map[string]any{"decide": true, "waiting": voiceList}, func(w http.ResponseWriter, r *http.Request) {
		if status.Load() == 400 {
			w.WriteHeader(400)
			return
		}
		writeJSON(w, int(status.Load()), map[string]any{"error": "private backend detail"})
	})
	body := `{"request_id":"decide-request-0101","app_key":"voice-6","id":"31","kind":"memo","action":"archive"}`
	for _, refused := range []int32{400, 403, 409} {
		status.Store(refused)
		code, out, raw := decideCall(t, f, f.ann, body)
		if code != 400 || out["status"] != "failed" || out["error"] != "The app did not accept this. Open it there to see why." || strings.Contains(raw, "private backend") {
			t.Error("the app answered", refused, "and Hub", code, raw)
		}
	}
	status.Store(503)
	if code, out, raw := decideCall(t, f, f.ann, body); code != 502 || out["status"] != "unknown" || out["retry"] != true || strings.Contains(raw, "private backend") {
		t.Error("an app that is down", code, raw)
	}
}

// Once the decision is on its way to the app it is finished, even when the
// caller has gone: half a decision would leave the list and the app apart.
func TestDecideIsFinishedWhenTheCallerLeaves(t *testing.T) {
	f := dailySetup(t, nobodyElse(t))
	reached, finished := make(chan struct{}), make(chan bool, 1)
	f.add(t, "voice", map[string]any{"decide": true, "waiting": voiceList}, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		close(reached)
		select {
		case <-r.Context().Done():
			finished <- false
		case <-time.After(400 * time.Millisecond):
			finished <- true
		}
		writeJSON(w, 200, map[string]any{"line": "Archived"})
	})
	ctx, leave := context.WithCancel(context.Background())
	defer leave()
	req, _ := http.NewRequestWithContext(ctx, "POST", f.hub.URL+"/api/v1/waiting/decide", strings.NewReader(`{"request_id":"decide-request-0201","app_key":"voice-6","id":"31","kind":"memo","action":"archive"}`))
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: f.ann})
	go func() {
		if res, err := http.DefaultClient.Do(req); err == nil {
			res.Body.Close()
		}
	}()
	select {
	case <-reached:
	case <-time.After(5 * time.Second):
		t.Fatal("the decision never reached the app")
	}
	leave()
	select {
	case done := <-finished:
		if !done {
			t.Fatal("the call to the app was dropped when the caller left")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the app never finished")
	}
}

// What Hub passes on of the kinds an app declares.
func TestWaitingKindsAreTidied(t *testing.T) {
	var many []core.WaitingAction
	for i := 0; i < maxWaitingActions+5; i++ {
		many = append(many, core.WaitingAction{Action: fmt.Sprintf("do%d", i)})
	}
	kinds := waitingKinds([]core.WaitingKind{
		{Kind: "memo", One: "  voice   memo ", Actions: []core.WaitingAction{
			{Action: "file-it", Style: "danger", Input: "date"}, {Action: "-", Style: "PRIMARY"}, {Action: strings.Repeat("a", 41)}, {Action: "note", Input: "text", Label: strings.Repeat("long ", 20)}, {Action: "pick", Input: "choice"}, {Action: ""},
		}},
		{Kind: "memo", One: "again"}, {Kind: ""}, {Kind: "two words"}, {Kind: "busy", Actions: many},
	})
	if len(kinds) != 2 || kinds[0].word != "memo" || kinds[0].one != "voice memo" || kinds[1].word != "busy" || len(kinds[1].actions) != maxWaitingActions {
		t.Fatalf("kinds %+v", kinds)
	}
	got := fmt.Sprintf("%+v", kinds[0].actions)
	if want := "[{Action:file-it Label:File it What: Style:danger Input:date} {Action:- Label:- What: Style: Input:} {Action:note Label:long long long long long long long long… What: Style: Input:text}]"; got != want {
		t.Errorf("actions\n got %s\nwant %s", got, want)
	}
	// An item of the only kind needs no word; with more kinds it does.
	if k := kindOf(kinds[:1], ""); k == nil || k.word != "memo" {
		t.Error("the only kind", k)
	}
	if kindOf(kinds, "") != nil || kindOf(kinds, "letter") != nil {
		t.Error("a kind was guessed")
	}
	// The item's own choice, in its order; one that fits nothing leaves nothing.
	if got := fmt.Sprint(len(actionsFor(&kinds[0], nil)), len(actionsFor(&kinds[0], []string{"note", "nope", "file-it", "note"})), len(actionsFor(&kinds[0], []string{"nope"})), len(actionsFor(nil, nil))); got != "3 2 0 0" {
		t.Error("actions for an item", got)
	}
	if first := actionsFor(&kinds[0], []string{"note", "file-it"}); first[0].Action != "note" {
		t.Error("the item's order", first)
	}
}
