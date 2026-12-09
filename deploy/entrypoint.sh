#!/bin/sh
# Loads the Mattermost credentials written by the "setup" service, then runs
# the requested JClaw service.
set -eu

state=/var/lib/jclaw-state/mattermost.env
if [ -f "$state" ]; then
  set -a
  # shellcheck disable=SC1090
  . "$state"
  set +a
fi

# Data folders on the service's volume (empty on first start).
mkdir -p /var/lib/jclaw/avatars /var/lib/jclaw/recordings /var/lib/jclaw/library 2>/dev/null || true

if [ "$#" -eq 0 ]; then
  set -- jclaw-core
fi

case "$1" in
  jclaw-core|jclaw-auth|jclaw-people|jclaw-chat|jclaw-worker|jclaw-resource|jclaw-call|jclaw-admin|jclaw-ai|jclaw-migrate)
    cmd="$1"
    shift
    exec "/usr/local/bin/$cmd" "$@"
    ;;
  *)
    exec "$@"
    ;;
esac
