#!/bin/sh
# Tests a built image: test/container.sh <image>
# UPSTREAM_IMAGE must answer HTTP on port 80.
set -eu
image=$1
upstream=${UPSTREAM_IMAGE:-traefik/whoami:v1.11}
id=hapm-test-$$

cleanup() {
    status=$?
    [ $status -eq 0 ] || docker logs "$id" 2>&1 | tail -40
    docker rm -f "$id" "$id-demo" >/dev/null 2>&1 || true
    docker volume rm "$id" >/dev/null 2>&1 || true
    docker network rm "$id" >/dev/null 2>&1 || true
}
trap cleanup EXIT

fail() { echo "FAIL: $*" >&2; exit 1; }
code() { curl -s --noproxy '*' -o /dev/null -m 5 -w '%{http_code}' -H "Host: $1" "http://127.0.0.1:$2/${3:-}" || true; }
ports() {
    http=$(docker port "$id" 80/tcp | head -1 | sed 's/.*://')
    admin=$(docker port "$id" 81/tcp | head -1 | sed 's/.*://')
}
wait_for() { # host port want [path]
    for _ in $(seq 60); do
        [ "$(code "$1" "$2" "${4:-}")" = "$3" ] && return 0
        sleep 0.5
    done
    fail "$1 on port $2 never returned $3"
}
in_hapm() { docker exec "$id" sh -c "PATH=/command:\$PATH; $1"; }

docker network create "$id" >/dev/null
docker run -d --name "$id" --network "$id" -v "$id:/data" \
    -p 127.0.0.1::80 -p 127.0.0.1::81 "$image" >/dev/null
ports

wait_for unknown.test "$http" 404
wait_for x "$admin" 200 healthz
wait_for demo.localhost "$http" 503
echo "ok: starts on an empty volume, although the demo upstream does not exist"

docker run -d --name "$id-demo" --network "$id" --network-alias demo "$upstream" >/dev/null
wait_for demo.localhost "$http" 200
echo "ok: finds the upstream once it appears"

for p in haproxy hapm; do
    pids=$(docker exec "$id" pidof "$p") || fail "$p is not running"
    for pid in $pids; do
        uid=$(docker exec "$id" sed -n 's/^Uid:[[:space:]]*\([0-9]*\).*/\1/p' "/proc/$pid/status")
        [ "$uid" != 0 ] || fail "$p runs as root"
    done
done
echo "ok: haproxy and hapm do not run as root"

in_hapm 's6-rc -d change hapm'
[ "$(code x "$admin" healthz)" = 000 ] || fail "hapm still answers after being stopped"
for _ in $(seq 100); do
    [ "$(code demo.localhost "$http")" = 200 ] || fail "traffic stopped with hapm"
done
in_hapm 's6-rc -u change hapm'
wait_for x "$admin" 200 healthz
echo "ok: traffic does not depend on hapm"

docker exec "$id" sh -c 'kill -9 $(pidof hapm)'
for _ in $(seq 100); do
    [ "$(code demo.localhost "$http")" = 200 ] || fail "traffic stopped when hapm crashed"
done
wait_for x "$admin" 200 healthz
echo "ok: hapm restarts after a crash without dropping traffic"

docker restart -t 20 "$id" >/dev/null
ports
wait_for demo.localhost "$http" 200
echo "ok: keeps its config across a restart"
