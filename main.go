package main

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"mime"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/labstack/echo/v5/middleware"
)

//go:embed web
var webFS embed.FS

const (
	readHeaderTimeout = 10 * time.Second
	readTimeout       = 30 * time.Second
	writeTimeout      = 30 * time.Minute
	idleTimeout       = 2 * time.Minute
	maxHeaderBytes    = 64 << 10
)

type config struct {
	addr               string
	downloadDir        string
	fileTTL            time.Duration
	downloadTimeout    time.Duration
	shutdownTimeout    time.Duration
	maxFileMB          int
	maxConcurrent      int
	ytdlpBin           string
	trustProxyHeaders  bool
	rateLimitPerMinute int
	rateLimitBurst     int
	publicOrigin       string
	hstsMaxAge         int
}

type app struct {
	cfg      config
	log      *slog.Logger
	jobs     *jobStore
	sem      chan struct{}
	ctx      context.Context
	cancel   context.CancelFunc
	wg       sync.WaitGroup
	stopMu   sync.Mutex
	stopping bool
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
	defer server.shutdown(cfg.shutdownTimeout)

	e := echo.New()
	e.Logger = logger
	e.Renderer = &echo.TemplateRenderer{
		Template: template.Must(template.ParseFS(webFS, "web/templates/*.html")),
	}
	e.IPExtractor = echo.ExtractIPDirect()
	if cfg.trustProxyHeaders {
		e.IPExtractor = echo.ExtractIPFromXFFHeader()
	}
	e.HTTPErrorHandler = httpErrorHandler

	e.Use(requestID)
	e.Use(requestLogger(logger))
	e.Use(middleware.Recover())
	e.Use(middleware.BodyLimit(16 << 10))
	e.Use(middleware.SecureWithConfig(middleware.SecureConfig{
		XSSProtection:         "0",
		ContentTypeNosniff:    "nosniff",
		XFrameOptions:         "DENY",
		HSTSMaxAge:            cfg.hstsMaxAge,
		HSTSExcludeSubdomains: true,
		ContentSecurityPolicy: contentSecurityPolicy,
		ReferrerPolicy:        "no-referrer",
	}))
	e.Use(securityHeaders)

	e.StaticFS("/static", echo.MustSubFS(webFS, "web/static"))
	e.GET("/", server.index)
	e.GET("/healthz", func(c *echo.Context) error { return c.String(http.StatusOK, "ok") })
	e.GET("/readyz", server.ready)

	postMiddleware := []echo.MiddlewareFunc{server.sameOrigin}
	if cfg.rateLimitPerMinute > 0 {
		postMiddleware = append(postMiddleware, server.downloadRateLimiter())
	}
	e.POST("/downloads", server.startDownload, postMiddleware...)
	e.GET("/downloads/:id", server.downloadStatus)
	e.GET("/files/:id", server.downloadFile)

	start := echo.StartConfig{
		Address:         cfg.addr,
		HideBanner:      true,
		HidePort:        true,
		GracefulTimeout: cfg.shutdownTimeout,
		BeforeServeFunc: func(s *http.Server) error {
			s.ReadHeaderTimeout = readHeaderTimeout
			s.ReadTimeout = readTimeout
			s.WriteTimeout = writeTimeout
			s.IdleTimeout = idleTimeout
			s.MaxHeaderBytes = maxHeaderBytes
			return nil
		},
	}

	logger.Info("server starting",
		"address", cfg.addr,
		"download_dir", cfg.downloadDir,
		"trust_proxy_headers", cfg.trustProxyHeaders,
		"rate_limit_per_minute", cfg.rateLimitPerMinute,
		"max_concurrent_downloads", cfg.maxConcurrent,
	)
	if err := start.Start(ctx, e); err != nil && ctx.Err() == nil {
		logger.Error("server stopped", "error", err)
		os.Exit(1)
	}
}

