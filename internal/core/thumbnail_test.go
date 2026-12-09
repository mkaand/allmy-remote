package core

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"net/http"
	"os"
	"testing"
)

func TestPersistentDeviceThumbnail(t *testing.T) {
	f := newMediaFixture(t)
	path := "/api/v1/devices/" + f.state.ID + "/thumbnail"
	d := f.a.devices
	var source bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 32, 16))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	if err := jpeg.Encode(&source, img, nil); err != nil {
		t.Fatal(err)
	}
	request := func(method string, cookie bool, origin string, body []byte, want int) []byte {
		t.Helper()
		req, err := http.NewRequest(method, f.server.URL+path, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if cookie {
			req.AddCookie(f.cookie)
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if method == http.MethodPost {
			req.Header.Set("Content-Type", "image/jpeg")
		}
		res, err := f.server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != want {
			t.Fatalf("thumbnail %s status %d, want %d", method, res.StatusCode, want)
		}
		data, err := io.ReadAll(io.LimitReader(res.Body, maxThumbnailBytes+1))
		if err != nil {
			t.Fatal(err)
		}
		if method == http.MethodGet && want == 200 && (res.Header.Get("Content-Type") != "image/jpeg" || res.Header.Get("Cache-Control") != "no-store") {
			t.Fatal("thumbnail response contract")
		}
		return data
	}
	request("GET", true, "", nil, 404)
	request("POST", false, f.server.URL, source.Bytes(), 401)
	request("POST", true, "https://wrong.example", source.Bytes(), 403)
	request("POST", true, f.server.URL, []byte("not jpeg"), 400)
	var result struct {
		At int64 `json:"thumbnail_at"`
	}
	if err := json.Unmarshal(request("POST", true, f.server.URL, source.Bytes(), 200), &result); err != nil || result.At <= 0 {
		t.Fatal("missing thumbnail timestamp")
	}
	name := d.thumbnailPath(f.state.ID)
	info, err := os.Stat(name)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("thumbnail not stored privately")
	}
	request("GET", false, "", nil, 401)
	got := request("GET", true, "", nil, 200)
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(got))
	if err != nil || cfg.Width != 32 || cfg.Height != 16 {
		t.Fatal("thumbnail dimensions")
	}
	request("POST", true, f.server.URL, source.Bytes(), 200)
	if _, err := os.Stat(name + ".tmp"); !os.IsNotExist(err) {
		t.Fatal("temporary thumbnail retained")
	}
	f.post(t, "/api/v1/devices/"+f.state.ID+"/revoke", struct{}{}, 200, nil)
	request("GET", true, "", nil, 404)
	request("POST", true, f.server.URL, source.Bytes(), 404)
	if _, err := os.Stat(name); !os.IsNotExist(err) {
		t.Fatal("revoked thumbnail retained")
	}
}
