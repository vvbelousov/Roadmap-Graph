#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")/.."
state=$(mktemp -d)
project="roadmap-verify-$(python3 -c 'import secrets; print(secrets.token_hex(8))')"
export ROADMAP_PASSWORD="$(python3 -c 'import secrets; print(secrets.token_urlsafe(24))')"
export ROADMAP_COOKIE_SECURE=false ROADMAP_DEMO=false
unset ROADMAP_BIND_IP ROADMAP_TRACKER_TOKEN ROADMAP_USERS_FILE
compose=(docker compose --env-file /dev/null --project-name "$project")
base=http://127.0.0.1:8080
cleanup() {
  "${compose[@]}" down --volumes >/dev/null
  rm -rf "$state"
}
trap cleanup EXIT

wait_for_app() {
  for ((attempt=0; attempt<60; attempt++)); do
    if curl --noproxy '*' -fsS "$base/healthz" >/dev/null 2>&1; then return; fi
    sleep 1
  done
  "${compose[@]}" logs roadmap >&2
  return 1
}
request() {
  curl --noproxy '*' -fsS --cookie "$state/cookies" --cookie-jar "$state/cookies" "$@"
}
login() {
  request -H 'Content-Type: application/json' --data "$(jq -nc --arg password "$ROADMAP_PASSWORD" '{password: $password}')" "$base/api/auth/login" |
    jq -er .csrf_token
}

mkdir "$state/fixture"
(
  cd backend
  ROADMAP_TEST_V4_BACKUP_PATH="$state/fixture/roadmap.db" go test ./internal/server -run '^TestTrackerBackupRestore$/^v4$' -count=1
)
# Freeze Tracker operations while exercising the container upgrade and archive restore.
python3 - "$state/fixture/roadmap.db" <<'PYTHON'
import sqlite3
import sys

with sqlite3.connect(sys.argv[1]) as db:
    db.execute("UPDATE tracker_connection SET config=json_set(config,'$.enabled',json('false'))")
PYTHON
"${compose[@]}" build
tar -C "$state/fixture" -czf - roadmap.db |
  "${compose[@]}" run --rm -T --no-deps --entrypoint tar roadmap --no-same-owner -C /data -xzf -
"${compose[@]}" up --detach
wait_for_app
test "$("${compose[@]}" port roadmap 8080)" = '127.0.0.1:8080'
csrf=$(login)
request -H "X-CSRF-Token: $csrf" -H 'Content-Type: application/json' \
  --data '{"name":"Backup fixture","slug":"backup-fixture","color":"#5588ff"}' "$base/api/projects" > "$state/project.json"

tracker_snapshot() {
  request "$base/api/tracker" |
    jq -Se '{records, outbox, publications} | select((.records | length) == 3 and
      ([.records[] | select(.state == "conflict" and .conflict_token != "")] | length) == 1 and
      ([.outbox[].kind] | sort) == ["links", "publish", "update"] and
      (.publications | length) == 1 and .publications[0].state == "outcome_unknown")'
}
tracker_snapshot > "$state/tracker-before.json"
tracker_project=$(jq -er '.records[0].project_id' "$state/tracker-before.json")
request "$base/api/projects/$tracker_project/tracker" | jq -Se '.config' > "$state/mapping-before.json"

"${compose[@]}" stop roadmap
"${compose[@]}" run --rm -T --no-deps --entrypoint tar roadmap -C /data -czf - . > "$state/backup.tar.gz"
"${compose[@]}" down --volumes
"${compose[@]}" run --rm -T --no-deps --entrypoint tar roadmap --no-same-owner -C /data -xzf - < "$state/backup.tar.gz"
"${compose[@]}" up --detach
wait_for_app
login >/dev/null
request "$base/api/graph" | jq -e --arg id "$(jq -er .id "$state/project.json")" '.projects | any(.id == $id)'

tracker_snapshot > "$state/tracker-after.json"
cmp "$state/tracker-before.json" "$state/tracker-after.json"

request "$base/api/projects/$tracker_project/tracker" | jq -Se '.config' > "$state/mapping-after.json"
cmp "$state/mapping-before.json" "$state/mapping-after.json"
