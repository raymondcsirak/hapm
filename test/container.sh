#!/bin/sh
# Tests a built image: test/container.sh <image>
# UPSTREAM_IMAGE must answer HTTP on port 80.
set -eu
image=$1
upstream=${UPSTREAM_IMAGE:-traefik/whoami:v1.11}
id=hapm-test-$$

jar=$(mktemp)
backup=$(mktemp)

cleanup() {
    status=$?
    [ $status -eq 0 ] || docker logs "$id" 2>&1 | grep -v 'setup token' | tail -40
    rm -f "$jar" "$backup"
    docker rm -f "$id" "$id-demo" >/dev/null 2>&1 || true
    docker volume rm "$id" >/dev/null 2>&1 || true
    docker network rm "$id" >/dev/null 2>&1 || true
}
trap cleanup EXIT

fail() { echo "FAIL: $*" >&2; exit 1; }
curl() { command curl -s --noproxy 127.0.0.1 "$@"; }
code() { curl -o /dev/null -m 5 -w '%{http_code}' -H "Host: $1" "http://127.0.0.1:$2/${3:-}" || true; }
published() { docker port "$1" "$2/tcp" | head -1 | sed 's/.*://'; }
ports() {
    http=$(published "$id" 80)
    admin=$(published "$id" 81)
}
wait_for() { # host port want [path]
    for _ in $(seq 60); do
        [ "$(code "$1" "$2" "${4:-}")" = "$3" ] && return 0
        sleep 0.5
    done
    fail "$1 on port $2 never returned $3"
}
api() { # method path [body]
    curl --fail-with-body -m 30 -b "$jar" -c "$jar" -X "$1" ${3:+-d "$3"} "http://127.0.0.1:$admin/api/v1$2" ||
        fail "$1 $2"
}
setup() {
    token=$(docker logs "$id" 2>&1 | sed -n 's/.*setup token: //p' | tail -1)
    api POST /setup "{\"token\": \"$token\", \"username\": \"ci\", \"password\": \"correct horse\"}" >/dev/null
}
in_hapm() { docker exec "$id" sh -c "PATH=/command:\$PATH; $1"; }
not_root() {
    for p in haproxy hapm; do
        pids=$(docker exec "$id" pidof "$p") || fail "$p is not running"
        for pid in $pids; do
            uid=$(docker exec "$id" sed -n 's/^Uid:[[:space:]]*\([0-9]*\).*/\1/p' "/proc/$pid/status")
            [ "$uid" != 0 ] || fail "$p runs as root"
        done
    done
}

# --- Docker network with published ports ---

start() {
    docker run -d --name "$id" --network "$id" -v "$id:/data" \
        -p 127.0.0.1::80 -p 127.0.0.1::81 "$image" >/dev/null
    ports
}
docker network create "$id" >/dev/null
begin=$(date +%s)
start
wait_for unknown.test "$http" 404
wait_for x "$admin" 200 healthz
took=$(($(date +%s) - begin))
[ "$took" -le 10 ] || fail "the first start took $took seconds"
setup
api POST /backends '{"name": "Demo", "servers": [{"address": "demo", "port": 80}]}' >/dev/null
api POST /hosts '{"domains": ["demo.localhost"], "backend_id": 1}' >/dev/null
wait_for demo.localhost "$http" 503
echo "ok: starts on an empty volume, and accepts an upstream that does not exist"

docker run -d --name "$id-demo" --network "$id" --network-alias demo -p 127.0.0.1::80 "$upstream" >/dev/null
wait_for demo.localhost "$http" 200
echo "ok: finds the upstream once it appears"

not_root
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

# A new container on the same volume, as after an image update.
docker rm -f "$id" >/dev/null
start
wait_for demo.localhost "$http" 200
wait_for x "$admin" 200 healthz
api GET /me >/dev/null
api GET /hosts | grep -q demo.localhost || fail "the host is gone"
echo "ok: hosts, users and sessions survive a new container"

docker exec "$id" sh -c 'cd /usr/share/licenses && grep -q "^HAProxy.*https://" haproxy/SOURCE && [ -s haproxy/gpl.txt ] && [ -s web/react/LICENSE ] && [ -s go/github.com/go-acme/lego/v5/LICENSE ]' ||
    fail "licences are missing"

# --- Backup, and restore on a new machine ---

api POST /backup '{"password": "correct horse", "backup_password": "backup password"}' >"$backup"
docker rm -f "$id" >/dev/null
docker volume rm "$id" >/dev/null
start
wait_for x "$admin" 200 healthz
token=$(docker logs "$id" 2>&1 | sed -n 's/.*setup token: //p' | tail -1)
curl --fail-with-body -m 30 -H "X-Setup-Token: $token" -F "backup_password=backup password" -F "file=@$backup" \
    "http://127.0.0.1:$admin/api/v1/restore" || fail "restore"
wait_for demo.localhost "$http" 200
wait_for x "$admin" 200 healthz
api POST /login '{"username": "ci", "password": "correct horse"}' >/dev/null
api GET /hosts | grep -q demo.localhost || fail "the host is not restored"
[ -z "$(docker exec "$id" sh -c 'ls -d /data/restore* 2>/dev/null')" ] || fail "restore left files behind"
echo "ok: a backup restores everything on a new machine"

# --- DNS that never answers ---

docker rm -f "$id" >/dev/null
docker run -d --name "$id" --network "$id" --dns 192.0.2.1 -v "$id:/data" \
    -p 127.0.0.1::80 -p 127.0.0.1::81 "$image" >/dev/null
