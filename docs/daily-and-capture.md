# Today and quick capture

Today brings together what the signed-in person's apps have for them. It is available in the main navigation and from Home (which shows the first six cards). The gallery also offers **Tasks today**, **Habit progress**, **Meal plan** and **Recent notes** widgets, and one widget for every other app that has a summary. Existing home layouts are preserved; people choose what to add.

- Tasks (its own widget, through its link): today, overdue and finished-today counts (`Today`, `Overdue`, `Finished today`), plus what is due and next. Dates follow the person's Tasks time zone.
- Habits (its own widget, through its link): today's habits, the ones still to do first, and done/total (`Done`, `Scheduled`, which the habit ring reads by name). Dates follow Habits' own today.
- Kitchen (hand-written adapter): today's planned meals, using the browser's local date.
- Notes (its own widget, through its link): recently changed notes, pinned ones first, without full note contents.

## Any app that says so

Hub does not keep a list of the apps it can show or capture into. An app declares it in the manifest it registers with Pocket Core (Core `docs/capabilities.md`). Hub asks Core who offers what to the signed-in person (`GET /api/v1/links/status?user=&scope=`, remembered for 45 seconds per person) and reaches each app through a Core link (see *Identity and destination boundaries*):

- `widget: {title, what}`: the app is a source of `/daily`. Hub asks `GET {app}/api/v1/pocket/widget` with a link token for `pocket:widget` and passes on the line, up to four numbers, up to eight rows and the place the widget is about. The card and the widget carry the title the app gave.
- `capture: {kinds: [{kind, label, what, fields}]}`: every kind is a destination. Hub posts `{request_id, kind, title, text, due, date}` to `{app}/api/v1/pocket/capture` with a link token for `pocket:capture` and expects `201 {id, title, url}`. Only the fields the kind lists (`title`, `due`, `date`) are sent besides the text.
- `category` (read from the registry, `GET /api/v1/apps`): the shelf the app sits on in Home and Apps. Hub has eight shelves (Everyday, Money, Photos & media, Files & work, Life & places, Tools, Downloads, Your box) and takes the app's word when it names one of them or is a common word for one, in any case: home, family, health, life, travel, places → Life & places; work, documents, files → Files & work; media, photos, music, video, books, reading → Photos & media; finance → Money; system, box → Your box; utilities → Tools. Any other word leaves the app where Hub's own table (`web/src/lib/categories.ts`) puts it.

What `/daily` answers for such an app, next to the fields it always had:

```jsonc
{ "sources": [ { "app_key": "garden-12", "kind": "garden", "name": "Pocket Garden", "icon": "https://…/favicon.svg",
                 "title": "Garden today", "what": "What needs water and what is ready to pick",   // from the manifest
                 "state": "ready", "line": "2 beds need water", "url": "https://…/today",
                 "figures": [ { "label": "Beds", "value": "3" }, { "label": "Watered", "value": "1 of 3" } ],  // every number, as worded
                 "metrics": [ { "label": "Beds", "value": 3 } ],                                               // the whole numbers only
                 "items": [ { "id": 7, "ref": "7", "title": "Tomatoes", "detail": "water today", "url": "https://…/bed/7" } ] } ],
  "more": [ { "app_key": "shed-14", "kind": "shed", "name": "Pocket Shed", "title": "Shed" },                  // has a widget, not asked this time
            { "app_key": "barn-15", "kind": "barn", "name": "Pocket Barn", "title": "Barn",
              "off": "You switched this off in Pocket Core. You can switch it back on there, in Settings under Apps acting for me." } ],  // link off: not asked, and why
  "destinations": [ { "app_key": "garden-12", "kind": "garden", "name": "Pocket Garden",
                      "capture_kind": "sowing", "label": "Sowing", "what": "A new row in your sowing diary", "fields": ["title", "date"] } ] }
```

