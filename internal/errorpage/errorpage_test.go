// SPDX-License-Identifier: Apache-2.0

package errorpage

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestPlainForNonBrowsers(t *testing.T) {
	for _, accept := range []string{"", "*/*", "application/json", "text/html;q=0"} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Header.Set("Accept", accept)
		w := httptest.NewRecorder()
		Error(w, r, "route not found", http.StatusNotFound)
		if w.Code != 404 || w.Body.String() != "route not found\n" || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/plain") {
			t.Fatalf("accept %q: %d %q %q", accept, w.Code, w.Header().Get("Content-Type"), w.Body.String())
		}
	}
	r := httptest.NewRequest(http.MethodPost, "/", nil)
	r.Header.Set("Accept", "text/html")
	w := httptest.NewRecorder()
	Error(w, r, "backend unavailable", http.StatusServiceUnavailable)
	if w.Body.String() != "backend unavailable\n" {
		t.Fatalf("POST got %q", w.Body.String())
	}
}

func TestHTMLForBrowsers(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/x", nil)
	r.Header.Set("Accept", "text/html,application/xhtml+xml,*/*;q=0.8")
	r.Header.Set("Accept-Language", "ko-KR,ko;q=0.9,en;q=0.8")
	w := httptest.NewRecorder()
	Error(w, r, "backend <unavailable>", http.StatusServiceUnavailable)
	body := w.Body.String()
	if w.Code != 503 || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") || w.Header().Get("Content-Security-Policy") == "" {
		t.Fatalf("headers: %d %v", w.Code, w.Header())
	}
	for _, want := range []string{`lang="ko"`, "잠시 쓸 수 없어요", `src="/.seafield/img/503.webp"`, "backend &lt;unavailable&gt;"} {
		if !strings.Contains(body, want) {
			t.Fatalf("body lacks %q", want)
		}
	}

	r.Header.Set("Accept-Language", "en-US")
	r.Method = http.MethodHead
	w = httptest.NewRecorder()
	Error(w, r, "Bad Gateway", http.StatusBadGateway)
	if w.Code != 502 || w.Body.Len() != 0 {
		t.Fatalf("HEAD: %d %d", w.Code, w.Body.Len())
	}
}

func TestHomeLink(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/assets/gone.js", nil)
	r.Header.Set("Accept", "text/html")
	w := httptest.NewRecorder()
	Error(w, r, "404 page not found", http.StatusNotFound)
	if strings.Contains(w.Body.String(), `class="home"`) {
		t.Fatal("Error shows a home link")
	}
	w = httptest.NewRecorder()
	ErrorHome(w, r, "404 page not found", http.StatusNotFound)
	if !strings.Contains(w.Body.String(), `<a class="home" href="/">Go to start</a>`) {
		t.Fatalf("ErrorHome lacks the home link:\n%s", w.Body.String())
	}
}

func TestMascotPerCode(t *testing.T) {
	if mascotFor(404) != AssetPrefix+"404.webp" || mascotFor(503) == mascotFor(404) {
		t.Fatal("404 and 503 should have their own pictures", mascotFor(404))
	}
	if mascotFor(499) != AssetPrefix+"goddess.webp" {
		t.Fatal("a code without a picture should get the plain mascot", mascotFor(499))
	}
}

// The pictures are cacheable files: 7 days, an ETag of date and size,
// Last-Modified, and 304 when the browser already has them.
func TestServeAsset(t *testing.T) {
	get := func(method, path string, header ...string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, nil)
		for i := 0; i+1 < len(header); i += 2 {
			r.Header.Set(header[i], header[i+1])
		}
		w := httptest.NewRecorder()
		if !ServeAsset(w, r) {
			w.Code = -1
		}
		return w
	}
	if get("GET", "/x").Code != -1 || get("GET", "/.well-known/seafield/error/goddess.webp").Code != -1 {
		t.Fatal("a path outside /.seafield/ was taken")
	}
	w := get("GET", mascotFor(404))
	a := assets["404.webp"]
	tag := `"` + a.mod.UTC().Format("2006-01-02") + "_" + strconv.Itoa(len(a.body)) + `"`
	h := w.Header()
	if w.Code != 200 || w.Body.Len() != len(a.body) || h.Get("Content-Type") != "image/webp" || h.Get("Cache-Control") != "public, max-age=604800" || h.Get("ETag") != tag {
		t.Fatal("asset", w.Code, w.Body.Len(), h)
	}
	if !a.mod.IsZero() && h.Get("Last-Modified") == "" {
		t.Fatal("no Last-Modified", h)
	}
	if w = get("GET", mascotFor(404), "If-None-Match", tag); w.Code != 304 || w.Body.Len() != 0 {
		t.Fatal("If-None-Match", w.Code)
	}
	if w = get("HEAD", mascotFor(404)); w.Code != 200 || w.Body.Len() != 0 {
		t.Fatal("HEAD", w.Code)
	}
	if w = get("POST", mascotFor(404)); w.Code != 405 {
		t.Fatal("POST", w.Code)
	}
	for _, p := range []string{"/.seafield/img/none.webp", "/.seafield/other", "/.seafield/error/goddess.webp", "/.seafield/img/x/../goddess.webp", "/.seafield/img/http/404.webp"} {
		if w = get("GET", p); w.Code != 404 {
			t.Fatal("unknown", p, w.Code)
		}
	}
}

// Pictures installed on disk replace the built-in ones, a missing one keeps
// the built-in picture.
func TestSetAssetDir(t *testing.T) {
	saved := map[string]assetFile{}
	for k, v := range assets {
		saved[k] = v
	}
	defer func() { assets = saved }()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "404.webp"), []byte("disk"), 0o644); err != nil {
		t.Fatal(err)
	}
	when := time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC)
	if err := os.Chtimes(filepath.Join(dir, "404.webp"), when, when); err != nil {
		t.Fatal(err)
	}
	SetAssetDir(dir)
	if a := assets["404.webp"]; string(a.body) != "disk" || a.etag() != `"2026-12-01_4"` {
		t.Fatal("disk picture not used", a.etag())
	}
	if string(assets["goddess.webp"].body) != string(saved["goddess.webp"].body) {
		t.Fatal("missing file replaced the built-in picture")
	}
}
