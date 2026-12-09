# Changelog

このプロジェクトの主な変更を記録します。形式は [Keep a Changelog](https://keepachangelog.com/ja/1.1.0/)、バージョンは [Semantic Versioning](https://semver.org/lang/ja/) に従います。

All notable changes to this project are documented here. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and versions follow [Semantic Versioning](https://semver.org/).

## [Unreleased]

## [0.1.0] - 2026-12-09

### 追加 / Added
- `docker compose up` ひとつで JClaw・PostgreSQL・Valkey・SeaweedFS・Caddy（自動 HTTPS）・Mattermost Team Edition が起動 / One-command self-hosting with Docker Compose
- 初期セットアップ、ログイン、プロフィール、メンバー管理（管理者 / メンバー、無効化、パスワード再設定） / Setup wizard, accounts and member management
- チャット：公開 / 非公開チャンネル、ダイレクトメッセージ、ファイル添付、未読数、リアルタイム更新 / Chat: channels, direct messages, attachments, unread counts and live updates
- AI アシスタント「JClaw AI」：DM と @メンションにストリーミングで返信。OpenAI 互換 / Anthropic 互換 API に対応し、管理画面で設定 / AI assistant replying to DMs and mentions, for any OpenAI- or Anthropic-compatible API
- 管理画面：メンバー、チャンネル、AI 設定 / Admin console for members, channels and AI settings
- バックアップと復元のスクリプト / Backup and restore scripts
- 日本語 / 英語 UI / Japanese and English UI

[Unreleased]: https://github.com/Jclaw-AI/jclaw/compare/v0.1.0...HEAD
[0.1.0]: https://github.com/Jclaw-AI/jclaw/releases/tag/v0.1.0
