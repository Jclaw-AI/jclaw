#!/usr/bin/env bash
# Run the Go integration tests against a throwaway PostgreSQL in Docker.
set -euo pipefail
cd "$(dirname "$0")/../server"

name="jclaw-test-pg-$$"
docker run -d --rm --name "$name" -e POSTGRES_PASSWORD=test -e POSTGRES_DB=jclaw_test \
  -p 127.0.0.1::5432 postgres:17.12-alpine >/dev/null
trap 'docker rm -f "$name" >/dev/null 2>&1 || true' EXIT

port="$(docker port "$name" 5432/tcp | head -1 | sed 's/.*://')"
for _ in $(seq 1 60); do
  docker exec "$name" pg_isready -U postgres -d jclaw_test >/dev/null 2>&1 && break
  sleep 1
done
sleep 1

JCLAW_TEST_DATABASE_URL="postgres://postgres:test@127.0.0.1:${port}/jclaw_test?sslmode=disable" \
  go test -count=1 -p 1 ./... "$@"