- Older clients keep working: `kind` is still the app's type, `metrics[].value` and `items[].id` are still numbers. A number the app worded ("1 of 3") is only in `figures`; an id that is not a whole number is in `ref`, and `id` is then a negative position.
- An app whose link is off for the person is not asked: no token, no call. It is listed in `more` with `off`, a sentence that says which switch in Pocket Core it is (the person's own, or the box-wide one), so its widget in the gallery and on Home explains why it is empty. Quick capture leaves such an app out. An app the person may not use at all is not mentioned.
- An app that is linked for the person but not on their launcher list still works. Its `app_key` is then its slug and it carries `app_url`; Hub opens it in a new browser tab.
- Addresses the app sends (`url`) are made absolute and kept only when they are inside that app; a row with an address opens it in the app's workspace tab, through the app's sign-in start when its tile has one (`…/auth/oidc/start?next=/bed/7`), so the item opens with the person signed in.
- One request asks at most 24 apps, in parallel, eight seconds each: the apps named in `want` (the widgets on the person's Home) first, then Tasks, Habits, Kitchen and Notes, then the rest by name. Apps beyond that are listed in `more` and are asked once their widget is on Home. One app failing never fails the others.
- A capture answers `{status: "saved", app_key, kind, id, item_id, title, url}`; `id` stays a number (0 when the app's id is not one) and `item_id` is the app's own id. When the app answers 400, its sentence is passed on as `{status: "failed", error}` with status 400, so the person reads what to fix. When Core refuses the token (the link was switched off a moment ago), nothing is sent and the receipt says which switch it is.
- In the capture window the task, the note and the journal moment come first; everything else is under **More**, grouped by app.

Tasks, Habits and Notes offer both and are reached only through their links, like any other app: with a link off their widget says why and quick capture leaves them out, and an older version that answers 404 reads as unavailable. Two apps offer neither yet and keep a hand-written adapter (below): Kitchen's meal plan as its widget, and a journal moment in Day as quick capture. An adapter is used only while its app offers nothing of the kind through Core; once it does, the link takes over for good. Tasks, Habits, Kitchen, Notes and Day still come first on Today, in that order, and are asked before other apps.

Summaries refresh once a minute while the window is visible and on returning to it; Refresh today requests another read. Each source has its own unavailable state, rather than silently turning failure into zero counts. No personal summary is cached on the Hub server. The browser holds only the current signed-in session's summary. Cards and widgets open the corresponding app inside the persistent workspace, at the row's own address when the app sent one; they do not complete tasks or check in habits inline.

**Capture** is available in the top bar from Home, Today or an open app, and with Ctrl/Command+Shift+K when Hub has keyboard focus. Embedded apps receive their own keystrokes, so the top-bar control remains the reliable action while working inside a frame. Customers can create:

- A task in Pocket Tasks, with a title, optional details and an optional due date. The app chooses its normal destination list.
- A note in Pocket Notes, with a title and body.
- A journal moment in Pocket Day, with text and a date (today unless the person picks another).

A date is sent only when the person picks one. Left empty, the app decides: Pocket Calendar puts "Dentist 3pm" typed in the evening on tomorrow, not in the past, and Pocket Habits adds a journal line to its own today.

Anything else an app declares it keeps is offered under **More**, with the app's own label and only the fields that kind takes.

The customer chooses the type and sees the destination before saving. This is a text capture flow; attachments, dictated audio and link classification are not included. Closing capture or changing pages within Hub preserves an unfinished draft in memory. It is cleared on reload/sign-out. Browser departure prompts while a draft is unfinished where supported. No draft text is placed into local storage or Hub's database. A successful capture creates an ordinary record owned by the person in the chosen app; when the app sends its address, **Open it** goes straight there.

## What waits for you

Most apps collect things only the person can settle: a voice memo nobody sorted, a visit without a rating, something that ran out. An app says so in its manifest (`waiting: {what, kinds: [{kind, one, many, actions}]}`, Core `docs/capabilities.md`, "Waiting and Decide"), and Hub gathers all of it into one list, where one tap settles one item. The two routes below are what the Pocket Homelab app's "Needs you" list reads; Hub's own page for it comes later.

Hub reaches these apps the same way as for a widget: through a Core link, with a token that works only in that app, for that one thing, for a few minutes. Two more rules in Hub's manifest ask for it in every app that offers it: `pocket:waiting` (read the list) and `pocket:decide` (do one of the app's own actions to one item). The person's own Core token is never used for either.

### `GET /api/v1/waiting[?limit=N]`

`limit` is how many items to take from each app: 10 unless asked, 50 at most. Every app that has a list and whose link is on for the person is asked at the same time, eight seconds each. One app failing never fails the answer.

```jsonc
{ "total": 30,                                  // what waits in all the apps that answered
  "refreshed_at": "2026-12-10T20:00:00Z",
  "sources": [ { "app_key": "voice-12", "kind": "voice", "name": "Pocket Voice", "icon": "https://…/favicon.svg", "app_url": "",
                 "what": "Voice memos you have not sorted yet",          // from the manifest
                 "state": "ready", "message": "",                        // or "unavailable" and a sentence
                 "total": 27,                                            // the app's whole pile
                 "url": "https://…/inbox",                               // where they wait in the app, "" when that is only its front door
                 "can_decide": true, "decide_off": "",                   // may Hub act here for the person; if not, which switch it is
                 "items": [ { "id": "31", "kind": "memo", "kind_name": "voice memo", "title": "Call the plumber about the boiler",
                              "detail": "2 min, Tuesday", "text": "…up to 2,000 characters, line breaks kept…",
                              "since": "2026-12-08T17:02:00Z", "url": "https://…/memo/31",
                              "actions": [ { "action": "archive", "label": "Archive", "what": "Keeps the memo and takes it out of the inbox", "style": "primary", "input": "" } ] } ] } ],
  "off": [ { "app_key": "tasks-3", "kind": "tasks", "name": "Pocket Tasks", "icon": "…", "app_url": "", "what": "…",
             "off": "Not allowed in Pocket Core yet. The person who looks after your box can switch it on there, under Links." } ] }
```

- `sources` are the apps whose link is on: first the ones where something waits, most first, then by name. An app that did not answer is there too, as `"state": "unavailable"` with a sentence and no items; it does not count in `total`.
- `off` are the apps that have a list Hub may not read for this person because of a switch in Pocket Core (the person's own or the box-wide one). They are not asked: no token, no call. An app the person may not use at all is not mentioned, and Hub is never its own source.
- Every field is always there and no list is ever `null`; a field with nothing to say is `""`, `0`, `false` or `[]`.
- `actions` are what can be done about that one item: the ones the item names, in its order, or all of its kind's when it names none. They are empty when the link to decide is off for the person (`can_decide: false`; `decide_off` then says which switch it is, when the app has actions at all).
- An action's `input` says it needs one value with it: `rating` (1 to 5), `date` (`YYYY-MM-DD`) or `text` (a line). `style` is `primary` for the usual choice and `danger` for one that deletes.
- The app is not taken at its word. Titles and details are one line each and cut (200 characters), `text` is cut at 2,000, `since` is kept only when it is a real time and is sent in UTC. Addresses are made absolute and kept only inside that app. An action is passed on only when its word can be sent back (letters, digits, `_` and `-`, up to 40) and its input is one Hub knows; a style Hub does not know becomes plain, and an action without a label is called by its word ("tag_later" reads "Tag later"). An item without an id or a title is dropped; an item of a kind the app did not declare is shown without actions.
- The descriptions of the actions come with each app's answer (`kinds`, which the SDK's handler adds); an app that leaves them out is read by what it declared to Core.
- One request asks at most 40 apps, the first by name.
- `app_key`, `kind`, `name`, `icon` and `app_url` mean what they mean in `/daily`.
- `503` with `{"error": "Your apps could not be connected. Try refreshing or signing in again."}` when the person's apps cannot be listed, as for `/daily`.

### `POST /api/v1/waiting/decide`

```jsonc
{ "request_id": "…16 to 80 of A-Z a-z 0-9 _ -…", "app_key": "voice-12", "id": "31", "kind": "memo", "action": "archive", "value": "" }
```

`id`, `kind` and `action` are sent back as the list gave them, `value` is what the action's `input` asked for, and `request_id` is new for every tap. The body must be `application/json`.

| Status | Body | When |
|---|---|---|
| 200 | `{"status": "done", "app_key": "voice-12", "id": "31", "line": "Archived", "waiting": false, "url": "https://…"}` | The app did it. `waiting: true` means the item is still on the list (it was only changed); `url` opens what it is now, `""` when the app named no place inside itself. |
| 404 | `{"status": "gone", "app_key": "voice-12", "id": "31", "error": "This was already taken care of."}` | The app says it no longer waits: decided elsewhere, or deleted. Take it off the list. |
| 400 | `{"status": "failed", "error": "…"}` | The app answered 400 with a sentence for the person, passed on word for word ("the archive is full"); or the app refused in another way (then the sentence is Hub's); or the request is malformed: a bad request id, no id or one over 200 characters, a kind or an action that is no word, a value over 2,000 characters. |
| 403 | `{"status": "failed", "error": "…"}` | The app is not among the person's apps, or Core does not let Hub decide there for the person. The sentence says which switch it is. Nothing was sent. |
| 415 | `{"status": "failed", "error": "Send JSON to decide an item."}` | The body is not `application/json`. |
| 502 | `{"status": "unknown", "app_key": "voice-12", "id": "31", "error": "The app did not confirm this. Check it there before trying again.", "retry": true}` | No answer, an error in the app, or 12 seconds without one. |
| 503 | `{"status": "failed", "error": "Your apps could not be connected. Nothing was sent."}` | The person's apps cannot be listed. |

- Hub keeps no record of decisions. The app answers the same for the same `request_id` and never acts twice, so after a 502 the same request may be sent again with the same id.
- Once the decision is on its way to the app, Hub finishes the call even if the caller has gone.
- A decision is one of the app's own actions on one of the person's own waiting items, checked by the app itself (the SDK's handler checks the kind, the action and the value before the app sees them). Hub only checks the shape and that the link is on.
- Only JSON is accepted, as for a capture, so a form on another website cannot decide for a person who is signed in.

## Identity and destination boundaries

`GET /api/v1/daily?date=YYYY-MM-DD`, `POST /api/v1/capture`, `GET /api/v1/waiting` and `POST /api/v1/waiting/decide` require normal Hub authentication and a person who is signed in through Pocket Core. Hub reaches apps in two ways and never mixes them.

**Through a Core link (any app that offers a widget, quick capture or a list of what waits).** Hub's manifest carries four rules, "this scope in every app that offers it": `pocket:widget`, `pocket:capture`, `pocket:waiting` and `pocket:decide`. An admin switches each rule on once in Pocket Core → Links → Pocket Hub; Core then keeps a link per app, new apps included. Each link has its own switch for the box (same page) and for each person (Pocket Core → Settings → Apps acting for me). For every read, every capture and every decision Hub asks Core for a fresh link token for the person's Core email: it works only in that app, only for that scope (one route, one method), for five minutes, and Core refuses it the moment a switch is off. Core names the app's address with the token. Hub never keeps a token. The app records "hub" as the acting app itself.

**With the person's own Core token (Kitchen and Day only).** The two hand-written adapters act as a first-party client with the person's own token, as the companion app does. That token works as the person in every app, so it goes nowhere else: never to a capability route (`/api/v1/pocket/*`), never to another app. Before each use Hub fetches the person's Core service audience and the registered app list; the service must be marked Pocket and its public base URL must exactly match the registered app. Only HTTPS destinations are supported, except loopback HTTP for local development. URLs containing userinfo, a query or a fragment are rejected. Redirects are never followed with the person's token.

Hub does **not** substitute an owner credential or its registration token for personal app reads/writes. There is no caller-supplied URL or generic proxy route. App errors are summarized without returning backend diagnostics or unrelated fields; the one exception is the sentence an app sends with a 400 on capture, which is meant for the person.

The routes are fixed: the three capability routes (`/api/v1/pocket/widget`, `/api/v1/pocket/capture`, and `/api/v1/pocket/waiting` to read the list and to decide) through links, and the two hand-written adapters: Kitchen `/plan` and Day POST `/moments`. No further adapter is needed for a new app: it offers the capability.

Without Pocket Core nothing is read. With an older Core that does not know the rules, or while the rules are off, only Kitchen and Day are reached; Tasks, Habits and Notes need their two rules switched on, and the list of what waits its own two (Pocket Core → Links → Pocket Hub).

## Reliable capture

A capture includes a unique request ID, destination, kind and content. `capture_requests` stores a per-user request ID, content digest, status and minimal receipt. It does not store task/note/journal text. Reserving the ID is atomic. Retries with the same ID and body replay the receipt; changed content with that ID is rejected. Audience is checked again even when replaying a receipt.

Once an outbound write starts, Hub gives it a bounded chance to finish and record the receipt even if the browser disconnects. When the answer never comes back (a timeout, a 5xx, a server interruption):

- **Through a Core link** the capture is sent again with the same request ID on the next attempt: the contract says the app answers the same for the same ID and adds nothing (Notes, Tasks and Money keep a receipt per ID with the SDK's `NewOperation` / `Replay` / `Save`). The receipt says `"status": "unknown", "retry": true`. A row still pending counts as on its way for a minute (`attempt_at`); later it is taken again. One request takes it at a time.
- **Day's journal moment** (Day's own route, no request ID) is never sent a second time. The UI offers **Check saved status** with the same ID and **Check app**.

Explicit 4xx refusals can be retried as a new attempt; Hub does not retry those automatically.

## Offline

On a phone without a connection Hub keeps working with what it last had:

- **Waiting to send.** A capture made offline (or one whose answer did not come back and may be sent again) is kept on the device, encrypted, and shown as "Waiting to send". It is sent on its own when the connection comes back, when Hub opens and every little while, always with its request ID, so it is never kept twice. One the app refuses says why and can be removed. This is any app's quick capture (a Money expense, a task, a note, a shopping item), nothing app-specific.
- **Last copy.** The home screen, Today, the apps list and the passes are kept from the last time they loaded. Opened offline, Hub shows them marked "Offline · last updated HH:MM".
- **Passes.** Tickets and boarding passes coming up (the next 30 days and pinned ones) with their barcodes, from Pocket Wallet through its `wallet:passes` link (`GET /api/v1/passes`; the widget link never carries a barcode). Hub declares the link to Wallet (`passApps`; Email's `mail:passes` means something else); it starts off until the admin switches it on in Pocket Core → Links → Pocket Hub.
- **Encrypted at rest.** The copy and the waiting captures live in IndexedDB (`pocket-hub-offline`), encrypted with AES-GCM under a key made in the browser that cannot be read out (non-extractable). Signing out (after trying to send what is waiting) throws away the key and everything; another person signing in on the same browser does too. A session that simply ended drops the copy but keeps waiting captures for when the same person signs in again.
- **The app itself.** A service worker (`/sw.js`, built from `web/sw.template.js`) keeps the built files so `hub.bjelke.org` opens offline. Pages are asked from the network first (the kept page only when there is none, or after 4 seconds), `index.html` and `sw.js` are served `no-cache`, and each deploy is a new worker that takes over at once and drops the old files, so a new version is never stuck behind an old one. `/api/` never goes through the worker.

Receipts remain in SQLite across restarts and are deleted with their owning user. There is no user-facing receipt history yet. Normal Box backups include the additional table.

## Validation

Go tests cover apps Hub has no code for (widget mapping, capture body, receipt, the app's own refusal, unknown kinds), that capability routes only ever see a link token and never the person's own, links that are off (not asked, reason given), a link switched off between two refreshes, an app outside the launcher list, Tasks, Habits and Notes reached only through their links (never their old routes, with the link off or on an older version), Kitchen's adapter until Kitchen offers a widget, Day's journal moment with and without a date, the bound on apps asked per request, user-token forwarding, separate account summaries, fresh audience revocation, exact registered destinations, rejected redirects, partial and malformed source responses, capture validation and durable receipts, simultaneous duplicate submissions, changed-body conflicts, uncertain outcomes (sent again with the same ID through a link, never for Day's moment) and passes through their own link. For what waits (`waiting_test.go`): apps read only with a link token, an app whose list is off (not asked, reason given), an app whose decide link is off (rows without actions, reason given), one app failing, a link switched off between two reads, what is dropped or tidied of an app's answer (actions, addresses, kinds, dates), each item's own actions in its order, totals and order, the bound on apps asked, and every answer of a decision: done, gone, the app's own refusal, links that are off, an app outside the person's list, malformed requests, anything but JSON, an app that fails or does not answer, and a caller who leaves before the app answered. Browser tests cover Today, capture inside an open app, draft retention, task/note/journal destinations, a date sent only when picked (a journal moment keeps today), unavailable connections, retry identity, connected widgets, an unknown app's card, widget and capture kinds, a widget whose link is off, an app outside the launcher list, shelves from the app's category, mobile layout, existing workspace/widget behavior, and offline (tests/offline.spec.ts): captures waiting and sent once under one request ID, a refusal while waiting, a Money expense through More, the encrypted last copy and its time, sign-out and a new person wiping it, passes with their barcode, and the service worker opening Hub with no network at all. Customer data is not used for synthetic write tests.
