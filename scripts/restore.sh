#!/usr/bin/env bash
# Restore a backup made by scripts/backup.sh into this stack. Everything
# currently stored is replaced.
#
#   scripts/restore.sh <backup-dir> [--yes]
#
# .env is not overwritten: restore it from <backup-dir>/env first if this is
# a new machine. JCLAW_SECRET_KEY must match the one used for the backup.
# Set JCLAW_COMPOSE to override the compose command (default: "docker compose").
set -euo pipefail
cd "$(dirname "$0")/.."

dir="${1:-}"
[ -n "$dir" ] && [ -f "$dir/jclaw.dump" ] || { sed -n '2,10p' "$0"; exit 2; }
dc() { ${JCLAW_COMPOSE:-docker compose} "$@"; }

if [ -f "$dir/env" ] && [ -f .env ]; then
  want="$(grep '^JCLAW_SECRET_KEY=' "$dir/env" | cut -d= -f2-)"
  have="$(grep '^JCLAW_SECRET_KEY=' .env | cut -d= -f2-)"
  if [ "$want" != "$have" ]; then
    echo "JCLAW_SECRET_KEY in .env differs from the backup. Copy $dir/env to .env first." >&2
    exit 1
  fi
fi
if [ "${2:-}" != "--yes" ]; then
  printf 'This replaces all JClaw data with %s. Continue? [y/N] ' "$dir"
  read -r answer
  [ "$answer" = "y" ] || [ "$answer" = "Y" ] || exit 1
fi

echo "==> stopping the app and chat server"
dc stop jclaw mattermost seaweedfs >/dev/null
dc up -d --wait postgres >/dev/null

for db in jclaw mattermost; do
  echo "==> database: $db"
  dc exec -T postgres pg_restore -U jclaw -d "$db" --clean --if-exists --single-transaction < "$dir/$db.dump"
done

echo "==> files (SeaweedFS)"
dc run --rm -T --no-deps --entrypoint sh seaweedfs -c 'rm -rf /data/* && tar xzf - -C /data' < "$dir/files.tar.gz"

echo "==> starting"
dc up -d --wait --wait-timeout 600
echo "restore complete"
