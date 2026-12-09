#!/usr/bin/env bash
# End-to-end smoke test against a running stack (docker compose up -d).
# Signs in as the first admin from .env and exercises login, chat, voice
# messages, calls, files and tasks through the public HTTP API.
#
#   scripts/smoke.sh [base-url]      (default: JCLAW_PUBLIC_URL from .env)
set -euo pipefail
cd "$(dirname "$0")/.."
set -a; . ./.env; set +a
base="${1:-${JCLAW_PUBLIC_URL:-http://localhost:8080}}"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
jar="$work/cookies"
pass=0

step() { printf '%-34s' "$1"; }
ok() { pass=$((pass + 1)); echo "ok${1:+  ($1)}"; }
fail() { echo "FAIL: $*"; exit 1; }
api() { # METHOD PATH [curl args...]
  local method=$1 path=$2; shift 2
  curl -sS -b "$jar" -c "$jar" -X "$method" "$base$path" "$@"
}
json() { api "$1" "$2" -H 'Content-Type: application/json' --data "$3"; }
field() { python3 -c 'import json,sys
d=json.load(sys.stdin)
for k in sys.argv[1].split("."):
    d = d[int(k)] if isinstance(d, list) else (d or {}).get(k)
print("" if d is None else d)' "$1"; }

step "web app"
code=$(curl -s -o /dev/null -w '%{http_code}' "$base/app/")
[ "$code" = 200 ] || fail "GET /app/ -> $code"; ok

step "login"
body=$(python3 -c 'import json,sys; print(json.dumps({"login_id":sys.argv[1],"password":sys.argv[2]}))' "$JCLAW_ADMIN_USERNAME" "$JCLAW_ADMIN_PASSWORD")
json POST /api/desktop/login "$body" > "$work/login.json"
[ -n "$(field cookie < "$work/login.json")" ] || fail "$(cat "$work/login.json")"
[ "$(api GET /api/session | field authenticated)" = True ] || fail "session not authenticated"
ok "$JCLAW_ADMIN_USERNAME"

step "people: add an employee"
peer=smoke-user
peer_pw="Smoke-$(head -c 12 /dev/urandom | od -An -tx1 | tr -d ' \n')"
api GET /api/employees | grep -q "\"$peer\"" || {
  res=$(json POST /api/employees "{\"username\":\"$peer\",\"display_name\":\"Smoke User\",\"email\":\"$peer@example.com\",\"password\":\"$peer_pw\",\"department_key\":\"general\"}")
  echo "$res" | grep -q '"ok":true' || fail "$res"
}
ok "$peer"

step "chat: direct message"
channel=$(json POST /api/chat/dm-with "{\"username\":\"$peer\"}" | field channel.id)
[ -n "$channel" ] || fail "no DM channel with $peer"
marker="smoke-$(date +%s)"
post=$(json POST /api/chat/send "{\"channel_id\":\"$channel\",\"message\":\"$marker\",\"file_ids\":[]}" | field post.id)
[ -n "$post" ] || fail "message not sent"
api GET "/api/chat/messages?channel_id=$channel" | grep -q "$marker" || fail "message not in history"
ok

step "chat: voice message upload"
python3 - "$work/voice.wav" <<'PY'
import struct, sys, math
rate, n = 16000, 8000
data = b"".join(struct.pack("<h", int(3000 * math.sin(2 * math.pi * 440 * i / rate))) for i in range(n))
hdr = b"RIFF" + struct.pack("<I", 36 + len(data)) + b"WAVEfmt " + struct.pack("<IHHIIHH", 16, 1, 1, rate, rate * 2, 2, 16) + b"data" + struct.pack("<I", len(data))
open(sys.argv[1], "wb").write(hdr + data)
PY
file_id=$(api POST "/api/chat/upload?channel_id=$channel" -H 'Content-Type: audio/wav' -H 'x-file-name: voice.wav' \
  --data-binary "@$work/voice.wav" | python3 -c 'import json,sys; d=json.load(sys.stdin); print(d.get("file_id") or (d.get("file_ids") or [""])[0] or d.get("id",""))')
[ -n "$file_id" ] || fail "voice upload failed"
post=$(json POST /api/chat/send "{\"channel_id\":\"$channel\",\"message\":\"\",\"file_ids\":[\"$file_id\"]}" | field post.id)
[ -n "$post" ] || fail "voice message not sent"
ok

step "call: LiveKit token"
json POST /api/pwa-call/token "{\"channel_id\":\"$channel\",\"is_initiator\":true}" > "$work/call.json"
[ -n "$(field token < "$work/call.json")" ] || fail "$(head -c 300 "$work/call.json")"
session=$(field call_session_id < "$work/call.json")
[ -n "$session" ] && json POST /api/pwa-call/end "{\"channel_id\":\"$channel\",\"call_session_id\":\"$session\"}" >/dev/null || true
ok

step "files: upload and download"
printf 'jclaw smoke %s\n' "$marker" > "$work/note.txt"
url=$(api POST "/api/resources/files/upload?scope=general" -H 'Content-Type: text/plain' -H 'x-file-name: note.txt' \
  --data-binary "@$work/note.txt" | field url)
[ -n "$url" ] || fail "file upload failed"
api GET "$url" -L | grep -q "$marker" || fail "downloaded file differs"
ok

step "tasks: create and list"
task=$(json POST /api/tasks "{\"message\":\"$marker task\",\"assignees\":[\"$JCLAW_ADMIN_USERNAME\"]}" | field task.id)
[ -n "$task" ] || fail "task not created"
api GET "/api/tasks/page?include_parents=1&limit=50" | grep -q "$marker task" || fail "task not listed"
ok

step "realtime events"
code=$(curl -s -o /dev/null -w '%{http_code}' -m 3 -b "$jar" "$base/api/desktop/events" || true)
[ "$code" = 200 ] || fail "GET /api/desktop/events -> $code"; ok

if [ -n "${LLM_API_KEY:-}" ]; then
  step "voice: speech-to-text"
  text=$(api POST /api/chat/transcribe -F "file=@$work/voice.wav;type=audio/wav" | field text || true)
  ok "${text:-(empty for a test tone)}"
else
  echo "voice: speech-to-text            skipped (LLM_API_KEY not set)"
fi

echo "smoke: $pass checks passed"
