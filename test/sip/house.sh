#!/bin/bash
# Proves the everyday features (busy lights, pickup, park, ring groups, 911...)
# on a real Asterisk with simulated phones and a simulated phone company.
#
#   test/sip/house.sh
#
# Needs only Docker. Everything runs on Docker networks with no way out, so no call can leave this computer,
# not even the 911 ones. It makes and removes only things named sipdeck-live*;
# a SipDeck already running here is not touched.
#
#   SIPDECK_LIVE_IMAGE=sipdeck:live    test this image instead of building one
#   SIPDECK_LIVE_BINARY=/path/sipdeck  put this Linux program in it first
#   SIPDECK_LIVE_PYTHON=python:3.13-alpine    image with python3 for the phones
#   SIPDECK_LIVE_PARTS="house after shared"   which parts to run (see house.py)
#   SIPDECK_LIVE_ONLY="park|pickup"    run only the checks with these names
#   SIPDECK_LIVE_FAKEMA=/path/fakema   also run the part "music", with this Linux build of ./test/fakema
#   SIPDECK_LIVE_LOGS=/some/dir        save the logs and every SIP message there
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
image=${SIPDECK_LIVE_IMAGE:-}
python=${SIPDECK_LIVE_PYTHON:-python:3.13-alpine}
parts=${SIPDECK_LIVE_PARTS:-house after shared${SIPDECK_LIVE_FAKEMA:+ music}}
logs=${SIPDECK_LIVE_LOGS:-}

box=sipdeck-live            # SipDeck and Asterisk
phones=sipdeck-live-phones  # house.py
lan=sipdeck-live-lan        # the house
line=sipdeck-live-line      # the phone company, on its own address
aiio=sipdeck-live-ai        # the AI line, on another address

tmp=$(mktemp -d)
made=()  # what this run created, so only that is removed
cleanup() {
  local i kind name
  for ((i = ${#made[@]} - 1; i >= 0; i--)); do
    kind=${made[i]%%:*} name=${made[i]#*:}
    # -v: the image declares volumes, and these are this container's own.
    if [ "$kind" = container ]; then docker rm -f -v "$name" >/dev/null 2>&1 || true
    else docker network rm "$name" >/dev/null 2>&1 || true; fi
  done
  made=()
}
finished=  # so that stopping halfway never looks like success
trap 'cleanup; rm -rf "$tmp"; [ -n "$finished" ] || exit 1' EXIT
trap 'exit 130' INT TERM

if [ -z "$image" ]; then
  image=sipdeck:live
  docker build -t "$image" "$here/../.."
fi

addr() { docker inspect -f "{{(index .NetworkSettings.Networks \"$2\").IPAddress}}" "$1"; }

# Runs one part of house.py in a fresh house. Called as "part x || ...", where
# set -e does nothing, so each step that matters says "|| return 1".
part() {
  local n c rc=0
  for n in "$lan" "$line" "$aiio"; do
    docker network create --internal "$n" >/dev/null || return 1
    made+=("network:$n")
  done
  docker create --name "$box" --network "$lan" -e SIPDECK_PBX_HOST="$box" "$image" >/dev/null || return 1
  made+=("container:$box")
  docker network connect "$line" "$box" || return 1
  docker network connect "$aiio" "$box" || return 1
  if [ -n "${SIPDECK_LIVE_BINARY:-}" ]; then
    docker cp "$SIPDECK_LIVE_BINARY" "$box:/usr/local/bin/sipdeck" >/dev/null || return 1
  fi
  if [ "$1" = music ]; then
    docker cp "${SIPDECK_LIVE_FAKEMA:?the part music needs a Linux build of ./test/fakema}" "$box:/usr/local/bin/fakema" >/dev/null || return 1
  fi
  docker start "$box" >/dev/null || return 1
  if [ "$1" = music ]; then
    docker exec -d "$box" fakema -http 0.0.0.0:18095 -token house-music-token-0123456789 || return 1
  fi

  # The recordings house.py listens for, converted by Asterisk itself.
  for _ in $(seq 30); do
    docker exec "$box" asterisk -rx 'core waitfullybooted' >/dev/null 2>&1 && break
    sleep 1
  done
  mkdir -p "$tmp/clips"
  for c in digits/7 digits/1 digits/2 ss-noservice vm-nobodyavail vm-password vm-intro; do
    docker exec "$box" asterisk -rx "file convert /usr/share/asterisk/sounds/en/$c.gsm /tmp/${c##*/}.ulaw" >/dev/null || return 1
    docker cp "$box:/tmp/${c##*/}.ulaw" "$tmp/clips/" >/dev/null || return 1
  done

  docker create --name "$phones" --network "$lan" \
    -e LAN_PBX="$(addr "$box" "$lan")" -e LINE_PBX="$(addr "$box" "$line")" -e AI_PBX="$(addr "$box" "$aiio")" -e SIP_TRACE="$logs" -e ONLY="${SIPDECK_LIVE_ONLY:-}" \
    "$python" python3 -u /house.py "$1" >/dev/null || return 1
  made+=("container:$phones")
  docker network connect "$line" "$phones" || return 1
  docker network connect "$aiio" "$phones" || return 1
  docker cp "$here/house.py" "$phones:/house.py" >/dev/null || return 1
  docker cp "$tmp/clips" "$phones:/clips" >/dev/null || return 1
  docker start -a "$phones" || rc=1
  # Nonsense from the simulated phones could make a check pass by accident.
  if docker logs "$box" 2>&1 | grep -q 'Dropping .* packet'; then
    echo "FAIL  Asterisk didn't understand a message from the simulated phones"
    rc=1
  fi
  if [ -n "$logs" ]; then
    mkdir -p "$logs"
    docker logs "$box" >"$logs/$1.log" 2>&1 || true
    docker cp "$phones:/trace.txt" "$logs/$1.sip" >/dev/null 2>&1 || true
  fi
  return $rc
}

failed=0
for p in $parts; do
  part "$p" || failed=1
  cleanup
done
finished=1
if [ $failed = 0 ]; then echo "All checks ok."; else echo "Some checks FAILED."; fi
exit $failed
