#!/usr/bin/env bash
# Disposable loopback-only test. Deployed browsers must use HTTPS.
set -euo pipefail
cd "$(dirname "$0")/.."
[[ "${CI:-}" == true ]] || { echo "Use only on a disposable CI runner." >&2; exit 2; }
project="inhousestaging-${GITHUB_RUN_ID:-$$}-${GITHUB_RUN_ATTEMPT:-1}"
compose=(docker compose --file scripts/compose.staging-ci.yml --project-name "$project")
jar="$(mktemp)"
appjar="$(mktemp)"
html="$(mktemp)"
cleanup() {
  local status=$?
  trap - EXIT
  "${compose[@]}" down --volumes --remove-orphans || true
  rm -f "$jar" "$appjar" "$html"
  exit "$status"
}
trap cleanup EXIT
export JWT_SECRET STAGING_GATE_SECRET STAGING_GATE_USER
JWT_SECRET="$(openssl rand -hex 32)"
STAGING_GATE_SECRET="$(openssl rand -hex 32)"
STAGING_GATE_USER="synthetic-ci"
password="$(openssl rand -hex 24)"
origin=http://localhost:8080

"${compose[@]}" up --build -d
status() {
  curl --silent --output /dev/null --write-out '%{http_code}' --max-time 5 "$@"
}
ready=false
for _ in {1..60}; do
  if [[ "$(status "$origin/" || true)" == 401 ]]; then ready=true; break; fi
  sleep 2
done
[[ "$ready" == true ]] || { echo "Private staging did not start." >&2; exit 1; }

# The dedicated image must refuse to start if both runtime markers are unset.
set +e
refusal="$(timeout 15s "${compose[@]}" run --rm --no-deps -e SPA_DIST_DIR= -e STAGING_DEMO= api 2>&1)"
refusal_status=$?
set -e
[[ "$refusal_status" == 1 && "$refusal" == *"staging artifact requires private staging configuration"* ]]

# Every delivered surface is private before the independent gate login.
[[ "$(status "$origin/markets")" == 401 ]]
[[ "$(status "$origin/api/me")" == 401 ]]
[[ "$(status -X POST "$origin/api/auth/register")" == 401 ]]
[[ "$(status "$origin/api/ws")" == 401 ]]

curl --silent --show-error --fail --max-time 10 --user "$STAGING_GATE_USER:$STAGING_GATE_SECRET" \
  --cookie-jar "$jar" --output "$html" "$origin/"
grep -q '<div id="root">' "$html"
asset="$(grep -o 'src="/assets/[^"]*\.js"' "$html" | head -1 | cut -d'"' -f2)"
[[ -n "$asset" ]]
[[ "$(status "$origin$asset")" == 401 ]]

# Extract cookies explicitly for this disposable HTTP loopback test only.
# The deployed browser automatically supplies Secure cookies over HTTPS.
gate="$(awk '$6 == "__Host-inhouse-staging" && $4 == "TRUE" {print $6 "=" $7}' "$jar")"
[[ -n "$gate" ]]
gate_header=(-H "Cookie: $gate")
[[ "$(status "${gate_header[@]}" "$origin/markets")" == 200 ]]
[[ "$(status "${gate_header[@]}" "$origin$asset")" == 200 ]]
[[ "$(status "${gate_header[@]}" "$origin/assets/missing.js")" == 404 ]]
[[ "$(status "${gate_header[@]}" "$origin/api/unknown-route")" == 404 ]]

fixture() {
  jq -n --arg email "$1" --arg password "$password" \
    '{name:"CI Synthetic",email:$email,password:$password}'
}
# Registration remains synthetic-only after authenticating at the gate.
[[ "$(fixture 'not-a-real-account@example.com' | status "${gate_header[@]}" \
      -H 'Content-Type: application/json' --data-binary @- "$origin/api/auth/register")" == 400 ]]
fixture 'creator@example.invalid' | curl --silent --show-error --fail --max-time 10 \
  "${gate_header[@]}" -H 'Content-Type: application/json' --data-binary @- "$origin/api/auth/register" \
  | jq -e '.data.email == "creator@example.invalid"' >/dev/null

token="$(jq -n --arg password "$password" '{email:"creator@example.invalid",password:$password}' \
  | curl --silent --show-error --fail --max-time 10 "${gate_header[@]}" \
    --cookie-jar "$appjar" -H 'Content-Type: application/json' --data-binary @- "$origin/api/auth/login" \
  | jq -er '.data.token | strings | select(length > 0)')"
app_cookie="$(awk '$6 == "inhousepredictor_token" && $4 == "TRUE" {print $6 "=" $7}' "$appjar")"
[[ -n "$app_cookie" ]]

curl --silent --show-error --fail --max-time 10 "${gate_header[@]}" -H "Authorization: Bearer $token" "$origin/api/me" \
  | jq -e '.data.email == "creator@example.invalid"' >/dev/null

# Verify a normal authenticated WebSocket handshake with both secure session
# cookies. curl times out because this is an upgraded live connection; require 101.
ws_status="$(curl --silent --output /dev/null --write-out '%{http_code}' --http1.1 --max-time 3 \
   -H "Cookie: $gate; $app_cookie" -H 'Origin: http://localhost:8080' \
   -H 'Connection: Upgrade' -H 'Upgrade: websocket' \
   -H 'Sec-WebSocket-Version: 13' -H "Sec-WebSocket-Key: $(openssl rand -base64 16)" \
   "$origin/api/ws" || true)"
[[ "$ws_status" == 101 ]]

echo "Private staging image, gate, deep links, auth, synthetic-only registration and WebSocket handshake passed."
