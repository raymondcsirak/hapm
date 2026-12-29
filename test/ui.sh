#!/bin/sh
# Tests the UI of a built image in Chrome: test/ui.sh <image>
set -eu
image=$1
upstream=${UPSTREAM_IMAGE:-traefik/whoami:v1.11}
id=hapm-ui-$$

cleanup() {
    docker rm -fv "$id" "$id-one" "$id-two" >/dev/null 2>&1 || true
    docker network rm "$id" >/dev/null 2>&1 || true
}
trap cleanup EXIT

docker network create "$id" >/dev/null
for name in one two; do
    docker run -d --name "$id-$name" --network "$id" --network-alias "$name" "$upstream" --name "$name" >/dev/null
done
docker run -d --name "$id" --network "$id" -p 127.0.0.1::80 -p 127.0.0.1::81 -p 127.0.0.1::443 -p 127.0.0.1::9000 \
    -e HAPM_ACME_DIRECTORY=https://127.0.0.1:1/ "$image" >/dev/null
for _ in $(seq 60); do
    HAPM_TOKEN=$(docker logs "$id" 2>&1 | sed -n 's/.*setup token: //p' | tail -1)
    [ -z "$HAPM_TOKEN" ] || break
    sleep 0.5
done
export HAPM_TOKEN
HAPM_URL=http://$(docker port "$id" 81/tcp | head -1)
HAPM_PROXY=http://$(docker port "$id" 80/tcp | head -1)
HAPM_HTTPS=$(docker port "$id" 443/tcp | head -1)
HAPM_TCP=http://$(docker port "$id" 9000/tcp | head -1)
export HAPM_TCP HAPM_URL HAPM_PROXY HAPM_HTTPS
cd "$(dirname "$0")/../web"
npm run e2e

docker exec "$id" hapm reset-password | grep -q '^new password: ' || { echo "FAIL: reset-password" >&2; exit 1; }
echo "ok: the password can be reset from the server"
