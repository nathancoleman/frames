#!/bin/sh
# Builds build/frames-tv.apk: the Go agent cross-compiled as lib/armeabi-v7a/libframeagent.so,
# plain Java against android.jar, no Gradle. Needs Go, a JDK 17 and the Android SDK.
#   ./build.sh            build
#   ./build.sh install    build, install over adb ($ADB_SERIAL, default 127.0.0.1:15555) and launch
set -eu
cd "$(dirname "$0")"

SDK=${ANDROID_HOME:-/opt/homebrew/share/android-commandlinetools}
BT=$SDK/build-tools/34.0.0
JAR=$SDK/platforms/android-34/android.jar
if [ -z "${JAVA_HOME:-}" ] && [ -d /opt/homebrew/opt/openjdk@17 ]; then
  JAVA_HOME=/opt/homebrew/opt/openjdk@17
fi
export JAVA_HOME PATH="${JAVA_HOME:+$JAVA_HOME/bin:}$PATH"
SERIAL=${ADB_SERIAL:-127.0.0.1:15555}
OUT=build
VERSION=$(git -C .. describe --always --dirty 2>/dev/null || echo dev)

rm -rf "$OUT" && mkdir -p "$OUT/classes" "$OUT/apk/lib/armeabi-v7a"

echo "agent (linux/arm, static)"
(cd ../agent && CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 go build -trimpath \
  -ldflags "-s -w -X main.version=$VERSION" -o "../tv/$OUT/apk/lib/armeabi-v7a/libframeagent.so" ./cmd/frame-agent)

[ -f res/drawable-xhdpi/banner.png ] || swift tools/banner.swift res/drawable-xhdpi/banner.png

echo "resources"
"$BT/aapt2" compile --dir res -o "$OUT/res.zip"
"$BT/aapt2" link -I "$JAR" --manifest AndroidManifest.xml -o "$OUT/base.apk" \
  --min-sdk-version 26 --target-sdk-version 34 --version-code 1 --version-name "$VERSION" \
  --debug-mode --java "$OUT/gen" "$OUT/res.zip"

echo "java"
javac -source 1.8 -target 1.8 -Xlint:-options -bootclasspath "$JAR:$BT/core-lambda-stubs.jar" -encoding UTF-8 \
  -d "$OUT/classes" $(find src "$OUT/gen" -name '*.java')
"$BT/d8" --min-api 26 --lib "$JAR" --output "$OUT/apk" $(find "$OUT/classes" -name '*.class')

echo "apk"
cp "$OUT/base.apk" "$OUT/unaligned.apk"
(cd "$OUT/apk" && zip -qr ../unaligned.apk classes.dex lib)
"$BT/zipalign" -f -p 4 "$OUT/unaligned.apk" "$OUT/aligned.apk"

KS=$HOME/.android/debug.keystore
if [ ! -f "$KS" ]; then
  KS=debug.keystore
  [ -f "$KS" ] || keytool -genkeypair -keystore "$KS" -storepass android -keypass android \
    -alias androiddebugkey -keyalg RSA -keysize 2048 -validity 10000 -dname "CN=Android Debug,O=Android,C=US"
fi
"$BT/apksigner" sign --ks "$KS" --ks-pass pass:android --ks-key-alias androiddebugkey --key-pass pass:android \
  --out "$OUT/frames-tv.apk" "$OUT/aligned.apk"
"$BT/apksigner" verify "$OUT/frames-tv.apk"
echo "built $OUT/frames-tv.apk"

if [ "${1:-}" = install ]; then
  adb -s "$SERIAL" install -r "$OUT/frames-tv.apk"
  adb -s "$SERIAL" shell am start -n com.nathancoleman.frames.tv/.MainActivity
fi
