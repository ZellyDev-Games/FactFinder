package emulator

import (
	"encoding/binary"
	"math"
	"math/bits"
)

// GB/GBC/GBA/SNES/NES/DS/3DS/PSX = little endian
// Genesis/N64 = big endian
func DecodeValue(readSpec ReadSpec, raw []byte) *Value {
	v, ok := decodeValue(readSpec, raw)
	if !ok {
		return nil
	}
	return &v
}

func decodeValue(readSpec ReadSpec, raw []byte) (Value, bool) {
	val := Value{
		Type: readSpec.Type,
		Name: readSpec.Name,
	}

	need := readSpec.Size()
	if len(raw) < need {
		return Value{}, false
	}

	var u uint64

	switch need {
	case 1:
		u = uint64(raw[0])

	case 2:
		u = uint64(binary.LittleEndian.Uint16(raw))

	case 4:
		u = uint64(binary.LittleEndian.Uint32(raw))

	case 8:
		u = binary.LittleEndian.Uint64(raw)

	default:
		return Value{}, false
	}

	switch readSpec.Type {

	case I8:
		val.Signed = int64(int8(u))

	case I16:
		val.Signed = int64(int16(u))

	case I32:
		val.Signed = int64(int32(u))

	case I64:
		val.Signed = int64(u)

	case U8, U16, U32, U64:
		val.Unsigned = u

	case F32:
		val.Float32 = math.Float32frombits(uint32(u))
	case F64:
		val.Float64 = math.Float64frombits(u)
	case Bool:
		val.Bool = u != 0

	case FlagCount:
		if readSpec.Mask != 0 {
			u &= uint64(readSpec.Mask)
		}

		val.FlagCount = bits.OnesCount64(u)
	default:
		return Value{}, false
	}

	return val, true
}
