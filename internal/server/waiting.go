package server

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	core "github.com/abjelosevic88/pocket-homelab-core/sdk"
)

// "Needs you": one list of what waits for the person in their apps, and one
// tap to settle an item (Core docs/capabilities.md, "Waiting and Decide").
//
// Any app that says things wait in it is read through a Core link, exactly as
// a widget is: Hub declares "every app" rules for pocket:waiting and
// pocket:decide, asks Core who offers them to this person, and calls the app
// with a link token that works only there, for that one route, for a few
// minutes (WaitingIn, DecideIn). The person's own Core token is never used.
//
// What an app answers is not taken at its word: lines are cut, addresses must
// be inside the app, and an action is passed on only when Hub can draw it.
const (
	// maxWaitingSources is how many apps one request asks, by name.
	maxWaitingSources = 40
	// The items of one app: 10 unless asked, never more than the contract's 50.
	defaultWaitingItems = 10
	maxWaitingItems     = 50
	// maxWaitingKinds and maxWaitingActions bound what one app can declare.
	maxWaitingKinds   = 40
	maxWaitingActions = 12
	// maxWaitingTotal keeps one app's count, and the sum, a number worth showing.
	maxWaitingTotal = 1_000_000
	// The contract's own limits for an item's id and for the value sent with a decision.
	maxWaitingID    = 200
	maxWaitingValue = 2000
)

// waitingListing is how an app is named in the list. Every field is always
// sent, empty when there is nothing to say.
type waitingListing struct {
	Key    string `json:"app_key"` // as in /daily: "<type>-<id>" of the launcher entry, else the slug
	Kind   string `json:"kind"`    // the app's slug in Core
	Name   string `json:"name"`
	Icon   string `json:"icon"`
	AppURL string `json:"app_url"` // set only when the app is not on the person's launcher list
	What   string `json:"what"`    // what waits there, from the manifest
}

// waitingApp is an app that says things wait in it, as it stands for one person.
type waitingApp struct {
	waitingListing
	public      string            // the app's address as Core has it; addresses the app sends must be inside it
	list        *core.WaitingList // what the app declared
	waitingLink linkStand
	decideLink  linkStand
}

type waitingAction struct {
	Action string `json:"action"`
	Label  string `json:"label"`
	What   string `json:"what"`
	Style  string `json:"style"` // "", "primary" or "danger"
	Input  string `json:"input"` // "", "rating", "date" or "text"
}

type waitingItem struct {
	ID       string          `json:"id"`
	Kind     string          `json:"kind"`
	KindName string          `json:"kind_name"`
	Title    string          `json:"title"`
	Detail   string          `json:"detail"`
	Text     string          `json:"text"`
	Since    string          `json:"since"`
	URL      string          `json:"url"`
	Actions  []waitingAction `json:"actions"`
}

type waitingSource struct {
	waitingListing
	State     string        `json:"state"` // "ready" or "unavailable"
	Message   string        `json:"message"`
	Total     int           `json:"total"`
	URL       string        `json:"url"`
	CanDecide bool          `json:"can_decide"`
	DecideOff string        `json:"decide_off"`
	Items     []waitingItem `json:"items"`
}

// waitingOff is an app that has a list Core does not let Hub read for this
// person; Off says which switch it is.
type waitingOff struct {
	waitingListing
	Off string `json:"off"`
}

// waitingKind is one kind of thing that waits, tidied.
type waitingKind struct {
	word, one string
	actions   []waitingAction
}

