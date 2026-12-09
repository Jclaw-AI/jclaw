# Third-party notices / サードパーティーの表記

JClaw 本体（このリポジトリのコード）は [Apache License 2.0](LICENSE) で公開しています。以下はビルドしたプログラムに含まれる、または `compose.yaml` が起動する第三者のソフトウェアです。それぞれのライセンスが適用されます。

JClaw itself (the code in this repository) is licensed under the [Apache License 2.0](LICENSE). The third-party software below is either compiled into the programs we build or started by `compose.yaml`, and stays under its own license.

This list was generated from `go list -deps ./cmd/...` (server) and the esbuild metafile of the production web build (only packages that end up in the shipped bundles). Development-only tools are not listed.

## 1. Libraries compiled into the server / サーバーに組み込まれるライブラリ

| Module | Version | License | Copyright |
|---|---|---|---|
| [github.com/cespare/xxhash/v2](https://pkg.go.dev/github.com/cespare/xxhash/v2) | v2.3.0 | MIT | Copyright (c) 2016 Caleb Spare |
| [github.com/dgryski/go-rendezvous](https://pkg.go.dev/github.com/dgryski/go-rendezvous) | v0.0.0-20200823014737-9f7001d12a5f | MIT | Copyright (c) 2017-2020 Damian Gryski |
| [github.com/go-redis/redis/v8](https://pkg.go.dev/github.com/go-redis/redis/v8) | v8.11.4 | BSD-2-Clause | Copyright (c) 2013 The github.com/go-redis/redis Authors |
| [github.com/google/jsonschema-go](https://pkg.go.dev/github.com/google/jsonschema-go) | v0.4.2 | MIT | Copyright (c) 2025 JSON Schema Go Project Authors |
| [github.com/google/uuid](https://pkg.go.dev/github.com/google/uuid) | v1.6.0 | BSD-3-Clause | Copyright (c) 2009,2014 Google Inc |
| [github.com/gorilla/websocket](https://pkg.go.dev/github.com/gorilla/websocket) | v1.5.3 | BSD-2-Clause | Copyright (c) 2013 The Gorilla WebSocket Authors |
| [github.com/jackc/pgpassfile](https://pkg.go.dev/github.com/jackc/pgpassfile) | v1.0.0 | MIT | Copyright (c) 2019 Jack Christensen |
| [github.com/jackc/pgservicefile](https://pkg.go.dev/github.com/jackc/pgservicefile) | v0.0.0-20240606120523-5a60cdf6a761 | MIT | Copyright (c) 2020 Jack Christensen |
| [github.com/jackc/pgx/v5](https://pkg.go.dev/github.com/jackc/pgx/v5) | v5.9.2 | MIT | Copyright (c) 2013-2021 Jack Christensen |
| [github.com/jackc/puddle/v2](https://pkg.go.dev/github.com/jackc/puddle/v2) | v2.2.2 | MIT | Copyright (c) 2018 Jack Christensen |
| [golang.org/x/crypto](https://pkg.go.dev/golang.org/x/crypto) | v0.58.0 | BSD-3-Clause | Copyright 2009 The Go Authors |
| [golang.org/x/sync](https://pkg.go.dev/golang.org/x/sync) | v0.24.0 | BSD-3-Clause | Copyright 2009 The Go Authors |
| [golang.org/x/text](https://pkg.go.dev/golang.org/x/text) | v0.43.0 | BSD-3-Clause | Copyright 2009 The Go Authors |

The Go standard library and runtime are also compiled in (BSD-3-Clause, Copyright The Go Authors).

## 2. Libraries bundled into the web UI / Web 画面に含まれるライブラリ

`web/bundle.web.js` and `web/chat-attachment-hash.worker.js`:

| Package | Version | License | Copyright |
|---|---|---|---|
| @babel/runtime | 7.29.7 | MIT | Copyright (c) 2014-present Sebastian McKenzie and other contributors |
| @noble/hashes | 1.8.0 | MIT | Copyright (c) 2022 Paul Miller (https://paulmillr.com) |
| @react-native/assets-registry | 0.81.6 | MIT | Copyright (c) Meta Platforms, Inc. and affiliates |
| @react-native/normalize-colors | 0.74.89 | MIT | Copyright (c) Meta Platforms, Inc. and affiliates |
| @tanstack/query-core | 5.101.0 | MIT | Copyright (c) 2021-present Tanner Linsley |
| @tanstack/react-query | 5.101.0 | MIT | Copyright (c) 2021-present Tanner Linsley |
| css-in-js-utils | 3.1.0 | MIT | Copyright (c) 2017 Robin Frischmann |
| dijkstrajs | 1.0.3 | MIT | Copyright (c) 2008 Michael Bolin; 2016 Tom Kaminski |
| fbjs | 3.0.5 | MIT | Copyright (c) 2013-present, Facebook, Inc |
| hyphenate-style-name | 1.1.0 | BSD-3-Clause | Copyright (c) 2015, Espen Hovlandsdal |
| inline-style-prefixer | 7.0.1 | MIT | Copyright (c) 2015 Robin Frischmann |
| memoize-one | 6.0.0 | MIT | Copyright (c) 2019 Alexander Reardon |
| nullthrows | 1.1.1 | MIT | Copyright (c) 2016 Andres Suarez |
| postcss-value-parser | 4.2.0 | MIT | Copyright (c) Bogdan Chadkin |
| qrcode | 1.5.4 | MIT | Copyright (c) 2012 Ryan Day |
| react-dom | 19.1.4 | MIT | Copyright (c) Meta Platforms, Inc. and affiliates |
| react-native-svg | 15.15.5 | MIT | Copyright (c) 2015-2016 Horcrux |
| react-native-web | 0.21.2 | MIT | Copyright (c) Nicolas Gallagher |
| react | 19.1.4 | MIT | Copyright (c) Meta Platforms, Inc. and affiliates |
| scheduler | 0.26.0 | MIT | Copyright (c) Meta Platforms, Inc. and affiliates |
| styleq | 0.1.3 | MIT | Copyright (c) Nicolas Gallagher |

`web/livekit-client.js` (calls; includes the dependencies of livekit-client):

| Package | Version | License | Copyright |
|---|---|---|---|
| livekit-client | 2.18.8 | Apache-2.0 | Copyright LiveKit, Inc |
| @livekit/mutex | 1.1.1 | Apache-2.0 | Copyright LiveKit, Inc |
| @livekit/protocol | 1.45.3 | Apache-2.0 | Copyright LiveKit, Inc |
| @bufbuild/protobuf | 1.10.1 | Apache-2.0 AND BSD-3-Clause | Copyright Buf Technologies, Inc.; Copyright Google Inc |
| events | 3.3.0 | MIT | Copyright Joyent, Inc. and other Node contributors |
| jose | 6.2.19 | MIT | Copyright (c) 2018 Filip Skokan |
| loglevel | 1.9.2 | MIT | Copyright (c) 2013 Tim Perry |
| sdp | 3.2.3 | MIT | Copyright (c) 2017 Philipp Hancke |
| sdp-transform | 2.15.0 | MIT | Copyright (c) 2013 Eirik Albrigtsen |
| tslib | 2.8.1 | 0BSD | Copyright (c) Microsoft Corporation |
| typed-emitter | 2.1.0 | MIT | Copyright (c) 2018 Andy Wermke |
| webrtc-adapter | 9.0.5 | BSD-3-Clause | Copyright (c) 2014, The WebRTC project authors |

## 3. Programs in the container image / コンテナイメージに含まれるプログラム

`Dockerfile` builds the `jclaw` image on top of the official `alpine` image and installs these Alpine packages (and their dependencies) with `apk`. They are not part of this repository; they are downloaded from the Alpine package mirrors when you build the image.

| Package | License | How JClaw uses it |
|---|---|---|
| ffmpeg | GPL-2.0-or-later AND LGPL-2.1-or-later | Run as a separate process to convert and trim audio (voice messages, call recordings). Not linked into JClaw. |
| curl, jq | curl / MIT | Used by `deploy/mattermost-setup.sh` during first-time setup |
| ca-certificates, tzdata | MPL-2.0 / public domain | TLS roots and time zones |
| Alpine base system (busybox, musl, apk-tools …) | GPL-2.0-only, MIT and others | Operating system of the image |

If you redistribute a built image, the GPL/LGPL terms of these packages apply to them (including offering their corresponding source, which Alpine publishes at https://gitlab.alpinelinux.org/alpine/aports).

## 4. Services started by `compose.yaml` / compose が起動する別コンテナ

These run as separate, unmodified containers pulled from their publishers' official images. JClaw talks to them only over the network. See [NOTICE](NOTICE).

| Image | License |
|---|---|
| mattermost/mattermost-team-edition 11.11.5 | Source: AGPL-3.0; official binaries: MIT (Mattermost, Inc.) |
| postgres 17.12 | PostgreSQL License |
| valkey/valkey 8.1.12 | BSD-3-Clause |
| chrislusf/seaweedfs 4.57 | Apache-2.0 |
| caddy 2.11.9 | Apache-2.0 |
| livekit/livekit-server v1.9.4 | Apache-2.0 |
