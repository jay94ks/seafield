// SPDX-License-Identifier: Apache-2.0

// Package errorpage writes the error pages that Seafield Cluster itself
// answers with (Ingress default errors such as 404, 502 and 503). A browser
// that asks for HTML gets a page with the cluster mascot (a cacheable
// picture under AssetPrefix); any other client gets the same plain-text
// body http.Error would send, so API clients, health checks and tests see
// no change.
package errorpage

import (
	"bytes"
	"embed"
	"html/template"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/jay94ks/seafield/internal/buildinfo"
)

//go:embed goddess.webp
var mascot []byte

// http/<code>.webp is the mascot drawn for that status code (Jay's set of 40
// standard 4xx/5xx codes, docs/brand/characters/http). Other codes get the
// plain mascot.
//
//go:embed http/*.webp
var byCode embed.FS

// Prefix is Seafield's own path (Jay 2026-12-01): every server that writes
// these pages answers everything under it itself (ingress for every host it
// serves, sfc-web), so an app never sees a request for it. Static files
// served from it are sorted by kind (Jay 2026-12-01): js/ (JavaScript),
// img/ (images), fnt/ (fonts), css/ (style sheets). The packages install
// them under PREFIX/share/sfc/static with the same layout.
const Prefix = "/.seafield/"

// AssetPrefix is where the error pages' pictures are served as their own
// cacheable files (Jay 2026-12-01: no base64 in every page), right under
// img/: goddess.webp and <code>.webp, the same names the packages install
// them under (PREFIX/share/sfc/static/img).
const AssetPrefix = Prefix + "img/"

// assetMaxAge is how long a browser keeps a picture before asking again with
// If-None-Match (Jay 2026-12-01: 7 days + ETag, not a year).
const assetMaxAge = 7 * 24 * time.Hour

type assetFile struct {
	body []byte
	mod  time.Time
}

// etag is `"<YYYY-mm-dd>_<size>"` (Jay 2026-12-01: date and size, no hash).
// The two are joined by "_" because an entity tag may not hold a space.
func (a assetFile) etag() string {
	return `"` + a.mod.UTC().Format(time.DateOnly) + "_" + strconv.Itoa(len(a.body)) + `"`
}

// assets maps a name under AssetPrefix to its picture. It is filled from the
// binary at start and may be replaced from disk by SetAssetDir before
// serving; it is only read after that.
var assets = func() map[string]assetFile {
	mod := embeddedTime()
	m := map[string]assetFile{"goddess.webp": {mascot, mod}}
	files, _ := byCode.ReadDir("http")
	for _, f := range files {
		if b, err := byCode.ReadFile("http/" + f.Name()); err == nil && codeFile(f.Name()) {
			m[f.Name()] = assetFile{b, mod}
		}
	}
	return m
}()

// embeddedTime dates the pictures built into the binary: the commit time Go
// recorded, else the binary's own modification time.
func embeddedTime() time.Time {
	if t, err := time.Parse(time.RFC3339, buildinfo.Source().Time); err == nil {
		return t
	}
	if exe, err := os.Executable(); err == nil {
		if st, err := os.Stat(exe); err == nil {
			return st.ModTime()
		}
	}
	return time.Time{}
}

func codeFile(name string) bool {
	code, err := strconv.Atoi(strings.TrimSuffix(name, ".webp"))
	return err == nil && code >= 100 && code <= 599 && strings.HasSuffix(name, ".webp")
}

// SetAssetDir makes the pictures come from dir, where the install packages
// put them (PREFIX/share/sfc/static/img: goddess.webp and <code>.webp).
// A picture missing there keeps the one built into the binary. It is meant
// to be called once at start-up, before serving.
func SetAssetDir(dir string) {
	if dir == "" {
		return
	}
	load := func(name string) {
		path := filepath.Join(dir, name)
		st, err := os.Stat(path)
		if err != nil || !st.Mode().IsRegular() {
			return
		}
		if b, err := os.ReadFile(path); err == nil && len(b) > 0 {
			assets[name] = assetFile{b, st.ModTime()}
		}
	}
	load("goddess.webp")
	files, _ := os.ReadDir(dir)
	for _, f := range files {
		if codeFile(f.Name()) {
			load(f.Name())
		}
	}
}