ports
wait_for x "$admin" 200 healthz
begin=$(date +%s)
api POST /backends '{"name": "Missing", "servers": [{"address": "missing1", "port": 80}, {"address": "missing2", "port": 80}, {"address": "missing3", "port": 80}]}' >/dev/null
took=$(($(date +%s) - begin))
[ "$took" -le 5 ] || fail "a change took $took seconds with three unknown names"
echo "ok: names that do not resolve do not hold up a change"

# --- A machine that blocks signals between processes, as some AppArmor profiles do ---

cat >"$backup" <<'EOF'
{"defaultAction": "SCMP_ACT_ALLOW", "syscalls": [{"names": ["kill"], "action": "SCMP_ACT_ERRNO", "errnoRet": 13}]}
EOF
docker rm -f "$id" >/dev/null
docker volume rm "$id" >/dev/null
docker run -d --name "$id" --network "$id" --security-opt "seccomp=$backup" -v "$id:/data" \
    -p 127.0.0.1::80 -p 127.0.0.1::81 "$image" >/dev/null
ports
wait_for x "$admin" 200 healthz
setup
api POST /hosts '{"domains": ["demo.localhost"], "backend": {"name": "Demo", "servers": [{"address": "demo", "port": 80}]}}' >/dev/null
wait_for demo.localhost "$http" 200
api POST /access-lists '{"name": "Nobody", "rules": [{"action": "deny", "source": "0.0.0.0/0"}]}' >/dev/null
api PUT /hosts/1 '{"domains": ["demo.localhost"], "backend_id": 1, "access_list_id": 1}' >/dev/null
for _ in $(seq 100); do
    [ "$(code demo.localhost "$http")" = 403 ] || fail "an old process still serves the old rules"
done
[ "$(api GET /warnings | tr -d '[:space:]')" = "[]" ] || fail "an old process could not be stopped"
for _ in $(seq 60); do # it waits for open connections
    [ "$(docker exec "$id" pidof haproxy | wc -w)" -gt 2 ] || break
    sleep 0.5
done
[ "$(docker exec "$id" pidof haproxy | wc -w)" -eq 2 ] || fail "old processes pile up"
echo "ok: old processes stop without signals"

processes() { docker exec "$id" pidof haproxy | wc -w; }
access() { api PUT /hosts/1 "{\"domains\": [\"demo.localhost\"], \"backend_id\": 1, \"access_list_id\": $1}" >/dev/null; }
hold() { # access lists: two changes that leave an old process each, with an open connection
    for list in "$@"; do
        docker exec -d "$id" sh -c 'sleep 300 | nc 127.0.0.1 9000'
        sleep 0.5
        access $list
    done
    [ "$(processes)" -eq 4 ] || fail "$(processes) processes instead of 4"
}
crash() { # the current process
    in_hapm 'master() { echo "$1" | socat -t5 - UNIX-CONNECT:/run/hapm/master.sock; }
        master "expert-mode on; @!$(master "show proc" | awk "\$2 == \"worker\" && \$3 == 0 { print \$1 }") debug dev exit 1"'
}
api POST /services '{"name": "Demo", "port": 9000, "backend_id": 1}' >/dev/null
hold 0 1
for _ in $(seq 40); do
    [ "$(code demo.localhost "$http")" = 403 ] || fail "an old process with an open connection still takes requests"
done
crash
access 0
for _ in $(seq 40); do
    [ "$(code demo.localhost "$http")" = 200 ] || fail "requests get lost after a crash and a change"
done
[ "$(processes)" -eq 2 ] || fail "$(processes) processes after a crash and a change"
hold 1 0
crash
[ "$(code demo.localhost "$http")" = 000 ] || fail "the current process did not crash"
wait_for demo.localhost "$http" 200
[ "$(processes)" -eq 2 ] || fail "$(processes) processes after a crash"
echo "ok: recovers from a crash while old processes have open connections"

api POST /services '{"name": "Second", "port": 9001, "backend_id": 1}' >/dev/null
docker exec -d "$id" sh -c 'sleep 300 | nc 127.0.0.1 9000'
sleep 0.5
api DELETE /services/2 >/dev/null
api POST /services '{"name": "Second", "port": 9001, "backend_id": 1}' >/dev/null
for _ in $(seq 20); do
    docker exec "$id" sh -c 'printf "GET / HTTP/1.0\r\n\r\n" | nc -w 5 127.0.0.1 9001' | grep -q '200 OK' || fail "port 9001 does not answer"
done
echo "ok: a port can come back while an old process still has it"

# --- Host networking: needs port 80 on this machine ---

docker rm -f "$id" >/dev/null
docker volume rm "$id" >/dev/null
http=80
admin=8181
docker run -d --name "$id" --network host -e HAPM_ADMIN_ADDR=127.0.0.1:$admin -v "$id:/data" "$image" >/dev/null
wait_for unknown.test "$http" 404
wait_for x "$admin" 200 healthz
setup
api POST /backends "{\"name\": \"Demo\", \"servers\": [{\"address\": \"127.0.0.1\", \"port\": $(published "$id-demo" 80)}]}" >/dev/null
api POST /hosts '{"domains": ["demo.localhost"], "backend_id": 1}' >/dev/null
wait_for demo.localhost "$http" 200
not_root
other=$(hostname -I 2>/dev/null | cut -d' ' -f1)
[ -z "$other" ] || [ "$(command curl -s --noproxy "$other" -o /dev/null -m 5 -w '%{http_code}' "http://$other:$admin/healthz" || true)" = 000 ] ||
    fail "the admin port ignores HAPM_ADMIN_ADDR"
echo "ok: works with host networking, without root"