// waitingApps lists the apps that say things wait in them, with how the link
// to read the list and the link to decide stand for this person. An app whose
// link is off is kept only when a switch in Core is the reason; Hub itself is
// never one of them.
func (s *Server) waitingApps(ctx context.Context, p *principal) ([]waitingApp, error) {
	token, err := s.userCoreToken(ctx, p)
	if err != nil {
		return nil, err
	}
	// A fresh read of the person's list: it names the app as they know it.
	var services []coreService
	if _, err := s.coreGet(ctx, "/api/v1/me/services", token, &services); err != nil {
		return nil, err
	}
	out := []waitingApp{}
	at := map[string]int{} // slug → index in out
	for _, a := range s.capable(ctx, p.user.Email, core.ScopeWaiting) {
		if _, dup := at[a.App]; dup || !linkShown(a) || a.Waiting == nil || len(a.Waiting.Kinds) == 0 {
			continue
		}
		app := listedApp(a, services)
		at[a.App] = len(out)
		out = append(out, waitingApp{
			waitingListing: waitingListing{Key: app.Key, Kind: app.Kind, Name: app.Name, Icon: app.Icon, AppURL: app.AppURL, What: oneLine(a.Waiting.What, 200)},
			public:         app.public, list: a.Waiting, waitingLink: linkStand{on: a.On, state: a.State},
		})
	}
	for _, a := range s.capable(ctx, p.user.Email, core.ScopeDecide) {
		if i, ok := at[a.App]; ok {
			out[i].decideLink = linkStand{on: a.On, state: a.State}
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if a, b := strings.ToLower(out[i].Name), strings.ToLower(out[j].Name); a != b {
			return a < b
		}
		return out[i].Key < out[j].Key
	})
	return out, nil
}

// waitingKinds tidies the kinds an app declared: a usable word, and of its
// actions only the ones Hub can draw. An action whose word cannot be sent back
// or whose input Hub has no field for is dropped; a style Hub does not know is
// plain; an action without a label is called by its word.
func waitingKinds(declared []core.WaitingKind) []waitingKind {
	out := []waitingKind{}
	seen := map[string]bool{}
	for _, k := range declared {
		if !captureWord.MatchString(k.Kind) || seen[k.Kind] {
			continue
		}
		seen[k.Kind] = true
		kind := waitingKind{word: k.Kind, one: oneLine(k.One, 40)}
		words := map[string]bool{}
		for _, a := range k.Actions {
			if !captureWord.MatchString(a.Action) || words[a.Action] {
				continue
			}
			switch a.Input {
			case "", "rating", "date", "text":
			default:
				continue
			}
			words[a.Action] = true
			action := waitingAction{Action: a.Action, Label: oneLine(a.Label, 40), What: oneLine(a.What, 200), Input: a.Input}
			if a.Style == "primary" || a.Style == "danger" {
				action.Style = a.Style
			}
			if action.Label == "" {
				word := strings.TrimSpace(strings.NewReplacer("-", " ", "_", " ").Replace(a.Action))
				if word == "" {
					word = a.Action
				}
				action.Label = strings.ToUpper(word[:1]) + word[1:]
			}
			if kind.actions = append(kind.actions, action); len(kind.actions) == maxWaitingActions {
				break
			}
		}
		if out = append(out, kind); len(out) == maxWaitingKinds {
			break
		}
	}
	return out
}

// kindOf finds an item's kind; an item that names none is of the only kind
// when the app has one.
func kindOf(kinds []waitingKind, word string) *waitingKind {
	if word == "" && len(kinds) == 1 {
		return &kinds[0]
	}
	for i := range kinds {
		if kinds[i].word == word {
			return &kinds[i]
		}
	}
	return nil
}

// decidable reports whether any of the kinds takes an action.
func decidable(kinds []waitingKind) bool {
	for _, k := range kinds {
		if len(k.actions) > 0 {
			return true
		}
	}
	return false
}

// actionsFor are the actions that fit one item: the ones it names, in its
// order, or all of its kind's when it names none.
func actionsFor(kind *waitingKind, own []string) []waitingAction {
	out := []waitingAction{}
	if kind == nil {
		return out
	}
	if len(own) == 0 {
		return append(out, kind.actions...)
	}
	seen := map[string]bool{}
	for _, word := range own {
		for _, a := range kind.actions {
			if a.Action == word && !seen[word] {
				seen[word] = true
				out = append(out, a)
			}
		}
	}
	return out
}

