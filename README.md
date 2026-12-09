<p align="center">
  <img src="docs/brand/hero.png" alt="jclaw — チャット・通話・タスクを自分のサーバーで" width="100%">
</p>

<p align="center"><b>AI アシスタント付きのチャット・通話・ファイル・タスク管理を、自分のサーバーで</b></p>

<p align="center">
  <a href="https://github.com/Jclaw-AI/jclaw/actions/workflows/ci.yml"><img alt="CI" src="https://img.shields.io/github/actions/workflow/status/Jclaw-AI/jclaw/ci.yml?branch=main&style=for-the-badge&label=CI&labelColor=0A0D14&color=00D2FF"></a>
  <a href="LICENSE"><img alt="License" src="https://img.shields.io/badge/License-Apache_2.0-2E5BFF?style=for-the-badge&labelColor=0A0D14"></a>
  <a href="https://apirouter.jp/register?aff=jclawai-jclaw&utm_source=github&utm_medium=readme&utm_campaign=jclaw"><img alt="Powered by APIRouter" src="https://img.shields.io/badge/Powered_by-APIRouter-2E5BFF?style=for-the-badge&labelColor=0A0D14"></a>
  <a href="https://jclawai.net"><img alt="JClawAI" src="https://img.shields.io/badge/JClawAI-open_source-00D2FF?style=for-the-badge&labelColor=0A0D14"></a>
</p>

<p align="center"><b>日本語</b> · <a href="README.en.md">English</a> · <a href="#クイックスタート">クイックスタート</a> · <a href="https://jclawai.net">jclawai.net</a></p>

