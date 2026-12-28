package main

import (
	"FactFinder/emulator"
	linuxmem "FactFinder/emulator/linux"
	"FactFinder/emulator/nwa"
	"FactFinder/emulator/qusb2snes"
	"FactFinder/emulator/retroarch"
	"FactFinder/logger"
	"FactFinder/processing"
	"FactFinder/repo"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"
)

var log = logger.Module("app").SetLevel(logger.DebugLevel)

type ConnectionState struct {
	ConnectionStatus emulator.ConnectionStatus `json:"connection_status"`
	Message          string                    `json:"message"`
}

// App struct
type App struct {
	switchMu   sync.Mutex
	m          sync.RWMutex
	emulatorWG sync.WaitGroup

	ctx            context.Context
	emulatorCancel context.CancelFunc

	Ready            bool
	factFinderFolder string
	osConnectionCh   chan bool

	readPlan     *emulator.ReadPlan
	planChanged  chan struct{}
	memoryReader emulator.MemoryReader

	processingEngine *processing.Engine

	retroarch          *retroarch.Client
	nwa                *nwa.Client
	qusb2snes          *qusb2snes.Client
	linuxProcessClient *linuxmem.Client
}

// NewApp creates a new App application struct
func NewApp(
	factFinderFolder string,
	retroarchClient *retroarch.Client,
	nwaClient *nwa.Client,
	qusb2snesClient *qusb2snes.Client,
	linuxProcessClient *linuxmem.Client,
	processingEngine *processing.Engine,
	osConnectionCh chan bool,
) *App {

	return &App{
		factFinderFolder:   factFinderFolder,
		planChanged:        make(chan struct{}),
		retroarch:          retroarchClient,
		nwa:                nwaClient,
		qusb2snes:          qusb2snesClient,
		linuxProcessClient: linuxProcessClient,

		processingEngine: processingEngine,
		osConnectionCh:   osConnectionCh,
	}
}

// The webview selects its saved reader once its event handlers are ready.
func (a *App) SetEmulatorClient(client string) error {
	log.Info("switching emulator -> %s", client)

	var reader emulator.MemoryReader
	switch client {
	case "retroarch":
		reader = a.retroarch
	case "nwa":
		reader = a.nwa
	case "qusb2snes":
		reader = a.qusb2snes
	case "linuxmem":
		reader = a.linuxProcessClient
	default:
		return fmt.Errorf("unknown emulator client: %s", client)
	}

	a.switchMu.Lock()
	defer a.switchMu.Unlock()
	a.stopWorker()
	a.memoryReader = reader
	a.startWorker()

	log.Info("switched emulator client to %s", client)

	return nil
}

// startup is called when the app starts. The context is saved
// so we can call the runtime methods
func (a *App) startup(ctx context.Context) {
	a.ctx = ctx
	go func() {
		s := ConnectionState{}
		for {
			status, ok := <-a.osConnectionCh
			if !ok {
				return
			}

			s.ConnectionStatus = emulator.Disconnected
			s.Message = "OpenSplit Not Found"
			if status {
				s.ConnectionStatus = emulator.Connected
				s.Message = "OpenSplit Connected"
			}

			runtime.EventsEmit(a.ctx, "opensplit:connection", s)
		}
	}()
}

func (a *App) shutdown(context.Context) {
	a.switchMu.Lock()
	defer a.switchMu.Unlock()
	a.stopWorker()
}

func (a *App) stopWorker() {
	if a.emulatorCancel != nil {
		a.emulatorCancel()
	}
	a.emulatorWG.Wait()
	if a.memoryReader != nil {
		_ = a.memoryReader.Close()
	}
}

func (a *App) startWorker() {
	ctx, cancel := context.WithCancel(context.Background())
	a.emulatorCancel = cancel
	reader := a.memoryReader
	a.emulatorWG.Go(func() {
		a.poll(ctx, reader, func(event string, payload any) {
			runtime.EventsEmit(a.ctx, event, payload)
		})
	})
}

func (a *App) GetFactProviders() ([]repo.Provider, error) {
	plans, err := repo.ScanReadPlans(a.factFinderFolder)
	if err != nil {
		return nil, err
	}

	return plans, nil
}

func (a *App) OpenFactProviderFolder() error {
	switch goruntime.GOOS {
	case "windows":
		return exec.Command("explorer", a.factFinderFolder).Start()

	case "darwin":
		return exec.Command("open", a.factFinderFolder).Start()

	default: // linux
		return exec.Command("xdg-open", a.factFinderFolder).Start()
	}
}

func (a *App) SetReadPlan(path string) error {
	f, err := os.Open(filepath.Join(path, "readplan.yml"))
	if err != nil {
		return err
	}
	defer func(f *os.File) {
		_ = f.Close()
	}(f)

	log.Info("loaded read plan from %s", path)

	rp, err := emulator.NewReadPlan(f)
	if err != nil {
		return err
	}

	a.m.Lock()
	defer a.m.Unlock()
	luaFile := filepath.Join(path, "factbuilder.lua")
	if err := a.processingEngine.LoadFile(luaFile, rp); err != nil {
		return err
	}
	a.readPlan = rp
	// Wake the poller even if the previous plan reads very infrequently.
	if a.planChanged != nil {
		close(a.planChanged)
	}
	a.planChanged = make(chan struct{})

	log.Info("loaded lua factbuilder: %s", luaFile)

	return nil
}

