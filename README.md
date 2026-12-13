# Frames

Your own software on cheap Android photo frames, controlled from an iOS app.

- **`frame/`**: the frame app (Android 6+, plain Java, no dependencies, built without Gradle).
  - `core/`: everything except drawing: HTTP API, photo storage, pairing, Wi-Fi setup state
    machine, slideshow. Shared by the Android app and the dev frame.
  - `android/`: the screen, Wi-Fi/hotspot control, Bonjour. `build.sh`, `install.sh`.
  - `devserver/`: a stand-in frame on the Mac, so the iOS app can be built before hardware.
- **`ios/`**: the iPhone app (SwiftUI, iOS 18+, xcodegen). Adds frames over their setup
  hotspot, then finds them on the home network with Bonjour; sends, orders and removes photos;
  next/previous/sleep; slideshow settings.
- **`docs/`**: [API](docs/api.md) and the [bring-up checklist](docs/bring-up.md) for when the frames arrive.

## How a frame gets on Wi-Fi

1. With no saved network, the frame starts a WPA2 hotspot `Frame-XXXX` and shows an 8-digit
   code. The code is both the hotspot password and the pairing code.
2. The app joins `Frame-*` with that code (`NEHotspotConfiguration`), pairs (gets a token),
   lists the networks the frame scanned and sends the chosen one.
3. The frame drops the hotspot and joins. The app goes back to home Wi-Fi and waits for the
   frame to appear over Bonjour (`_frame._tcp`, TXT `id=`). If it doesn't, the frame is back on
   its hotspot with the reason; the app rejoins and shows it.

The phone and frames talk directly on the LAN; nothing goes through a server.

## Run it

```sh
frame/test.sh            # core tests (also checks the core compiles for Java 8 / Android 6)
frame/ios-e2e.sh         # iOS unit tests + end-to-end against a dev frame, in a Simulator
frame/dev-frame.sh       # a dev frame in setup mode on :8080; prints its code
frame/android/build.sh   # -> frame/android/build/frames.apk
```

To try the app in the Simulator: run `frame/dev-frame.sh`, open `ios/` (`xcodegen` first), run,
tap **+**, and pick the dev frame under "Already on this network". It's in setup mode, so you
also get the Wi-Fi step (a network named `fail` fails like a wrong password). The hotspot step
needs a real phone and frame.

The real device needs the Hotspot Configuration capability on the App ID (in the entitlements
file; automatic signing adds it).
