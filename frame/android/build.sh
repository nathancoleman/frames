#!/usr/bin/env bash
# Builds frame/android/build/frames.apk without Gradle (same toolchain as the photo-frame-dashboard
# kiosk). Needs JDK 17 + Android build-tools 34 + platform 34:
#   brew install --cask android-commandlinetools
#   sdkmanager --sdk_root=$ANDROID_HOME "build-tools;34.0.0" "platforms;android-34"
set -euo pipefail
cd "$(dirname "$0")"
export JAVA_HOME="${JAVA_HOME:-/opt/homebrew/opt/openjdk@17}"
ANDROID_HOME="${ANDROID_HOME:-/opt/homebrew/share/android-commandlinetools}"
BT="${BUILD_TOOLS:-$ANDROID_HOME/build-tools/34.0.0}"
JAR="$ANDROID_HOME/platforms/android-34/android.jar"
KS="$HOME/.android/debug.keystore"
VERSION_CODE="${VERSION_CODE:-1}"

rm -rf build && mkdir -p build/gen build/classes
"$BT/aapt2" compile --dir res -o build/res.zip
# minSdk 23 = Android 6, which both candidate boards run. Target 28 matches the kiosk reference
# (30+ needs package-visibility changes); runtime permissions are granted by install.sh.
"$BT/aapt2" link -o build/base.apk -I "$JAR" --manifest AndroidManifest.xml build/res.zip \
  --java build/gen --min-sdk-version 23 --target-sdk-version 28 \
  --version-code "$VERSION_CODE" --version-name "$(sed -n 's/.*VERSION = "\(.*\)".*/\1/p' src/com/nathancoleman/frames/BuildInfo.java)"

"$JAVA_HOME/bin/javac" -nowarn -Xlint:-options -source 8 -target 8 -classpath "$JAR" -d build/classes \
  $(find src ../core/src -name '*.java') build/gen/com/nathancoleman/frames/R.java

"$BT/d8" --min-api 23 --lib "$JAR" --output build $(find build/classes -name '*.class')
(cd build && zip -qj base.apk classes.dex)
"$BT/zipalign" -f 4 build/base.apk build/aligned.apk

if [ ! -f "$KS" ]; then
  mkdir -p "$(dirname "$KS")"
  "$JAVA_HOME/bin/keytool" -genkeypair -keystore "$KS" -storepass android -keypass android -alias androiddebugkey \
    -keyalg RSA -keysize 2048 -validity 10000 -dname "CN=Android Debug,O=Android,C=US" >/dev/null 2>&1
fi
"$BT/apksigner" sign --ks "$KS" --ks-pass pass:android --key-pass pass:android --out build/frames.apk build/aligned.apk
echo "Built frame/android/build/frames.apk"
