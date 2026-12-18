#!/usr/bin/env bash
# Publish a frame agent build for every frame to update to. Builds from a clean, committed tree,
# signs it with ~/.config/frames/update-key (frames-sign -genkey made it), and copies it to the
# server's releases folder. Frames check about every 6 hours, verify the signature against the
# key built into them, and install when they're quiet (asleep, or 3-4 AM).
#
#   deploy/release.sh
set -euo pipefail
cd "$(dirname "$0")/.."

server=${FRAMES_SERVER:-root@104.131.96.2}
known_hosts=../server/deploy/known_hosts
key="$HOME/.config/frames/update-key"

[[ -e $key ]] || { echo "No update key at $key. Frames only trust builds signed with it." >&2; exit 1; }
if [[ -n $(git status --porcelain -- . ../docs) ]]; then
  echo "Commit your changes before releasing: a release must be a commit." >&2
  exit 1
fi

build=$(git rev-list --count HEAD)
version=$(git rev-parse --short HEAD)
make test >/dev/null
make arm BUILD="$build" VERSION="$version" >/dev/null

out=$(mktemp -d)
trap 'rm -rf "$out"' EXIT
go run ./cmd/frames-sign -build "$build" -version "$version" -in build/frame-agent-linux-armv7 -out "$out"

remote() { ssh -o BatchMode=yes -o StrictHostKeyChecking=yes -o UserKnownHostsFile="$known_hosts" "$server" "$@"; }
# The binary goes first and latest.json last, so a frame never sees a manifest without its file.
COPYFILE_DISABLE=1 tar -C "$out" -czf - "frame-agent-$build" |
  remote "umask 077 && mkdir -p /opt/frames/data/releases && tar -xzf - -C /opt/frames/data/releases"
remote "umask 077 && cat > /opt/frames/data/releases/latest.json.tmp && mv /opt/frames/data/releases/latest.json.tmp /opt/frames/data/releases/latest.json" < "$out/latest.json"
# Keep the last three builds.
remote "cd /opt/frames/data/releases && ls -1t frame-agent-* | tail -n +4 | xargs -r rm -f"
echo "Released build $build ($version). Frames install it within about 6 hours, when they're quiet."
