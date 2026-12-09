<p align="center">
  <img src="docs/brand/hero.png" alt="jclaw — AI アシスタント付きのチームチャット。docker compose 一発で、自分のサーバーにセルフホスト" width="100%">
</p>

<p align="center"><b>AI アシスタント付きのチームチャット。docker compose 一発で、自分のサーバーにセルフホスト</b></p>

<p align="center">
  <a href="https://github.com/Jclaw-AI/jclaw/actions/workflows/ci.yml"><img alt="CI" src="https://img.shields.io/github/actions/workflow/status/Jclaw-AI/jclaw/ci.yml?branch=main&style=for-the-badge&label=CI&labelColor=0A0D14&color=00D2FF"></a>
  <a href="LICENSE"><img alt="License" src="https://img.shields.io/badge/License-Apache_2.0-2E5BFF?style=for-the-badge&labelColor=0A0D14"></a>
  <a href="https://apirouter.jp/register?aff=jclawai-jclaw&utm_source=github&utm_medium=readme&utm_campaign=jclaw"><img alt="Powered by APIRouter" src="https://img.shields.io/badge/Powered_by-APIRouter-2E5BFF?style=for-the-badge&labelColor=0A0D14"></a>
  <a href="https://jclawai.net"><img alt="JClawAI" src="https://img.shields.io/badge/JClawAI-open_source-00D2FF?style=for-the-badge&labelColor=0A0D14"></a>
</p>

<p align="center"><b>日本語</b> · <a href="README.en.md">English</a> · <a href="#クイックスタート">クイックスタート</a> · <a href="https://jclawai.net">jclawai.net</a></p>


> [!NOTE]
> 最初のバージョン（0.1.0）です。フィードバックや Issue を歓迎します。

## 特長

- **docker compose 一発でセルフホスト**：アプリ・PostgreSQL・Valkey・SeaweedFS（S3 互換ストレージ）・Caddy（自動 HTTPS）・チャットサーバーがまとめて起動します
- **チャット**：公開 / 非公開チャンネル、ダイレクトメッセージ、ファイル添付、未読バッジ、リアルタイム更新
- **データは手元に**：メッセージ・ファイル・アカウントはすべて自分のサーバーに永続保存
- **日本語ファースト**：UI は日本語がデフォルト、英語にも切り替え可能
- **AI アシスタント**：DM や @メンションで呼び出せる AI メンバー。OpenAI 互換 / Anthropic 互換の API ならどこにでもつなげます

## クイックスタート

必要なもの：Docker（Compose v2）、メモリ 4GB 以上

```bash
git clone https://github.com/Jclaw-AI/jclaw.git
cd jclaw
scripts/init.sh        # .env を作成し、パスワード類をランダム生成
docker compose up -d
```

http://localhost:8080 を開き、`scripts/init.sh` が表示した**セットアップトークン**を入力して最初の管理者アカウントを作成します。

### 独自ドメインで公開する

`.env` を次のように変更すると、Caddy が Let's Encrypt の証明書を自動で取得します。

```bash
JCLAW_SITE_ADDRESS=chat.example.com
JCLAW_PUBLIC_URL=https://chat.example.com
JCLAW_HTTP_PORT=80
JCLAW_HTTPS_PORT=443
```

### 構成

| コンテナ | 役割 |
|---|---|
| `caddy` | リバースプロキシ・自動 HTTPS。外部に公開するのはこのコンテナだけ |
| `jclaw` | JClaw 本体（Go の API サーバー + Web UI） |
| `postgres` | JClaw とチャットサーバーのデータベース（それぞれ別 DB） |
| `valkey` | ログイン試行回数の制限など |
| `seaweedfs` | 添付ファイルの保存先（S3 互換） |
| `mattermost` | チャットサーバー（Mattermost Team Edition、内部ネットワークのみ） |

チャットサーバーには [Mattermost Team Edition](https://github.com/mattermost/mattermost) の公式イメージを**改変せずに**別コンテナとして使い、JClaw からは API 経由でのみ接続します。ライセンスは [NOTICE](NOTICE) を参照してください。Apple Silicon の Mac では amd64 エミュレーションで動くため、初回起動に数分かかります。

## AI アシスタント

チャットには AI メンバー「JClaw AI」がいます。

- 「ダイレクトメッセージ」の＋から JClaw AI を選ぶと 1 対 1 で相談できます
- チャンネルで `@ai` または `@jclaw-ai` と書くと、直近の会話を読んで返信します（非公開チャンネルでは、メンションすると AI がメンバーに追加されます）
- 返信はストリーミングで少しずつ表示されます

接続先は OpenAI 互換 API と Anthropic 互換 API のどちらでも使えます。管理者は画面の「AI 設定」で接続先・API キー・モデルを設定し、接続テストできます（キーは暗号化して保存）。初期値は `.env` でも指定できます。

AI に話しかけると、そのメッセージと直近の会話が、管理者が設定した AI API（既定は [APIRouter](https://apirouter.jp)）に送られます。社内の規程に合わせて接続先を選んでください。

| 変数 | 説明 |
|---|---|
| `JCLAW_AI_MODEL` | 使うモデル名（キーとモデルがそろうと有効） |
| `OPENAI_BASE_URL` / `OPENAI_API_KEY` | OpenAI 互換 API の接続先とキー |
| `ANTHROPIC_BASE_URL` / `ANTHROPIC_API_KEY` | Anthropic 互換 API の接続先とキー |

おすすめは [APIRouter](https://apirouter.jp/register?aff=jclawai-jclaw&utm_source=github&utm_medium=readme&utm_campaign=jclaw) です。1 つのキーで主要なモデルをまとめて使えます。もちろん各社の公式 API や、ほかの互換サービスもそのまま使えます。

## 運用

バックアップ・復元・アップグレード・設定項目は [運用ガイド](docs/operations.md) を参照してください。

```bash
scripts/backup.sh                    # データベース・添付ファイル・.env をバックアップ
scripts/restore.sh backups/<日時>     # 復元
```

## 開発

```bash
# API サーバー（PostgreSQL が必要）
cd server && JCLAW_DATABASE_URL=postgres://... go run ./cmd/jclaw
# Web UI（/api は :8080 にプロキシ）
cd web && npm install && npm run dev

# テスト
cd server && go test ./...          # ユニットテスト
scripts/test-integration.sh         # PostgreSQL を使う結合テスト（Docker）
cd web && npm test
scripts/smoke.sh                    # compose 全体の E2E スモークテスト
```

## コントリビュート

Issue や Pull Request を歓迎します。[CONTRIBUTING.md](CONTRIBUTING.md) をご覧ください。
質問や雑談は [JClawAI コミュニティ](https://jclawai.net) へどうぞ。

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
