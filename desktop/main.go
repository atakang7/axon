package main

import (
	"context"
	"embed"
	"flag"
	"fmt"
	"io/fs"
	"os"

	"github.com/atakang7/axon/v2/acp/piece"
	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/linux"
	"github.com/wailsapp/wails/v2/pkg/options/mac"
	"github.com/wailsapp/wails/v2/pkg/options/windows"
)

//go:embed all:ui
var uiAssets embed.FS

//go:embed assets/icon.png
var appIconPNG []byte

func main() {
	piece.Name = "axon-desktop"
	showVersion := flag.Bool("version", false, "print version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println(piece.Line())
		return
	}

	watchCtx, stopWatch := context.WithCancel(context.Background())
	defer stopWatch()
	if exe, err := os.Executable(); err == nil {
		go piece.Watch(watchCtx, exe)
	}

	assets, err := fs.Sub(uiAssets, "ui")
	if err != nil {
		fmt.Fprintf(os.Stderr, "axon-desktop: failed to load embedded UI: %v\n", err)
		os.Exit(1)
	}

	app := NewApp()
	err = wails.Run(&options.App{
		Title:     "Axon Desktop",
		Width:     1240,
		Height:    820,
		MinWidth:  880,
		MinHeight: 580,
		AssetServer: &assetserver.Options{
			Assets: assets,
		},
		BackgroundColour: &options.RGBA{R: 10, G: 10, B: 10, A: 255},
		OnStartup:        app.startup,
		OnShutdown:       app.shutdown,
		Bind:             []any{app},
		Windows: &windows.Options{
			WebviewIsTransparent: false,
			WindowIsTranslucent:  false,
			Theme:                windows.SystemDefault,
		},
		Mac: &mac.Options{
			Appearance: mac.DefaultAppearance,
			About: &mac.AboutInfo{
				Title:   "Axon Desktop",
				Message: piece.Line(),
				Icon:    appIconPNG,
			},
		},
		Linux: &linux.Options{
			ProgramName: "axon-desktop",
			Icon:        appIconPNG,
		},
	})
	stopWatch()
	if next := piece.Next(); err == nil && next != "" {
		_ = piece.Become(next)
		return
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "axon-desktop: %v\n", err)
		os.Exit(1)
	}
}