func newApp(cfg config, logger *slog.Logger, parent context.Context) (*app, error) {
	if _, err := exec.LookPath(cfg.ytdlpBin); err != nil {
		return nil, fmt.Errorf("yt-dlp executable %q not found: %w", cfg.ytdlpBin, err)
	}
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		return nil, errors.New("ffmpeg executable not found in PATH")
	}
	if err := os.MkdirAll(cfg.downloadDir, 0o755); err != nil {
		return nil, fmt.Errorf("create download directory: %w", err)
	}
	if err := checkWritable(cfg.downloadDir); err != nil {
		return nil, err
	}

	ctx, cancel := context.WithCancel(parent)
	a := &app{
		cfg:    cfg,
		log:    logger,
		jobs:   newJobStore(cfg.fileTTL),
		sem:    make(chan struct{}, cfg.maxConcurrent),
		ctx:    ctx,
		cancel: cancel,
	}
	a.jobs.restore(cfg.downloadDir)
	go a.jobs.cleanup(ctx)
	return a, nil
}

func checkWritable(dir string) error {
	f, err := os.CreateTemp(dir, ".ready-*")
	if err != nil {
		return fmt.Errorf("download directory is not writable: %w", err)
	}
	name := f.Name()
	if err := f.Close(); err != nil {
		_ = os.Remove(name)
		return fmt.Errorf("download directory is not writable: %w", err)
	}
	if err := os.Remove(name); err != nil {
		return fmt.Errorf("download directory is not writable: %w", err)
	}
	return nil
}

func (a *app) shutdown(timeout time.Duration) {
	a.stopMu.Lock()
	a.stopping = true
	a.stopMu.Unlock()

	a.cancel()

	done := make(chan struct{})
	go func() {
		a.wg.Wait()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(timeout):
		a.log.Warn("shutdown timed out waiting for active downloads")
	}
}

