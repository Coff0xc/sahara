package control

import (
	"bytes"
	"embed"
	"io/fs"
	"net/http"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/api"
)

//go:embed web/*
var assets embed.FS

func isStatic(path string) bool {
	return path == "/" || strings.HasPrefix(path, "/assets/")
}

func uiHandler() http.Handler {
	content, err := fs.Sub(assets, "web")
	if err != nil {
		panic(err)
	}
	return compressedConsoleAssets(content)
}

func (value *Server) index(writer http.ResponseWriter, request *http.Request) {
	if request.URL.Path != "/" {
		api.NoRoute(writer, request)
		return
	}
	if page := consoleBundles().index; len(page) > 0 && request.URL.Query().Get("assets") != "individual" {
		http.ServeContent(writer, request, "index.html", time.Time{}, bytes.NewReader(page))
		return
	}
	content, err := fs.Sub(assets, "web")
	if err != nil {
		api.NoRoute(writer, request)
		return
	}
	http.ServeFileFS(writer, request, content, "index.html")
}
