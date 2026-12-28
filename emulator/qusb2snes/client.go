package qusb2snes

import (
	"FactFinder/emulator"
	"FactFinder/logger"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/url"
	"time"

	"github.com/gorilla/websocket"
)

var log = logger.Module("emulator/qusb2snes/client").SetLevel(logger.InfoLevel)

const wramBase = 0xF50000
const sramBase = 0xE00000

const timeout = time.Second

type Command int

const (
	AppVersion Command = iota
	Name
	DeviceList
	Attach
	InfoCommand
	Boot
	Reset
	Menu
	List
	PutFile
	GetFile
	Rename
	Remove
	GetAddress
)

func (c Command) String() string {
	return [...]string{
		"AppVersion",
		"Name",
		"DeviceList",
		"Attach",
		"Info",
		"Boot",
		"Reset",
		"Menu",
		"List",
		"PutFile",
		"GetFile",
		"Rename",
		"Remove",
		"GetAddress",
	}[c]
}

type Space int

const (
	CMD Space = iota
	SNES
)

func (s Space) String() string {
	return [...]string{
		"CMD",
		"SNES",
	}[s]
}

type Info struct {
	Version string
	DevType string
	Game    string
	Flags   []string
}

type USB2SnesQuery struct {
	Opcode   string   `json:"Opcode"`
	Space    string   `json:"Space,omitempty"`
	Flags    []string `json:"Flags,omitempty"`
	Operands []string `json:"Operands"`
}

type USB2SnesResult struct {
	Results []string `json:"Results"`
}

type USB2SnesFileType int

type Client struct {
	conn          *websocket.Conn
	addr          string
	status        string
	gameConnected bool
	plan          *emulator.CompiledReadPlan
	request       []byte
}

func NewClient(host, port string) *Client {
	addr := url.URL{Scheme: "ws", Host: net.JoinHostPort(host, port), Path: "/"}
	return &Client{addr: addr.String()}
}

func (c *Client) ConnectEmulator() emulator.ConnectionStatus {
	if c.conn != nil {
		return emulator.Connected
	}
	dialer := websocket.Dialer{HandshakeTimeout: timeout}
	conn, _, err := dialer.Dial(c.addr, nil)
	if err != nil {
		c.status = "Waiting for QUsb2Snes at " + c.addr
		return emulator.Disconnected
	}
	c.conn = conn
	conn.SetReadLimit(64 << 10)
	if err := c.attachDevice(); err != nil {
		_ = c.Close()
		c.status = "QUsb2Snes: " + err.Error()
		return emulator.Disconnected
	}
	log.Info("%s", c.status)
	return emulator.Connected
}

