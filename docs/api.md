# Frames API (v2)

Three parties: the **iOS app**, the **server** (`frames.nathancoleman.dev`, Go + SQLite) and the
**frames**. Frames only ever connect out to the server; the app talks to a frame directly only
during Wi-Fi setup, over the frame's hotspot.

All bodies are JSON unless noted. Errors are `{"error": "message"}` with a 4xx/5xx status.
Times are RFC 3339 UTC strings. IDs are opaque strings.

## 1. App ⇄ server

`Authorization: Bearer <session token>` on everything except `POST /api/auth/apple`.

### Auth and devices

| Method | Path | Body | Returns |
| --- | --- | --- | --- |
| POST | `/api/auth/apple` | `{identityToken, name?}` (from Sign in with Apple; `name` only on first sign-in) | `200 {token, user, household}`; `403` account not allowed |
| GET | `/api/me` | | `{user, household, notify: {touched, moved, offline}}` |
| PATCH | `/api/me` | `{notify: {touched?, moved?, offline?}}` | same as `GET /api/me` |
| POST | `/api/auth/signout` | | `204`, ends this session |
| POST | `/api/devices` | `{apnsToken, environment: "sandbox"\|"production"}` | `204` (upsert) |
| DELETE | `/api/devices/{apnsToken}` | | `204` |

`user = {id, name, email}`; `household = {id, name}`. Only Apple accounts on the server's allowlist
can sign in; everyone allowed shares one household for now. A server started with `FRAMES_DEV=1`
also takes `POST /api/auth/dev {sub, name}` (same response, no Apple) for the Simulator; it doesn't
exist otherwise. `GET /up` is the health check.

### Frames

`Frame = {id, name, orientation, intervalSeconds, nightOff, awake, online, lastSeenAt,
albumIds, current, model, screen, hasMotionSensor, showCaptions, showLocation, standing?, guestUploads, hiddenCount, paused, easyToSee, brightness}`

- `showCaptions`, `showLocation`: booleans, default `true`. Settable with PATCH.

