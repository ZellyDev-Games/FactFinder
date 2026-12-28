package linuxmem

import (
	"bytes"
	"debug/elf"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Match the executable, never a later argument to Steam, Proton or a shell.
func matchesProcess(name, comm string, cmdline []byte) bool {
	if name == "" {
		return false
	}
	if strings.EqualFold(name, strings.TrimSpace(comm)) {
		return true
	}
	args := bytes.SplitN(cmdline, []byte{0}, 3)
	basename := func(arg []byte) string {
		return filepath.Base(strings.ReplaceAll(strings.Trim(string(arg), `"`), `\`, "/"))
	}
	exe := basename(args[0])
	if strings.EqualFold(exe, name) {
		return true
	}
	switch strings.ToLower(exe) {
	case "wine", "wine64", "wine-preloader", "wine64-preloader":
		return len(args) > 1 && strings.EqualFold(basename(args[1]), name)
	}
	return false
}

func findGamePID(name string) (int, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return 0, err
	}
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		dir := filepath.Join("/proc", e.Name())
		comm, err := os.ReadFile(filepath.Join(dir, "comm"))
		if err != nil {
			continue
		}
		args, err := os.ReadFile(filepath.Join(dir, "cmdline"))
		if err == nil && len(args) > 0 && matchesProcess(name, string(comm), args) {
			return pid, nil
		}
	}
	return 0, fmt.Errorf("process %q not found", name)
}

func pointerSize(dir string) (int, error) {
	exe, err := elf.Open(filepath.Join(dir, "exe"))
	if err != nil {
		return 0, err
	}
	defer func() { _ = exe.Close() }()
	if exe.Class == elf.ELFCLASS32 {
		return 4, nil
	}
	return 8, nil
}

type MemoryMap struct {
	Start, End  uint64
	Perms, Path string
}

func parseMaps(data string) []MemoryMap {
	var maps []MemoryMap
	for line := range strings.SplitSeq(data, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 5 {
			continue
		}
		a, b, _ := strings.Cut(fields[0], "-")
		start, err1 := strconv.ParseUint(a, 16, 64)
		end, err2 := strconv.ParseUint(b, 16, 64)
		if err1 != nil || err2 != nil || end <= start {
			continue
		}
		path := strings.TrimSuffix(strings.Join(fields[5:], " "), " (deleted)")
		maps = append(maps, MemoryMap{start, end, fields[1], path})
	}
	return maps
}

func moduleBase(maps []MemoryMap, name string) (uint64, error) {
	for _, m := range maps {
		if m.Path != "" && strings.EqualFold(filepath.Base(m.Path), name) {
			return m.Start, nil
		}
	}
	return 0, fmt.Errorf("module %q not mapped", name)
}

const chunkSize = 64 * 1024

// Include anonymous executable maps: Wine Mono generates code at runtime.
func scanPattern(mem io.ReaderAt, maps []MemoryMap, pattern string) (uint64, error) {
	fields := strings.Fields(pattern)
	var fixed []int
	pat := make([]byte, len(fields))
	for i, s := range fields {
		if s == "?" || s == "??" {
			continue
		}
		b, err := strconv.ParseUint(s, 16, 8)
		if err != nil {
			return 0, fmt.Errorf("invalid signature byte %q", s)
		}
		pat[i] = byte(b)
		fixed = append(fixed, i)
	}
	if len(fixed) == 0 {
		return 0, fmt.Errorf("signature needs a fixed byte")
	}
	anchor := fixed[0]
	buf := make([]byte, chunkSize+len(pat)-1)
	for _, m := range maps {
		if !strings.HasPrefix(m.Perms, "r") || !strings.Contains(m.Perms, "x") {
			continue
		}
		for addr := m.Start; addr < m.End; addr += chunkSize {
			// Overlap reads so a signature spanning a chunk boundary is visible.
			n, _ := mem.ReadAt(buf[:min(uint64(len(buf)), m.End-addr)], int64(addr))
			for i := 0; i <= n-len(pat); i++ {
				if buf[i+anchor] != pat[anchor] {
					continue
				}
				matched := true
				for _, j := range fixed[1:] {
					if buf[i+j] != pat[j] {
						matched = false
						break
					}
				}
				if matched {
					return addr + uint64(i), nil
				}
			}
		}
	}
	return 0, fmt.Errorf("signature not found")
}
