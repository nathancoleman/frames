# Frames server

The cloud side of Frames, at `frames.nathancoleman.dev`. The iOS app manages albums, photos and
frames through `/api`; frames connect out to `/frame/v1` and long-poll for what to show. The
server pushes to the app when a frame is touched, picked up or goes offline. The contract is
[`../docs/api.md`](../docs/api.md), sections 1 and 2.

One Go program with SQLite (`modernc.org/sqlite`, no cgo). Photos are files next to the database.

```
main.go                 config from env, starts the server and the offline checker
internal/store          SQLite: households, users, sessions, devices, frames, albums, photos, commands, events
internal/server         HTTP handlers, long-poll notifier, pushes, offline detection
internal/photos         originals on disk, thumb/large/w×h copies (CatmullRom, JPEG q85), cached
internal/apple          Sign in with Apple identity-token check (RS256 against Apple's JWKS)
internal/apns           APNs HTTP/2 client with a .p8 provider token, and a logging stand-in
cmd/fakeframe           a pretend frame for manual testing
deploy/, bin/           deploy to the Lean Into Life server, like gift-list
```

## Run it locally

    FRAMES_DEV=1 go run .

`FRAMES_DEV=1` adds `POST /api/auth/dev {"sub": "...", "name": "..."}`, which signs anyone in
without Apple, for the iOS Simulator. Without `FRAMES_DEV=1` that route doesn't exist. Never set
it on the real server. Without an APNs key, pushes are only logged.

Try it with a pretend frame:

    go run ./cmd/fakeframe -server http://localhost:8080

It prints its claim key (and keeps its identity in `fakeframe.json`), long-polls its state, logs
and completes commands, and posts a `touched` event each time you press Enter (`m` then Enter
posts `moved`). Claim it from the app, or with curl:

    TOKEN=$(curl -s localhost:8080/api/auth/dev -d '{"sub":"me","name":"Nathan"}' | jq -r .token)
    curl -s localhost:8080/api/frames/claim -H "Authorization: Bearer $TOKEN" \
      -d '{"frameId":"fake-…","claimKey":"…","name":"Hall","orientation":"landscape"}'

Tests: `go test ./...` and `go vet ./...`.

| Variable | Default | Purpose |
| --- | --- | --- |
| `FRAMES_DATA` | `./data` | Folder for `frames.db` and `photos/` |
| `FRAMES_ADDR` | `:8080` | Listen address |
| `FRAMES_ALLOWED_APPLE_SUBS` | (none) | Comma-separated Apple `sub` values allowed to sign in |
| `FRAMES_APPLE_AUDIENCE` | `com.nathancoleman.frames` | The identity token's `aud` (the app's bundle id) |
| `FRAMES_DEV` | unset | `1` turns on `POST /api/auth/dev` |
| `APNS_KEY_P8` | unset | Contents of the APNs `.p8` key (line breaks may be written `\n`). Unset = log pushes |
| `APNS_KEY_ID` | | The key's 10-character id |
| `APNS_TEAM_ID` | `J3GLV5WWSZ` | Apple team id |
| `APNS_TOPIC` | `com.nathancoleman.frames` | The app's bundle id |

`GET /up` is the health check. Everyone allowed joins one household, made on the first sign-in.
Each device registers as `sandbox` (Xcode builds) or `production` (TestFlight, App Store), and
the server picks the APNs host to match.

## Deploy

The server runs on the Lean Into Life server, in its own container (`frames-<version>`) with data
in `/opt/frames/data` and env in `/opt/frames/env`, behind the kamal-proxy that's already there.

    bin/setup      # once: creates ~/.config/frames/config.json
    bin/deploy     # each release; needs server/ committed

`bin/deploy` checks that Lean Into Life is healthy, runs the tests, builds a Linux binary on this
Mac, uploads it with a fresh env file, and only switches over once the new container passes
`/up`. It never restarts the proxy. The database isn't backed up yet.

Before the first deploy:

1. **DNS.** Point an `A` record for `frames.nathancoleman.dev` at `104.131.96.2`. The script
   won't deploy until public DNS shows it.
2. **App ID.** At developer.apple.com → Certificates, IDs & Profiles → Identifiers, open (or
   create) the App ID `com.nathancoleman.frames` and turn on **Sign in with Apple** and **Push
   Notifications**. Automatic signing in Xcode picks these up.
3. **APNs key.** Keys → **+** → name it "Frames APNs", tick **Apple Push Notifications service
   (APNs)**, continue and download `AuthKey_XXXXXXXXXX.p8` (it can only be downloaded once). Save
   it as `~/.config/frames/AuthKey.p8` (`chmod 600`) and put the 10-character key id in
   `apns_key_id` in the config. One key works for both sandbox and production. Without it, deploys
   still work and pushes are only logged.
4. **Your Apple `sub`.** Deploy, then sign in from the app. The server answers 403 and logs
   `sign-in rejected: Apple sub "001234.abcdef…" isn't in FRAMES_ALLOWED_APPLE_SUBS`. Read it
   with `ssh root@104.131.96.2 'docker logs $(docker ps -qf name=^frames-) 2>&1 | grep "sign-in rejected"'`,
   add Nathan's and Katherine's to `allowed_apple_subs` in the config, and deploy again. (The
   first deploy needs at least one entry; any placeholder works.)

`~/.config/frames/config.json`:

```json
{
  "base_url": "https://frames.nathancoleman.dev",
  "allowed_apple_subs": ["001234.abc…", "005678.def…"],
  "apns_key_path": "/Users/nathancoleman/.config/frames/AuthKey.p8",
  "apns_key_id": "ABCDE12345",
  "apns_team_id": "J3GLV5WWSZ",
  "apns_topic": "com.nathancoleman.frames",
  "apple_audience": "com.nathancoleman.frames"
}
```
