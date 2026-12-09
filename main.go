package main

import (
	"embed"
	"io"
	"log"
	"os"
	"path/filepath"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/mogu/remotedesk/internal/app"
	"github.com/mogu/remotedesk/internal/config"
	"github.com/mogu/remotedesk/internal/preview"
)

// Wails embeds the built frontend into the binary.
//
//go:embed all:frontend/dist
var assets embed.FS

func main() {
	// A GUI-subsystem build has no stdout on Windows, so tee the log to a file.
	// Failures here are not fatal: the app still works, just silently.
	setupLogging()

	// The hub carries encoded frames from the capture loop to the media server.
	// The media server is a separate loopback listener (created inside the
	// service) because the Wails asset server buffers whole responses and
	// therefore cannot stream on Windows.
	hub := preview.NewHub()
	svc := app.NewService(hub)
	if u := svc.PreviewURL(); u != "" {
		log.Printf("preview stream: %s", u)
	}

	a := application.New(application.Options{
		Name:        "RemoteDesk",
		Description: "LAN remote desktop control",
		Services: []application.Service{
			application.NewService(svc),
		},
		Assets: application.AssetOptions{
			Handler: application.AssetFileServerFS(assets),
		},
	})

	a.Window.NewWithOptions(application.WebviewWindowOptions{
		Title:            "RemoteDesk",
		Width:            1100,
		Height:           700,
		BackgroundColour: application.NewRGB(6, 7, 15),
		URL:              "/",
	})

	if err := a.Run(); err != nil {
		log.Fatal(err)
	}
}

// setupLogging mirrors the standard logger into the per-user log file, and
// truncates it when it grows past a few megabytes so it cannot fill the disk.
func setupLogging() {
	path := config.LogPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return
	}
	if info, err := os.Stat(path); err == nil && info.Size() > 8<<20 {
		_ = os.Rename(path, path+".old")
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return
	}
	log.SetOutput(io.MultiWriter(os.Stderr, f))
	log.Printf("--- RemoteDesk %s starting, log at %s", app.Version, path)
}