// InstalledAssetDir is where the packages install the pictures, found from
// the running binary (PREFIX/lib/sfc/bin/<binary> →
// PREFIX/share/sfc/static/img).
func InstalledAssetDir() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	return filepath.Join(filepath.Dir(exe), "..", "..", "..", "share", "sfc", "static", "img")
}

// mascotFor returns the picture URL for code.
func mascotFor(code int) string {
	name := strconv.Itoa(code) + ".webp"
	if _, ok := assets[name]; ok {
		return AssetPrefix + name
	}
	return AssetPrefix + "goddess.webp"
}

// ServeAsset answers every request under Prefix and reports whether the path
// was there. A picture under AssetPrefix is image/webp, publicly cacheable
// for 7 days, with ETag and Last-Modified (304 on If-None-Match or
// If-Modified-Since). Anything else under Prefix is a plain 404.
func ServeAsset(w http.ResponseWriter, r *http.Request) bool {
	rest, ok := strings.CutPrefix(r.URL.Path, Prefix)
	if !ok {
		return false
	}
	name, _ := strings.CutPrefix(rest, strings.TrimPrefix(AssetPrefix, Prefix))
	a, found := assets[name]
	if !found || !strings.HasPrefix(r.URL.Path, AssetPrefix) {
		http.Error(w, "404 page not found", http.StatusNotFound)
		return true
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return true
	}
	h := w.Header()
	h.Set("Content-Type", "image/webp")
	h.Set("Cache-Control", "public, max-age="+strconv.Itoa(int(assetMaxAge/time.Second)))
	h.Set("ETag", a.etag())
	h.Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, "", a.mod, bytes.NewReader(a.body))
	return true
}

type text struct{ title, body string }

// Messages say what happened from the visitor's side. Unknown codes fall
// back to the status text.
var messages = map[string]map[int]text{
	"en": {
		400: {"Bad request", "The address or request could not be understood."},
		403: {"Access blocked", "The cluster operator has blocked this address for now."},
		404: {"Page not found", "Check the address and try again."},
		413: {"Request too large", "The request body is larger than this address accepts."},
		421: {"Wrong server", "This server does not serve that address."},
		431: {"Headers too large", "The request headers are larger than this address accepts."},
		502: {"The app did not answer", "The cluster reached the app, but it did not give a proper answer. Try again in a moment."},
		503: {"Temporarily unavailable", "The app cannot take requests right now. Try again in a moment."},
		504: {"The app took too long", "The app did not answer in time. Try again in a moment."},
	},
	"ko": {
		400: {"잘못된 요청", "주소나 요청을 알아들을 수 없어요."},
		403: {"막힌 주소", "클러스터 운영자가 이 주소를 잠시 막아 두었어요."},
		404: {"찾는 페이지가 없어요", "주소를 다시 확인해 주세요."},
		413: {"요청이 너무 커요", "이 주소가 받는 크기보다 요청 본문이 커요."},
		421: {"다른 서버", "이 서버는 그 주소를 맡고 있지 않아요."},
		431: {"헤더가 너무 커요", "이 주소가 받는 크기보다 요청 헤더가 커요."},
		502: {"앱이 제대로 답하지 않았어요", "클러스터가 앱에 닿았지만 올바른 답을 받지 못했어요. 잠시 뒤 다시 시도해 주세요."},
		503: {"잠시 쓸 수 없어요", "지금은 앱이 요청을 받을 수 없어요. 잠시 뒤 다시 시도해 주세요."},
		504: {"앱이 너무 늦게 답했어요", "앱이 정해진 시간 안에 답하지 않았어요. 잠시 뒤 다시 시도해 주세요."},
	},
}

