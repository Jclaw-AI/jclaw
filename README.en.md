<p align="center">
  <img src="docs/brand/hero.png" alt="jclaw — Team chat with an AI assistant you self-host with one docker compose command" width="100%">
</p>

<p align="center"><b>Team chat with an AI assistant you self-host with one docker compose command</b></p>

<p align="center">
  <a href="https://github.com/Jclaw-AI/jclaw/actions/workflows/ci.yml"><img alt="CI" src="https://img.shields.io/github/actions/workflow/status/Jclaw-AI/jclaw/ci.yml?branch=main&style=for-the-badge&label=CI&labelColor=0A0D14&color=00D2FF"></a>
  <a href="LICENSE"><img alt="License" src="https://img.shields.io/badge/License-Apache_2.0-2E5BFF?style=for-the-badge&labelColor=0A0D14"></a>
  <a href="https://apirouter.jp/register?aff=jclawai-jclaw&utm_source=github&utm_medium=readme&utm_campaign=jclaw"><img alt="Powered by APIRouter" src="https://img.shields.io/badge/Powered_by-APIRouter-2E5BFF?style=for-the-badge&labelColor=0A0D14"></a>
  <a href="https://jclawai.net"><img alt="JClawAI" src="https://img.shields.io/badge/JClawAI-open_source-00D2FF?style=for-the-badge&labelColor=0A0D14"></a>
</p>

<p align="center"><a href="README.md">日本語</a> · <b>English</b> · <a href="#quick-start">Quick start</a> · <a href="https://jclawai.net">jclawai.net</a></p>


> [!NOTE]
> This is the first release (0.1.0). Feedback and issues are welcome.

## Features

- **Self-host with one docker compose command**: app, PostgreSQL, Valkey, SeaweedFS (S3-compatible storage), Caddy (automatic HTTPS) and the chat server start together
- **Chat**: public and private channels, direct messages, file attachments, unread badges and live updates
- **Your data stays with you**: messages, files and accounts are stored permanently on your own server
- **Japanese first**: the UI defaults to Japanese and can switch to English
- **AI assistant**: an AI member you reach by DM or @mention, connected to any OpenAI- or Anthropic-compatible API

## Quick start

Requirements: Docker with Compose v2, 4 GB RAM or more

```bash
git clone https://github.com/Jclaw-AI/jclaw.git
cd jclaw
scripts/init.sh        # creates .env with random secrets
docker compose up -d
```

Open http://localhost:8080, enter the **setup token** printed by `scripts/init.sh`, and create the first admin account.

### Serving on your own domain

Set these in `.env` and Caddy obtains a Let's Encrypt certificate automatically:

```bash
JCLAW_SITE_ADDRESS=chat.example.com
JCLAW_PUBLIC_URL=https://chat.example.com
JCLAW_HTTP_PORT=80
JCLAW_HTTPS_PORT=443
```

### Architecture

| Container | Role |
|---|---|
| `caddy` | Reverse proxy and automatic HTTPS; the only container with published ports |
| `jclaw` | JClaw itself (Go API server + web UI) |
| `postgres` | Databases for JClaw and the chat server (separate databases) |
| `valkey` | Login rate limiting and similar |
| `seaweedfs` | Attachment storage (S3-compatible) |
| `mattermost` | Chat server (Mattermost Team Edition, internal network only) |

The chat server is the official, **unmodified** [Mattermost Team Edition](https://github.com/mattermost/mattermost) image running as a separate container; JClaw talks to it only through its API. See [NOTICE](NOTICE) for licenses. On Apple Silicon it runs under amd64 emulation, so the first start takes a few minutes.

## AI assistant

The chat has an AI member, "JClaw AI".

- Pick JClaw AI under Direct messages (+) to talk one-on-one
- Write `@ai` or `@jclaw-ai` in a channel and it replies after reading the recent conversation (in a private channel, mentioning it adds it as a member)
- Replies stream in as they are generated

It works with any OpenAI-compatible or Anthropic-compatible API. Admins set the endpoint, API key and model under "AI settings" and can test the connection there (keys are stored encrypted). Defaults can also come from `.env`.

When someone talks to the AI, that message and the recent conversation are sent to the AI API the admin configured (APIRouter by default). Pick an endpoint that fits your organization's policies.

| Variable | Description |
|---|---|
| `JCLAW_AI_MODEL` | Model name (the assistant turns on once a key and a model are set) |
| `OPENAI_BASE_URL` / `OPENAI_API_KEY` | Endpoint and key for an OpenAI-compatible API |
| `ANTHROPIC_BASE_URL` / `ANTHROPIC_API_KEY` | Endpoint and key for an Anthropic-compatible API |

We recommend [APIRouter](https://apirouter.jp/register?aff=jclawai-jclaw&utm_source=github&utm_medium=readme&utm_campaign=jclaw): one key for all major models. Official provider APIs and other compatible services work just as well.

## Operations

See the [operations guide](docs/operations.en.md) for backup, restore, upgrades and configuration.

```bash
scripts/backup.sh                    # back up databases, attachments and .env
scripts/restore.sh backups/<timestamp>
```

## Development

```bash
# API server (needs PostgreSQL)
cd server && JCLAW_DATABASE_URL=postgres://... go run ./cmd/jclaw
# Web UI (proxies /api to :8080)
cd web && npm install && npm run dev

# Tests
cd server && go test ./...          # unit tests
scripts/test-integration.sh         # integration tests with PostgreSQL (Docker)
cd web && npm test
scripts/smoke.sh                    # end-to-end smoke test of the whole compose stack
```

## Contributing

Issues and pull requests are welcome. See [CONTRIBUTING.md](CONTRIBUTING.md).
For questions and discussion, join the [JClawAI community](https://jclawai.net).

## License

[Apache-2.0](LICENSE). Bundled libraries and the components started by compose, such as Mattermost, stay under their own licenses ([NOTICE](NOTICE), [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)).

---

<a href="https://jclawai.net">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/brand/logotype-dark-bg.svg">
    <img alt="JClawAI" src="docs/brand/logotype.svg" width="140">
  </picture>
</a>

Open source and community for AI builders in Japan. Powered by [APIRouter](https://apirouter.jp/register?aff=jclawai-jclaw&utm_source=github&utm_medium=readme&utm_campaign=jclaw).
