// Static files: the embedded favicon and assets, served with a content-hash ETag.

package webapp

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"net/http"
	"path"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/labstack/echo/v4/middleware"
)

// templateExt marks the embedded page templates, which are rendered, never served as is.
const templateExt = ".html"

// headerETag is the response header naming a file's version (echo defines no constant
// for it).
const headerETag = "ETag"

// etagHashBytes is how many bytes of a file's SHA-256 its ETag carries: 128 bits, far
// past any chance of two versions of an asset colliding.
const etagHashBytes = 16

// staticAsset is one embedded file served as is.
type staticAsset struct {
	// name is the file's path in the embedded FS; its extension picks the content type.
	name string
	// content is the file's bytes.
	content []byte
	// etag is the strong ETag naming this exact content.
	etag string
}

// loadStaticAssets reads every file of fsys that is not a page template, so a new asset
// is served without being listed anywhere, and computes its ETag once, at startup.
func loadStaticAssets(fsys fs.FS) ([]staticAsset, error) {
	var assets []staticAsset
	err := fs.WalkDir(fsys, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || path.Ext(name) == templateExt {
			return err
		}
		content, err := fs.ReadFile(fsys, name)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(content)
		assets = append(assets, staticAsset{
			name:    name,
			content: content,
			etag:    `"` + hex.EncodeToString(sum[:etagHashBytes]) + `"`,
		})
		return nil
	})
	return assets, err
}

// serve answers with the asset. Cache-Control: no-cache lets the browser keep its copy
// but revalidate it on every use; http.ServeContent then answers a matching
// If-None-Match with 304 and no body. The embedded files carry no modification time,
// so the ETag is the only validator.
func (a staticAsset) serve(c echo.Context) error {
	header := c.Response().Header()
	header.Set(echo.HeaderCacheControl, "no-cache")
	header.Set(headerETag, a.etag)
	http.ServeContent(c.Response(), c.Request(), a.name, time.Time{}, bytes.NewReader(a.content))
	return nil
}

// isAssetRequest returns a middleware skipper matching GET requests for one of assets.
func isAssetRequest(assets []staticAsset) middleware.Skipper {
	paths := make(map[string]bool, len(assets))
	for _, asset := range assets {
		paths["/"+asset.name] = true
	}
	return func(c echo.Context) bool {
		req := c.Request()
		return req.Method == http.MethodGet && paths[req.URL.Path]
	}
}