var page = template.Must(template.New("error").Parse(`<!doctype html>
<html lang="{{.Lang}}">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex">
<title>{{.Code}} · {{.Title}}</title>
<style>
:root { color-scheme: dark; }
* { box-sizing: border-box; }
body { margin: 0; min-height: 100vh; display: flex; align-items: center; justify-content: center; padding: 24px 16px;
  background: radial-gradient(ellipse at 50% 30%, #13284a 0%, #0b1326 70%); color: #e2e8f0;
  font: 15px/1.6 system-ui, -apple-system, "Segoe UI", "Noto Sans KR", sans-serif; }
main { max-width: 440px; width: 100%; text-align: center; }
img { width: 220px; max-width: 60vw; height: auto; filter: drop-shadow(0 0 24px rgba(34, 211, 238, .45)); }
.code { margin: 16px 0 0; font-size: 64px; line-height: 1; font-weight: 800; letter-spacing: .04em; color: #22d3ee; text-shadow: 0 0 24px rgba(34, 211, 238, .35); }
h1 { margin: 12px 0 6px; font-size: 22px; font-weight: 700; color: #f8fafc; }
p { margin: 0; color: #94a3b8; }
.detail { margin-top: 14px; font: 12px/1.5 ui-monospace, SFMono-Regular, Menlo, monospace; color: #64748b; }
.home { display: inline-block; margin-top: 20px; padding: 8px 18px; border-radius: 8px; background: #0e7c9e; color: #fff; text-decoration: none; font-weight: 600; }
footer { margin-top: 28px; font-size: 12px; color: #5b6370; letter-spacing: .14em; }
</style>
</head>
<body>
<main>
<img src="{{.Mascot}}" width="220" height="220" alt="">
<div class="code">{{.Code}}</div>
<h1>{{.Title}}</h1>
<p>{{.Body}}</p>
{{if .Detail}}<div class="detail">{{.Detail}}</div>{{end}}
{{if .Home}}<a class="home" href="/">{{.Home}}</a>{{end}}
<footer>SEAFIELD CLUSTER</footer>
</main>
</body>
</html>
`))

// Error replies like http.Error(w, detail, code), but sends the mascot page
// when the client prefers HTML. detail is the short reason already used as
// the plain-text body; it is shown in small print on the page.
func Error(w http.ResponseWriter, r *http.Request, detail string, code int) {
	write(w, r, detail, code, false)
}

// ErrorHome is Error with a link back to the site root, for servers whose
// root is a page the visitor can go back to (the sfc-web UI).
func ErrorHome(w http.ResponseWriter, r *http.Request, detail string, code int) {
	write(w, r, detail, code, true)
}

var homeLabel = map[string]string{"en": "Go to start", "ko": "처음으로"}

func write(w http.ResponseWriter, r *http.Request, detail string, code int, home bool) {
	if r == nil || !wantsHTML(r) {
		http.Error(w, detail, code)
		return
	}
	lang := language(r.Header.Get("Accept-Language"))
	t, ok := messages[lang][code]
	if !ok {
		t = text{http.StatusText(code), ""}
	}
	if detail == http.StatusText(code) || strings.EqualFold(detail, t.title) {
		detail = ""
	}
	h := w.Header()
	h.Del("Content-Length")
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Security-Policy", "default-src 'none'; img-src 'self'; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	w.WriteHeader(code)
	if r.Method == http.MethodHead {
		return
	}
	var homeText string
	if home {
		homeText = homeLabel[lang]
	}
	_ = page.Execute(w, struct {
		Lang, Code, Title, Body, Detail, Home string
		Mascot                                string
	}{lang, strconv.Itoa(code), t.title, t.body, detail, homeText, mascotFor(code)})
}

// wantsHTML is true for a browser page load: a GET or HEAD whose Accept
// lists text/html. Fetches from scripts and API clients rarely do.
func wantsHTML(r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	for _, part := range strings.Split(r.Header.Get("Accept"), ",") {
		media, params, _ := strings.Cut(strings.TrimSpace(part), ";")
		if strings.EqualFold(strings.TrimSpace(media), "text/html") && !zeroQ(params) {
			return true
		}
	}
	return false
}

func zeroQ(params string) bool {
	for _, p := range strings.Split(params, ";") {
		k, v, ok := strings.Cut(strings.TrimSpace(p), "=")
		if ok && strings.EqualFold(k, "q") {
			q, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
			return err == nil && q == 0
		}
	}
	return false
}

// language picks Korean when the visitor's first listed language is Korean,
// English otherwise.
func language(accept string) string {
	first, _, _ := strings.Cut(accept, ",")
	first, _, _ = strings.Cut(first, ";")
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(first)), "ko") {
		return "ko"
	}
	return "en"
}
