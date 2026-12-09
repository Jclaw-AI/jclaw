# Changelog

このプロジェクトの主な変更を記録します。形式は [Keep a Changelog](https://keepachangelog.com/ja/1.1.0/)、バージョンは [Semantic Versioning](https://semver.org/lang/ja/) に従います。

All notable changes to this project are documented here. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and versions follow [Semantic Versioning](https://semver.org/).

## [Unreleased]

## [0.2.0] - 2026-12-09

0.1.0 は別実装の試作版で、公開を取り下げました。0.2.0 が社内で使っている JClaw のコードをもとにした最初の公開版です。 / 0.1.0 was a separate prototype and has been withdrawn. 0.2.0 is the first public release based on the JClaw code we use in production.

### 追加 / Added
- JClaw コミュニティ版の最初の公開 / First public release of the JClaw community edition
- `docker compose up` で JClaw のサービス群・PostgreSQL・Valkey・SeaweedFS・Caddy・Mattermost Team Edition・LiveKit が起動し、最初の管理者を自動作成 / One `docker compose up` starts every service and creates the first admin
- チャット（チャンネル、DM、ファイル、ボイスメッセージ）、通話、ファイルライブラリ、タスク管理 / Chat (channels, DMs, files, voice messages), calls, file library and task management
- OpenAI 互換 API による AI アシスタントと文字起こし（既定の接続先は APIRouter） / AI assistant and transcription through any OpenAI-compatible API (APIRouter by default)
- UI は日本語が既定、英語・中国語にも対応 / Japanese UI by default, with English and Chinese

### セキュリティ / Security
- 既知の脆弱性がある依存ライブラリを更新（kin-openapi、shell-quote、ws など） / Updated dependencies with known vulnerabilities (kin-openapi, shell-quote, ws and others)