JClaw は、複数の企業で日々の業務コミュニケーションに使われている AI オフィススイートです。クラウド版（SaaS）の [JClaw Work](https://work.jclawai.net) もサブスクリプションで提供しています。このリポジトリは、そのコミュニティ版（セルフホスト向け）です。

> [!NOTE]
> コミュニティ版の最初の公開バージョンです。一部の機能は JClaw Work のみで提供しています。フィードバックや Issue を歓迎します。

## 特長

- **チャット**：チャンネル、ダイレクトメッセージ、ファイル添付、ボイスメッセージ、リアルタイム更新
- **通話**：ブラウザからの音声通話（LiveKit）
- **ファイル**：チームの資料ライブラリ。ファイルは S3 互換ストレージ（SeaweedFS）に永続保存
- **タスク**：タスクの作成・割り当て・進捗管理、週次の計画
- **AI アシスタント**：チャットでの質問、タスクの整理、ボイスメッセージや通話の文字起こし。OpenAI 互換の API ならどこにでもつなげます
- **データは手元に**：メッセージ・ファイル・アカウントはすべて自分のサーバーに保存
- **日本語ファースト**：UI は日本語が既定。英語・中国語（簡体 / 繁體）にも切り替え可能

## スクリーンショット

コミュニティ版（Web）。画面のデータはすべて架空のものです。

| ワークデスク（週の計画とタスク） | チャット |
|---|---|
| <img src="docs/screenshots/workdesk.png" alt="ワークデスク" width="100%"> | <img src="docs/screenshots/chat.png" alt="チャット" width="100%"> |

クラウド版 [JClaw Work](https://work.jclawai.net) は iOS・Android・Web で提供しています（App Store 掲載画像より）。

<p>
  <img src="docs/screenshots/work-mobile-chat.png" alt="JClaw Work のチャット" width="32%">
  <img src="docs/screenshots/work-mobile-tasks.png" alt="JClaw Work のタスク" width="32%">
  <img src="docs/screenshots/work-mobile-calls.png" alt="JClaw Work の音声通話" width="32%">
</p>

## クイックスタート

必要なもの：Docker（Compose v2）、メモリ 8GB 以上

```bash
git clone https://github.com/Jclaw-AI/jclaw.git
cd jclaw
scripts/init.sh        # .env を作成し、パスワード類をランダム生成
docker compose up -d
```

初回起動は数分かかります。http://localhost:8080 を開き、`scripts/init.sh` が表示した最初の管理者のユーザー名とパスワードでログインしてください。管理者のパスワードはログイン後に変更してください。

### 独自ドメインで公開する

`.env` を次のように変更すると、Caddy が Let's Encrypt の証明書を自動で取得します。

```bash
JCLAW_SITE_ADDRESS=jclaw.example.com
JCLAW_PUBLIC_URL=https://jclaw.example.com
LIVEKIT_PUBLIC_URL=wss://jclaw.example.com
LIVEKIT_NODE_IP=<サーバーのグローバル IP>
JCLAW_HTTP_PORT=80
JCLAW_HTTPS_PORT=443
```

通話を使う場合は、80 / 443 に加えて LiveKit のポート（TCP 7881、UDP 50000–50100）をファイアウォールで開けてください。

### 構成

| コンテナ | 役割 |
|---|---|
| `caddy` | リバースプロキシ・自動 HTTPS。外部に公開するのはこのコンテナ（と通話用の LiveKit）だけ |
| `core` / `auth` / `people` / `chat` / `worker` / `resource` / `call` | JClaw 本体（Go のサービス群 + Web UI）。イメージは 1 つで、サービスごとに起動コマンドが違うだけ |
| `migrate` / `setup` | 起動時にデータベースを準備し、最初の管理者・チーム・ボットを作成 |
| `postgres` | JClaw とチャットサーバーのデータベース（それぞれ別 DB） |
| `valkey` | キャッシュ・ログイン試行回数の制限など |
| `seaweedfs` | ファイルの保存先（S3 互換） |
| `mattermost` | チャットサーバー（Mattermost Team Edition、内部ネットワークのみ） |
| `livekit` | 音声通話のメディアサーバー |

チャットサーバーには [Mattermost Team Edition](https://github.com/mattermost/mattermost) の公式イメージを**改変せずに**別コンテナとして使い、JClaw からは API 経由でのみ接続します。Enterprise 版のライセンスは不要です。ライセンスは [NOTICE](NOTICE) を参照してください。Apple Silicon の Mac では amd64 エミュレーションで動くため、初回起動に時間がかかります。

## AI の設定

AI 機能は OpenAI 互換の API を使います。`.env` に設定してから `docker compose up -d` で反映してください。

| 変数 | 説明 |
|---|---|
| `LLM_BASE_URL` | API の接続先（既定：`https://apirouter.jp/v1`） |
| `LLM_API_KEY` | API キー（空のままだと AI 機能はオフ） |
| `LLM_MODEL` | チャットやタスク整理に使うモデル（既定：`gpt-5-mini`） |
| `ASR_MODEL` | 文字起こしに使うモデル（既定：`whisper-1`） |

AI 機能を使うと、メッセージや音声などの内容が設定した API に送られます。社内の規程に合わせて接続先を選んでください。

おすすめは [APIRouter](https://apirouter.jp/register?aff=jclawai-jclaw&utm_source=github&utm_medium=readme&utm_campaign=jclaw) です。1 つのキーで主要なモデルをまとめて使えます。もちろん各社の公式 API や、ほかの互換サービスもそのまま使えます。

## 開発

```bash
# サーバー（Go）
cd server && go build ./... && go test ./...
# PostgreSQL を使うテストは JCLAW_TEST_DATABASE_URL を設定すると実行されます

# Web UI
cd web && pnpm install && pnpm run build && pnpm test

# compose 全体の E2E スモークテスト（docker compose up -d の後で）
scripts/smoke.sh
```

## コントリビュート

Issue や Pull Request を歓迎します。[CONTRIBUTING.md](CONTRIBUTING.md) をご覧ください。
質問や雑談は [JClawAI コミュニティ](https://jclawai.net) へどうぞ。脆弱性の報告は [SECURITY.md](SECURITY.md) を参照してください。

## ライセンス

[Apache-2.0](LICENSE)。組み込んでいるライブラリと、compose で起動する Mattermost などの外部コンポーネントは、それぞれのライセンスに従います（[NOTICE](NOTICE)、[THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)）。

---

<a href="https://jclawai.net">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/brand/logotype-dark-bg.svg">
    <img alt="JClawAI" src="docs/brand/logotype.svg" width="140">
  </picture>
</a>

日本の AI ビルダーのための、オープンソースとコミュニティ。 Powered by [APIRouter](https://apirouter.jp/register?aff=jclawai-jclaw&utm_source=github&utm_medium=readme&utm_campaign=jclaw).
