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

## Deploy to Miren

Pushes to `main` automatically test, build and deploy the frames server through GitHub Actions. Use **Deploy to Miren** on `main` to retry a release. Production secrets stay on Miren. The runner uses short-lived GitHub OIDC credentials and connects directly to Miren over QUIC (UDP 8443). MIREN_CLUSTER pins the endpoint and TLS fingerprint. Device firmware still uses the separate signed agent release process.

Run `bin/deploy --check` to test and build the committed server locally.
Run `bin/deploy --verify` to also check the build with Miren and verify HTTPS without releasing.
Run `bin/deploy` to send the build to personal-miren over SSH and check
[the live service](https://frames.nathancoleman.dev/up). The host key is pinned in
`deploy/miren_known_hosts`. The server runs Miren app `frames`.

Keep a single instance with its persistent disk mounted at `/data`.
The cluster supplies credentials through references in `.miren/app.toml`.
Changing a local setup file will not rotate them. On the server use
`miren secret set` with the reference path and redeploy. Verify backups
before changing disk settings or migrating data.

The signed agent publisher uses the same disk's releases directory and the
existing local signing key. Keep the disk marker `.import-target` set to
`frames` when restoring. Allow at least 60 seconds for frame long polling.
Update `frames/frames-allowed-apple-subs` with comma-separated Apple subjects.
APNs delivery requires both APNS_KEY_P8 and APNS_KEY_ID secret references.
Without those credentials the app logs pushes.


At developer.apple.com → Certificates, IDs & Profiles → Identifiers, open (or
   create) the App ID `com.nathancoleman.frames` and turn on **Sign in with Apple** and **Push
   Notifications**. Automatic signing in Xcode picks these up.
