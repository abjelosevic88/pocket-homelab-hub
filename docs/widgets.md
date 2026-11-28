# Personal home widgets

Open Home → **Add widgets** to browse 19 built-in kinds, plus one entry for every app on your list that has a summary to show. Choose a size in the live preview, then add. Widgets with personal content open their editor immediately. **Edit home** exposes drag handles, size selectors, customization and removal. Handles work with mouse and touch; arrow keys move one position, Home/End move first/last, and explicit earlier/later buttons provide an alternative. Grid order follows reading order across desktop, tablet and phone layouts.

Each account can have up to 24 widgets, including multiple copies of a kind. A clock for home and another for family abroad, for example, have independent titles and time zones. Home options can hide the spaces or app grid; the library and search remain available. Removing all widgets deliberately leaves an empty board. Restore starter widgets is reversible with the current session’s undo action. Undo restores the immediately preceding widget layout and contents. Making a subsequent widget edit clears that undo to protect newer changes.

| Widget | Source and behavior |
| --- | --- |
| Tasks today | Live personal Tasks due counts and next tasks from Tasks' own widget; app time zone. |
| Habit progress | Personal scheduled habits and check-ins from Habits' own widget, for Habits' today. |
| Meal plan | Personal Kitchen plan for the browser’s local date. |
| Recent notes | Recent personal Notes titles from Notes' own widget; full note content is not read. |
| *An app's own widget* (kind `app`) | Any Pocket app that offers a widget, read through its Core link (the *Show a summary* rule in Pocket Core → Links → Pocket Hub). Listed in the gallery under the title and icon of the app; when its link is off for the person the entry and the widget say which switch in Pocket Core it is; shows the app's line, up to two numbers and its first rows. A row opens that item in the workspace; ↗ opens the app. The widget remembers the app by its key and finds it again by type when the app was set up anew. |
| Clock | Device time; analog/digital; optional IANA time zone; follows the 24-hour preference. |
| Calendar | Local month calendar with previous/next/today navigation. No appointments integration. |
| Focus | Existing account-scoped browser timer; start, pause and resume from Home or open the focus room. |
| Favorites | Current dock preferences, resolved against apps available to the account. |
| Recently opened | Account-scoped history in this browser; unavailable apps are excluded. |
| Activity | Existing authorized activity endpoint. No additional permissions or service polling. |
| Space | A built-in or custom space, resolved against currently visible apps. |
| App shortcut | A selected available app; opens in the persistent workspace. Removed access yields an unavailable state. |
| Quick note | Up to 500 characters saved in this account’s Hub preferences. |
| Checklist | Up to 12 items, 100 characters each; inline additions and checkboxes, full list editing in Customize. Independent of Pocket Tasks. |
| Countdown | Calendar days to a personal date, using the device’s local date; handles past dates and daylight saving changes. |
| Photo frame | Direct HTTPS image URL loaded by the browser without a referrer. Failed images offer a change action. Local upload and photo-library integration are not included. |
| App health | Latest provided checks for this account’s available apps; unchecked apps remain separately labeled. |
| Your Box | Live Box name, available app count, Core uptime and version when provided. |
| Something to do | Local intent suggestions based on available apps, opening a matching app inside the workspace. |

Widget definitions, sizes and configuration types live in `web/src/lib/widgets.ts`; rendering, gallery, editor and board live in `web/src/components/widgets/`. Styling is in `web/src/widgets.css`. Add a definition, renderer and any configuration fields to introduce another kind. Unknown kinds are ignored; malformed configuration is normalized before rendering. A missing saved board receives starter widgets; an empty saved array stays empty.

Layout and contents use the existing per-person `/api/v1/prefs` endpoint (`home_widgets`, `home_show_spaces`, `home_show_apps`). The preference payload limit is 256 KiB to accommodate full checklists in multibyte scripts. No migration or shared customer-content table is introduced. Saving is debounced and serialized; failures preserve pending edits and expose retry, refresh cannot overwrite pending edits, and sign-out waits for successful saving. A browser departure with pending changes prompts before leaving where supported. Like other preferences, concurrent edits from separate devices are last-write-wins; this is not collaborative document editing.

Widget layout syncs through the account; recent apps and the focus timer remain browser-local. Activity uses the home screen’s shared refresh; widgets do not independently poll services. The four connected widgets and every app's own widget use the shared Today refresh, which asks first for the apps whose widget is on Home; remaining app widgets derive data from the current launcher. See [Today and capture](daily-and-capture.md). The shared clock updates every 15 seconds. No weather, appointment or storage figures are fabricated. Task, Habits and Notes figures come from each app's own widget, read through its Core link; Kitchen's meal plan from its own API. A further app needs no change here: it declares `widget` in its manifest and serves `GET /api/v1/pocket/widget` (Core `docs/capabilities.md`); Hub reaches it through a Core link, never with the person's own token.

## Live events

When something happens in one of the person's apps, Pocket Core's event reaches their open Hub pages within a second (`GET /api/v1/live`, see the [README](../README.md#live-badges-instead-of-waiting-for-the-next-refresh) for who gets what). For an event from app X:

- X's widget is asked again: events within 1.5 s are gathered into one `GET /api/v1/daily?only=X,Y`, and the answer replaces just those widgets. A hidden page waits; the full refresh runs when it is shown again.
- X's icon in the sidebar and its tab get a dot, until the person opens X. Nothing is badged while X is the app in front. The dot does not move or pulse.
- An open activity feed (the page or the widget) gets the line at the top. `event: resync` (the page may have missed events) reloads it and Today once.

Without a live stream nothing changes: widgets, the launcher and the feed keep their usual refresh.

### Apps open in a tab

Hub talks to the app in each tab with `postMessage`, only on the app's own origin:

```js
// Hub → app: one of the person's events, from this app only (no payload: ask your own API)
{ type: 'pocket-hub:event', event: { id: 41, topic: 'tasks.created', subject: 'task:7', created_at: '…' } }

// app → Hub: the app's own count on its icon and tab (0 clears it). Accepted only from
// that tab's frame and the app's origin; anything else is ignored.
window.parent.postMessage({ type: 'pocket-app:report', count: 3 }, hubOrigin)
```

A count the app sets stays until the app changes it; the dot from an event goes when the person opens the app.

These are the web Hub's half of `window.pocketApp`, which Pocket Core's shared `/pocket-ask.js` gives every app (Core `docs/ask.md`). That script talks to the native Hub through `window.pocketHub`. For the web Hub it needs two backwards-compatible additions there, with no change in Hub:

- `pocketApp.report({ count })`: when there is no `window.pocketHub` and the page is in a frame, also post `{ type: 'pocket-app:report', count }` to `window.parent`.
- `pocketApp.onEvent(fn)` → `unsubscribe`: call `fn(event)` for each `pocket-hub:event` message from `window.parent`. Treat it as "refresh now", never as data: read the change from your own API.

