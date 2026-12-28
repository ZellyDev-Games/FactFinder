package retroarch

import (
	"FactFinder/emulator"
	"bytes"
	"errors"
	"fmt"
	"strconv"
)

func isSpace(b byte) bool {
	return b == ' ' || b == '\n' || b == '\r' || b == '\t'
}

func fromHexNibble(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, true
	default:
		return 0, false
	}
}

func skipSpace(buf []byte, i int) int {
	for i < len(buf) && isSpace(buf[i]) {
		i++
	}
	return i
}

var errOtherAddress = errors.New("unexpected RetroArch address")

// READ_CORE_MEMORY <hex address> <hex bytes...> or <address> -1 <reason>.
func decodeRetroArchReadCoreMemoryBytes(resp, dst []byte, address int) error {
	const prefix = "READ_CORE_MEMORY "
	if !bytes.HasPrefix(resp, []byte(prefix)) {
		return fmt.Errorf("invalid READ_CORE_MEMORY reply")
	}
	start := skipSpace(resp, len(prefix))
	i := start
	for i < len(resp) && !isSpace(resp[i]) {
		i++
	}
	field := resp[start:i]
	if len(field) > 2 && field[0] == '0' && (field[1] == 'x' || field[1] == 'X') {
		field = field[2:]
	}
	got, err := strconv.ParseUint(string(field), 16, 64)
	if err != nil {
		return fmt.Errorf("invalid READ_CORE_MEMORY address")
	}
	if got != uint64(address) {
		return errOtherAddress
	}
	i = skipSpace(resp, i)
	if bytes.HasPrefix(resp[i:], []byte("-1")) {
		return emulator.ErrGameNotLoaded
	}
	for j := range dst {
		if i+2 > len(resp) {
			return fmt.Errorf("short reply (%d of %d bytes)", j, len(dst))
		}
		hi, hOK := fromHexNibble(resp[i])
		lo, lOK := fromHexNibble(resp[i+1])
		i += 2
		if !hOK || !lOK || i < len(resp) && !isSpace(resp[i]) {
			return fmt.Errorf("invalid hex byte %d", j)
		}
		dst[j] = hi<<4 | lo
		i = skipSpace(resp, i)
	}
	if i != len(resp) {
		return fmt.Errorf("extra data after %d bytes", len(dst))
	}
	return nil
}

func appendHexUpper(dst []byte, v uint64) []byte {
	// Write v in uppercase hex with no 0x prefix.
	// This avoids strconv.FormatUint allocations and avoids lowercase a-f.
	if v == 0 {
		return append(dst, '0')
	}

	// Max 16 hex digits for uint64
	var tmp [16]byte
	i := len(tmp)

	for v != 0 {
		n := v & 0xF
		i--
		if n < 10 {
			tmp[i] = byte('0' + n)
		} else {
			tmp[i] = byte('A' + (n - 10))
		}
		v >>= 4
	}

	return append(dst, tmp[i:]...)
}
