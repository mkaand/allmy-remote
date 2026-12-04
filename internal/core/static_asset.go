package core

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"time"
)

// Only immutable, embedded public assets may override no-store. Revalidate
// every use with a content-derived ETag; never cache HTML or authenticated API.
func staticAsset(static fs.FS, filename string) http.HandlerFunc {
	data, err := fs.ReadFile(static, filename)
	if err != nil {
		panic(err)
	}
	tag := fmt.Sprintf("\"%x\"", sha256.Sum256(data))
	contentType := mime.TypeByExtension(path.Ext(filename))
	if path.Ext(filename) == ".js" {
		contentType = "application/javascript; charset=utf-8"
	}
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, no-cache")
		w.Header().Set("ETag", tag)
		w.Header().Set("Content-Type", contentType)
		http.ServeContent(w, r, filename, time.Time{}, bytes.NewReader(data))
	}
}
