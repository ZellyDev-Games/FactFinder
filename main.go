package main

import (
	linuxmem "FactFinder/emulator/linux"
	"FactFinder/emulator/nwa"
	"FactFinder/emulator/qusb2snes"
	"FactFinder/emulator/retroarch"
	"FactFinder/logger"
	"FactFinder/processing"
	"FactFinder/repo"
	"context"
	"embed"
	"os"
	"os/exec"
	"runtime"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

//go:embed all:frontend/dist
var assets embed.FS

func main() {
	logger.Init()

	paths, err := repo.SetupPaths()
	if err != nil {
		panic(err)
	}

	_, err = repo.ScanReadPlans(paths.ProviderDir)
	if err != nil {
		panic(err)
	}

	raClient := retroarch.NewClient("localhost", "55355")
	nwaClient := nwa.NewClient("localhost", "48879")
	qUSB2SNESClient := qusb2snes.NewClient("localhost", "23074")
	linuxProcessClient := linuxmem.NewClient()
	engine, osConnCh := processing.NewEngine()

	app := NewApp(
		paths.ProviderDir,
		raClient,
		nwaClient,
		qUSB2SNESClient,
		linuxProcessClient,
		engine,
		osConnCh,
	)

	var onReady func(context.Context)
	// Steam launch option: /path/to/FactFinder --launch %command%
	// Keep the game a descendant on Linux hosts with restricted ptrace.
	if runtime.GOOS == "linux" && len(os.Args) > 1 && os.Args[1] == "--launch" {
		if len(os.Args) < 3 {
			log.Error("--launch requires a command")
			return
		}
		game := exec.Command(os.Args[2], os.Args[3:]...)
		game.Stdin, game.Stdout, game.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := game.Start(); err != nil {
			log.Error("starting game: %v", err)
			return
		}
		os.Args = os.Args[:1]
		// Steam tracks the wrapper. Close it with the game, but let the game
		// finish normally if the user closes FactFinder first.
		done := make(chan struct{})
		go func() {
			defer close(done)
			if err := game.Wait(); err != nil {
				log.Error("game exited: %v", err)
			}
		}()
		uiClosed := make(chan struct{})
		defer func() { close(uiClosed); <-done }()
		onReady = func(ctx context.Context) {
			go func() {
				select {
				case <-done:
					wailsruntime.Quit(ctx)
				case <-uiClosed:
				}
			}()
		}
	}

	// Create application with options
	err = wails.Run(&options.App{
		Title:  "FactFinder",
		Width:  400,
		Height: 450,
		AssetServer: &assetserver.Options{
			Assets: assets,
		},
		BackgroundColour: &options.RGBA{R: 27, G: 38, B: 54, A: 1},
		OnStartup:        app.startup,
		OnDomReady:       onReady,
		OnShutdown:       app.shutdown,
		Bind: []interface{}{
			app,
		},
	})

	if err != nil {
		println("Error:", err.Error())
	}
}