func (c *Client) attachDevice() error {
	if err := c.SetName("FactFinder"); err != nil {
		return err
	}
	devices, err := c.ListDevice()
	if err != nil {
		return err
	}
	if len(devices) == 0 {
		return fmt.Errorf("waiting for a device")
	}
	if err := c.Attach(devices[0]); err != nil {
		return err
	}
	info, err := c.Info()
	if err != nil {
		return fmt.Errorf("could not attach to %s: %w", devices[0], err)
	}
	c.status = "QUsb2Snes connected to " + devices[0]
	log.Debug("attached device=%s type=%s game=%s", info.Version, info.DevType, info.Game)
	return nil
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

func (c *Client) EmulatorConnected() emulator.ConnectionStatus {
	if c.conn == nil {
		return emulator.Disconnected
	}
	return emulator.Connected
}

func (c *Client) GameConnected() bool {
	return c.gameConnected
}

func (c *Client) SetName(name string) error {
	return c.sendCommand(Name, CMD, name)
}

func (c *Client) AppVersion() (string, error) {
	err := c.sendCommand(AppVersion, CMD)
	if err != nil {
		return "", err
	}

	reply, err := c.getReply()
	if err != nil {
		return "", err
	}

	if len(reply.Results) == 0 {
		return "", fmt.Errorf("no results in reply")
	}

	return reply.Results[0], nil
}

func (c *Client) ListDevice() ([]string, error) {
	err := c.sendCommand(DeviceList, CMD)
	if err != nil {
		return nil, err
	}
	reply, err := c.getReply()
	if err != nil {
		return nil, err
	}
	return reply.Results, nil
}

func (c *Client) Attach(device string) error {
	return c.sendCommand(Attach, SNES, device)
}

func (c *Client) Info() (*Info, error) {
	err := c.sendCommand(InfoCommand, CMD)

	if err != nil {
		return nil, err
	}

	usbReply, err := c.getReply()
	if err != nil {
		return nil, err
	}

	info := usbReply.Results

	if len(info) < 3 {
		return nil, fmt.Errorf("unexpected reply length")
	}

	var flags []string

	if len(info) > 3 {
		flags = info[3:]
	}

	return &Info{
		Version: info[0],
		DevType: info[1],
		Game:    info[2],
		Flags:   flags,
	}, nil
}

func (c *Client) Reset() error {
	return c.sendCommand(Reset, CMD)
}

func (c *Client) CompileReadPlan(
	plan *emulator.ReadPlan,
) *emulator.CompiledReadPlan {
	return emulator.CompileReadPlan(
		plan,
		emulator.BankOffset,
		qusb2snesAddress,
	)
}

func qusb2snesAddress(
	plan *emulator.ReadPlan,
	spec emulator.ReadSpec,
	addr int,
) int {
	switch spec.Bank {
	case emulator.WRAM:
		return addr + wramBase

	case emulator.SRAM:
		return addr + sramBase
	}

	return addr
}

func (c *Client) GetValues(plan *emulator.CompiledReadPlan) ([]emulator.Value, error) {
	c.gameConnected = false
	if c.conn == nil {
		return nil, net.ErrClosed
	}
	if len(plan.Regions) == 0 {
		return []emulator.Value{}, nil
	}
	if c.plan != plan {
		args := make([]string, 0, 2*len(plan.Regions))
		for _, r := range plan.Regions {
			args = append(args, fmt.Sprintf("%X", r.Start), fmt.Sprintf("%X", r.Size))
		}
		request, err := encodeCommand(GetAddress, SNES, args)
		if err != nil {
			return nil, err
		}
		c.request = request
		c.plan = plan
	}
	if err := c.send(c.request, 500*time.Millisecond); err != nil {
		return nil, err
	}
	if err := c.readMemory(plan.Buffer); err != nil {
		_ = c.Close()
		return nil, fmt.Errorf("QUsb2Snes read: %w", err)
	}
	c.gameConnected = true
	return plan.DecodeValues()
}

// GetAddress can span several binary messages. Only publish a complete reply,
// and discard the connection if message boundaries no longer match the plan.
func (c *Client) readMemory(dst []byte) error {
	c.conn.SetReadLimit(int64(len(dst)))
	defer c.conn.SetReadLimit(64 << 10)
	for len(dst) > 0 {
		kind, r, err := c.conn.NextReader()
		if err != nil {
			return err
		}
		if kind != websocket.BinaryMessage {
			return fmt.Errorf("expected binary memory data")
		}
		n, err := io.ReadFull(r, dst)
		if err == io.ErrUnexpectedEOF {
			dst = dst[n:]
			continue
		}
		if err != nil {
			return err
		}
		var extra [1]byte
		if n, err := r.Read(extra[:]); n != 0 || err != io.EOF {
			return fmt.Errorf("invalid memory reply length")
		}
		return nil
	}
	return nil
}

func encodeCommand(command Command, space Space, args []string) ([]byte, error) {
	return json.Marshal(USB2SnesQuery{Opcode: command.String(), Space: space.String(), Operands: args})
}

func (c *Client) sendCommand(command Command, space Space, args ...string) error {
	msg, err := encodeCommand(command, space, args)
	if err != nil {
		return err
	}
	return c.send(msg, timeout)
}

func (c *Client) send(msg []byte, wait time.Duration) error {
	if c.conn == nil {
		return net.ErrClosed
	}
	deadline := time.Now().Add(wait)
	err := c.conn.SetWriteDeadline(deadline)
	if err == nil {
		err = c.conn.SetReadDeadline(deadline)
	}
	if err == nil {
		err = c.conn.WriteMessage(websocket.TextMessage, msg)
	}
	if err != nil {
		_ = c.Close()
	}
	return err
}

func (c *Client) getReply() (*USB2SnesResult, error) {
	var result USB2SnesResult
	if err := c.conn.ReadJSON(&result); err != nil {
		_ = c.Close()
		return nil, err
	}
	return &result, nil
}
