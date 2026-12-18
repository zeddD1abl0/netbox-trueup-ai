package web

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"time"
)

// embeddedAssets holds the bundled JavaScript and CSS built by
// scripts/build-web.mjs and committed under assets/dist.
//
//go:embed assets/dist
var embeddedAssets embed.FS

type asset struct {
	data        []byte
	contentType string
	etag        string
}

// loadAssets reads the embedded bundle into memory, with an ETag for each
// file. app.js and app.css must be present: a missing bundle means the
// generated files weren't built.
func loadAssets() (map[string]asset, error) {
	sub, err := fs.Sub(embeddedAssets, "assets/dist")
	if err != nil {
		return nil, fmt.Errorf("embedded assets: %w", err)
	}
	entries, err := fs.ReadDir(sub, ".")
	if err != nil {
		return nil, fmt.Errorf("read embedded assets: %w", err)
	}
	assets := make(map[string]asset, len(entries))
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if strings.ContainsAny(name, `/\`) || name == "." || name == ".." {
			continue
		}
		data, err := fs.ReadFile(sub, name)
		if err != nil {
			return nil, fmt.Errorf("read embedded asset %q: %w", name, err)
		}
		sum := sha256.Sum256(data)
		assets[name] = asset{
			data:        data,
			contentType: assetContentType(name),
			etag:        `"` + hex.EncodeToString(sum[:16]) + `"`,
		}
	}
	for _, required := range []string{"app.js", "app.css"} {
		if _, ok := assets[required]; !ok {
			return nil, fmt.Errorf("embedded assets are missing %s: run make generate", required)
		}
	}
	return assets, nil
}

func assetContentType(name string) string {
	switch path.Ext(name) {
	case ".js":
		return "text/javascript; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".svg":
		return "image/svg+xml"
	case ".ico":
		return "image/x-icon"
	case ".png":
		return "image/png"
	case ".woff2":
		return "font/woff2"
	default:
		return "application/octet-stream"
	}
}

// handleAsset serves one file from the embedded bundle. Only top-level files
// are served, and only GET and HEAD.
func (s *Server) handleAsset(w http.ResponseWriter, r *http.Request) {
	if !s.allowMethods(w, r, http.MethodGet, http.MethodHead) {
		return
	}
	name := strings.TrimPrefix(r.URL.Path, s.basePath+"/assets/")
	if name == "" || strings.ContainsAny(name, `/\`) || name == "." || name == ".." {
		s.renderError(w, r, http.StatusNotFound, "Page not found")
		return
	}
	a, ok := s.assets[name]
	if !ok {
		s.renderError(w, r, http.StatusNotFound, "Page not found")
		return
	}
	w.Header().Set("Content-Type", a.contentType)
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("ETag", a.etag)
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(a.data))
}
