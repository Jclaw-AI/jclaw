# One image for every JClaw service. docker compose starts it once per
# service with a different command (jclaw-core, jclaw-chat, ...).

ARG GO_VERSION=1.27.3
ARG NODE_VERSION=22

FROM node:${NODE_VERSION}-alpine AS web
WORKDIR /src/web
RUN corepack enable
COPY web/package.json web/pnpm-lock.yaml web/pnpm-workspace.yaml ./
RUN pnpm install --frozen-lockfile
COPY web/ ./
RUN pnpm run build \
 && mkdir -p /out \
 && cp web/index.html web/bundle.web.js web/chat-attachment-hash.worker.js web/livekit-client.js web/locale-*.json /out/ \
 && if [ -d web/static ]; then cp -r web/static/. /out/; fi

FROM golang:${GO_VERSION}-alpine AS server
WORKDIR /src/server
COPY server/go.mod server/go.sum ./
RUN go mod download
COPY server/ ./
COPY VERSION /VERSION
ARG TARGETOS
ARG TARGETARCH
RUN set -eux; \
    version="$(cat /VERSION)"; \
    mkdir -p /out; \
    for cmd in jclaw-core jclaw-auth jclaw-people jclaw-chat jclaw-worker jclaw-resource jclaw-call jclaw-admin jclaw-ai jclaw-migrate; do \
      CGO_ENABLED=0 GOOS="${TARGETOS:-linux}" GOARCH="${TARGETARCH:-$(go env GOARCH)}" \
        go build -trimpath \
        -ldflags="-s -w -buildid= -X github.com/Jclaw-AI/jclaw/server/internal/platform/buildinfo.revision=${version}" \
        -o "/out/${cmd}" "./cmd/${cmd}"; \
    done

FROM alpine:3.22
# ffmpeg: call recordings and video thumbnails. curl + jq: the setup script.
RUN apk add --no-cache ca-certificates tzdata ffmpeg curl jq \
 && addgroup -S jclaw && adduser -S -G jclaw -h /home/jclaw -s /sbin/nologin jclaw \
 && mkdir -p /opt/jclaw/config /opt/jclaw/web /var/lib/jclaw /var/lib/jclaw-state /var/lib/livekit-recordings \
 && chown -R jclaw:jclaw /var/lib/jclaw /var/lib/jclaw-state /var/lib/livekit-recordings
COPY --from=server /out/ /usr/local/bin/
COPY --from=web /out/ /opt/jclaw/web/
COPY server/config/manifests/ /opt/jclaw/config/manifests/
COPY deploy/routes.json deploy/apps.json /opt/jclaw/config/
COPY deploy/entrypoint.sh /usr/local/bin/jclaw-entrypoint
COPY deploy/mattermost-setup.sh /opt/jclaw/mattermost-setup.sh
COPY VERSION /opt/jclaw/VERSION
USER jclaw:jclaw
WORKDIR /var/lib/jclaw
ENTRYPOINT ["jclaw-entrypoint"]
CMD ["jclaw-core"]
