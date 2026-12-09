#!/usr/bin/env bash
# End-to-end smoke test: start the full stack in an isolated compose project,
# create the admin through the public URL, log in, check health, tear down.
#
#   scripts/smoke.sh           # build, test, remove everything
#   KEEP=1 scripts/smoke.sh    # leave the stack running afterwards
set -euo pipefail
cd "$(dirname "$0")/.."

project="jclaw-smoke"
port="${SMOKE_PORT:-18080}"
envfile="$(mktemp -t jclaw-smoke-env.XXXXXX)"
jar="$(mktemp -t jclaw-smoke-cookies.XXXXXX)"
jar2="$(mktemp -t jclaw-smoke-cookies2.XXXXXX)"
work="$(mktemp -d -t jclaw-smoke-work.XXXXXX)"
secret() { head -c 512 /dev/urandom | LC_ALL=C tr -dc "A-Za-z0-9" | cut -c1-24; }
token="$(secret)"

sed 's/=change-me$/=__SECRET__/' .env.example | while IFS= read -r l; do
  [ "${l#*=}" = "__SECRET__" ] && l="${l%%=*}=$(secret)"
  printf '%s\n' "$l"
done > "$envfile"
{
  echo "JCLAW_SETUP_TOKEN=$token"
  echo "JCLAW_HTTP_PORT=$port"
  echo "JCLAW_HTTPS_PORT=$((port + 1))"
  echo "JCLAW_PUBLIC_URL=http://localhost:$port"
} >> "$envfile"

# A stand-in LLM (OpenAI-compatible streaming) so the AI assistant can be
# tested without a real API key. It reuses the Caddy image.
caddy_image="$(sed -n 's/^ *image: \(caddy:.*\)$/\1/p' compose.yaml | head -1)"
cat > "$work/compose.smoke.yaml" <<EOF
services:
  mock-llm:
    image: $caddy_image
    networks: [edge]
    configs:
      - source: mock-llm
        target: /etc/caddy/Caddyfile