- `orientation`: `auto` | `landscape` | `portrait` (auto needs `hasMotionSensor`). With `auto` the frame follows its accelerometer and fits each photo to the way it's standing
- `nightOff`: `{start: "22:00", end: "07:00"}` (frame's local time) or `null`
- `current`: `{photoId, albumId}` or `null`; `screen`: `{width, height}` of the screen as mounted (after the board's panel rotation, before the user's orientation choice), e.g. 1280×800

| Method | Path | Body | Returns |
| --- | --- | --- | --- |
| GET | `/api/frames` | | `{frames: [Frame]}` in the household's chosen order |
| PUT | `/api/frames/order` | `{ids: [frameId...]}`: every frame, in the new order | `204`; `400` if the ids aren't exactly the household's frames |
| GET | `/api/frames/{id}` | | `Frame` |
| POST | `/api/frames/claim` | `{frameId, claimKey, name, orientation?}`. Without `orientation`, a new frame gets `auto` if it has a motion sensor, else `landscape`; a frame the household already has keeps its own, and keeps its name (`name` only names a new frame) | `201 Frame`; `404` frame hasn't checked in yet (retry); `401` wrong key; `409` claimed by another household; `429` after 5 wrong keys for that frame in an hour |
| PATCH | `/api/frames/{id}` | any of `name, orientation, intervalSeconds (10–86400), nightOff, albumIds, showCaptions, showLocation, guestUploads, easyToSee, brightness (10–100)` | `Frame` |
| DELETE | `/api/frames/{id}` | | `204`; the frame forgets its photos and shows its setup screen |
| POST | `/api/frames/{id}/commands` | `{action: next\|previous\|show\|sleep\|wake\|pause\|play, photoId?}` | `202` |
| POST | `/api/frames/{id}/hidden` | `{photoId}` | `204`; the frame stops showing that photo |
| DELETE | `/api/frames/{id}/hidden` | | `204`; shows again every photo hidden from the frame's screen (`hiddenCount` goes to 0) |
| GET | `/api/frames/{id}/events?limit=20` | | `{events: [{kind, at, detail, photoId?}]}` newest first; also the server's own `online`/`offline` events |

### Albums and photos

`Album = {id, name, kind: "upload"|"shared", sourceId, photoCount, coverPhotoId, previewPhotoIds (first 4, cover first), lastSyncedAt,
lastSyncedBy}`. A `shared` album mirrors an iCloud shared album on someone's iPhone;
`sourceId` is the PhotoKit collection's `localIdentifier` on the phone that linked it.

`Photo = {id, albumId, width, height, takenAt, addedAt, sourceId, caption, location, captionPosition, fit}`

- `caption`: text shown on the frame, up to 200 characters, or `null`.
- `location`: a place name such as "Pismo Beach, California", or `null`. The phone works it out from the photo's GPS before upload (reverse geocoding). Coordinates never leave the phone, and the uploaded JPEG has no metadata.
- `captionPosition`: where the caption and location sit on the frame: `topLeft`, `topCenter`, `topRight`, `bottomLeft` (default), `bottomCenter` or `bottomRight`. It is relative to the screen as it stands, so it holds in portrait and landscape.
- `fit`: `auto` (default), `cover` or `whole`. How frames show the photo: cover the screen, show the whole photo, or choose by its shape. Set with `X-Fit` on upload or `PATCH /api/photos/{id}`.

| Method | Path | Body | Returns |
| --- | --- | --- | --- |
| GET | `/api/albums` | | `{albums: [Album]}` in the household's chosen order; new albums go first |
| POST | `/api/albums` | `{name, kind, sourceId?}` | `201 Album` |
| PUT | `/api/albums/order` | `{ids: [albumId...]}`: every album | `204`; `400` on a mismatch |
| PATCH | `/api/albums/{id}` | any of `name`, `coverPhotoId` (a photo in this album, or `null` for the first photo) | `Album` |
| DELETE | `/api/albums/{id}` | | `204` (removes its photos; frames drop it) |
| GET | `/api/albums/{id}/photos` | | `{photos: [Photo]}` in album order. New uploads go first; shared-album photos are added in the order they were taken, newest first |
| PUT | `/api/albums/{id}/photos/order` | `{ids: [photoId...]}`: every photo in the album | `204`; `400` on a mismatch. Bumps `rev` for frames showing the album |
| POST | `/api/albums/{id}/photos[?showOn=<frameId>]` | JPEG bytes, `Content-Type: image/jpeg` | `201 Photo`, or `200` with the existing photo |
| POST | `/api/albums/{id}/sync` | `{sourceIds: [...]}`: every asset now in the shared album | `{removed: n}`: deletes photos whose `sourceId` isn't listed; `400` for an `upload` album |
| PATCH | `/api/photos/{id}` | any of `caption`, `location`, `captionPosition`, `fit` (`null` clears caption or location) | `Photo`; bumps `rev` for frames showing the album |
| DELETE | `/api/photos/{id}` | | `204` |
| GET | `/api/photos/{id}?size=thumb\|large` | | JPEG (`thumb` 400 px, `large` 2048 px long edge) |

Upload headers: `X-Caption` and `X-Location` (optional, percent-encoded UTF-8), `X-Caption-Position` (optional), `X-Photo-Id` (client UUID; the same id again returns the existing photo),
`X-Source-Id` (PhotoKit asset `localIdentifier`; the same source in the same album returns the
existing photo), `X-Taken-At` (optional RFC 3339). Uploads are upright JPEGs, long edge ≤ 2048,
no metadata, ≤ 20 MB.

## 2. Frame ⇄ server

The frame makes a random `frameId` (16 base32 characters), `secret` (32 bytes, hex) and `claimKey`
(26 base32 characters, no padding) at first boot and keeps them. A `404` or `401` from `state`
means the frame should say `hello` again. `Authorization: Frame <frameId>.<secret>` on every call after `hello`.

| Method | Path | Body | Returns |
| --- | --- | --- | --- |
| POST | `/frame/v1/hello` | `{frameId, secret, claimKeyHash (sha256 hex of claimKey), model, screen: {width, height}, version, hasMotionSensor}` | `{claimed}`. First contact registers the frame; later ones must send the same secret (`401` otherwise) |
| GET | `/frame/v1/state?rev=N` | | Long poll, up to 45 s: answers as soon as the state's `rev` > N, else with the same state. `{rev, claimed, name, orientation, intervalSeconds, nightOff, awake, showCaptions, showLocation, easyToSee, brightness, playlist: [{photoId, albumId, caption, location, captionPosition, width, height, fit}] (albums in the household's order, each album's photos in album order), commands: [{id, action, photoId}], guestUrl?, guestCode?, siteUrl?}`. `guestUrl` is the page the frame's QR code opens so anyone at the frame can add a photo; absent when `guestUploads` is off |
| POST | `/frame/v1/commands/{id}/done` | | `204` |
| GET | `/frame/v1/photos/{photoId}?w=&h=&fit=fill` | | JPEG cropped to fill exactly w×h (16–2048 each); `fit=contain` scales to fit; without `w` and `h`, the `large` size. A photo's `fit` decides: `cover` fills the screen, `whole` shows all of it over a blurred copy of itself, `auto` fills when the photo's shape is within 1.34× of the screen's (from the playlist's `width`/`height`) and shows it whole otherwise |
| PATCH | `/frame/v1/settings` | any of `{intervalSeconds (10–86400), brightness (10–100)}`, changed on the frame's own screen | `204` |
| PATCH | `/frame/v1/photos/{photoId}` | `{fit}` (`cover`/`whole`/`auto`), from the frame's controls | `204` |
| POST | `/frame/v1/photos/{photoId}/hide` | | `204`; the frame stops showing that photo (bumps `rev`) |
| GET | `/frame/v1/update?build=N` | | `204` when there's no build newer than N, else `{build, version, sha256, size, signature}`. `signature` is base64 ed25519 over `frames-agent\0<build>\0<sha256>`, made with the release key on Nathan's Mac; frames check it against the key built into them and only take a newer build |
| GET | `/frame/v1/update/agent` | | The latest build's binary |
| POST | `/frame/v1/events` | `{events: [{kind, at, detail?, photoId?}]}` | `204` |

