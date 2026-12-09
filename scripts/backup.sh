#!/usr/bin/env bash
# Back up a running JClaw stack: both databases (JClaw and chat), uploaded
# files (SeaweedFS) and .env (it holds JCLAW_SECRET_KEY, without which the
# stored chat and AI credentials cannot be decrypted).
#
#   scripts/backup.sh [output-dir]       # default: backups/jclaw-<timestamp>
#
# The stack keeps running. Set JCLAW_COMPOSE to override the compose command
# (default: "docker compose").
set -euo pipefail
cd "$(dirname "$0")/.."

dc() { ${JCLAW_COMPOSE:-docker compose} "$@"; }
out="${1:-backups/jclaw-$(date +%Y%m%d-%H%M%S)}"
umask 077
mkdir -p "$out"

for db in jclaw mattermost; do
  echo "==> database: $db"
  dc exec -T postgres pg_dump -U jclaw -d "$db" --format=custom > "$out/$db.dump"
done

echo "==> files (SeaweedFS)"
dc exec -T seaweedfs tar czf - -C /data . > "$out/files.tar.gz"

if [ -f .env ]; then
  cp .env "$out/env"
else
  echo "! .env not found: keep your JCLAW_SECRET_KEY safe yourself" >&2
fi

cat > "$out/MANIFEST" <<MANIFEST
jclaw_version=$(tr -d ' \n' < VERSION)
created_at=$(date -u +%Y-%m-%dT%H:%M:%SZ)
MANIFEST
du -sh "$out" | awk '{print "backup written: " $2 " (" $1 ")"}'
echo "It contains secrets (env). Store it somewhere safe."
