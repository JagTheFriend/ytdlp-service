# ytdlp-service

A self-hosted media download service built with **Go**, **Echo v5**, and
**HTMX 4**. Paste a YouTube link, choose MP3 audio or an MP4 with audio, and the
server runs `yt-dlp` in the background while the page polls for status. The web
UI is titled **Take It Offline**.

> **Use responsibly.** Downloading content you do not own or have permission to
> save may violate YouTube's Terms of Service and copyright law. This project
> exists to demonstrate a Go + HTMX workflow. It does not bypass DRM, scrape
> private APIs, or reverse engineer YouTube. Use it only with content you have
> the rights to download.

## What it does

- **Audio:** best available audio, converted to MP3 by ffmpeg.
- **Video:** MP4 with audio at 360p, 480p, 720p, 1080p, or best available.
- **Safe input handling:** allowlisted YouTube hosts, validated 11-character
  video IDs, and a rebuilt canonical URL passed to yt-dlp after `--`.
- **Async jobs:** downloads run in the background while HTMX polls for status.
- **Durable results:** completed downloads are recorded next to their files and
  remain available after a restart until `FILE_TTL` expires.
- **Bounded work:** concurrency limit, download timeout, file-size cap, per-IP
  rate limit, body limit, and HTTP server timeouts.
- **Clean shutdown:** SIGTERM cancels active yt-dlp jobs, waits for them, and
  removes partial folders; stale folders are also cleaned at startup.
- **Defense in depth:** CSP and security headers, same-origin POST checks,
  request IDs, structured logs, and non-root container execution.
- **One binary:** templates and static assets are embedded with `go:embed`.

## Requirements (local development)

