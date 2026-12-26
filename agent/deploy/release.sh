#!/usr/bin/env bash
# Publish a frame agent build for every frame to update to. Builds from a clean, committed tree,
# signs it with ~/.config/frames/update-key (frames-sign -genkey made it), and copies it to the
# server's releases folder. Frames check about every hour, verify the signature against the
# key built into them, and install when they're quiet (asleep, or 3-4 AM).
#
#   deploy/release.sh
set -euo pipefail
cd "$(dirname "$0")/.."

server=${FRAMES_SERVER:-root@157.245.12.106}
known_hosts=../server/deploy/miren_known_hosts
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
# Resolve the mounted production disk and fail closed if it has changed.
release_dir=$(remote 'set -e; cd /var/lib/miren/disks; marker=$(grep -lxF frames */.import-target); disk=${marker%/*}; mountpoint -q "$disk"; test -s "$disk/frames.db"; echo "$PWD/$disk/releases"')
[[ $release_dir =~ ^/var/lib/miren/disks/disk-vol-[a-zA-Z0-9]+/releases$ ]] || exit 1
# The binary goes first and latest.json last, so a frame never sees a manifest without its file.
COPYFILE_DISABLE=1 tar -C "$out" -czf - "frame-agent-$build" |
  remote "umask 077 && mkdir -p $release_dir && tar -xzf - -C $release_dir"
remote "umask 077 && cat > $release_dir/latest.json.tmp && mv $release_dir/latest.json.tmp $release_dir/latest.json" < "$out/latest.json"
# Keep the last three builds.
remote "cd $release_dir && ls -1t frame-agent-* | tail -n +4 | xargs -r rm -f"
echo "Released build $build ($version). Frames download it within about an hour and install it when they're quiet."
