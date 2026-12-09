package core

import (
	"bytes"
	"encoding/base64"
	"image/jpeg"
	"io"
	"net/http"
	"os"
	"path/filepath"
)

const maxThumbnailBytes = 128 << 10

// Only canonical enrolled device IDs may be used as filenames. A single
// private JPEG per device lives beside the DB, outside SQLite schema changes.
func (d *DeviceRegistry) thumbnailPath(id string) string {
	raw, err := base64.RawURLEncoding.Strict().DecodeString(id)
	if err != nil || len(raw) != 16 || base64.RawURLEncoding.EncodeToString(raw) != id || d.store.dataDir == "" {
		return ""
	}
	return filepath.Join(d.store.dataDir, "thumbnail-"+id+".jpg")
}

func (d *DeviceRegistry) thumbnailTime(id string) int64 {
	path := d.thumbnailPath(id)
	if path == "" {
		return 0
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() <= 0 || info.Size() > maxThumbnailBytes {
		return 0
	}
	return info.ModTime().UnixMilli()
}

func (d *DeviceRegistry) removeThumbnail(id string) {
	if path := d.thumbnailPath(id); path != "" {
		_ = os.Remove(path)
		_ = os.Remove(path + ".tmp")
	}
}

// Both endpoints are wrapped by application authentication; mutations
// additionally require the exact browser Origin. Only enabled media and
// currently enrolled (not revoked) devices may expose or replace a thumbnail.
func (d *DeviceRegistry) thumbnailAllowed(r *http.Request, id string) bool {
	if d.media == nil || !d.media.viewerBoundary(r) || d.thumbnailPath(id) == "" {
		return false
	}
	var found int
	return d.store.db.QueryRowContext(r.Context(), "SELECT 1 FROM devices WHERE id=? AND revoked_at IS NULL", id).Scan(&found) == nil
}

func (d *DeviceRegistry) readThumbnail(w http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	defer d.mu.Unlock()
	id := r.PathValue("id")
	if !d.thumbnailAllowed(r, id) || d.thumbnailTime(id) == 0 {
		status(w, 404, "not_found")
		return
	}
	data, err := os.ReadFile(d.thumbnailPath(id))
	if err != nil || len(data) == 0 || len(data) > maxThumbnailBytes {
		status(w, 404, "not_found")
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	_, _ = w.Write(data)
}

func (d *DeviceRegistry) writeThumbnail(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	d.mu.Lock()
	allowed := d.thumbnailAllowed(r, id)
	d.mu.Unlock()
	if !allowed {
		status(w, 404, "not_found")
		return
	}
	if len(r.Header.Values("Origin")) != 1 || r.Header.Get("Origin") != d.media.auth.origin || r.Header.Get("Content-Type") != "image/jpeg" {
		status(w, 400, "invalid_thumbnail")
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxThumbnailBytes))
	if err != nil {
		status(w, 400, "invalid_thumbnail")
		return
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 320 || cfg.Height > 180 {
		status(w, 400, "invalid_thumbnail")
		return
	}
	img, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		status(w, 400, "invalid_thumbnail")
		return
	}
	// Re-encode to discard metadata and appended arbitrary content.
	var clean bytes.Buffer
	if jpeg.Encode(&clean, img, &jpeg.Options{Quality: 72}) != nil || clean.Len() > maxThumbnailBytes {
		status(w, 400, "invalid_thumbnail")
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	// Recheck after decoding so revoke cannot race publication.
	if !d.thumbnailAllowed(r, id) {
		status(w, 404, "not_found")
		return
	}
	path := d.thumbnailPath(id)
	tmp := path + ".tmp"
	_ = os.Remove(tmp)
	file, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		status(w, 503, "thumbnail_unavailable")
		return
	}
	defer os.Remove(tmp)
	_, err = file.Write(clean.Bytes())
	if err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err != nil || closeErr != nil || os.Rename(tmp, path) != nil {
		status(w, 503, "thumbnail_unavailable")
		return
	}
	writeJSON(w, 200, map[string]int64{"thumbnail_at": d.thumbnailTime(id)})
}