func loadConfig() (config, error) {
	port, err := envInt("PORT", 8080)
	if err != nil || port < 1 || port > 65535 {
		return config{}, errors.New("PORT must be a number between 1 and 65535")
	}

	ttl, err := envDuration("FILE_TTL", "30m")
	if err != nil {
		return config{}, err
	}
	timeout, err := envDuration("DOWNLOAD_TIMEOUT", "10m")
	if err != nil {
		return config{}, err
	}
	shutdown, err := envDuration("SHUTDOWN_TIMEOUT", "15s")
	if err != nil {
		return config{}, err
	}

	maxFileMB, err := envInt("MAX_FILESIZE_MB", 500)
	if err != nil || maxFileMB <= 0 {
		return config{}, errors.New("MAX_FILESIZE_MB must be a positive integer")
	}

	maxConcurrent, err := envInt("MAX_CONCURRENT_DOWNLOADS", 2)
	if err != nil || maxConcurrent < 1 {
		return config{}, errors.New("MAX_CONCURRENT_DOWNLOADS must be at least 1")
	}

	trustProxy, err := envBool("TRUST_PROXY_HEADERS", false)
	if err != nil {
		return config{}, err
	}

	rateLimit, err := envInt("DOWNLOAD_RATE_LIMIT_PER_MINUTE", 10)
	if err != nil || rateLimit < 0 {
		return config{}, errors.New("DOWNLOAD_RATE_LIMIT_PER_MINUTE must be zero or a positive integer")
	}

	burst, err := envInt("DOWNLOAD_RATE_LIMIT_BURST", 3)
	if err != nil || burst < 1 {
		return config{}, errors.New("DOWNLOAD_RATE_LIMIT_BURST must be at least 1")
	}

	hstsMaxAge, err := envInt("HSTS_MAX_AGE", 0)
	if err != nil || hstsMaxAge < 0 {
		return config{}, errors.New("HSTS_MAX_AGE must be zero or a positive number of seconds")
	}

	publicOrigin, err := parsePublicOrigin(os.Getenv("PUBLIC_ORIGIN"))
	if err != nil {
		return config{}, err
	}

	return config{
		addr:               ":" + strconv.Itoa(port),
		downloadDir:        envOr("DOWNLOAD_DIR", "./downloads"),
		fileTTL:            ttl,
		downloadTimeout:    timeout,
		shutdownTimeout:    shutdown,
		maxFileMB:          maxFileMB,
		maxConcurrent:      maxConcurrent,
		ytdlpBin:           envOr("YTDLP_BIN", "yt-dlp"),
		trustProxyHeaders:  trustProxy,
		rateLimitPerMinute: rateLimit,
		rateLimitBurst:     burst,
		publicOrigin:       publicOrigin,
		hstsMaxAge:         hstsMaxAge,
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

func envBool(key string, fallback bool) (bool, error) {
	value := os.Getenv(key)
	if value == "" {
		return fallback, nil
	}
	parsed, err := strconv.ParseBool(value)
	if err != nil {
		return false, fmt.Errorf("%s must be true or false", key)
	}
	return parsed, nil
}

func envDuration(key, fallback string) (time.Duration, error) {
	value, err := time.ParseDuration(envOr(key, fallback))
	if err != nil || value <= 0 {
		return 0, fmt.Errorf("%s must be a positive duration (for example 30m)", key)
	}
	return value, nil
}

func (a *app) index(c *echo.Context) error {
	c.Response().Header().Set("Cache-Control", "no-store")
	return c.Render(http.StatusOK, "index", nil)
}

func (a *app) ready(c *echo.Context) error {
	if _, err := os.Stat(a.cfg.downloadDir); err != nil {
		return c.String(http.StatusServiceUnavailable, "not ready")
	}
	if _, err := exec.LookPath(a.cfg.ytdlpBin); err != nil {
		return c.String(http.StatusServiceUnavailable, "not ready")
	}
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		return c.String(http.StatusServiceUnavailable, "not ready")
	}
	return c.String(http.StatusOK, "ok")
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

	a.stopMu.Lock()
	if a.stopping {
		a.stopMu.Unlock()
		<-a.sem
		return a.renderError(c, http.StatusServiceUnavailable, "The server is shutting down. Try again shortly.")
	}
	a.wg.Add(1)
	a.stopMu.Unlock()

	job := a.jobs.create(videoURL, videoID, format.Label)
	a.log.Info("download queued", "job", job.ID, "video", videoID, "format", format.Label)
	current := *job
	current.Fresh = true

	go func() {
		defer a.wg.Done()
		defer func() { <-a.sem }()
		a.runJob(job, format)
	}()

	return c.Render(http.StatusOK, "job", current)
}

func (a *app) downloadStatus(c *echo.Context) error {
	c.Response().Header().Set("Cache-Control", "no-store")

	current, ok := a.jobs.snapshot(c.Param("id"))
	if !ok {
		return a.renderStatusError(c, http.StatusNotFound, "This download has expired. Start a new one.")
	}

	if current.Status != statusWorking {
		// The poller may only replace its own text while working. Moving to a
		// final state needs to replace the whole card and stop polling.
		current.Fresh = true
		current.OOB = true
	}
	return c.Render(http.StatusOK, "job-status", current)
}

// renderStatusError returns an out-of-band error card for a status poll. The
// regular renderError partial is for form submissions, where the card is the
// primary target rather than a swap into the working card.
func (a *app) renderStatusError(c *echo.Context, code int, message string) error {
	id := c.Param("id")
	if !validJobID(id) {
		id = ""
	}
	return c.Render(code, "job-status", job{ID: id, Status: statusError, Err: message, Fresh: true, OOB: true})
}

func (a *app) downloadFile(c *echo.Context) error {
	job, ok := a.jobs.snapshot(c.Param("id"))
	if !ok || job.Status != statusDone {
		return c.String(http.StatusNotFound, "This file has expired. Start a new download.")
	}

	c.Response().Header().Set("Cache-Control", "private, no-store")
	disposition := mime.FormatMediaType("attachment", map[string]string{"filename": job.FileName})
	c.Response().Header().Set("Content-Disposition", disposition)
	http.ServeFile(c.Response(), c.Request(), job.File)
	return nil
}

func (a *app) renderError(c *echo.Context, code int, message string) error {
	return c.Render(code, "job", job{Status: statusError, Err: message})
}
