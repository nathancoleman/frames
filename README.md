# Frames

Your own software on cheap Android photo frames: a native iPhone app, a small server at
`frames.nathancoleman.dev`, and a program that replaces the vendor software on each frame.

- **`ios/`**: the iPhone app (SwiftUI, iOS 18+, xcodegen), plus a "Send to a frame" share
  extension.
  - Sign in with Apple, for invited accounts only.
  - Frames and albums with long press, drag to reorder and a full-screen photo viewer.
  - Captions placed per photo, and place names worked out on the phone (coordinates never leave it).
  - iCloud shared albums synced from Photos.
  - Push notifications when a frame is touched, picked up or goes offline.
  - Run it with `-SampleData` to use it without a server.
- **`server/`**: Go + SQLite. Accounts, albums, photos (resized for each frame), frame
  settings, commands over long polling, events and APNs. Deploys the gift-list way; see
  [server/README.md](server/README.md).
- **`agent/`**: the frame program (Go, static armv7 binary). Stops Android's apps and
  draws straight to the framebuffer. It also:
  - reads touches and runs Wi-Fi itself (wpa_supplicant, plus hostapd, DHCP and DNS for setup),
  - trusts only Let's Encrypt's roots,
  - firewalls everything except the server.

  It includes the install and lockdown scripts, and the per-board bring-up checklist; see
  [agent/README.md](agent/README.md).
- **`docs/api.md`**: the contract between all three.

## Adding a frame

1. A new frame starts a hotspot and shows a QR code with the hotspot's name and password and
   a one-time claim key.
2. The app scans it, joins the hotspot, lists the networks the frame can see, and sends the
   chosen one.
3. The frame joins and says hello to the server. The app claims it with the key and names it.

## Run everything on a Mac

```sh
cd server && FRAMES_DEV=1 FRAMES_ADDR=127.0.0.1:8090 go run .
cd agent && go run ./cmd/frame-agent --dev --server http://127.0.0.1:8090   # preview at http://localhost:8098
cd ios && xcodegen && open Frames.xcodeproj   # launch argument FRAMES_SERVER=http://localhost:8090
```

## Tests

```sh
cd server && go test ./...
cd agent && make test
cd ios && xcodegen -q && xcodebuild test -project Frames.xcodeproj -scheme Frames -destination 'platform=iOS Simulator,name=Frames Test'
```
