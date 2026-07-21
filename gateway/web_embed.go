package main

import (
	"embed"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

//go:embed web/*
var adminWebFiles embed.FS

func adminWebHandler() http.Handler {
	webRoot, err := fs.Sub(adminWebFiles, "web")
	if err != nil {
		panic(err)
	}
	index, err := fs.ReadFile(webRoot, "index.html")
	if err != nil {
		panic(err)
	}
	files := http.FileServer(http.FS(webRoot))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assetPath := strings.TrimPrefix(r.URL.Path, "/admin")
		if assetPath == "" || assetPath == "/" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write(index)
			return
		}
		assetPath = path.Clean("/" + strings.TrimPrefix(assetPath, "/"))
		if assetPath == "/." || strings.Contains(assetPath, "..") {
			http.NotFound(w, r)
			return
		}
		request := r.Clone(r.Context())
		requestURL := *r.URL
		requestURL.Path = assetPath
		request.URL = &requestURL
		files.ServeHTTP(w, request)
	})
}
