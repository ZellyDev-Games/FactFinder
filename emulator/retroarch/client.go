package retroarch

import (
	"FactFinder/emulator"
	"bytes"
	"errors"
	"fmt"
	"net"
	"strconv"
	"time"
)

const wramOffset = 0x7e0000
const iwramOffset = 0x19000
const ewramOffset = 0x21000
const fcramOffset = 0x20000000
const psramOffset = 0x02000000
const psxRAMOffset = 0x010000

// RetroArch 1.22 caps READ_CORE_MEMORY replies at 1024 data bytes.
const maxChunk = 1024

type Client struct {
	conn          net.Conn
	addr          string
	status        string
	gameConnected bool
	respBuf       [4096]byte
	cmdBuf        []byte
}

func NewClient(host, port string) *Client {
	// A UDP dial to ::1 succeeds even when RetroArch only listens on IPv4.
	if host == "localhost" {
		host = "127.0.0.1"
	}
	return &Client{addr: net.JoinHostPort(host, port), cmdBuf: make([]byte, 0, 64)}
}

func (c *Client) ConnectEmulator() emulator.ConnectionStatus {
	if c.conn != nil {
		return emulator.Connected
	}
	c.status = "Waiting for RetroArch at " + c.addr + " (enable Network Commands)"
	conn, err := net.DialTimeout("udp", c.addr, time.Second)
	if err != nil {
		return emulator.Disconnected
	}
	if err = conn.SetDeadline(time.Now().Add(time.Second)); err == nil {
		_, err = conn.Write([]byte("VERSION"))
	}
	var n int
	if err == nil {
		n, err = conn.Read(c.respBuf[:])
	}
	version := bytes.TrimSpace(c.respBuf[:n])
	if err != nil || len(version) == 0 {
		_ = conn.Close()
		return emulator.Disconnected
	}
	c.conn = conn
	c.status = "RetroArch " + string(version) + " connected"
	return emulator.Connected
}

func (c *Client) StatusMessage() string { return c.status }

func (c *Client) Close() error {
	c.gameConnected = false
	if c.conn == nil {
		return nil
	}
	conn := c.conn
	c.conn = nil
	return conn.Close()
}

func (c *Client) buildReadCoreMemoryCmd(address int, size int) []byte {
	c.cmdBuf = c.cmdBuf[:0]
	c.cmdBuf = append(c.cmdBuf, "READ_CORE_MEMORY "...)
	c.cmdBuf = appendHexUpper(c.cmdBuf, uint64(address))
	c.cmdBuf = append(c.cmdBuf, ' ')
	c.cmdBuf = strconv.AppendInt(c.cmdBuf, int64(size), 10)
	return c.cmdBuf
}

func (c *Client) EmulatorConnected() emulator.ConnectionStatus {
	if c.conn == nil {
		return emulator.Disconnected
	}
	return emulator.Connected
}

func (c *Client) GameConnected() bool {
	return c.gameConnected
}

func (c *Client) CompileReadPlan(
	plan *emulator.ReadPlan,
) *emulator.CompiledReadPlan {
	return emulator.CompileReadPlan(
		plan,
		emulator.ResolveAddress,
		retroarchAddress,
	)
}

func retroarchAddress(
	plan *emulator.ReadPlan,
	spec emulator.ReadSpec,
	addr int,
) int {
	switch spec.Bank {
	case emulator.WRAM:
		// GB & GBC 0xC000-0xDFFF
		return addr + wramOffset

	case emulator.IWRAM:
		// GBA 0x19000 – 0x20FFF
		return addr + iwramOffset

	case emulator.EWRAM:
		// GBA 0x21000 – 0x60FFF
		return addr + ewramOffset

	case emulator.FCRAM:
		// 3DS 0x20000000-0x28000000
		return addr + fcramOffset

	case emulator.PSRAM:
		// DeSmuME 0x02000000-0x02400000
		// MelonDS 0x00000000-0x00400000
		return addr + psramOffset

	case emulator.RAM:
		if plan.Platform == "PSX" {

			// PSX 0x010000-0x200000
			return addr + psxRAMOffset
		}
	}

	// NES 0x0000-0x07FF
	// Genesis 0xFF0000-0xFFFFFF
	// 0x00000000 – 0x003FFFFF No expansion pack
	// 0x00000000 – 0x007FFFFF With expansion pack
	return addr
}

func (c *Client) GetValues(plan *emulator.CompiledReadPlan) ([]emulator.Value, error) {
	c.gameConnected = false
	if c.conn == nil {
		return nil, net.ErrClosed
	}
	if err := c.conn.SetDeadline(time.Now().Add(500 * time.Millisecond)); err != nil {
		_ = c.Close()
		return nil, err
	}
	for _, r := range plan.Regions {
		for offset := 0; offset < r.Size; offset += maxChunk {
			addr := r.Start + offset
			dst := r.Buffer[offset:min(offset+maxChunk, r.Size)]
			if err := c.readChunk(addr, dst); err != nil {
				if !errors.Is(err, emulator.ErrGameNotLoaded) {
					_ = c.Close()
				}
				return nil, fmt.Errorf("RetroArch $%X: %w", addr, err)
			}
		}
	}
	c.gameConnected = true
	return plan.DecodeValues()
}

func (c *Client) readChunk(address int, dst []byte) error {
	if _, err := c.conn.Write(c.buildReadCoreMemoryCmd(address, len(dst))); err != nil {
		return err
	}
	for {
		n, err := c.conn.Read(c.respBuf[:])
		if err != nil {
			return err
		}
		err = decodeRetroArchReadCoreMemoryBytes(c.respBuf[:n], dst, address)
		// Ignore delayed datagrams under the same poll deadline.
		if err != errOtherAddress {
			return err
		}
	}
}
