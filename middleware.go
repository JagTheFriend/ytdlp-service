package main

import (
	"crypto/rand"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/labstack/echo/v5/middleware"
)

// HTMX injects a tiny <style> block for its indicator CSS, so style-src needs
// 'unsafe-inline'. Scripts remain locked to same-origin files.
const contentSecurityPolicy = "default-src 'self'; base-uri 'none'; form-action 'self'; " +
	"frame-ancestors 'none'; object-src 'none'; script-src 'self'; " +
	"style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self'; " +
	"connect-src 'self'; manifest-src 'self'"

func requestID(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c *echo.Context) error {
		// Always generate the ID instead of trusting an unbounded client header.
		c.Response().Header().Set(echo.HeaderXRequestID, rand.Text())
		return next(c)
	}
}

func requestLogger(logger *slog.Logger) echo.MiddlewareFunc {
	return middleware.RequestLoggerWithConfig(middleware.RequestLoggerConfig{
		Skipper: func(c *echo.Context) bool {
			switch c.Request().URL.Path {
			case "/healthz", "/readyz":
				return true
			}
			return false
		},
		LogLatency:      true,
		LogRemoteIP:     true,
		LogMethod:       true,
		LogURIPath:      true,
		LogRequestID:    true,
		LogStatus:       true,
		LogUserAgent:    true,
		LogResponseSize: true,
		HandleError:     true,
		LogValuesFunc: func(_ *echo.Context, v middleware.RequestLoggerValues) error {
			attrs := []any{
				slog.String("method", v.Method),
				slog.String("path", v.URIPath),
				slog.Int("status", v.Status),
				slog.Duration("latency", v.Latency),
				slog.String("remote_ip", v.RemoteIP),
				slog.String("user_agent", v.UserAgent),
				slog.String("request_id", v.RequestID),
				slog.Int64("bytes_out", v.ResponseSize),
			}
			if v.Error != nil {
				attrs = append(attrs, slog.String("error", v.Error.Error()))
				if v.Status >= 500 {
					logger.Error("request", attrs...)
				} else {
					logger.Warn("request", attrs...)
				}
				return nil
			}
			logger.Info("request", attrs...)
			return nil
		},
	})
}

func securityHeaders(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c *echo.Context) error {
		h := c.Response().Header()
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=(), usb=()")
		h.Set("X-Permitted-Cross-Domain-Policies", "none")
		return next(c)
	}
}

func parsePublicOrigin(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}

	u, err := url.Parse(raw)
	if err != nil {
		return "", errors.New("PUBLIC_ORIGIN must be an origin such as https://yt.example.com")
	}
	scheme := strings.ToLower(u.Scheme)
	if (scheme != "http" && scheme != "https") || u.Host == "" || u.User != nil ||
		(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("PUBLIC_ORIGIN must be an origin such as https://yt.example.com")
	}
	return scheme + "://" + u.Host, nil
}

// sameOrigin blocks cross-site form posts without requiring a session or token.
// It is not a substitute for authentication, but it stops other websites from
// triggering downloads on a visitor's behalf.
func (a *app) sameOrigin(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c *echo.Context) error {
		r := c.Request()

		if strings.EqualFold(r.Header.Get("Sec-Fetch-Site"), "cross-site") {
			return a.rejectCrossOrigin(c)
		}

		origin := strings.TrimSuffix(r.Header.Get("Origin"), "/")
		if origin == "" {
			return next(c)
		}

		if a.cfg.publicOrigin != "" {
			if !strings.EqualFold(origin, a.cfg.publicOrigin) {
				return a.rejectCrossOrigin(c)
			}
			return next(c)
		}

		u, err := url.Parse(origin)
		if err != nil {
			return a.rejectCrossOrigin(c)
		}
		scheme := strings.ToLower(u.Scheme)
		if (scheme != "http" && scheme != "https") || !strings.EqualFold(u.Host, r.Host) {
			return a.rejectCrossOrigin(c)
		}
		return next(c)
	}
}

func (a *app) rejectCrossOrigin(c *echo.Context) error {
	c.Response().Header().Set("Cache-Control", "no-store")
	c.Response().Header().Set("Vary", "Origin, Sec-Fetch-Site")
	return a.renderError(c, http.StatusForbidden, "Cross-site requests are not allowed.")
}

func (a *app) downloadRateLimiter() echo.MiddlewareFunc {
	store := middleware.NewRateLimiterMemoryStoreWithConfig(middleware.RateLimiterMemoryStoreConfig{
		Rate:      float64(a.cfg.rateLimitPerMinute) / 60,
		Burst:     a.cfg.rateLimitBurst,
		ExpiresIn: 10 * time.Minute,
	})
	return middleware.RateLimiterWithConfig(middleware.RateLimiterConfig{
		Store: store,
		DenyHandler: func(c *echo.Context, _ string, _ error) error {
			c.Response().Header().Set("Retry-After", "60")
			c.Response().Header().Set("Cache-Control", "no-store")
			return a.renderError(c, http.StatusTooManyRequests, "Too many downloads from your network. Wait a minute and try again.")
		},
	})
}

func httpErrorHandler(c *echo.Context, err error) {
	code := http.StatusInternalServerError
	var he *echo.HTTPError
	if errors.As(err, &he) && he.Code >= 400 && he.Code <= 599 {
		code = he.Code
	}

	if res, err := echo.UnwrapResponse(c.Response()); err == nil && res.Committed {
		return
	}

	c.Response().Header().Set("Cache-Control", "no-store")
	if c.Request().Header.Get("HX-Request") == "true" {
		view := job{Status: statusError, Err: publicError(code)}
		templateName := "job"
		if c.Request().Method == http.MethodGet && strings.HasPrefix(c.Request().URL.Path, "/downloads/") {
			// A failed status poll targets the working card's inner content, so
			// the error card has to replace the whole card out of band.
			view.Fresh = true
			view.OOB = true
			templateName = "job-status"
		}
		if renderErr := c.Render(code, templateName, view); renderErr == nil {
			return
		}
	}
	_ = c.String(code, publicError(code))
}

func publicError(code int) string {
	switch code {
	case http.StatusNotFound:
		return "Page not found."
	case http.StatusMethodNotAllowed:
		return "Method not allowed."
	case http.StatusRequestEntityTooLarge:
		return "That request is too large."
	case http.StatusTooManyRequests:
		return "Too many requests. Try again shortly."
	}
	if code >= 500 {
		return "Something went wrong on the server."
	}
	return http.StatusText(code)
}
