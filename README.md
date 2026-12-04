# Take It Offline

A small YouTube downloader demo built with **Go**, **Echo v5**, and **HTMX 4**.
Paste a link, pick MP3 audio or an MP4 with audio, and watch a tiny 3D cube spin
while the server runs `yt-dlp`.

> **Use responsibly.** Downloading content you do not own or have permission to
> save may violate YouTube's Terms of Service and copyright law. This project
> exists to demonstrate a Go + HTMX workflow. It does not bypass DRM, scrape
> private APIs, or reverse engineer YouTube. Use it only with content you have
> the rights to download.

## What it does

- **Audio:** best available audio, converted to MP3 by ffmpeg.
- **Video:** MP4 with audio at 360p, 480p, 720p, 1080p, or best available.
- **Safe input handling:** only allowlisted YouTube hosts are accepted, the
  video ID is validated, and yt-dlp receives a rebuilt canonical URL.
- **Async jobs:** downloads run in the background while HTMX polls for status,
  so long downloads do not hit request timeouts.
- **Automatic cleanup:** finished files expire after `FILE_TTL` (30 minutes by
  default), and stale folders from a previous process are removed at startup.
- **One binary:** templates and static assets are embedded with `go:embed`.

## Requirements (local development)

- [Go 1.27+](https://go.dev/dl/)
- [yt-dlp](https://github.com/yt-dlp/yt-dlp/wiki/Installation) on `PATH`
- [ffmpeg](https://ffmpeg.org/download.html) on `PATH` (audio conversion and
  video/audio muxing)
- [Node.js](https://nodejs.org/) LTS on `PATH` (needed by `yt-dlp-ejs` for full
  YouTube support)

On Windows, `YTDLP_BIN` can point at a full executable path if `yt-dlp` is not
on `PATH`.

## Run locally

```sh
go mod download
go run .
```

Open <http://localhost:8080>.

The Go app reads environment variables directly. A `.env` file is **not** loaded
automatically; it is only used by Docker Compose. Set variables in your shell
before `go run .`, for example:

```powershell
$env:PORT = "9090"
$env:FILE_TTL = "15m"
go run .
```

```sh
PORT=9090 FILE_TTL=15m go run .
```

## Run with Docker

The image bundles yt-dlp, ffmpeg, and Node.js, runs as a non-root user, and
includes a healthcheck.

```sh
copy .env.example .env   # Windows
# cp .env.example .env   # macOS / Linux
docker compose up --build
```

Open <http://localhost:8080> (or the host `PORT` from `.env`). Compose maps the
host port to the container's fixed port `8080` and stores downloads in the
`downloads` named volume.

Without Compose:

```sh
docker build -t yt-video-downloader .
docker run --rm --init -p 8080:8080 -v ytdl-downloads:/data/downloads yt-video-downloader
```

> YouTube may block datacenter IPs or require cookies/PO tokens for some videos.
> A container that works on your laptop can still fail on a cloud host. That is
> an upstream limitation of yt-dlp, not something this demo tries to bypass.

## Configuration

| Variable | Default | Purpose |
| --- | --- | --- |
| `PORT` | `8080` | HTTP port inside the container; Compose also uses it as the host port. |
| `DOWNLOAD_DIR` | `./downloads` | Directory for in-progress and finished files. |
| `FILE_TTL` | `30m` | How long a finished download stays available. |
| `DOWNLOAD_TIMEOUT` | `10m` | Maximum runtime for one yt-dlp job. |
| `MAX_FILESIZE_MB` | `500` | Reject larger files; also passed to yt-dlp as `--max-filesize`. |
| `MAX_CONCURRENT_DOWNLOADS` | `2` | Number of yt-dlp processes allowed at once. |
| `YTDLP_BIN` | `yt-dlp` | Path or name of the yt-dlp executable. |

Durations use Go syntax: `30m`, `1h`, `10m30s`.

## How a download works

1. `POST /downloads` validates the URL, format, and quality.
2. The URL is parsed with an allowlist of YouTube hosts and reduced to an
   11-character video ID. The canonical `https://www.youtube.com/watch?v=...`
   URL is passed to yt-dlp **after `--`**, never the raw user input.
3. A job ID is stored in an in-memory map, a semaphore caps concurrency, and a
   goroutine runs yt-dlp in a unique folder under `DOWNLOAD_DIR`.
4. The initial HTML response renders a working card with
   `hx-trigger="load delay:1s"`. Each poll hits `GET /downloads/:id` and swaps
   the card until it becomes a result or an error.
5. `GET /files/:id` serves the finished file as an attachment, but only while
   the job exists and is complete.
6. A janitor deletes files and job records after `FILE_TTL`.

Useful routes:

| Route | Purpose |
| --- | --- |
| `GET /` | Upload form. |
| `POST /downloads` | Start a job; returns the HTMX job partial. |
| `GET /downloads/:id` | Job status partial for polling. |
| `GET /files/:id` | Download the finished file. |
| `GET /healthz` | Healthcheck. |
| `GET /static/*` | Embedded CSS and vendored HTMX. |

## Tests

```sh
gofmt -w .
go vet ./...
go test ./...
```

The tests cover URL allowlisting/canonicalization, format validation, yt-dlp
argument construction (including the `--` terminator), and byte formatting.
They do not invoke yt-dlp.

## Limitations

- Single instance only: jobs live in memory, so a restart loses status pages.
  Downloads are not resumable across restarts.
- Playlists, channels, and search URLs are rejected. One video per request.
- The UI caps specific choices at 1080p; "best available" can be higher.
- Live streams may run until `DOWNLOAD_TIMEOUT`.
- No authentication, user accounts, or per-user rate limiting. Do not expose
  this demo directly to the public internet without putting auth and rate limits
  in front of it.
- yt-dlp changes frequently. If YouTube breaks, update the version pinned in
  `Dockerfile` (and locally with `python -m pip install -U "yt-dlp[default]"`).

## Third-party notes

- [Echo](https://echo.labstack.com/) is MIT licensed.
- [HTMX](https://htmx.org/) is BSD licensed; the vendored license is in
  `web/static/htmx.LICENSE.txt`.
- [yt-dlp](https://github.com/yt-dlp/yt-dlp) is Unlicense licensed and depends on
  other packages with their own licenses.
- ffmpeg licensing depends on the build; Alpine's package is used here.

This project is not affiliated with YouTube or Google.