func displayValues(values []emulator.Value, base int) [][]string {
	out := make([][]string, len(values))
	for i, v := range values {
		stringKey := v.Name
		stringVal := ""
		switch v.Type {
		case emulator.U8, emulator.U16, emulator.U32, emulator.U64:
			stringVal = strconv.FormatUint(v.Unsigned, base)
		case emulator.I8, emulator.I16, emulator.I32, emulator.I64:
			stringVal = strconv.FormatInt(v.Signed, base)
		case emulator.F32:
			stringVal = strconv.FormatFloat(float64(v.Float32), 'f', -1, 32)
		case emulator.F64:
			stringVal = strconv.FormatFloat(float64(v.Float64), 'f', -1, 64)
		case emulator.String:
			stringVal = v.String
		case emulator.Bool:
			stringVal = strconv.FormatBool(v.Bool)
		case emulator.FlagCount:
			stringVal = strconv.FormatInt(int64(v.FlagCount), 10)
		}
		out[i] = []string{
			stringKey,
			stringVal,
		}
	}

	return out
}

func (a *App) poll(ctx context.Context, reader emulator.MemoryReader, emit func(string, any)) {
	const displayInterval = time.Second / 30
	var nextDisplay time.Time
	var shownState [][]string
	var shownValues []emulator.Value

	clearDisplay := func() {
		if shownValues != nil || shownState != nil {
			emit("emulator:values", [][]string{})
			emit("emulator:state", [][]string{})
			shownValues, shownState = nil, nil
		}
		nextDisplay = time.Time{}
	}
	defer clearDisplay()
	var active *emulator.ReadPlan
	var planChanged <-chan struct{}
	var compiled *emulator.CompiledReadPlan
	var period time.Duration
	var frameStart time.Time
	_, isProcess := reader.(*linuxmem.Client)
	base := 16
	if isProcess {
		base = 10
	}
	var last ConnectionState
	report := func(status emulator.ConnectionStatus, message string) {
		state := ConnectionState{ConnectionStatus: status, Message: message}
		if state != last {
			if status != emulator.Connected {
				clearDisplay()
			}
			emit("emulator:connection", state)
			last = state
		}
	}

	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		case <-planChanged:
		}

		a.m.RLock()
		plan := a.readPlan
		planChanged = a.planChanged
		a.m.RUnlock()
		if plan != active {
			clearDisplay()
			// Process discovery needs the plan before the first connection.
			compiled = reader.CompileReadPlan(plan)
			period = plan.PollInterval()
			frameStart = time.Time{}
			active = plan
		}

		if plan != nil && (plan.ProcessName != "") != isProcess {
			report(emulator.WaitingForGame, "Select a matching reader and fact provider")
			timer.Reset(250 * time.Millisecond)
			continue
		}
		if reader.EmulatorConnected() != emulator.Connected && reader.ConnectEmulator() != emulator.Connected {
			report(emulator.Reconnecting, reader.StatusMessage())
			timer.Reset(time.Second)
			continue
		}
		if plan == nil {
			report(emulator.WaitingForGame, reader.StatusMessage()+" · Select a Fact Provider")
			timer.Reset(250 * time.Millisecond)
			continue
		}
		delay := period
		if plan.FPS > 0 {
			// Anchor reads to the first sample. Skip missed frames instead of
			// accumulating scheduling delays or replaying stale ticks.
			if frameStart.IsZero() {
				frameStart = time.Now()
			}
			delay -= time.Since(frameStart) % period
		}
		timer.Reset(delay)
		values, err := reader.GetValues(compiled)
		if ctx.Err() != nil {
			// Discard a sample that arrived while switching readers.
			return
		}
		if err != nil {
			if reader.EmulatorConnected() != emulator.Connected {
				report(emulator.Reconnecting, err.Error())
				timer.Reset(time.Second)
			} else {
				message := err.Error()
				if errors.Is(err, emulator.ErrGameNotLoaded) {
					message = "Memory unavailable. Load a game and check the provider."
				}
				report(emulator.WaitingForGame, message)
				if !isProcess {
					timer.Reset(250 * time.Millisecond)
				}
			}
			continue
		}

		// A new provider may have been selected while the read was in flight.
		a.m.Lock()
		if a.readPlan != active {
			a.m.Unlock()
			continue
		}
		// Run every Lua tick, even when nothing visible has changed.
		err = a.processingEngine.ProcessValues(values)
		now := time.Now()
		refresh := !now.Before(nextDisplay)
		var state [][]string
		if err == nil && refresh {
			state = a.processingEngine.GetState()
		}
		a.m.Unlock()
		if err != nil {
			report(emulator.WaitingForGame, err.Error())
			timer.Reset(250 * time.Millisecond)
			continue
		}
		if !refresh {
			continue
		}
		nextDisplay = now.Add(displayInterval)
		if isProcess {
			report(emulator.Connected, "Connected to "+plan.ProcessName)
		} else {
			report(emulator.Connected, reader.StatusMessage())
		}
		if !slices.EqualFunc(state, shownState, slices.Equal[[]string]) {
			emit("emulator:state", state)
			shownState = state
		}
		if !slices.Equal(values, shownValues) {
			emit("emulator:values", displayValues(values, base))
			shownValues = values
		}
	}
}
