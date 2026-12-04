package main

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/labstack/echo/v5/middleware"
)

//go:embed web
var webFS embed.FS

type config struct {
	addr            string
	downloadDir     string
	fileTTL         time.Duration
	downloadTimeout time.Duration
	maxFileMB       int
	maxConcurrent   int
	ytdlpBin        string
}

type app struct {
	cfg  config
	log  *slog.Logger
	jobs *jobStore
	sem  chan struct{}
}

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))

	cfg, err := loadConfig()
	if err != nil {
		logger.Error("invalid configuration", "error", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	server, err := newApp(cfg, logger, ctx)
	if err != nil {
		logger.Error("failed to start", "error", err)
		os.Exit(1)
	}

	e := echo.New()
	e.Logger = logger
	e.Renderer = &echo.TemplateRenderer{
		Template: template.Must(template.ParseFS(webFS, "web/templates/*.html")),
	}
	e.Use(middleware.RequestLogger())
	e.Use(middleware.Recover())
	e.Use(middleware.BodyLimit(16 << 10))
	e.Use(middleware.Secure())

	e.StaticFS("/static", echo.MustSubFS(webFS, "web/static"))
	e.GET("/", server.index)
	e.GET("/healthz", func(c *echo.Context) error { return c.String(http.StatusOK, "ok") })
	e.POST("/downloads", server.startDownload)
	e.GET("/downloads/:id", server.downloadStatus)
	e.GET("/files/:id", server.downloadFile)

	start := echo.StartConfig{
		Address:         cfg.addr,
		HideBanner:      true,
		HidePort:        true,
		GracefulTimeout: 10 * time.Second,
		BeforeServeFunc: func(s *http.Server) error {
			s.ReadHeaderTimeout = 10 * time.Second
			return nil
		},
	}

	logger.Info("server starting", "address", cfg.addr)
	if err := start.Start(ctx, e); err != nil && ctx.Err() == nil {
		logger.Error("server stopped", "error", err)
		os.Exit(1)
	}
}

func newApp(cfg config, logger *slog.Logger, ctx context.Context) (*app, error) {
	if err := os.MkdirAll(cfg.downloadDir, 0o755); err != nil {
		return nil, fmt.Errorf("create download directory: %w", err)
	}
	purgeStaleDownloads(cfg.downloadDir)

	a := &app{
		cfg:  cfg,
		log:  logger,
		jobs: newJobStore(cfg.fileTTL),
		sem:  make(chan struct{}, cfg.maxConcurrent),
	}
	go a.jobs.cleanup(ctx)
	return a, nil
}

func loadConfig() (config, error) {
	port, err := envInt("PORT", 8080)
	if err != nil || port < 1 || port > 65535 {
		return config{}, errors.New("PORT must be a number between 1 and 65535")
	}

	ttl, err := time.ParseDuration(envOr("FILE_TTL", "30m"))
	if err != nil || ttl <= 0 {
		return config{}, errors.New("FILE_TTL must be a positive duration (for example 30m)")
	}

	timeout, err := time.ParseDuration(envOr("DOWNLOAD_TIMEOUT", "10m"))
	if err != nil || timeout <= 0 {
		return config{}, errors.New("DOWNLOAD_TIMEOUT must be a positive duration (for example 10m)")
	}

	maxFileMB, err := envInt("MAX_FILESIZE_MB", 500)
	if err != nil || maxFileMB <= 0 {
		return config{}, errors.New("MAX_FILESIZE_MB must be a positive integer")
	}

	maxConcurrent, err := envInt("MAX_CONCURRENT_DOWNLOADS", 2)
	if err != nil || maxConcurrent < 1 {
		return config{}, errors.New("MAX_CONCURRENT_DOWNLOADS must be at least 1")
	}

	return config{
		addr:            ":" + strconv.Itoa(port),
		downloadDir:     envOr("DOWNLOAD_DIR", "./downloads"),
		fileTTL:         ttl,
		downloadTimeout: timeout,
		maxFileMB:       maxFileMB,
		maxConcurrent:   maxConcurrent,
		ytdlpBin:        envOr("YTDLP_BIN", "yt-dlp"),
	}, nil
}

func envOr(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func envInt(key string, fallback int) (int, error) {
	value := os.Getenv(key)
	if value == "" {
		return fallback, nil
	}
	return strconv.Atoi(value)
}

func (a *app) index(c *echo.Context) error {
	c.Response().Header().Set("Cache-Control", "no-store")
	return c.Render(http.StatusOK, "index", nil)
}

func (a *app) startDownload(c *echo.Context) error {
	c.Response().Header().Set("Cache-Control", "no-store")

	videoURL, videoID, err := normalizeYouTubeURL(c.FormValue("url"))
	if err != nil {
		return a.renderError(c, http.StatusUnprocessableEntity, err.Error())
	}

	format, err := parseFormat(c.FormValue("mode"), c.FormValue("quality"))
	if err != nil {
		return a.renderError(c, http.StatusUnprocessableEntity, err.Error())
	}

	select {
	case a.sem <- struct{}{}:
	default:
		return a.renderError(c, http.StatusTooManyRequests, "The server is busy downloading other videos. Try again in a moment.")
	}

	job := a.jobs.create(videoURL, videoID, format.Label)
	a.log.Info("download queued", "job", job.ID, "video", videoID, "format", format.Label)
	current := *job

	go func() {
		defer func() { <-a.sem }()
		a.runJob(job, format)
	}()

	return c.Render(http.StatusOK, "job", current)
}

func (a *app) downloadStatus(c *echo.Context) error {
	c.Response().Header().Set("Cache-Control", "no-store")

	job, ok := a.jobs.snapshot(c.Param("id"))
	if !ok {
		return a.renderError(c, http.StatusNotFound, "This download has expired. Start a new one.")
	}
	return c.Render(http.StatusOK, "job", job)
}

func (a *app) downloadFile(c *echo.Context) error {
	job, ok := a.jobs.snapshot(c.Param("id"))
	if !ok || job.Status != statusDone {
		return c.String(http.StatusNotFound, "This file has expired. Start a new download.")
	}

	c.Response().Header().Set("Cache-Control", "private, no-store")
	c.Response().Header().Set("Content-Disposition", `attachment; filename="`+job.FileName+`"`)
	http.ServeFile(c.Response(), c.Request(), job.File)
	return nil
}

func (a *app) renderError(c *echo.Context, code int, message string) error {
	return c.Render(code, "job", job{Status: statusError, Err: message})
}