configs:
  mock-llm:
    content: |
      :8080 {
        handle /v1/chat/completions {
          header Content-Type text/event-stream
          respond \`data: {"choices":[{"delta":{"content":"こんにちは、"}}]}

      data: {"choices":[{"delta":{"content":"JClaw AI です"}}]}

      data: [DONE]

      \` 200
        }
        respond 404
      }
EOF

dc() { docker compose -p "$project" -f compose.yaml -f "$work/compose.smoke.yaml" --env-file "$envfile" "$@"; }
cleanup() {
  status=$?
  if [ $status -ne 0 ]; then dc logs --tail 60 jclaw mattermost >&2 || true; fi
  if [ "${KEEP:-0}" != "1" ]; then dc down -v --remove-orphans >/dev/null 2>&1 || true; fi
  [ -n "${sse_pid:-}" ] && kill "$sse_pid" 2>/dev/null || true
  rm -rf "$envfile" "$jar" "$jar2" "$work"
  exit $status
}
trap cleanup EXIT

echo "==> docker compose up"
dc up -d --build --wait --wait-timeout 600

base="http://localhost:$port"
api() { curl -sS -b "$jar" -c "$jar" -H 'X-JClaw-Request: 1' -H 'Content-Type: application/json' "$@"; }
api2() { curl -sS -b "$jar2" -c "$jar2" -H 'X-JClaw-Request: 1' -H 'Content-Type: application/json' "$@"; }
field() { grep -o "\"$1\":\"[^\"]*\"" | head -1 | cut -d'"' -f4; } # first string value of a JSON key
expect() { # expect <description> <needle> <haystack>
  if printf '%s' "$3" | grep -q -- "$2"; then echo "ok   $1"; else echo "FAIL $1: $3" >&2; exit 1; fi
}

expect "web UI served"            '<div id="root">' "$(curl -sS "$base/")"
expect "instance needs setup"     '"needs_setup":true' "$(api "$base/api/instance")"
expect "setup rejects bad token"  'invalid_setup_token' \
  "$(api -X POST "$base/api/setup" -d '{"username":"taro","password":"smoke-password-1","setup_token":"wrong"}')"
setup_body="$(printf '{"username":"taro","display_name":"山田 太郎","password":"smoke-password-1","setup_token":"%s"}' "$token")"
expect "setup creates admin"      '"role":"admin"' "$(api -X POST "$base/api/setup" -d "$setup_body")"
expect "session works"            '"username":"taro"' "$(api "$base/api/me")"
expect "admin creates member"     '"role":"member"' \
  "$(api -X POST "$base/api/admin/users" -d '{"username":"hanako","password":"smoke-password-2"}')"
api -X POST "$base/api/auth/logout" >/dev/null
expect "logged out"               'unauthenticated' "$(api "$base/api/me")"
expect "member can log in"        '"username":"hanako"' \
  "$(api -X POST "$base/api/auth/login" -d '{"username":"hanako","password":"smoke-password-2"}')"

echo "==> waiting for Mattermost (slow under amd64 emulation)"
for _ in $(seq 1 60); do
  h="$(api "$base/api/health")"
  printf '%s' "$h" | grep -q '"chat":"ok"' && break
  sleep 5
done
expect "health: database"         '"database":"ok"' "$h"
expect "health: valkey"           '"valkey":"ok"' "$h"
expect "health: chat (Mattermost)" '"chat":"ok"' "$h"

echo "==> chat"
api2 -X POST "$base/api/auth/login" -d '{"username":"taro","password":"smoke-password-1"}' >/dev/null
chans="$(api2 "$base/api/chat/channels")"
expect "default channels renamed"  '"display_name":"全体"' "$chans"
channel="$(api2 -X POST "$base/api/chat/channels" -d '{"display_name":"開発","purpose":"smoke"}')"
expect "admin creates channel"     '"display_name":"開発"' "$channel"
cid="$(printf '%s' "$channel" | field id)"
expect "member finds channel"      '"開発"' "$(api "$base/api/chat/channels/browse")"
api -X POST "$base/api/chat/channels/$cid/join" >/dev/null

curl -sSN -b "$jar2" "$base/api/chat/events" > "$work/events" &
sse_pid=$!
sleep 2
expect "member posts"              '"message":"こんにちは、開発チーム"' \
  "$(api -X POST "$base/api/chat/channels/$cid/posts" -d '{"message":"こんにちは、開発チーム"}')"
posts="$(api2 "$base/api/chat/channels/$cid/posts")"
expect "admin reads post"          '"username":"hanako"' "$posts"
for _ in $(seq 1 20); do grep -q 'こんにちは、開発チーム' "$work/events" && break; sleep 0.5; done
expect "live event delivered"      '"type":"post_created"' "$(cat "$work/events")"
kill "$sse_pid" 2>/dev/null || true; sse_pid=""

taro_id="$(api2 "$base/api/me" | field id)"
dm="$(api -X POST "$base/api/chat/direct" -d "{\"user_id\":\"$taro_id\"}")"
expect "member opens DM"           '"username":"taro"' "$dm"
dmid="$(printf '%s' "$dm" | field id)"
api -X POST "$base/api/chat/channels/$dmid/posts" -d '{"message":"DM test"}' >/dev/null
expect "admin sees DM"             '"username":"hanako"' "$(api2 "$base/api/chat/channels")"

printf 'hello file' > "$work/note.txt"
up="$(curl -sS -b "$jar" -H 'X-JClaw-Request: 1' -F "file=@$work/note.txt" "$base/api/chat/channels/$cid/files")"
expect "file uploaded"             '"name":"note.txt"' "$up"
fid="$(printf '%s' "$up" | field id)"
api -X POST "$base/api/chat/channels/$cid/posts" -d "{\"message\":\"\",\"file_ids\":[\"$fid\"]}" >/dev/null
expect "file downloads"            'hello file' "$(curl -sS -b "$jar2" "$base/api/chat/files/$fid")"
expect "file forced to download"   'attachment' "$(curl -sS -D - -o /dev/null -b "$jar2" "$base/api/chat/files/$fid")"

echo "==> AI assistant"
expect "AI listed for DMs"         '"username":"jclaw-ai"' "$(api "$base/api/chat/users")"
expect "member cannot read AI settings" 'forbidden' "$(api "$base/api/admin/ai")"
ai_body='{"enabled":true,"protocol":"openai","base_url":"http://mock-llm:8080/v1","model":"smoke-model","api_key":"sk-smoke"}'
expect "AI connection test"        '"ok":true' "$(api2 -X POST "$base/api/admin/ai/test" -d "$ai_body")"
expect "AI settings saved"         '"has_api_key":true' "$(api2 -X PUT "$base/api/admin/ai" -d "$ai_body")"
aidm="$(api -X POST "$base/api/chat/direct" -d '{"user_id":"ai"}' | field id)"
api -X POST "$base/api/chat/channels/$aidm/posts" -d '{"message":"自己紹介して"}' >/dev/null
for _ in $(seq 1 40); do
  r="$(api "$base/api/chat/channels/$aidm/posts")"; printf '%s' "$r" | grep -q 'こんにちは、JClaw AI です"' && break; sleep 0.5
done
expect "AI replies in DM"          'こんにちは、JClaw AI です"' "$r"
api -X POST "$base/api/chat/channels/$cid/posts" -d '{"message":"@ai 今日の議題は？"}' >/dev/null
for _ in $(seq 1 40); do
  r="$(api "$base/api/chat/channels/$cid/posts")"; printf '%s' "$r" | grep -q '"bot":true' && break; sleep 0.5
done
expect "AI replies to mention"     'こんにちは、JClaw AI です"' "$r"

echo "==> data survives a restart"
dc restart jclaw seaweedfs >/dev/null
dc up -d --wait --wait-timeout 300 >/dev/null
expect "member still exists"      '"username":"hanako"' \
  "$(api -X POST "$base/api/auth/login" -d '{"username":"hanako","password":"smoke-password-2"}')"
for _ in $(seq 1 30); do
  h="$(api "$base/api/health")"; printf '%s' "$h" | grep -q '"chat":"ok"' && break; sleep 2
done
expect "messages survive restart"  'こんにちは、開発チーム' "$(api "$base/api/chat/channels/$cid/posts")"

echo "==> admin console"
expect "admin lists channels"      '"display_name":"開発"' "$(api2 "$base/api/admin/channels")"
expect "member cannot list all"    'forbidden' "$(api "$base/api/admin/channels")"

echo "==> backup, wipe everything, restore"
export JCLAW_COMPOSE="docker compose -p $project -f compose.yaml -f $work/compose.smoke.yaml --env-file $envfile"
scripts/backup.sh "$work/backup" > "$work/backup.log" 2>&1 || { cat "$work/backup.log" >&2; exit 1; }
expect "backup written"            'jclaw.dump mattermost.dump' "$(cd "$work/backup" && ls *.dump | tr '\n' ' ')"
api -X POST "$base/api/chat/channels/$cid/posts" -d '{"message":"after-backup"}' >/dev/null
dc down -v >/dev/null 2>&1
dc up -d --wait --wait-timeout 600 >/dev/null 2>&1
expect "stack is empty after wipe" '"needs_setup":true' "$(api "$base/api/instance")"
scripts/restore.sh "$work/backup" --yes > "$work/restore.log" 2>&1 || { cat "$work/restore.log" >&2; exit 1; }
expect "accounts restored"         '"username":"hanako"' \
  "$(api -X POST "$base/api/auth/login" -d '{"username":"hanako","password":"smoke-password-2"}')"
for _ in $(seq 1 60); do
  h="$(api "$base/api/health")"; printf '%s' "$h" | grep -q '"chat":"ok"' && break; sleep 2
done
expect "chat healthy after restore" '"chat":"ok"' "$h"
r="$(api "$base/api/chat/channels/$cid/posts")"
expect "messages restored"         'こんにちは、開発チーム' "$r"
if printf '%s' "$r" | grep -q after-backup; then echo "FAIL post made after the backup came back" >&2; exit 1; fi
echo "ok   later posts are gone"
expect "files restored"            'hello file' "$(curl -sS -b "$jar" "$base/api/chat/files/$fid")"

echo "==> ports: only Caddy is published"
published="$(dc ps --format '{{.Service}}{{range .Publishers}}{{if .PublishedPort}} {{.PublishedPort}}{{end}}{{end}}' \
  | awk 'NF > 1 {print $1}' | sort -u | tr '\n' ' ')"
expect "only caddy publishes ports" '^caddy $' "$published"

echo "smoke test passed"
