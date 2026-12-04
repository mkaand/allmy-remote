package core

import (
	"context"
	"image/png"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestRoutes(t *testing.T) {
	tests := []struct {
		method string
		path   string
		ready  bool
		code   int
		body   string
	}{
		{"GET", "/", true, 200, "AllMy Remote"},
		{"GET", "/style.css", true, 200, "color-scheme"},
		{"GET", "/app.js", true, 200, "AllMy Remote"},
		{"GET", "/allmy-theme-init.js", true, 200, "allmy-theme"},
		{"GET", "/allmy-theme-controls.css", true, 200, "allmy-theme-switch"},
		{"GET", "/health", false, 200, "\"ok\""},
		{"GET", "/ready", true, 200, "\"ready\""},
		{"GET", "/ready", false, 503, "\"not_ready\""},
		{"HEAD", "/health", true, 200, ""},
		{"GET", "/api/v1/devices", true, 404, ""},
		{"GET", "/missing", true, 404, ""},
		{"POST", "/health", true, 405, ""},
	}
	for _, tt := range tests {
		t.Run(tt.method+" "+tt.path+" "+tt.body, func(t *testing.T) {
			res := httptest.NewRecorder()
			Handler(func() bool { return tt.ready }, nil).ServeHTTP(res, httptest.NewRequest(tt.method, tt.path, nil))
			if res.Code != tt.code || !strings.Contains(res.Body.String(), tt.body) {
				t.Fatalf("unexpected response: %d %q", res.Code, res.Body.String())
			}
			cache := "no-store"
			switch tt.path {
			case "/style.css", "/app.js", "/allmy-theme-init.js", "/allmy-theme-controls.css":
				cache = "private, no-cache"
			}
			if res.Header().Get("Cache-Control") != cache ||
				res.Header().Get("X-Content-Type-Options") != "nosniff" ||
				res.Header().Get("Content-Security-Policy") == "" {
				t.Fatal("missing response security headers")
			}
		})
	}
}

func TestBrandAssets(t *testing.T) {
	handler := Handler(func() bool { return true }, nil)
	for _, tt := range []struct {
		path   string
		width  int
		height int
	}{
		{"/logo.png", 480, 78},
		{"/logo-dark.png", 480, 78},
		{"/favicon.png", 180, 180},
		{"/apple-touch-icon.png", 180, 180},
	} {
		t.Run(tt.path, func(t *testing.T) {
			res := httptest.NewRecorder()
			handler.ServeHTTP(res, httptest.NewRequest("GET", tt.path, nil))
			if res.Code != http.StatusOK || res.Header().Get("Content-Type") != "image/png" {
				t.Fatalf("unexpected asset response: %d %s", res.Code, res.Header().Get("Content-Type"))
			}
			img, err := png.Decode(res.Body)
			if err != nil {
				t.Fatal(err)
			}
			if img.Bounds().Dx() != tt.width || img.Bounds().Dy() != tt.height {
				t.Fatalf("unexpected dimensions: %v", img.Bounds())
			}
			if !strings.Contains(res.Header().Get("Content-Security-Policy"), "img-src 'self'") {
				t.Fatal("missing same-origin image restriction")
			}
		})
	}
}

func TestGracefulShutdown(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- serve(ctx, listener, nil) }()

	client := &http.Client{Timeout: 2 * time.Second}
	res, err := client.Get("http://" + listener.Addr().String() + "/ready")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	client.CloseIdleConnections()
	if res.StatusCode != 200 {
		t.Fatalf("expected ready, got %d", res.StatusCode)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(6 * time.Second):
		t.Fatal("shutdown timed out")
	}
}

func TestStaticRevalidation(t *testing.T) {
	h := Handler(func() bool { return true }, nil)
	for _, path := range []string{"/app.js", "/style.css", "/logo.png", "/allmy-theme-init.js", "/allmy-theme-controls.css"} {
		first := httptest.NewRecorder()
		h.ServeHTTP(first, httptest.NewRequest("GET", path, nil))
		tag := first.Header().Get("ETag")
		if first.Code != 200 || tag == "" || first.Header().Get("Cache-Control") != "private, no-cache" {
			t.Fatal("static asset missing revalidation policy")
		}
		req := httptest.NewRequest("GET", path, nil)
		req.Header.Set("If-None-Match", tag)
		second := httptest.NewRecorder()
		h.ServeHTTP(second, req)
		if second.Code != 304 || second.Body.Len() != 0 {
			t.Fatal("static revalidation transferred a body")
		}
		req.Header.Set("If-None-Match", "\"stale\"")
		third := httptest.NewRecorder()
		h.ServeHTTP(third, req)
		if third.Code != 200 || third.Body.Len() != first.Body.Len() {
			t.Fatal("changed asset validator did not return content")
		}
		t.Logf("STATIC_ASSET path=%s cold_body_bytes=%d revalidated_body_bytes=%d", path, first.Body.Len(), second.Body.Len())
	}
	for _, path := range []string{"/", "/health", "/api/v1/session", "/api/v1/devices"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("ETag") != "" {
			t.Fatal("non-static response became cacheable")
		}
	}
}
