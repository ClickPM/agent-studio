# syntax=docker/dockerfile:1

FROM node:22-bookworm-slim AS web-builder
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ ./
RUN npm run build

FROM golang:1.27-bookworm AS go-builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY skills/ ./skills/
COPY --from=web-builder /src/web/dist/ ./internal/webui/dist/
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/studio ./cmd/studio

FROM debian:bookworm-slim AS runtime
RUN apt-get update \
    && apt-get install -y --no-install-recommends \
        ca-certificates \
        chromium \
        curl \
        ffmpeg \
        fonts-liberation \
        fonts-noto-cjk \
    && rm -rf /var/lib/apt/lists/* \
    && groupadd --system studio \
    && useradd --system --gid studio --create-home --home-dir /home/studio studio \
    && mkdir -p /data \
    && chown -R studio:studio /data

COPY --from=go-builder /out/studio /usr/local/bin/studio

ENV CHROME_PATH=/usr/bin/chromium
ENV STUDIO_HOME=/data
ENV STUDIO_PUBLIC_URL=""
ENV STUDIO_CONTENT_URL=""

VOLUME ["/data"]
USER studio
EXPOSE 4810

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
    CMD curl -fsS http://127.0.0.1:4810/healthz || exit 1

ENTRYPOINT ["/usr/local/bin/studio"]
CMD ["serve", "--mode", "remote", "--addr", "0.0.0.0:4810", "--home", "/data"]
