#!/usr/bin/env bash
# Runs a stand-in frame on this Mac (same core as the Android app) for building the iOS app.
# Usage: frame/dev-frame.sh [--online] [--port 8080] [--data frame/devdata] [--no-bonjour]
set -euo pipefail
cd "$(dirname "$0")"
export JAVA_HOME="${JAVA_HOME:-/opt/homebrew/opt/openjdk@17}"
J="$JAVA_HOME/bin"
rm -rf build/dev && mkdir -p build/dev
"$J/javac" -nowarn -d build/dev $(find core/src devserver/src -name '*.java')
exec "$J/java" -Djava.awt.headless=true -cp build/dev com.nathancoleman.frames.dev.DevFrame "$@"