Event `kind`: `touched` (detail: `previous`/`next`/`tap`/`wake` or a control: `pause`, `play`, `hide`, `sleep`, `fit:…`, `every:…`), `moved`, `paused`/`resumed` (set the frame's `paused`), `turned` (detail: `landscape`/`portrait`, sent when the way the photos show changes; sets the frame's `standing`), `showing` (photoId),
`slept`, `woke`. Each state request counts as a heartbeat; no request for 5 minutes = offline.

The server sends push notifications for `touched` and `moved` (at most one per frame per minute
per kind) and when a frame goes offline. Each user can switch those off (`PATCH /api/me`
`{notify: {touched, moved, offline}}`).

## 3. Phone ⇄ frame (setup only, over the frame's hotspot)

In setup the frame shows a standard Wi-Fi QR code, `WIFI:T:WPA;S:<hotspot ssid>;P:<hotspot WPA2
passphrase>;;` (`\ ; , : "` escaped with `\`). The passphrase is new each time the frame starts.
A frame that is already online but was removed from its household shows
`frames://setup?id=<frameId>&key=<claimKey>` (no hotspot): the app skips the Wi-Fi steps and claims it directly.
Older frames showed `frames://setup?id=<frameId>&ssid=<hotspot ssid>&pass=<passphrase>&key=<claimKey>`;
the app still reads it.

The hotspot's DNS answers every name with the frame (192.168.43.1).

**Without the app.** A phone's camera joins the hotspot from the code. Its captive-network check
(Apple's `hotspot-detect.html`, Android's `generate_204`) reaches the frame on port 80 and gets the
setup page instead, so the phone opens it. The page lists networks, takes the password and sends
it. It needs no claim key, because only someone who can see the frame's screen can join the hotspot.
The page uses:

| Method | Path | Body | Returns |
| --- | --- | --- | --- |
| GET | `/portal/networks` | | `{networks: [{ssid, signal 0–4, secure}]}` |
| GET | `/portal/status` | | `{mode, lastError}` |
| POST | `/portal/wifi` | `{ssid, password}` | `202`, then as `POST /setup/v1/wifi` |
| GET | `/portal/frame` | | `{frameId, claimKey}`, for the app |
| GET | anything else | | the setup page (HTML) |

A frame set up this way and already in a household goes back to it. A new one shows its
`frames://setup?id=…&key=…` code once it's online, for the app to claim it.

**With the app.** The app scans the same code and joins the hotspot (`NEHotspotConfiguration`, or
by hand in Settings if that fails). It reads `frameId` and `claimKey` from `GET
http://192.168.43.1/portal/frame`, then calls `http://192.168.43.1:8080` with header
`X-Claim-Key: <claimKey>`:

| Method | Path | Body | Returns |
| --- | --- | --- | --- |
| GET | `/setup/v1/info` | | `{frameId, model, screen, mode}` |
| GET | `/setup/v1/networks` | | `{networks: [{ssid, signal 0–4, secure}]}` (2.4 GHz, scanned before the hotspot started) |
| POST | `/setup/v1/wifi` | `{ssid, password}` | `202`; ~1.5 s later the frame drops the hotspot and joins |
| GET | `/setup/v1/status` | | `{mode: setup\|connecting\|online, lastError}` |

After `POST /setup/v1/wifi`, the app leaves the hotspot. It then polls `POST /api/frames/claim`
for up to 90 s (404 means the frame isn't online yet). A frame the household already has claims
straight away, so for one of those the app also waits until the frame's `lastSeenAt` is after the
Wi-Fi was sent. If the frame never shows up, the app rejoins the hotspot and reads
`/setup/v1/status` for the error.

## 4. Guests

Anyone at a frame can add a photo by scanning the QR code on its controls, no app or account needed.

| Method | Path | Body | Returns |
| --- | --- | --- | --- |
| GET | `/` | | The site's front page: type the six-character code from a frame's controls |
| GET | `/code?c=ABC234` | | `303` to that frame's `/g/{token}` (case, spaces and dashes ignored); the front page again with an error for a wrong or expired code, `429` after 20 wrong codes from one address in an hour |
| GET | `/g/{token}` | | The web page: pick a photo, add a name and caption, choose **Cover the screen** or **Whole photo**. It resizes the photo in the browser (HEIC becomes JPEG) |
| POST | `/g/{token}/photos` | JPEG bytes; `X-Guest-Name`, `X-Caption` (percent-encoded), `X-Fit` (`cover`/`whole`/`auto`) | `201`; `404` wrong or expired code, or guests turned off; `429` after 30 photos in an hour for that frame |

The token and its six-character `guestCode` (letters and digits that can't be mistaken for each other) change every 24 hours, and the previous ones keep working for one more day, so a photo of
the code stops working after at most two days. A guest photo goes in the frame's own guests album
(`<frame name> guests`, made and added to the frame the first time), its caption reads
"`<caption> — <name>`" or "From `<name>`", the frame shows it next, and the household gets a push.
Turn it off per frame with `guestUploads: false`. Guest photos are ordinary photos in that album: they stay until someone in the
household deletes them or the album, including after the frame is removed.
