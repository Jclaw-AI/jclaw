#!/usr/bin/env bash
# Create .env from .env.example and replace every "change-me" with a random
# secret. Never overwrites an existing .env.
set -euo pipefail
cd "$(dirname "$0")/.."

if [ -e .env ]; then
  echo ".env already exists; leaving it unchanged." >&2
  exit 0
fi

secret() { head -c 512 /dev/urandom | LC_ALL=C tr -dc "A-Za-z0-9" | cut -c1-${1:-32}; }

umask 077
while IFS= read -r line || [ -n "$line" ]; do
  case "$line" in
    *=change-me) printf '%s=%s\n' "${line%%=*}" "$(secret 32)" ;;
    *) printf '%s\n' "$line" ;;
  esac
done < .env.example > .env

token="$(grep '^JCLAW_SETUP_TOKEN=' .env | cut -d= -f2-)"
cat <<MSG
Created .env with random secrets.

  Setup token (enter it when creating the first admin / 初回セットアップで入力):
    $token

Next / 次に:
  docker compose up -d
  open http://localhost:8080
MSG
