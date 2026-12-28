package linuxmem

import (
	"FactFinder/emulator"
	"FactFinder/logger"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"unicode/utf16"
)

var clientLogger = logger.Module("emulator/linux/client")

type Client struct {
	m         sync.Mutex
	plan      *emulator.ReadPlan
	process   *process
	lastError string
}

type process struct {
	mem         *os.File
	pointerSize int
	base        uint64
	modules     map[string]uint64
	tree        treeIndex
}

func NewClient() *Client { return &Client{} }

func (c *Client) SetReadPlan(plan *emulator.ReadPlan) {
	c.m.Lock()
	defer c.m.Unlock()
	if c.plan != plan {
		_ = c.close()
		c.plan = plan
		c.lastError = ""
	}
}

func (c *Client) close() error {
	p := c.process
	c.process = nil
	if p != nil {
		return p.mem.Close()
	}
	return nil
}

func (c *Client) Close() error {
	c.m.Lock()
	defer c.m.Unlock()
	return c.close()
}

func (c *Client) ConnectEmulator() emulator.ConnectionStatus {
	c.m.Lock()
	defer c.m.Unlock()
	if c.process != nil {
		return emulator.Connected
	}
	if c.plan == nil || c.plan.ProcessName == "" {
		return emulator.WaitingForGame
	}
	p, err := attach(c.plan)
	if err != nil {
		if errors.Is(err, os.ErrPermission) {
			err = fmt.Errorf("%w (try FactFinder --launch %%command%% in Steam)", err)
		}
		if c.lastError != err.Error() {
			clientLogger.Warn("%v", err)
		}
		c.lastError = err.Error()
		return emulator.Disconnected
	}
	c.process = p
	c.lastError = ""
	clientLogger.Info("connected to %s (%d-bit) via %s", c.plan.ProcessName, p.pointerSize*8, p.mem.Name())
	return emulator.Connected
}

func (c *Client) StatusMessage() string {
	c.m.Lock()
	defer c.m.Unlock()
	if c.lastError != "" {
		return c.lastError
	}
	return "Select a process fact provider"
}

func attach(plan *emulator.ReadPlan) (*process, error) {
	pid, err := findGamePID(plan.ProcessName)
	if err != nil {
		return nil, err
	}
	dir := fmt.Sprintf("/proc/%d", pid)
	p := &process{pointerSize: plan.PointerSize, modules: make(map[string]uint64)}
	if p.pointerSize == 0 {
		p.pointerSize, err = pointerSize(dir)
		if err != nil {
			return nil, err
		}
	}
	if p.pointerSize != 4 && p.pointerSize != 8 {
		return nil, fmt.Errorf("unsupported pointer size %d", p.pointerSize)
	}
	data, err := os.ReadFile(filepath.Join(dir, "maps"))
	if err != nil {
		return nil, err
	}
	maps := parseMaps(string(data))
	needsBase := false
	for _, w := range plan.Watches {
		if w.Module == "" {
			needsBase = true
			continue
		}
		base, err := moduleBase(maps, w.Module)
		if err != nil {
			return nil, err
		}
		p.modules[w.Module] = base
	}
	p.mem, err = os.Open(filepath.Join(dir, "mem"))
	if err != nil {
		return nil, err
	}
	if needsBase {
		p.base, err = p.gameBase(plan, maps)
		if err != nil {
			_ = p.mem.Close()
			return nil, err
		}
	}
	return p, nil
}

func (p *process) gameBase(plan *emulator.ReadPlan, maps []MemoryMap) (uint64, error) {
	sig := plan.ProcessSignature
	if sig.Pattern == "" {
		return moduleBase(maps, plan.ProcessName)
	}
	addr, err := scanPattern(p.mem, maps, sig.Pattern)
	if err != nil {
		return 0, err
	}
	addr += uint64(sig.ScanOffset)
	if sig.Deref {
		addr, err = p.readPtr(addr)
		if err != nil {
			return 0, err
		}
		if addr == 0 {
			return 0, emulator.ErrGameNotLoaded
		}
	}
	return addr + uint64(sig.ResultOffset), nil
}

func (c *Client) EmulatorConnected() emulator.ConnectionStatus {
	c.m.Lock()
	defer c.m.Unlock()
	if c.process == nil {
		return emulator.Disconnected
	}
	return emulator.Connected
}

func (c *Client) GameConnected() bool { return c.EmulatorConnected() == emulator.Connected }

