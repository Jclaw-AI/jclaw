# 運用ガイド

[English](operations.en.md)

## 設定（.env）

`scripts/init.sh` がランダムな値で `.env` を作ります。主な項目：

| 変数 | 説明 |
|---|---|
| `JCLAW_PUBLIC_URL` | 利用者がアクセスする URL |
| `JCLAW_SITE_ADDRESS` | Caddy が受けるアドレス。ドメイン名を書くと HTTPS 証明書を自動取得 |
| `JCLAW_HTTP_PORT` / `JCLAW_HTTPS_PORT` | 公開するポート |
| `JCLAW_DEFAULT_LOCALE` | 既定の言語（`ja` / `en`） |
| `JCLAW_SETUP_TOKEN` | 最初の管理者を作るときに必要なトークン |
| `JCLAW_SECRET_KEY` | チャットのトークンと AI の API キーを暗号化する鍵。**バックアップと一緒に保管してください。失うと AI 設定とチャット連携を作り直すことになります** |
| `JCLAW_MAX_UPLOAD_MB` | 添付ファイルの上限（MB、既定 50） |
| `JCLAW_AI_MODEL`、`OPENAI_*`、`ANTHROPIC_*` | AI アシスタントの初期値（管理画面の「AI 設定」が優先） |
| `POSTGRES_PASSWORD` ほか | 内部サービスのパスワード。外部には公開されません |

ポートを公開するのは Caddy だけです。PostgreSQL・Valkey・SeaweedFS・Mattermost は内部ネットワークにだけつながっています。

## バックアップ

```bash
scripts/backup.sh                 # backups/jclaw-<日時>/ に保存
scripts/backup.sh /path/to/dir    # 保存先を指定
```

動かしたままバックアップできます。中身：

- `jclaw.dump`、`mattermost.dump`：データベース（アカウント、設定、メッセージ）
- `files.tar.gz`：添付ファイル（SeaweedFS）
- `env`：`.env` のコピー（秘密情報を含むので取り扱いに注意）

定期的に取るには cron などで実行し、別のマシンやストレージにコピーしてください。

## 復元

```bash
cp backups/jclaw-20261209-120000/env .env    # 新しいマシンの場合のみ
docker compose up -d --wait
scripts/restore.sh backups/jclaw-20261209-120000
```

いまのデータはすべてバックアップの内容に置き換わります。`.env` の `JCLAW_SECRET_KEY` がバックアップと違う場合は、復元を中止します。

## アップグレード

1. `scripts/backup.sh` でバックアップを取る
2. [CHANGELOG](../CHANGELOG.md) で「破壊的変更 / Breaking」がないか確認する
3. 新しいバージョンを取得して起動し直す

```bash
git fetch --tags && git checkout v0.2.0      # 使うバージョン
docker compose up -d --build --wait
```

データベースの変更（マイグレーション）は JClaw の起動時に自動で適用されます。うまくいかない場合は、前のバージョンに戻してから `scripts/restore.sh` で復元してください。

Mattermost のイメージを更新するときは、Mattermost のリリースノートで必要な手順を確認してください。JClaw の各リリースは、`compose.yaml` に書かれたバージョンで動作確認しています。

## 状態の確認

- 画面の「システム状態」、または `curl http://localhost:8080/api/health`
- ログ：`docker compose logs -f jclaw mattermost`
