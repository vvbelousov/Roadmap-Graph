#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")/.."
state=$(mktemp -d)
port=$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1])')
export ROADMAP_ADDR="127.0.0.1:$port"
export ROADMAP_DB="$state/roadmap.db"
export ROADMAP_STATIC="$PWD/frontend/dist"
export ROADMAP_PASSWORD="$(python3 -c 'import secrets; print(secrets.token_urlsafe(24))')"
export ROADMAP_COOKIE_SECURE=false ROADMAP_DEMO=false
export ROADMAP_TEST_URL="http://$ROADMAP_ADDR" ROADMAP_TEST_PASSWORD="$ROADMAP_PASSWORD"
unset ROADMAP_TRACKER_TOKEN ROADMAP_USERS_FILE

backend/roadmap > "$state/server.log" 2>&1 &
server_pid=$!
cleanup() {
  kill "$server_pid" 2>/dev/null || true
  wait "$server_pid" 2>/dev/null || true
  rm -rf "$state"
}
trap cleanup EXIT

for ((attempt=0; attempt<80; attempt++)); do
  if curl --noproxy '*' -fsS "$ROADMAP_TEST_URL/healthz" >/dev/null 2>&1; then
    npm --prefix frontend run test:e2e -- "$@"
    exit
  fi
  if ! kill -0 "$server_pid" 2>/dev/null; then break; fi
  sleep 0.1
done
cat "$state/server.log" >&2
exit 1