- [Go 1.27+](https://go.dev/dl/)
- [yt-dlp](https://github.com/yt-dlp/yt-dlp/wiki/Installation) on `PATH`
- [ffmpeg](https://ffmpeg.org/download.html) on `PATH`
- [Node.js](https://nodejs.org/) LTS on `PATH` (for `yt-dlp-ejs` YouTube support)

Startup fails fast with a clear error if yt-dlp or ffmpeg is missing. On Windows,
`YTDLP_BIN` can point at a full executable path.

## Run locally

```sh
git clone https://github.com/YOUR-USERNAME/ytdlp-service.git
cd ytdlp-service
go mod download
go run .
```

Open <http://localhost:8080>.

The Go app reads environment variables directly. A `.env` file is **not** loaded
automatically; it is only used by Docker Compose. Set variables in your shell:

```powershell
$env:PORT = "9090"
$env:FILE_TTL = "15m"
go run .
```

```sh
PORT=9090 FILE_TTL=15m go run .
```

## Run with Docker

The image bundles yt-dlp, ffmpeg, and Node.js, runs as an unprivileged user, and
includes a `/readyz` healthcheck.

```sh
docker build -t yt-video-downloader .
docker run --rm --init -p 8080:8080 -v ytdl-downloads:/data/downloads yt-video-downloader
```

Open <http://localhost:8080>.

The checked-in `docker-compose.yml` targets reverse-proxy deployments such as
Dokploy: it uses `expose: 8080` instead of publishing a host port. To run it
locally instead, add a temporary mapping to the `app` service:

```yaml
    ports:
      - "8080:8080"
```

The Compose file stores downloads in the `downloads` volume, drops all Linux
capabilities, rotates container logs, and sends SIGTERM with a 30-second grace
period.

## Deploy on Dokploy

The included Compose file works with Dokploy's Docker Compose service type.

1. Push the repository to a Git provider and create a **Docker Compose** service
   in Dokploy using `docker-compose.yml`.
2. In the **Environment** tab, add the variables from `.env.example`. Dokploy
   writes them to a `.env` file next to the Compose file, which the `${...}`
   references pick up. At minimum set:
   - `PUBLIC_ORIGIN=https://yt.iotkiit.in`
   - `TRUST_PROXY_HEADERS=true`
   - `HSTS_MAX_AGE=31536000`
3. Create the DNS `A`/`AAAA` record for the domain, then in **Domains** add
   `yt.iotkiit.in`, select service `app`, container port `8080`, and enable
   HTTPS. Use **Preview Compose** to confirm the generated Traefik labels.
4. Deploy. For Compose services, every domain change requires a redeploy.
5. Confirm `https://yt.iotkiit.in/readyz` returns `ok`.

Dokploy terminates TLS at Traefik and appends `X-Forwarded-For`, so
`TRUST_PROXY_HEADERS=true` and an `https://` `PUBLIC_ORIGIN` are required. The
named `downloads` volume persists finished files across deployments. Keep
`MAX_CONCURRENT_DOWNLOADS` sized for the VPS; ten concurrent ffmpeg merges can
exhaust a small instance. Add authentication at the proxy for anything beyond
a private audience.

## Production checklist

This app is intentionally a single-node demo. It can be run safely for a small
private audience, but it is **not multi-tenant** and has no built-in accounts.
Before exposing it:

1. **Terminate TLS at a reverse proxy** and keep the app port private.
2. Set `PUBLIC_ORIGIN=https://your.domain` and
   `TRUST_PROXY_HEADERS=true` if the proxy appends `X-Forwarded-For`.
3. Set `HSTS_MAX_AGE=31536000` once HTTPS is confirmed working.
4. **Add authentication** at the proxy (basic auth, OIDC, etc.). The app has no
   login, user isolation, or per-user quotas.
5. Keep the per-IP download rate limit enabled and tune
   `MAX_CONCURRENT_DOWNLOADS`, `MAX_FILESIZE_MB`, and `FILE_TTL` for your disk.
6. Rebuild regularly to pick up yt-dlp fixes; YouTube changes break older
   releases. The Dockerfile pins one known version, and the image includes
   `yt-dlp[default]` plus Node.js for `yt-dlp-ejs`.
7. Monitor disk usage and `/readyz`. Completed files expire, but abusive or
   very large traffic can still fill the volume.
8. Do not run multiple replicas against different volumes and expect shared job
   links. Job state and rate limiting are per process.

> YouTube may block datacenter IPs or require cookies/PO tokens for some videos.
> A container that works on your laptop can still fail on a cloud host. That is
> an upstream yt-dlp limitation, not something this demo tries to bypass.

## Configuration

| Variable | Default | Purpose |
| --- | --- | --- |
| `PORT` | `8080` | HTTP port inside the container; Dokploy routes to it via the domain's container port. |
| `DOWNLOAD_DIR` | `./downloads` | Directory for in-progress and finished files. |
| `FILE_TTL` | `30m` | How long a finished download remains available. |
| `DOWNLOAD_TIMEOUT` | `10m` | Maximum runtime for one yt-dlp job. |
| `SHUTDOWN_TIMEOUT` | `15s` | Graceful HTTP and job-shutdown budget. |
| `MAX_FILESIZE_MB` | `500` | Reject larger files; passed to yt-dlp as `--max-filesize`. |
| `MAX_CONCURRENT_DOWNLOADS` | `2` | Maximum simultaneous yt-dlp processes. |
| `YTDLP_BIN` | `yt-dlp` | Path or name of the yt-dlp executable. |
| `DOWNLOAD_RATE_LIMIT_PER_MINUTE` | `10` | Per-IP POST limit; `0` disables it. |
| `DOWNLOAD_RATE_LIMIT_BURST` | `3` | Burst allowance for the download limiter. |
| `TRUST_PROXY_HEADERS` | `false` | Trust `X-Forwarded-For`; only enable behind a proxy you control. |
| `PUBLIC_ORIGIN` | empty | Expected browser origin, for example `https://yt.example.com`. |
| `HSTS_MAX_AGE` | `0` | HSTS max-age in seconds; apply only over HTTPS. |

Durations use Go syntax: `30m`, `1h`, `10m30s`.

The HTTP server uses a 10-second header timeout, 30-second read timeout,
30-minute write timeout (for large downloads), and 2-minute idle timeout. Adjust
the constants in `main.go` if your clients are slower.

## How a download works

1. `POST /downloads` validates the URL, format, and quality, then applies the
   same-origin check and per-IP rate limit.
2. The URL is parsed against a YouTube host allowlist and reduced to an
   11-character video ID. The canonical watch URL is passed to yt-dlp **after
   `--`**, never the raw user input.
3. A job ID is stored in memory, a semaphore caps concurrency, and a goroutine
   runs yt-dlp in a unique folder under `DOWNLOAD_DIR`.
4. On success, `job.json` is written next to the media file. At startup,
   completed jobs within their TTL are restored; incomplete or corrupt folders
   are removed.
5. The initial HTML response renders a working card with
   `hx-trigger="load delay:1s"`. Each poll hits `GET /downloads/:id` and swaps
   the card until it becomes a result or an error.
6. `GET /files/:id` serves the finished file as an attachment, but only while
   the job exists and is complete.
7. A janitor deletes files, metadata, and job records after `FILE_TTL`.

Useful routes:

| Route | Purpose |
| --- | --- |
| `GET /` | Upload form. |
| `POST /downloads` | Start a job; returns the HTMX job partial. |
| `GET /downloads/:id` | Job status partial for polling. |
| `GET /files/:id` | Download the finished file. |
| `GET /healthz` | Liveness check. |
| `GET /readyz` | Readiness check (storage plus yt-dlp/ffmpeg availability). |
| `GET /static/*` | Embedded CSS and vendored HTMX. |

## Tests

```sh
gofmt -w .
go vet ./...
go test ./...
```

Tests cover URL allowlisting/canonicalization, format validation, yt-dlp
arguments, persisted-job restoration, path-safety checks, origin parsing, and
the same-origin middleware. They do not invoke yt-dlp or require a browser.

## Limitations

- Single instance only. Completed jobs survive restarts, but queued/running jobs
  do not, and a second replica will not see the first replica's jobs.
- Playlists, channels, and search URLs are rejected. One video per request.
- The UI caps specific choices at 1080p; "best available" can be higher.
- Live streams may run until `DOWNLOAD_TIMEOUT`.
- No built-in authentication, accounts, or per-user quotas. Use a reverse proxy
  for access control.
- Rate limiting is in-memory and per process; it resets on restart.
- yt-dlp changes frequently. Update the pinned version in `Dockerfile` (and
  locally with `python -m pip install -U "yt-dlp[default]"`).

## Third-party notes

- [Echo](https://echo.labstack.com/) is MIT licensed.
- [HTMX](https://htmx.org/) is BSD licensed; the vendored license is in
  `web/static/htmx.LICENSE.txt`.
- [yt-dlp](https://github.com/yt-dlp/yt-dlp) is Unlicense licensed and depends on
  other packages with their own licenses.
- ffmpeg licensing depends on the build; Alpine's package is used here.

This project is not affiliated with YouTube or Google.
