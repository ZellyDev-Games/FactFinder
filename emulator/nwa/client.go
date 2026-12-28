package nwa

import (
	"FactFinder/emulator"
	"FactFinder/logger"
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"
)

var log = logger.Module("emulator/nwa/client").SetLevel(logger.InfoLevel)

const timeout = time.Second

type Error struct {
	Kind   errorKind
	Reason string
}

type Client struct {
	addr          string
	conn          net.Conn
	in            *bufio.Reader
	header        [4]byte
	status        string
	gameConnected bool
	plan          *emulator.CompiledReadPlan
	commands      [][]byte
}

func NewClient(ip, port string) *Client {
	return &Client{addr: net.JoinHostPort(ip, port)}
}

func (c *Client) ConnectEmulator() emulator.ConnectionStatus {
	if c.conn != nil {
		return emulator.Connected
	}
	conn, err := net.DialTimeout("tcp", c.addr, timeout)
	if err != nil {
		c.status = "Waiting for NWA at " + c.addr
		return emulator.Disconnected
	}
	c.conn = conn
	c.in = bufio.NewReader(conn)
	reply, err := c.EmuInfo()
	info, ok := reply.(hash)
	if err != nil || !ok {
		_ = c.Close()
		c.status = "NWA handshake failed at " + c.addr
		return emulator.Disconnected
	}
	c.status = strings.TrimSpace("NWA connected " + info["name"] + " " + info["version"])
	log.Info("%s", c.status)
	return emulator.Connected
}

func (c *Client) StatusMessage() string { return c.status }

func (c *Client) ExecuteCommand(cmd string, argString *string) (EmulatorReply, error) {
	if argString != nil {
		cmd += " " + *argString
	}
	if c.conn == nil {
		return nil, net.ErrClosed
	}
	if err := c.conn.SetDeadline(time.Now().Add(timeout)); err != nil {
		_ = c.Close()
		return nil, err
	}
	return c.exchange([]byte(cmd+"\n"), nil)
}

func (c *Client) exchange(command, dst []byte) (EmulatorReply, error) {
	if _, err := c.conn.Write(command); err != nil {
		_ = c.Close()
		return nil, err
	}
	reply, err := c.getReply(dst)
	if err != nil {
		// A partial reply cannot be safely reused for another command.
		_ = c.Close()
	}
	return reply, err
}

func (c *Client) Close() error {
	c.gameConnected = false
	if c.conn == nil {
		return nil
	}
	conn := c.conn
	c.conn, c.in = nil, nil
	return conn.Close()
}

type errorKind int

const (
	InvalidError errorKind = iota
	InvalidCommand
	InvalidArgument
	NotAllowed
	ProtocolError
)

type hash map[string]string

type EmulatorReply interface{}

func (c *Client) getReply(dst []byte) (EmulatorReply, error) {
	firstByte, err := c.in.ReadByte()
	if err != nil {
		return nil, err
	}
	switch firstByte {
	case 0:
		if _, err := io.ReadFull(c.in, c.header[:]); err != nil {
			return nil, err
		}
		size := binary.BigEndian.Uint32(c.header[:])
		if dst != nil {
			if size != uint32(len(dst)) {
				return nil, fmt.Errorf("expected %d bytes, got %d", len(dst), size)
			}
		} else {
			if size > 16<<20 {
				return nil, fmt.Errorf("oversized NWA response (%d bytes)", size)
			}
			dst = make([]byte, size)
		}
		if _, err := io.ReadFull(c.in, dst); err != nil {
			return nil, err
		}
		return dst, nil
	case '\n':
		fields := make(hash)
		for {
			line, err := c.in.ReadSlice('\n')
			if err != nil {
				return nil, err
			}
			line = bytes.TrimSpace(line)
			if len(line) == 0 {
				break
			}
			key, val, ok := bytes.Cut(line, []byte(":"))
			if !ok {
				return nil, errors.New("malformed NWA reply")
			}
			fields[string(bytes.TrimSpace(key))] = string(bytes.TrimSpace(val))
		}
		if len(fields) == 0 {
			return nil, nil
		}
		if name, ok := fields["error"]; ok {
			kind := map[string]errorKind{"protocol_error": ProtocolError, "invalid_command": InvalidCommand, "invalid_argument": InvalidArgument, "not_allowed": NotAllowed}[name]
			reason := fields["reason"]
			if reason == "" {
				reason = name
			}
			return Error{Kind: kind, Reason: reason}, nil
		}
		return fields, nil
	default:
		return nil, errors.New("invalid NWA reply")
	}
}

