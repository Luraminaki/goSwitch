package webapp

import (
	"io/fs"
	"net/http"
	"path"
	"strings"
	"testing"

	"github.com/labstack/echo/v4"

	webui "goSwitch/webui"
)

// assetContentTypes maps the path of every embedded static file to the content type it
// must be served with.
var assetContentTypes = map[string]string{
	"/favicon.ico":        "image/vnd.microsoft.icon",
	"/assets/style.css":   "text/css; charset=utf-8",
	"/assets/help.css":    "text/css; charset=utf-8",
	"/assets/htmx.min.js": "text/javascript; charset=utf-8",
	"/assets/sse.min.js":  "text/javascript; charset=utf-8",
}

// TestAssetTableCoversEveryEmbeddedFile checks assetContentTypes lists every embedded
// file that is not a page template, so the tests below check them all.
func TestAssetTableCoversEveryEmbeddedFile(t *testing.T) {
	err := fs.WalkDir(webui.FS, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || path.Ext(name) == templateExt {
			return err
		}
		if _, listed := assetContentTypes["/"+name]; !listed {
			t.Errorf("embedded file %s has no expected content type in assetContentTypes", name)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walking webui.FS failed: %v", err)
	}
}

// TestStaticAssetsAreServed checks every static file is served from the embedded
// webui.FS with its content type, an ETag and Cache-Control: no-cache. The test runs
// from modules/webapp, where no webui/ directory exists, so the bytes can only come
// from the binary.
func TestStaticAssetsAreServed(t *testing.T) {
	app := newTestApp(t, nil)

	for path, contentType := range assetContentTypes {
		res := app.get(t, http.DefaultClient, path)
		if res.status != http.StatusOK || res.header.Get(echo.HeaderContentType) != contentType {
			t.Errorf("GET %s = %d %q, want 200 %q", path, res.status, res.header.Get(echo.HeaderContentType), contentType)
		}
		embedded, err := fs.ReadFile(webui.FS, strings.TrimPrefix(path, "/"))
		if err != nil || res.body != string(embedded) {
			t.Errorf("GET %s body (%d bytes) differs from the embedded file (%d bytes, %v)", path, len(res.body), len(embedded), err)
		}
		if etag := res.header.Get(headerETag); !strings.HasPrefix(etag, `"`) {
			t.Errorf("GET %s ETag = %q, want a strong (quoted) ETag", path, etag)
		}
		if got := res.header.Get(echo.HeaderCacheControl); got != "no-cache" {
			t.Errorf("GET %s Cache-Control = %q, want \"no-cache\"", path, got)
		}
	}
}

// TestStaticAssetRevalidation is a regression test: the assets carried no validator
// (no ETag, no Last-Modified), so every page load downloaded all of them again. A
// request naming the current ETag now gets 304 with no body.
func TestStaticAssetRevalidation(t *testing.T) {
	app := newTestApp(t, nil)

	for path := range assetContentTypes {
		etag := app.get(t, http.DefaultClient, path).header.Get(headerETag)
		if etag == "" {
			t.Fatalf("GET %s sent no ETag", path)
		}

		req := newRequest(t, http.MethodGet, app.srv.URL+path, nil)
		req.Header.Set("If-None-Match", etag)
		res := mustDo(t, http.DefaultClient, req)

		if res.status != http.StatusNotModified || res.body != "" {
			t.Errorf("GET %s with If-None-Match %s = %d with %d body bytes, want 304 and none",
				path, etag, res.status, len(res.body))
		}
	}
}

// TestUnknownStaticFileIs404 checks a path that names no embedded asset, or a page
// template, is not served.
func TestUnknownStaticFileIs404(t *testing.T) {
	app := newTestApp(t, nil)

	for _, path := range []string{"/assets/missing.css", "/index.html", "/webui.go"} {
		if res := app.get(t, http.DefaultClient, path); res.status != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", path, res.status)
		}
	}
}
