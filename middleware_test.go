package main

import (
	"html/template"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/labstack/echo/v5"
)

func TestParsePublicOrigin(t *testing.T) {
	tests := []struct {
		input   string
		want    string
		wantErr bool
	}{
		{"", "", false},
		{"https://yt.example.com", "https://yt.example.com", false},
		{"https://yt.example.com/", "https://yt.example.com", false},
		{" http://localhost:8080 ", "http://localhost:8080", false},
		{"ftp://yt.example.com", "", true},
		{"https://", "", true},
		{"https://yt.example.com/path", "", true},
		{"https://user@yt.example.com", "", true},
		{"https://yt.example.com?x=1", "", true},
	}
	for _, test := range tests {
		got, err := parsePublicOrigin(test.input)
		if test.wantErr {
			if err == nil {
				t.Errorf("parsePublicOrigin(%q) expected an error, got %q", test.input, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("parsePublicOrigin(%q): %v", test.input, err)
			continue
		}
		if got != test.want {
			t.Errorf("parsePublicOrigin(%q) = %q, want %q", test.input, got, test.want)
		}
	}
}

func TestSameOriginMiddleware(t *testing.T) {
	e := echo.New()
	e.Renderer = &echo.TemplateRenderer{
		Template: template.Must(template.ParseFS(webFS, "web/templates/*.html")),
	}

	a := &app{cfg: config{}}
	e.POST("/downloads", func(c *echo.Context) error {
		return c.String(http.StatusOK, "ok")
	}, a.sameOrigin)

	tests := []struct {
		name       string
		origin     string
		fetchSite  string
		wantStatus int
	}{
		{"no browser headers", "", "", http.StatusOK},
		{"same origin", "http://example.com", "same-origin", http.StatusOK},
		{"cross site", "http://evil.example", "cross-site", http.StatusForbidden},
		{"origin mismatch", "http://evil.example", "same-site", http.StatusForbidden},
		{"same host", "http://example.com", "same-site", http.StatusOK},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/downloads", nil)
			req.Host = "example.com"
			if test.origin != "" {
				req.Header.Set("Origin", test.origin)
			}
			if test.fetchSite != "" {
				req.Header.Set("Sec-Fetch-Site", test.fetchSite)
			}
			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, req)

			if rec.Code != test.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, test.wantStatus)
			}
		})
	}
}

func TestSameOriginWithPublicOrigin(t *testing.T) {
	e := echo.New()
	e.Renderer = &echo.TemplateRenderer{
		Template: template.Must(template.ParseFS(webFS, "web/templates/*.html")),
	}

	a := &app{cfg: config{publicOrigin: "https://yt.example.com"}}
	e.POST("/downloads", func(c *echo.Context) error {
		return c.String(http.StatusOK, "ok")
	}, a.sameOrigin)

	for origin, want := range map[string]int{
		"https://yt.example.com": http.StatusOK,
		"https://evil.example":   http.StatusForbidden,
	} {
		req := httptest.NewRequest(http.MethodPost, "/downloads", nil)
		req.Host = "internal-app:8080"
		req.Header.Set("Origin", origin)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Errorf("origin %q: status = %d, want %d", origin, rec.Code, want)
		}
	}
}
