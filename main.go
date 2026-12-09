package main

import (
	"embed"
	"log"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/mogu/remotedesk/internal/app"
	"github.com/mogu/remotedesk/internal/preview"
)

// Wails embeds the built frontend into the binary.
//
//go:embed all:frontend/dist
var assets embed.FS

func main() {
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
