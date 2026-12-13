#!/usr/bin/env bash
# Compiles the frame core for Android's Java 8 level, then runs the core tests on the desktop JVM.
set -euo pipefail
cd "$(dirname "$0")"
export JAVA_HOME="${JAVA_HOME:-/opt/homebrew/opt/openjdk@17}"
J="$JAVA_HOME/bin"
rm -rf build/test && mkdir -p build/test/core8 build/test/classes
# Android 6 can't run newer bytecode or APIs, so the core must build at --release 8.
"$J/javac" -nowarn --release 8 -d build/test/core8 $(find core/src -name '*.java')
"$J/javac" -nowarn -d build/test/classes $(find core/src core/test -name '*.java')
"$J/java" -cp build/test/classes CoreTests