func (s *Server) handleWaiting(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	limit := defaultWaitingItems
	if n, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && n > 0 {
		limit = min(n, maxWaitingItems)
	}
	p := principalFrom(r.Context())
	apps, err := s.waitingApps(r.Context(), p)
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, "Your apps could not be connected. Try refreshing or signing in again.")
		return
	}
	sources, asked, off := []waitingSource{}, []waitingApp{}, []waitingOff{}
	for _, app := range apps {
		switch {
		case !app.waitingLink.on:
			// Not asked: no token, no call. Listed with the reason.
			off = append(off, waitingOff{waitingListing: app.waitingListing, Off: linkOffSentence(app.waitingLink.state)})
		case len(sources) < maxWaitingSources:
			src := waitingSource{waitingListing: app.waitingListing, State: "ready", CanDecide: app.decideLink.on, Items: []waitingItem{}}
			// Until the app answers, what it declared says whether it has actions at all.
			if !src.CanDecide && decidable(waitingKinds(app.list.Kinds)) {
				src.DecideOff = linkOffSentence(app.decideLink.state)
			}
			sources, asked = append(sources, src), append(asked, app)
		}
	}
	var wg sync.WaitGroup
	for i := range sources {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
			defer cancel()
			if err := s.loadWaiting(ctx, &sources[i], asked[i], p.user.Email, limit); err != nil {
				sources[i].State = "unavailable"
				sources[i].Message = "This app couldn’t be refreshed. Open it or try again shortly."
				var refused *core.LinkError
				if errors.As(err, &refused) {
					// The link was on a moment ago and Core has just refused it.
					sources[i].Message = linkOffSentence(refused.Reason)
					s.forgetCapable(p.user.Email)
				}
				sources[i].Total, sources[i].URL, sources[i].Items = 0, "", []waitingItem{}
			}
		}(i)
	}
	wg.Wait()
	// First the apps where something waits, most first; then by name.
	sort.SliceStable(sources, func(i, j int) bool {
		if sources[i].Total != sources[j].Total {
			return sources[i].Total > sources[j].Total
		}
		if a, b := strings.ToLower(sources[i].Name), strings.ToLower(sources[j].Name); a != b {
			return a < b
		}
		return sources[i].Key < sources[j].Key
	})
	total := 0
	for _, src := range sources {
		total += src.Total
	}
	writeJSON(w, http.StatusOK, map[string]any{"total": total, "refreshed_at": time.Now().UTC().Format(time.RFC3339), "sources": sources, "off": off})
}

// loadWaiting reads what waits in one app for the person with a link token and
// keeps of the answer only what the list shows.
func (s *Server) loadWaiting(ctx context.Context, dst *waitingSource, app waitingApp, email string, limit int) error {
	data, err := s.core.WaitingIn(ctx, email, app.Kind, limit)
	if err != nil {
		return err
	}
	// The SDK answers the app's own front door when the list names no place; that is no place.
	if dst.URL = appLink(app.public, data.URL); strings.TrimRight(dst.URL, "/") == app.public {
		dst.URL = ""
	}
	// The app sends its kinds with every answer; one that does not is read by what it declared to Core.
	declared := data.Kinds
	if len(declared) == 0 {
		declared = app.list.Kinds
	}
	kinds := waitingKinds(declared)
	dst.DecideOff = ""
	if !dst.CanDecide && decidable(kinds) {
		dst.DecideOff = linkOffSentence(app.decideLink.state)
	}
	for _, it := range data.Items {
		id, title, word := strings.TrimSpace(it.ID), oneLine(it.Title, 200), strings.TrimSpace(it.Kind)
		if id == "" || utf8.RuneCountInString(id) > maxWaitingID || title == "" {
			continue
		}
		kind := kindOf(kinds, word)
		if kind == nil && word != "" && !captureWord.MatchString(word) {
			continue
		}
		item := waitingItem{ID: id, Kind: word, Title: title, Detail: oneLine(it.Detail, 200), Text: strings.TrimSpace(it.Text), URL: appLink(app.public, it.URL), Actions: []waitingAction{}}
		if kind != nil {
			item.Kind, item.KindName = kind.word, kind.one
		}
		if r := []rune(item.Text); len(r) > 2000 {
			item.Text = strings.TrimSpace(string(r[:1999])) + "…"
		}
		if since, err := time.Parse(time.RFC3339, strings.TrimSpace(it.Since)); err == nil {
			item.Since = since.UTC().Format(time.RFC3339)
		}
		if dst.CanDecide {
			item.Actions = actionsFor(kind, it.Actions)
		}
		if dst.Items = append(dst.Items, item); len(dst.Items) == limit {
			break
		}
	}
	dst.Total = min(max(data.Total, len(dst.Items)), maxWaitingTotal)
	return nil
}

type decideInput struct {
	RequestID string `json:"request_id"`
	AppKey    string `json:"app_key"`
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Action    string `json:"action"`
	Value     string `json:"value"`
}

