#!/bin/sh
# Prepares Mattermost for JClaw through its REST API: the first admin, the
# team, the JClaw bot and access tokens. Writes the values the JClaw services
# need to $STATE_FILE. Safe to run on every start.
set -eu

api="${MATTERMOST_URL:-http://mattermost:8065}/api/v4"
out="${STATE_FILE:-/var/lib/jclaw-state/mattermost.env}"
team="${JCLAW_TEAM_NAME:-jclaw}"
bot="${JCLAW_BOT_USERNAME:-jclaw}"

die() { echo "mattermost setup: $*" >&2; exit 1; }

# call METHOD PATH [JSON]: response body in $body, HTTP status in $status
tmp=$(mktemp)
trap 'rm -f "$tmp"' EXIT
call() {
  status=$(curl -sS -o "$tmp" -w '%{http_code}' -X "$1" "$api$2" \
    -H "Authorization: Bearer ${auth:-}" -H 'Content-Type: application/json' \
    ${3:+--data "$3"}) || die "request failed: $1 $2"
  body=$(cat "$tmp")
}
field() { printf '%s' "$body" | jq -r "$1 // empty"; }
ok() { case "$status" in 2??) return 0 ;; esac; return 1; }

i=0
until curl -sf "$api/system/ping" >/dev/null 2>&1; do
  i=$((i + 1)); [ "$i" -gt 90 ] && die "Mattermost is not reachable"
  sleep 2
done

login() {
  curl -sS -o /dev/null -D - -X POST "$api/users/login" -H 'Content-Type: application/json' \
    --data "$(jq -n --arg l "$JCLAW_ADMIN_USERNAME" --arg p "$JCLAW_ADMIN_PASSWORD" '{login_id:$l,password:$p}')" \
    | tr -d '\r' | sed -n 's/^[Tt]oken: //p'
}

auth=$(login)
if [ -z "$auth" ]; then
  # The first account created on a new Mattermost server becomes its system admin.
  call POST /users "$(jq -n --arg u "$JCLAW_ADMIN_USERNAME" --arg e "$JCLAW_ADMIN_EMAIL" --arg p "$JCLAW_ADMIN_PASSWORD" \
    '{username:$u,email:$e,password:$p}')"
  ok || die "could not create the admin user (HTTP $status): $body"
  auth=$(login)
  [ -n "$auth" ] || die "could not sign in as $JCLAW_ADMIN_USERNAME"
fi
call GET /users/me
admin_id=$(field .id)
case "$(field .roles)" in *system_admin*) ;; *) die "$JCLAW_ADMIN_USERNAME is not a Mattermost system admin" ;; esac

call GET "/teams/name/$team"
if ok; then
  team_id=$(field .id)
else
  call POST /teams "$(jq -n --arg n "$team" --arg d "${JCLAW_TEAM_DISPLAY_NAME:-JClaw}" '{name:$n,display_name:$d,type:"I"}')"
  ok || die "could not create team $team (HTTP $status): $body"
  team_id=$(field .id)
fi
call POST "/teams/$team_id/members" "$(jq -n --arg t "$team_id" --arg u "$admin_id" '{team_id:$t,user_id:$u}')"

call GET "/users/username/$bot"
if ok; then
  bot_id=$(field .id)
else
  call POST /bots "$(jq -n --arg u "$bot" --arg d "${JCLAW_BOT_DISPLAY_NAME:-JClaw AI}" '{username:$u,display_name:$d}')"
  ok || die "could not create bot $bot (HTTP $status): $body"
  bot_id=$(field .user_id)
fi
# JClaw manages users, channels and members through the bot, so it needs admin rights.
call PUT "/users/$bot_id/roles" '{"roles":"system_user system_admin"}'
ok || echo "mattermost setup: warning: could not make $bot a system admin (HTTP $status)" >&2
call POST "/teams/$team_id/members" "$(jq -n --arg t "$team_id" --arg u "$bot_id" '{team_id:$t,user_id:$u}')"

valid() {
  [ -n "$1" ] || return 1
  saved=$auth; auth=$1; call GET /users/me; auth=$saved
  ok
}
old() { [ -f "$out" ] && sed -n "s/^$1=//p" "$out" | head -n 1; }

bot_token=$(old JCLAW_BOT_TOKEN || true)
if ! valid "$bot_token"; then
  call POST "/users/$bot_id/tokens" '{"description":"jclaw"}'
  ok || die "could not create a bot token (HTTP $status): $body"
  bot_token=$(field .token)
fi
admin_token=$(old JCLAW_MM_ADMIN_TOKEN || true)
if ! valid "$admin_token"; then
  call POST "/users/$admin_id/tokens" '{"description":"jclaw-admin"}'
  ok || die "could not create an admin token (HTTP $status): $body"
  admin_token=$(field .token)
fi

umask 022
cat > "$out.tmp" <<ENV
JCLAW_BOT_TOKEN=$bot_token
JCLAW_BOT_USER_ID=$bot_id
JCLAW_BOT_USERNAME=$bot
MATTERMOST_BOT_TOKEN=$bot_token
MATTERMOST_BOT_USER_ID=$bot_id
MATTERMOST_BOT_USERNAME=$bot
JCLAW_MM_ADMIN_TOKEN=$admin_token
JCLAW_MM_TEAM_ID=$team_id
MM_TEAM_ID=$team_id
ENV
mv "$out.tmp" "$out"

# Put the admin on the JClaw staff roster (super_admin) and register the bot.
JCLAW_ADMIN_MM_USER_ID=$admin_id JCLAW_BOT_USER_ID=$bot_id JCLAW_BOT_USERNAME=$bot JCLAW_MM_TEAM_ID=$team_id \
  /usr/local/bin/jclaw-migrate -bootstrap-admin
echo "mattermost setup complete (team $team, bot $bot)"
