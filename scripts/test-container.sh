#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")/.."
state=$(mktemp -d)
project="roadmap-verify-$(python3 -c 'import secrets; print(secrets.token_hex(8))')"
export ROADMAP_PASSWORD="$(python3 -c 'import secrets; print(secrets.token_urlsafe(24))')"
export ROADMAP_COOKIE_SECURE=false ROADMAP_DEMO=false
unset ROADMAP_BIND_IP ROADMAP_TRACKER_TOKEN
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

"${compose[@]}" up --build --detach
wait_for_app
test "$("${compose[@]}" port roadmap 8080)" = '127.0.0.1:8080'
csrf=$(login)
request -H "X-CSRF-Token: $csrf" -H 'Content-Type: application/json' \
  --data '{"name":"Backup fixture","slug":"backup-fixture","color":"#5588ff"}' "$base/api/projects" > "$state/project.json"

"${compose[@]}" stop roadmap
"${compose[@]}" run --rm -T --no-deps --entrypoint tar roadmap -C /data -czf - . > "$state/backup.tar.gz"
"${compose[@]}" down --volumes
"${compose[@]}" run --rm -T --no-deps --entrypoint tar roadmap --no-same-owner -C /data -xzf - < "$state/backup.tar.gz"
"${compose[@]}" up --detach
wait_for_app
login >/dev/null
request "$base/api/graph" | jq -e --arg id "$(jq -er .id "$state/project.json")" '.projects | any(.id == $id)'
