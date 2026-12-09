# syntax=docker/dockerfile:1
# JClaw server + web UI in one image.

FROM node:24-alpine@sha256:c20202e30389495313c0525dea9595a486ff2b09dda6bdf40bf95706e2498a54 AS web
WORKDIR /web
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY web/ ./
RUN npm run build

FROM golang:1.26-alpine@sha256:7092ef53ed1c692a612acc4547cd4f7779deff8936f5e12bd0da12e61fc06b95 AS server
WORKDIR /src
COPY server/go.mod server/go.sum ./
RUN go mod download
COPY server/ ./
COPY VERSION /VERSION
# The version comes from the VERSION file; the build arg can override it.
ARG VERSION=
RUN v="${VERSION:-$(cat /VERSION)}" && CGO_ENABLED=0 go build -trimpath \
      -ldflags "-s -w -X github.com/Jclaw-AI/jclaw/server/internal/server.Version=${v}" \
      -o /out/jclaw ./cmd/jclaw

FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab
COPY --from=server /out/jclaw /usr/local/bin/jclaw
COPY --from=web /web/dist /app/web
ENV JCLAW_WEB_DIR=/app/web \
    JCLAW_LISTEN_ADDR=:8080
EXPOSE 8080
USER nonroot:nonroot
HEALTHCHECK --interval=10s --timeout=5s --start-period=10s --retries=6 CMD ["/usr/local/bin/jclaw", "healthcheck"]
ENTRYPOINT ["/usr/local/bin/jclaw"]
