# syntax=docker/dockerfile:1

FROM golang:1.27.4-alpine3.23 AS build

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -buildvcs=false -ldflags="-s -w" -o /out/server .

FROM python:3.15.2-alpine3.23 AS runtime

RUN apk add --no-cache ca-certificates ffmpeg nodejs \
 && adduser -D -u 10001 app

ENV PATH="/opt/yt-dlp/bin:${PATH}" \
    PYTHONDONTWRITEBYTECODE=1 \
    PYTHONUNBUFFERED=1 \
    PORT=8080 \
    DOWNLOAD_DIR=/data/downloads \
    HOME=/home/app

# yt-dlp-ejs (in the default extra) needs Node.js for full YouTube support.
RUN python -m venv /opt/yt-dlp \
 && /opt/yt-dlp/bin/pip install --no-cache-dir --upgrade pip \
 && /opt/yt-dlp/bin/pip install --no-cache-dir "yt-dlp[default]==2026.11.23" \
 && yt-dlp --version \
 && ffmpeg -version >/dev/null \
 && node --version

WORKDIR /app
COPY --from=build /out/server /app/server

RUN mkdir -p /data/downloads && chown -R app:app /data /app

USER app
EXPOSE 8080
STOPSIGNAL SIGTERM

HEALTHCHECK --interval=30s --timeout=5s --start-period=15s --retries=3 \
  CMD wget -qO- "http://127.0.0.1:${PORT}/readyz" | grep -qx ok || exit 1

ENTRYPOINT ["/app/server"]