func (c *Client) ClientID() {
	cmd := "MY_NAME_IS"
	args := "OpenSplit"
	summary, err := c.ExecuteCommand(cmd, &args)
	if err != nil {
		log.Error("MY_NAME_IS failed: %v", err)
		return
	}

	log.Info("MY_NAME_IS response: %#v", summary)
}

func (c *Client) EmuInfo() (EmulatorReply, error) {
	cmd := "EMULATOR_INFO"
	args := "0"
	summary, err := c.ExecuteCommand(cmd, &args)
	if err != nil {
		log.Error("EMULATOR_INFO failed: %v", err)
		return nil, err
	}

	log.Debug("EMULATOR_INFO response: %#v", summary)
	return summary, nil
}

func (c *Client) EmuGameInfo() {
	cmd := "GAME_INFO"
	summary, err := c.ExecuteCommand(cmd, nil)
	if err != nil {
		log.Error("GAME_INFO failed: %v", err)
		return
	}

	log.Info("GAME_INFO response: %#v", summary)
}

func (c *Client) EmuStatus() {
	cmd := "EMULATION_STATUS"
	summary, err := c.ExecuteCommand(cmd, nil)
	if err != nil {
		log.Error("EMULATION_STATUS failed: %v", err)
		return
	}

	log.Info("EMULATION_STATUS response: %#v", summary)
}

func (c *Client) CoreInfo() {
	cmd := "CORE_CURRENT_INFO"
	summary, err := c.ExecuteCommand(cmd, nil)
	if err != nil {
		log.Error("CORE_CURRENT_INFO failed: %v", err)
		return
	}

	log.Info("CORE_CURRENT_INFO response: %#v", summary)
}

func (c *Client) CoreMemories() {
	summary, err := c.ExecuteCommand("CORE_MEMORIES", nil)
	if err != nil {
		log.Error("CORE_MEMORIES failed: %v", err)
		return
	}

	log.Info("CORE_MEMORIES response: %#v", summary)
}

func (c *Client) SoftResetConsole() {
	cmd := "EMULATION_RESET"
	summary, err := c.ExecuteCommand(cmd, nil)
	if err != nil {
		log.Error("EMULATION_RESET failed: %v", err)
		return
	}

	log.Info("EMULATION_RESET response: %#v", summary)
}

func (c *Client) HardResetConsole() {
	// cmd := "EMULATION_STOP"
	cmd := "EMULATION_RELOAD"
	summary, err := c.ExecuteCommand(cmd, nil)
	if err != nil {
		log.Error("EMULATION_RELOAD failed: %v", err)
		return
	}

	log.Info("EMULATION_RELOAD response: %#v", summary)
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
		emulator.BankOffset,
		nil,
	)
}

func domainForBank(bank emulator.Bank) string {
	switch bank {
	case emulator.SRAM:
		return "SRAM"

	case emulator.WRAM:
		return "WRAM"

	case emulator.RAM:
		return "RAM"

	case emulator.IWRAM:
		return "IWRAM"

	case emulator.EWRAM:
		return "EWRAM"

	case emulator.FCRAM:
		return "FCRAM"

	case emulator.PSRAM:
		return "PSRAM"

	case emulator.RDRAM:
		return "RDRAM"

	default:
		return "RAM"
	}
}

func (c *Client) GetValues(plan *emulator.CompiledReadPlan) ([]emulator.Value, error) {
	c.gameConnected = false
	if c.conn == nil {
		return nil, net.ErrClosed
	}
	if c.plan != plan {
		c.commands = make([][]byte, len(plan.Regions))
		for i, r := range plan.Regions {
			c.commands[i] = fmt.Appendf(nil, "CORE_READ %s;$%X;%d\n", domainForBank(r.Bank), r.Start, r.Size)
		}
		c.plan = plan
	}
	if err := c.conn.SetDeadline(time.Now().Add(500 * time.Millisecond)); err != nil {
		_ = c.Close()
		return nil, err
	}
	for i, r := range plan.Regions {
		reply, err := c.exchange(c.commands[i], r.Buffer)
		if err != nil {
			return nil, fmt.Errorf("NWA %s $%X: %w", r.Bank, r.Start, err)
		}
		switch v := reply.(type) {
		case []byte:
		case Error:
			return nil, fmt.Errorf("NWA %s $%X: %s", r.Bank, r.Start, v.Reason)
		default:
			return nil, fmt.Errorf("NWA expected binary data for %s $%X", r.Bank, r.Start)
		}
	}
	c.gameConnected = true
	return plan.DecodeValues()
}
