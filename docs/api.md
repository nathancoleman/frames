# Frame API (v1)

HTTP on port 8080, JSON bodies. On the setup hotspot the frame is at `192.168.43.1`; on the home
network, find it with Bonjour `_frame._tcp` (TXT `id`). Everything except `/api/info` and
`/api/pair` needs `Authorization: Bearer <token>`. Errors are `{"error": "message"}`.

| Method | Path | Body | Returns |
| --- | --- | --- | --- |
| GET | `/api/info` | | `{id, name, apiVersion, version, model, screen:{width,height}, mode, paired}` |
| POST | `/api/pair` | `{code, deviceName}` | `201 {token, frame}`; `401` wrong code; `429` after 5 misses (backs off to 5 min) |
| GET | `/api/status` | | `{mode, ssid, pendingSsid, lastError, hotspot, currentPhotoId, awake, photoCount}` |
| GET | `/api/wifi/networks` | | `{networks:[{ssid, signal 0–4, secure}]}` (from the scan before the hotspot started) |
| POST | `/api/wifi` | `{ssid, password}` | `202 status`; the frame drops the hotspot ~1.5 s later and joins |
| GET | `/api/photos` | | `{photos:[{id, width, height, addedAt, bytes}]}` in slideshow order |
| POST | `/api/photos[?show=1]` | JPEG bytes, `X-Photo-Id` header | `201 photo`; same id again returns the existing photo |
| GET | `/api/photos/{id}` · `/api/photos/{id}/thumb` | | JPEG (thumb: 360 px long edge) |
| DELETE | `/api/photos/{id}` | | `204` |
| PUT | `/api/photos/order` | `{ids:[…]}` every photo once | `204`; `409` otherwise |
| GET / PATCH | `/api/settings` | partial `{name, intervalSeconds 5–86400, shuffle, fit: fill\|fit, sleepStart, sleepEnd "HH:mm" or null}` | settings |
| POST | `/api/display` | `{action: next\|previous\|show\|sleep\|wake, photoId?}` | `{currentPhotoId, awake}` |

`mode` is `starting`, `setup`, `connecting` or `online`. Uploads are capped at 25 MB, must be JPEG,
and must use `Content-Length` (no chunked bodies). The app sends upright JPEGs with no metadata,
long edge 2048 px for a 1280×800 screen.

Tokens are stored on the frame as SHA-256 hashes. The pairing code doesn't change when a phone
pairs; "forget phones" (not yet exposed) rotates it.