// decideFailed answers a decision that was not made, with the reason in a sentence.
func decideFailed(w http.ResponseWriter, status int, sentence string) {
	writeJSON(w, status, map[string]any{"status": "failed", "error": sentence})
}

func (s *Server) handleDecide(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if strings.Split(r.Header.Get("Content-Type"), ";")[0] != "application/json" {
		decideFailed(w, http.StatusUnsupportedMediaType, "Send JSON to decide an item.")
		return
	}
	var in decideInput
	if err := decode(r, &in); err != nil {
		decideFailed(w, http.StatusBadRequest, "Invalid decision.")
		return
	}
	in.ID, in.Kind, in.Action, in.Value = strings.TrimSpace(in.ID), strings.TrimSpace(in.Kind), strings.TrimSpace(in.Action), strings.TrimSpace(in.Value)
	switch {
	case !captureKey.MatchString(in.RequestID):
		decideFailed(w, http.StatusBadRequest, "This could not be sent. Refresh the list and try again.")
		return
	case in.ID == "" || utf8.RuneCountInString(in.ID) > maxWaitingID || (in.Kind != "" && !captureWord.MatchString(in.Kind)):
		decideFailed(w, http.StatusBadRequest, "That is not on your list. Refresh it and try again.")
		return
	case !captureWord.MatchString(in.Action):
		decideFailed(w, http.StatusBadRequest, "Choose one of the things the app offers.")
		return
	case utf8.RuneCountInString(in.Value) > maxWaitingValue:
		decideFailed(w, http.StatusBadRequest, "Use up to 2,000 characters.")
		return
	}
	p := principalFrom(r.Context())
	apps, err := s.waitingApps(r.Context(), p)
	if err != nil {
		decideFailed(w, http.StatusServiceUnavailable, "Your apps could not be connected. Nothing was sent.")
		return
	}
	var target *waitingApp
	for i := range apps {
		if apps[i].Key == in.AppKey {
			target = &apps[i]
			break
		}
	}
	if target == nil {
		decideFailed(w, http.StatusForbidden, linkOffSentence("not_in_audience"))
		return
	}
	if !target.decideLink.on {
		// Not asked: no token, no call.
		decideFailed(w, http.StatusForbidden, linkOffSentence(target.decideLink.state))
		return
	}
	// Finish the call even if the client disconnects after sending. Hub keeps no
	// record of decisions: the app answers the same for the same request id, so
	// one that got no answer can be sent again.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 12*time.Second)
	defer cancel()
	done, err := s.core.DecideIn(ctx, p.user.Email, target.Kind, core.DecideInput{RequestID: in.RequestID, ID: in.ID, Kind: in.Kind, Action: in.Action, Value: in.Value})
	var off *core.LinkError
	var refused *core.CapabilityError
	switch {
	case errors.As(err, &off):
		// The link was on a moment ago and Core gave no token: nothing reached the app.
		s.forgetCapable(p.user.Email)
		decideFailed(w, http.StatusForbidden, linkOffSentence(off.Reason))
	case errors.As(err, &refused) && refused.Status == http.StatusNotFound:
		// Decided elsewhere or deleted: it no longer waits.
		writeJSON(w, http.StatusNotFound, map[string]any{"status": "gone", "app_key": target.Key, "id": in.ID, "error": "This was already taken care of."})
	case errors.As(err, &refused) && refused.Status >= 400 && refused.Status < 500:
		// The app refused and did nothing. A 400 is the app telling the person
		// what to fix, in its own words.
		sentence := "The app did not accept this. Open it there to see why."
		if own := oneLine(refused.Message, 300); refused.Status == http.StatusBadRequest && own != "" && own != http.StatusText(http.StatusBadRequest) {
			sentence = own
		}
		decideFailed(w, http.StatusBadRequest, sentence)
	case err != nil || done == nil:
		writeJSON(w, http.StatusBadGateway, map[string]any{"status": "unknown", "app_key": target.Key, "id": in.ID, "error": "The app did not confirm this. Check it there before trying again.", "retry": true})
	default:
		writeJSON(w, http.StatusOK, map[string]any{"status": "done", "app_key": target.Key, "id": in.ID, "line": oneLine(done.Line, 200), "waiting": done.Waiting, "url": appLink(target.public, done.URL)})
	}
}
