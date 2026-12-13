# Frames for Android TV

A test frame on a TV: the real frame program (`../agent`, in `--tv` mode) runs inside an Android
app, and a full-screen WebView shows its screen. Slideshow, captions, the server protocol, touches
and events are all the agent's own code, so a TV behaves like a frame until the real ones arrive.

- **`MainActivity`**: an immersive WebView on `http://127.0.0.1:8098/kiosk`, kept on screen. It
  says "Starting…" until the agent answers. It also starts the agent itself whenever it comes to the
  front, so the frame works even if the TV blocks background services (TCL's TGuard does).
- **`AgentService`**: a foreground service that keeps the agent running while the app is in the
  background, if the system allows it.
- **`AgentRunner`**: runs `libframeagent.so` from the app's native library directory with
  `--tv --data <files>/agent --dev-size <screen> --preview-addr 127.0.0.1:8098 --server … --model …`,
  logs its output to logcat (tag `FramesAgent`), and restarts it with backoff (1 s to 60 s) if it
  exits.

The agent is the static `linux/arm` build packaged as `lib/armeabi-v7a/libframeagent.so` with
`extractNativeLibs="true"`, the standard way to ship an executable in an APK. It runs on
Android 14 as the app's user. Android runs the network, so `--tv` has no Wi-Fi control, setup
API or clock setting. DNS goes to the `--dns` servers (default `1.1.1.1,8.8.8.8`), since apps
have no `/etc/resolv.conf`.

## Build and install

Needs Go, JDK 17 (`brew install openjdk@17`) and the Android SDK at
`/opt/homebrew/share/android-commandlinetools` (build-tools 34.0.0, platform android-34), or set
`ANDROID_HOME`. No Gradle.

```sh
cd tv
./build.sh                                   # build/frames-tv.apk
./build.sh install                           # also install over adb and launch
ADB_SERIAL=192.168.1.50:5555 ./build.sh install
```

It signs with `~/.android/debug.keystore`, or makes `tv/debug.keystore` (ignored by git) if there
isn't one. The build is debuggable, so `adb shell run-as com.nathancoleman.frames.tv …` works.

`tools/banner.swift` makes the 320×180 launcher banner:
`swift tools/banner.swift res/drawable-xhdpi/banner.png`.

## Point it at a server

The server comes from the launch intent's `server` extra, else the last one saved, else
`https://frames.nathancoleman.dev`. A new one is saved and the agent restarts with it:

```sh
adb shell am start -n com.nathancoleman.frames.tv/.MainActivity --es server http://127.0.0.1:8091
```

Plain http works only for `localhost` and `127.0.0.1`. To use the dev server on your Mac:

```sh
cd server && FRAMES_DEV=1 FRAMES_ADDR=127.0.0.1:8091 FRAMES_DATA=/tmp/frames-tv go run .
adb reverse tcp:8091 tcp:8091
```

Then claim the TV from the iOS app (it shows a `frames://setup?id=…&key=…` QR code), or with curl:
`POST /api/auth/dev`, then `POST /api/frames/claim` with the frameId and claimKey from
`adb shell run-as com.nathancoleman.frames.tv cat files/agent/identity.json`.

To start over as a new frame: `adb shell pm clear com.nathancoleman.frames.tv`.

## Remote

| Key | Does |
| --- | --- |
| Left | a tap in the left third: previous photo |
| Right | a tap in the right third: next photo |
| OK / Enter | a tap in the middle (wakes the frame if it's asleep) |
| Back | leaves the app; the agent keeps running in the background if Android lets it |

Each press goes to the agent's `POST /touch` as a press and a release, so it sends the same
`touched` event (`previous`/`next`/`tap`/`wake`) as a finger on a frame. Holding a key does not
open the Wi-Fi reset screen; a TV has no Wi-Fi to reset.

## Logs

```sh
adb logcat -s FramesAgent
```

## Limits

- Sleep shows a black screen; the app can't turn the TV's backlight off.
- No start at boot and no screensaver: open Frames from the home screen.
- Crossfades turn themselves off: encoding each 1080p frame as PNG takes 200–800 ms on this TV,
  so photos change with a straight cut about a second after the key press.
