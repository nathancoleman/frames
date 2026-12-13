#!/usr/bin/env bash
# Runs the iOS tests in the Simulator against a dev frame on port 8099 (same core as the Android app).
set -euo pipefail
cd "$(dirname "$0")/.."
rm -rf frame/devdata-e2e && mkdir -p frame/build
frame/dev-frame.sh --port 8099 --data devdata-e2e --no-bonjour > frame/build/e2e-frame.log 2>&1 &
FRAME=$!
trap 'kill $FRAME 2>/dev/null || true' EXIT
for _ in $(seq 1 60); do curl -sf http://127.0.0.1:8099/api/info >/dev/null && break; sleep 0.5; done
cd ios && xcodegen -q
DEST="${DEST:-platform=iOS Simulator,name=Frames Test}"
xcrun simctl list devices | grep -q "Frames Test" || xcrun simctl create "Frames Test" "iPhone 17 Pro" >/dev/null
xcodebuild test -project Frames.xcodeproj -scheme Frames -destination "$DEST" 2>&1 | grep -E "Test Case .*(passed|failed|skipped)|error:|TEST (SUCCEEDED|FAILED)"
