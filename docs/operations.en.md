# Operations guide

[日本語](operations.md)

## Configuration (.env)

`scripts/init.sh` creates `.env` with random values. The main settings:

| Variable | Description |
|---|---|
| `JCLAW_PUBLIC_URL` | URL that users open |
| `JCLAW_SITE_ADDRESS` | Address Caddy listens on. A domain name gets an HTTPS certificate automatically |
| `JCLAW_HTTP_PORT` / `JCLAW_HTTPS_PORT` | Published ports |
| `JCLAW_DEFAULT_LOCALE` | Default language (`ja` / `en`) |
| `JCLAW_SETUP_TOKEN` | Token required to create the first admin |
| `JCLAW_SECRET_KEY` | Encrypts chat tokens and AI API keys. **Keep it with your backups. Without it you must set up AI and chat access again** |
| `JCLAW_MAX_UPLOAD_MB` | Attachment size limit in MB (default 50) |
| `JCLAW_AI_MODEL`, `OPENAI_*`, `ANTHROPIC_*` | AI assistant defaults ("AI settings" in the admin console take precedence) |
| `POSTGRES_PASSWORD` and others | Passwords of internal services, never exposed |

Only Caddy publishes ports. PostgreSQL, Valkey, SeaweedFS and Mattermost are on an internal network.

## Backup

```bash
scripts/backup.sh                 # writes backups/jclaw-<timestamp>/
scripts/backup.sh /path/to/dir    # choose the destination
```

The stack keeps running. A backup contains:

- `jclaw.dump`, `mattermost.dump`: the databases (accounts, settings, messages)
- `files.tar.gz`: attachments (SeaweedFS)
- `env`: a copy of `.env` (contains secrets, handle with care)

Schedule it with cron or similar and copy the result to another machine or storage.

## Restore

```bash
cp backups/jclaw-20261209-120000/env .env    # only on a new machine
docker compose up -d --wait
scripts/restore.sh backups/jclaw-20261209-120000
```

All current data is replaced by the backup. The restore stops if `JCLAW_SECRET_KEY` in `.env` differs from the backup.

## Upgrade

1. Take a backup with `scripts/backup.sh`
2. Check the [CHANGELOG](../CHANGELOG.md) for breaking changes
3. Get the new version and restart

```bash
git fetch --tags && git checkout v0.2.0      # the version you want
docker compose up -d --build --wait
```

Database migrations run automatically when JClaw starts. If something goes wrong, go back to the previous version and restore with `scripts/restore.sh`.

Before changing the Mattermost image, read the Mattermost release notes. Each JClaw release is tested with the Mattermost version pinned in `compose.yaml`.

## Health

- "Status" in the web UI, or `curl http://localhost:8080/api/health`
- Logs: `docker compose logs -f jclaw mattermost`
