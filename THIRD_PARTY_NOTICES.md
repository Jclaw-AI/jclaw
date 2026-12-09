# Third-party notices / サードパーティーの表記

JClaw 本体（このリポジトリのコード）は [Apache License 2.0](LICENSE) で公開しています。以下はビルドしたプログラムに含まれる、または `compose.yaml` が起動する第三方のソフトウェアです。それぞれのライセンスが適用されます。

JClaw itself (the code in this repository) is licensed under the [Apache License 2.0](LICENSE). The third-party software below is either compiled into the programs we build or started by `compose.yaml`, and stays under its own license.

## 1. Libraries compiled into the `jclaw` server / サーバーに組み込まれるライブラリ

| Module | Version | License | Copyright |
|---|---|---|---|
| [github.com/coder/websocket](https://github.com/coder/websocket) | v1.8.16 | ISC | Copyright (c) 2025 Coder |
| [github.com/jackc/pgx/v5](https://github.com/jackc/pgx) | v5.13.0 | MIT | Copyright (c) 2013-2021 Jack Christensen |
| [github.com/jackc/pgpassfile](https://github.com/jackc/pgpassfile) | v1.0.0 | MIT | Copyright (c) 2019 Jack Christensen |
| [github.com/jackc/pgservicefile](https://github.com/jackc/pgservicefile) | v0.0.0-20240606120523 | MIT | Copyright (c) 2020 Jack Christensen |
| [github.com/jackc/puddle/v2](https://github.com/jackc/puddle) | v2.2.3 | MIT | Copyright (c) 2018 Jack Christensen |
| [github.com/valkey-io/valkey-go](https://github.com/valkey-io/valkey-go) | v1.0.80 | Apache-2.0 | Copyright 2024 Rueian |
| [golang.org/x/crypto](https://pkg.go.dev/golang.org/x/crypto) | v0.60.0 | BSD-3-Clause | Copyright 2009 The Go Authors |
| [golang.org/x/sync](https://pkg.go.dev/golang.org/x/sync) | v0.25.0 | BSD-3-Clause | Copyright 2009 The Go Authors |
| [golang.org/x/sys](https://pkg.go.dev/golang.org/x/sys) | v0.50.0 | BSD-3-Clause | Copyright 2009 The Go Authors |
| [golang.org/x/text](https://pkg.go.dev/golang.org/x/text) | v0.44.0 | BSD-3-Clause | Copyright 2009 The Go Authors |

The Go standard library and runtime are also compiled in (BSD-3-Clause, Copyright The Go Authors).

## 2. Libraries bundled into the web UI / Web 画面に含まれるライブラリ

| Package | Version | License | Copyright |
|---|---|---|---|
| [react](https://github.com/facebook/react) | 19.3.1 | MIT | Copyright (c) Meta Platforms, Inc. and affiliates |
| react-dom | 19.3.1 | MIT | Copyright (c) Meta Platforms, Inc. and affiliates |
| scheduler | 0.28.0 | MIT | Copyright (c) Meta Platforms, Inc. and affiliates |

Build and test tools in `web/package.json` (`devDependencies`: Vite, Vitest, TypeScript, Testing Library, jsdom and their dependencies) are used only at build time and are not shipped.

## 3. Programs started by `compose.yaml` / `compose.yaml` が起動するプログラム

These run as separate, unmodified containers pulled from their publishers' official images. They are not part of this repository and are not redistributed by this project. JClaw talks to them only over the network.

これらは各提供元の公式イメージをそのまま使う別コンテナです。このリポジトリには含まれず、本プロジェクトが再配布することもありません。JClaw はネットワーク経由でのみ通信します。

| Program | Image | Publisher | License |
|---|---|---|---|
| Mattermost Team Edition 11.11.5 | `mattermost/mattermost-team-edition` | Mattermost, Inc. | Official compiled binaries: MIT. Server source code: AGPL-3.0 (see below) |
| PostgreSQL 17 | `postgres` | PostgreSQL Global Development Group | PostgreSQL License |
| Valkey 8.1 | `valkey/valkey` | Valkey contributors (Linux Foundation) | BSD-3-Clause |
| SeaweedFS 4.57 | `chrislusf/seaweedfs` | Chris Lu and contributors | Apache-2.0 |
| Caddy 2.11 | `caddy` | Caddy contributors | Apache-2.0 |

The `jclaw` image is built from `node`, `golang` (build stages only) and `gcr.io/distroless/static-debian12` (runtime base; Debian packages under their own licenses).

### Mattermost

- [Mattermost's licensing](https://github.com/mattermost/mattermost/blob/master/LICENSE.txt): compiled versions produced by Mattermost, Inc. are licensed under the MIT license; the server source code is available under AGPL-3.0 or a commercial license.
- JClaw uses the official Team Edition image as is, does not modify, fork or link to Mattermost code, and calls it only through its REST and WebSocket APIs. The chat layer sits behind a `ChatBackend` interface in `server/internal/chat`.
- "Mattermost" is a trademark of Mattermost, Inc. JClaw is not affiliated with or endorsed by Mattermost, Inc. and does not use its logo.

Mattermost の公式バイナリは MIT ライセンスで提供されています。JClaw は公式の Team Edition イメージを改変せずに使い、REST / WebSocket API だけで連携します。「Mattermost」は Mattermost, Inc. の商標であり、JClaw は同社と提携・承認関係にありません。
