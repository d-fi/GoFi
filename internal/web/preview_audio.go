package web

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/d-fi/GoFi/internal/dfi"
)

// resolvePreviewURL is a variable so tests can replace the Deezer lookup.
var resolvePreviewURL = func(sngID string) (string, error) {
	return dfi.ResolvePreviewURL(sngID, nil)
}

// previewHTTPClient fetches the clip from Deezer's CDN. The timeout covers the
// whole transfer; a 30 second MP3 preview is well below one megabyte.
var previewHTTPClient = &http.Client{Timeout: 60 * time.Second}

// handlePreviewAudio streams Deezer's 30 second preview clip of a track to the
// browser. The link is resolved freshly on every request because Deezer's preview
// links are signed and expire, so links delivered with the track list could be
// stale by the time someone presses the pre-listen button.
func (s *Server) handlePreviewAudio(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !isDeezerID(id) {
		writeError(w, http.StatusBadRequest, fmt.Errorf("invalid track id"))
		return
	}

	url, err := resolvePreviewURL(id)
	switch {
	case err == nil && url == "", errors.Is(err, dfi.ErrNoPreview):
		writeError(w, http.StatusNotFound, dfi.ErrNoPreview)
		return
	case err != nil:
		writeError(w, http.StatusBadGateway, err)
		return
	}
	if !strings.HasPrefix(url, "https://") {
		writeError(w, http.StatusBadGateway, fmt.Errorf("unexpected preview link"))
		return
	}

	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, url, nil)
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	if rangeHeader := r.Header.Get("Range"); rangeHeader != "" {
		req.Header.Set("Range", rangeHeader)
	}
	// The URL comes from Deezer's API for a numeric track id, never from the client.
	res, err := previewHTTPClient.Do(req) //nolint:gosec // G704: see above
	if err != nil {
		writeError(w, http.StatusBadGateway, fmt.Errorf("unable to load preview: %w", err))
		return
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK && res.StatusCode != http.StatusPartialContent {
		writeError(w, http.StatusBadGateway, fmt.Errorf("unable to load preview: Deezer answered %s", res.Status))
		return
	}

	for _, header := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges"} {
		if value := res.Header.Get(header); value != "" {
			w.Header().Set(header, value)
		}
	}
	if w.Header().Get("Content-Type") == "" {
		w.Header().Set("Content-Type", "audio/mpeg")
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(res.StatusCode)
	_, _ = io.Copy(w, res.Body)
}

// isDeezerID accepts numeric track ids. Uploaded personal tracks have negative ids.
func isDeezerID(value string) bool {
	value = strings.TrimPrefix(value, "-")
	if value == "" || len(value) > 20 {
		return false
	}
	for _, ch := range value {
		if ch < '0' || ch > '9' {
			return false
		}
	}
	return true
}
