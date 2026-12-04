#!/usr/bin/env bash
# Disposable CI stack only. Never point this rehearsal at a shared database.
set -euo pipefail

cd "$(dirname "$0")/.."
if [[ "${CI:-}" != true ]]; then
  echo "Run on a disposable CI runner (CI=true), not a shared development host." >&2
  exit 2
fi
project="inhousesmoke-${GITHUB_RUN_ID:-$$}-${GITHUB_RUN_ATTEMPT:-1}"
compose=(docker compose --file scripts/compose.ci.yml --project-name "$project")
backup="$(mktemp)"
cleanup() {
  local status=$?
  trap - EXIT
  if [[ "$status" -ne 0 ]]; then
    "${compose[@]}" ps || true
    "${compose[@]}" logs --no-color api postgres || true
  fi
  "${compose[@]}" down --volumes --remove-orphans || true
  rm -f "$backup"
  exit "$status"
}
trap cleanup EXIT
export JWT_SECRET
JWT_SECRET="$(openssl rand -hex 32)"
password="$(openssl rand -hex 24)"
base=http://127.0.0.1:8080/api

"${compose[@]}" up --build -d
ready=false
for _ in {1..60}; do
  status="$(curl --silent --output /dev/null --write-out '%{http_code}' --max-time 2 "$base/me" || true)"
  if [[ "$status" == 401 ]]; then
    ready=true
    break
  fi
  sleep 2
done
if [[ "$ready" != true ]]; then
  echo "API failed to become ready." >&2
  exit 1
fi

register() {
  jq -n --arg name "$1" --arg email "$2" --arg password "$password"     '{name:$name,email:$email,password:$password}' |
    curl --silent --show-error --fail --max-time 10 -H 'Content-Type: application/json'       --data-binary @- "$base/auth/register"
}

creator="$(register 'CI Creator' 'creator@example.invalid')"
resolver="$(register 'CI Resolver' 'resolver@example.invalid')"
creator_id="$(jq -er '.data.id | strings | select(length > 0)' <<<"$creator")"
resolver_id="$(jq -er '.data.id | strings | select(length > 0)' <<<"$resolver")"
token="$(jq -n --arg email 'creator@example.invalid' --arg password "$password"   '{email:$email,password:$password}' |
  curl --silent --show-error --fail --max-time 10 -H 'Content-Type: application/json'     --data-binary @- "$base/auth/login" |
  jq -er '.data.token | strings | select(length > 0)')"
auth=(-H "Authorization: Bearer $token")

curl --silent --show-error --fail --max-time 10 "${auth[@]}" "$base/me" |
  jq -e --arg id "$creator_id" '.data.id == $id and .data.email == "creator@example.invalid"' >/dev/null

closes_at="$(date -u -d '+1 day' '+%Y-%m-%dT%H:%M:%SZ')"
resolves_at="$(date -u -d '+2 days' '+%Y-%m-%dT%H:%M:%SZ')"
market="$(jq -n --arg resolver "$resolver_id" --arg closes "$closes_at" --arg resolves "$resolves_at"   '{question:"CI smoke market?",description:"Disposable release test",category:"general",options:["YES","NO"],resolver_id:$resolver,initial_liquidity:100,closes_at:$closes,resolves_at:$resolves}' |
  curl --silent --show-error --fail --max-time 10 "${auth[@]}" -H 'Content-Type: application/json'     --data-binary @- "$base/markets")"
market_id="$(jq -er '.data.id | strings | select(length > 0)' <<<"$market")"
curl --silent --show-error --fail --max-time 10 "${auth[@]}" "$base/markets/$market_id" |
  jq -e --arg id "$market_id" '.data.id == $id and .data.status == "open"' >/dev/null

# Rehearse a logical backup and restore using generated CI data only.
"${compose[@]}" exec -T postgres pg_dump -U app --format=custom --no-owner --no-privileges inhousepredictor >"$backup"
"${compose[@]}" exec -T postgres createdb -U app inhousepredictor_restore
"${compose[@]}" exec -T postgres pg_restore -U app --exit-on-error --no-owner --no-privileges -d inhousepredictor_restore <"$backup"
restored_users="$("${compose[@]}" exec -T postgres psql -U app -d inhousepredictor_restore -tAc "SELECT count(*) FROM users WHERE email IN ('creator@example.invalid','resolver@example.invalid')")"
restored_markets="$("${compose[@]}" exec -T postgres psql -U app -d inhousepredictor_restore -tAc "SELECT count(*) FROM markets WHERE question = 'CI smoke market?'")"
[[ "$restored_users" == 2 && "$restored_markets" == 1 ]]

echo "Disposable API startup, account workflow, market creation, and database restore passed."
