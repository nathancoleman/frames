# bin/deploy runs this on the server. Usage: release.sh VERSION HOST
set -euo pipefail
version=$1
host=${2:?no hostname given}
name="frames-$version"

cd /opt/frames/build
cp -L /etc/ssl/certs/ca-certificates.crt .
DOCKER_BUILDKIT=0 docker build -q -t "frames:$version" . 2>/dev/null

# The memory limit protects the other apps on this small server. Resizing a
# photo needs a few tens of MB at a time.
docker run -d --name "$name" --network kamal --restart unless-stopped \
  --memory 300m --log-opt max-size=10m --log-opt max-file=2 \
  --env-file /opt/frames/env -v /opt/frames/data:/data --tmpfs /tmp \
  "frames:$version" > /dev/null

# The proxy only switches over once the new version passes its health check.
# Frames long-poll for 45 seconds, under the 60-second target timeout.
if ! docker exec kamal-proxy kamal-proxy deploy frames --target "$name:8080" \
  --host "$host" --tls --target-timeout 60s; then
  docker logs --tail 20 "$name" >&2 || true
  docker rm -f "$name" > /dev/null
  echo "The new version didn't start, so nothing was switched." >&2
  exit 1
fi

# Remove this site's older versions. The name pattern matches nothing else.
docker ps -a --format '{{.Names}}' | { grep -E '^frames-[0-9a-f]+-[0-9]+$' || true; } |
  while read -r old; do
    if [[ $old != "$name" ]]; then
      docker stop -t 15 "$old" > /dev/null
      docker rm "$old" > /dev/null
    fi
  done
docker images --format '{{.Repository}}:{{.Tag}}' | { grep -E '^frames:' || true; } |
  while read -r image; do
    if [[ $image != "frames:$version" ]]; then docker rmi "$image" > /dev/null || true; fi
  done