func (c *Client) CompileReadPlan(plan *emulator.ReadPlan) *emulator.CompiledReadPlan {
	c.SetReadPlan(plan)
	return emulator.CompileReadPlan(plan, emulator.ResolveAddress, nil)
}

func (c *Client) GetValues(plan *emulator.CompiledReadPlan) ([]emulator.Value, error) {
	c.m.Lock()
	defer c.m.Unlock()
	if c.process == nil || plan == nil || len(plan.PointerWatches) == 0 {
		return nil, emulator.ErrGameNotLoaded
	}
	values := make([]emulator.Value, 0, len(plan.PointerWatches))
	stringsRead := make(map[string]string)
	for _, w := range plan.PointerWatches {
		v := emulator.Value{Name: w.Name, Type: w.Type}
		enabled := true
		for name, want := range w.When {
			if got, ok := stringsRead[name]; !ok || got != want {
				enabled = false
				break
			}
		}
		if enabled {
			err := c.process.readWatch(w, &v)
			if err != nil && w.MonoTree != nil && !errors.Is(err, io.EOF) {
				// The level or an object can move during a scan. Follow the
				// current root again before dropping the entire sample.
				c.process.tree = treeIndex{}
				err = c.process.readWatch(w, &v)
			}
			if err != nil {
				// Linux returns EOF on the old mem descriptor after exit or exec.
				if errors.Is(err, io.EOF) {
					_ = c.close()
					return nil, emulator.ErrGameNotLoaded
				}
				return nil, fmt.Errorf("read %s: %w", w.Name, err)
			}
		}
		if w.Type == emulator.String {
			stringsRead[w.Name] = v.String
		}
		values = append(values, v)
	}
	return values, nil
}

func (p *process) readPtr(addr uint64) (uint64, error) {
	var buf [8]byte
	_, err := p.mem.ReadAt(buf[:p.pointerSize], int64(addr))
	return binary.LittleEndian.Uint64(buf[:]), err
}

func (p *process) readWatch(w emulator.ReadSpec, v *emulator.Value) error {
	base := p.base
	if w.Module != "" {
		base = p.modules[w.Module]
	}
	addr := base + uint64(w.Address)
	for i, off := range w.Offsets {
		addr += uint64(off)
		if i == len(w.Offsets)-1 {
			break
		}
		ptr, err := p.readPtr(addr)
		if err != nil {
			return err
		}
		// A null managed reference (e.g. no players at the menu) clears the value.
		if ptr == 0 {
			return nil
		}
		addr = ptr
	}
	if w.Type == emulator.String {
		var err error
		switch {
		case w.MonoList != nil:
			v.String, err = p.readMonoList(addr, *w.MonoList)
		case w.MonoTree != nil:
			v.String, err = p.readMonoTree(addr, *w.MonoTree, w.ObjectNames)
		default:
			v.String, err = p.readString(addr, w.StringLength)
		}
		return err
	}
	var raw [8]byte
	size := w.Size()
	if size <= 0 || size > len(raw) {
		return fmt.Errorf("unsupported %s size %d", w.Type, size)
	}
	if _, err := p.mem.ReadAt(raw[:size], int64(addr)); err != nil {
		return err
	}
	decoded := emulator.DecodeValue(w, raw[:])
	if decoded == nil {
		return fmt.Errorf("unsupported size %d", size)
	}
	*v = *decoded
	return nil
}

func (p *process) readString(addr uint64, limit int) (string, error) {
	const maxChars = 512
	if limit > 0 {
		buf := make([]byte, min(limit, maxChars))
		n, err := p.mem.ReadAt(buf, int64(addr))
		if i := bytes.IndexByte(buf[:n], 0); i >= 0 {
			return string(buf[:i]), nil
		}
		return string(buf[:n]), err
	}
	// Mono strings have two object header words, a 32-bit length, then UTF-16LE.
	addr += uint64(2 * p.pointerSize)
	var header [4]byte
	if _, err := p.mem.ReadAt(header[:], int64(addr)); err != nil {
		return "", err
	}
	n := min(binary.LittleEndian.Uint32(header[:]), maxChars)
	if n == 0 {
		return "", nil
	}
	buf := make([]byte, n*2)
	if _, err := p.mem.ReadAt(buf, int64(addr+4)); err != nil {
		return "", err
	}
	units := make([]uint16, n)
	for i := range units {
		units[i] = binary.LittleEndian.Uint16(buf[2*i:])
	}
	return string(utf16.Decode(units)), nil
}
