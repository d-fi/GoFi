package web

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/d-fi/GoFi/internal/dfi"
)

func withCDN(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	cdn := httptest.NewTLSServer(handler)
	t.Cleanup(cdn.Close)
	old := previewHTTPClient
	previewHTTPClient = cdn.Client()
	t.Cleanup(func() { previewHTTPClient = old })
	return cdn
}

func withResolver(t *testing.T, fn func(string) (string, error)) {
	old := resolvePreviewURL
	resolvePreviewURL = fn
	t.Cleanup(func() { resolvePreviewURL = old })
}

func get(t *testing.T, path string, header map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	for k, v := range header {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	NewServer(Options{ConfigPath: filepath.Join(t.TempDir(), "d-fi.config.json")}).ServeHTTP(rec, req)
	return rec
}

func TestPreviewAudioStreamsClip(t *testing.T) {
	var gotRange string
	cdn := withCDN(t, func(w http.ResponseWriter, r *http.Request) {
		gotRange = r.Header.Get("Range")
		w.Header().Set("Content-Type", "audio/mpeg")
		w.Header().Set("Accept-Ranges", "bytes")
		if gotRange != "" {
			w.Header().Set("Content-Range", "bytes 0-3/10")
			w.WriteHeader(http.StatusPartialContent)
			_, _ = io.WriteString(w, "ID3x")
			return
		}
		_, _ = io.WriteString(w, "ID3xxxxxxx")
	})
	var askedID string
	withResolver(t, func(id string) (string, error) { askedID = id; return cdn.URL + "/clip.mp3", nil })

	rec := get(t, "/api/tracks/3135556/preview-audio", nil)
	if rec.Code != 200 || rec.Body.String() != "ID3xxxxxxx" || askedID != "3135556" {
		t.Fatalf("code=%d body=%q id=%q", rec.Code, rec.Body.String(), askedID)
	}
	if rec.Header().Get("Content-Type") != "audio/mpeg" || rec.Header().Get("Cache-Control") != "no-store" || rec.Header().Get("Accept-Ranges") != "bytes" {
		t.Fatalf("headers=%v", rec.Header())
	}

	rec = get(t, "/api/tracks/3135556/preview-audio", map[string]string{"Range": "bytes=0-3"})
	if rec.Code != 206 || gotRange != "bytes=0-3" || rec.Header().Get("Content-Range") != "bytes 0-3/10" || rec.Body.String() != "ID3x" {
		t.Fatalf("range: code=%d range=%q headers=%v", rec.Code, gotRange, rec.Header())
	}
}

func TestPreviewAudioErrors(t *testing.T) {
	cdn := withCDN(t, func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "nope", http.StatusForbidden) })

	if rec := get(t, "/api/tracks/abc/preview-audio", nil); rec.Code != 400 {
		t.Fatalf("invalid id: %d", rec.Code)
	}
	withResolver(t, func(string) (string, error) { return "", dfi.ErrNoPreview })
	rec := get(t, "/api/tracks/-12/preview-audio", nil)
	if rec.Code != 404 || !strings.Contains(rec.Body.String(), "no preview available") {
		t.Fatalf("no preview: %d %s", rec.Code, rec.Body.String())
	}
	withResolver(t, func(string) (string, error) {
		return "", errors.New("unable to look up the preview: dial tcp: timeout")
	})
	rec = get(t, "/api/tracks/1/preview-audio", nil)
	if rec.Code != 502 || !strings.Contains(rec.Body.String(), "unable to look up the preview") {
		t.Fatalf("lookup error: %d %s", rec.Code, rec.Body.String())
	}
	withResolver(t, func(string) (string, error) { return "http://insecure/clip.mp3", nil })
	if rec := get(t, "/api/tracks/1/preview-audio", nil); rec.Code != 502 {
		t.Fatalf("http url: %d", rec.Code)
	}
	withResolver(t, func(string) (string, error) { return cdn.URL + "/expired.mp3", nil })
	rec = get(t, "/api/tracks/1/preview-audio", nil)
	if rec.Code != 502 || !strings.Contains(rec.Body.String(), "403") {
		t.Fatalf("cdn error: %d %s", rec.Code, rec.Body.String())
	}
}
