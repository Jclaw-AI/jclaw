<p align="center">
  <img src="docs/brand/hero.png" alt="jclaw — chat, calls, files and tasks on your own server" width="100%">
</p>

<p align="center"><b>Chat, calls, files and tasks with an AI assistant, on your own server</b></p>

<p align="center">
  <a href="https://github.com/Jclaw-AI/jclaw/actions/workflows/ci.yml"><img alt="CI" src="https://img.shields.io/github/actions/workflow/status/Jclaw-AI/jclaw/ci.yml?branch=main&style=for-the-badge&label=CI&labelColor=0A0D14&color=00D2FF"></a>
  <a href="LICENSE"><img alt="License" src="https://img.shields.io/badge/License-Apache_2.0-2E5BFF?style=for-the-badge&labelColor=0A0D14"></a>
  <a href="https://apirouter.jp/register?aff=jclawai-jclaw&utm_source=github&utm_medium=readme&utm_campaign=jclaw"><img alt="Powered by APIRouter" src="https://img.shields.io/badge/Powered_by-APIRouter-2E5BFF?style=for-the-badge&labelColor=0A0D14"></a>
  <a href="https://jclawai.net"><img alt="JClawAI" src="https://img.shields.io/badge/JClawAI-open_source-00D2FF?style=for-the-badge&labelColor=0A0D14"></a>
</p>

<p align="center"><a href="README.md">日本語</a> · <b>English</b> · <a href="#quick-start">Quick start</a> · <a href="https://jclawai.net">jclawai.net</a></p>

JClaw is an AI office suite that several companies use for their day-to-day team communication. A hosted SaaS edition, [JClaw Work](https://work.jclawai.net), is available by subscription. This repository is the community edition, for running on your own servers.

> [!NOTE]
> This is the first public release of the community edition. Some features are available only in JClaw Work. Feedback and issues are welcome.

## Features

- **Chat**: channels, direct messages, file attachments, voice messages, live updates
- **Calls**: voice calls in the browser (LiveKit)
- **Files**: a shared team library, stored in S3-compatible storage (SeaweedFS)
- **Tasks**: create, assign and track tasks, plus weekly planning
- **AI assistant**: answers questions in chat, helps organise tasks, transcribes voice messages and calls. Works with any OpenAI-compatible API
- **Your data stays with you**: messages, files and accounts are stored on your own server
- **Japanese first**: the UI defaults to Japanese and can switch to English or Chinese (Simplified / Traditional)

## Screenshots

The community edition (web). All data on screen is made up.

| Workdesk (weekly plan and tasks) | Chat |
|---|---|
| <img src="docs/screenshots/workdesk.png" alt="Workdesk" width="100%"> | <img src="docs/screenshots/chat.png" alt="Chat" width="100%"> |

The hosted edition, [JClaw Work](https://work.jclawai.net), is available on iOS, Android and the web (images from its App Store listing).

<p>
  <img src="docs/screenshots/work-mobile-chat.png" alt="Chat in JClaw Work" width="32%">
  <img src="docs/screenshots/work-mobile-tasks.png" alt="Tasks in JClaw Work" width="32%">
  <img src="docs/screenshots/work-mobile-calls.png" alt="Voice calls in JClaw Work" width="32%">
</p>

## Quick start

Requirements: Docker (Compose v2) and at least 8 GB of memory.

```bash
git clone https://github.com/Jclaw-AI/jclaw.git
cd jclaw
scripts/init.sh        # creates .env with random passwords
docker compose up -d
```

The first start takes a few minutes. Open http://localhost:8080 and sign in with the first admin's username and password that `scripts/init.sh` printed. Change that password after signing in.

### Running on your own domain

Change `.env` as below and Caddy obtains a Let's Encrypt certificate automatically.

```bash
JCLAW_SITE_ADDRESS=jclaw.example.com
JCLAW_PUBLIC_URL=https://jclaw.example.com
LIVEKIT_PUBLIC_URL=wss://jclaw.example.com
LIVEKIT_NODE_IP=<your server's public IP>
JCLAW_HTTP_PORT=80
JCLAW_HTTPS_PORT=443
```

For calls, also open the LiveKit ports (TCP 7881, UDP 50000–50100) on your firewall.

### Containers

| Container | Role |
|---|---|
| `caddy` | Reverse proxy with automatic HTTPS. The only container exposed to the outside (plus LiveKit for calls) |
| `core` / `auth` / `people` / `chat` / `worker` / `resource` / `call` | JClaw itself (Go services and the web UI). One image, started with a different command per service |
| `migrate` / `setup` | Prepare the database on start and create the first admin, team and bot |
| `postgres` | Databases for JClaw and the chat server (separate databases) |
| `valkey` | Cache, sign-in rate limiting and similar |
| `seaweedfs` | File storage (S3-compatible) |
| `mattermost` | Chat server (Mattermost Team Edition, internal network only) |
| `livekit` | Media server for voice calls |

The chat server is the official [Mattermost Team Edition](https://github.com/mattermost/mattermost) image, used **unmodified** as a separate container; JClaw talks to it only through its API. No Enterprise licence is needed. See [NOTICE](NOTICE) for licensing. On Apple Silicon Macs it runs under amd64 emulation, so the first start is slower.

## AI settings

AI features use an OpenAI-compatible API. Set these in `.env`, then apply them with `docker compose up -d`.

| Variable | Description |
|---|---|
| `LLM_BASE_URL` | API endpoint (default: `https://apirouter.jp/v1`) |
| `LLM_API_KEY` | API key (AI features stay off while this is empty) |
| `LLM_MODEL` | Model for chat and task help (default: `gpt-5-mini`) |
| `ASR_MODEL` | Model for transcription (default: `whisper-1`) |

When you use AI features, the relevant messages or audio are sent to the API you configure. Choose a provider that fits your organisation's policies.

We recommend [APIRouter](https://apirouter.jp/register?aff=jclawai-jclaw&utm_source=github&utm_medium=readme&utm_campaign=jclaw): one key for all the major models. Any vendor's official API or another compatible service works as well.

## Development

```bash
# Server (Go)
cd server && go build ./... && go test ./...
# Tests that need PostgreSQL run when JCLAW_TEST_DATABASE_URL is set

# Web UI
cd web && pnpm install && pnpm run build && pnpm test

# End-to-end smoke test of the whole stack (after docker compose up -d)
scripts/smoke.sh
```

## Contributing

Issues and pull requests are welcome; see [CONTRIBUTING.md](CONTRIBUTING.md).
For questions and discussion, join the [JClawAI community](https://jclawai.net). To report a vulnerability, see [SECURITY.md](SECURITY.md).

## License

[Apache-2.0](LICENSE). Bundled libraries and the external components started by compose, such as Mattermost, keep their own licenses ([NOTICE](NOTICE), [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)).

---

<a href="https://jclawai.net">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/brand/logotype-dark-bg.svg">
    <img alt="JClawAI" src="docs/brand/logotype.svg" width="140">
  </picture>
</a>

Open source and community for AI builders in Japan. Powered by [APIRouter](https://apirouter.jp/register?aff=jclawai-jclaw&utm_source=github&utm_medium=readme&utm_campaign=jclaw).
