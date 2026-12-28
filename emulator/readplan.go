package emulator

import (
	"FactFinder/logger"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

var log = logger.Module("emulator/readplan").SetLevel(logger.DebugLevel)

type ResolvedWatch struct {
	Spec   ReadSpec
	Addr   int
	Size   int
	Offset int
}

type MergedRegion struct {
	Bank    Bank
	Start   int
	Size    int
	Watches []ResolvedWatch
	Buffer  []byte
}

type CompiledReadPlan struct {
	Buffer         []byte
	watchCount     int
	Regions        []MergedRegion
	PointerWatches []ReadSpec
}

type Bank string

const (
	WRAM          Bank = "wram"    // SNES/GB/GBC Memory
	SRAM          Bank = "sram"    // SNES Save Memory
	RAM           Bank = "ram"     // PSX/NES/Genesis Memory
	IWRAM         Bank = "iwram"   // GBA Internal Memory
	EWRAM         Bank = "ewram"   // GBA External Memory
	FCRAM         Bank = "fcram"   // 3DS Memory
	PSRAM         Bank = "psram"   // DS Memory
	RDRAM         Bank = "rdram"   // N64 Memory
	ProcessMemory Bank = "process" // PC Memory
)

func (b *Bank) UnmarshalYAML(value *yaml.Node) error {
	if value.Kind != yaml.ScalarNode {
		return fmt.Errorf("expected scalar for bank")
	}

	switch strings.ToLower(strings.TrimSpace(value.Value)) {
	case "wram":
		*b = WRAM
	case "sram":
		*b = SRAM
	case "ram":
		*b = RAM
	case "iwram":
		*b = IWRAM
	case "ewram":
		*b = EWRAM
	case "fcram":
		*b = FCRAM
	case "psram":
		*b = PSRAM
	case "rdram":
		*b = RDRAM
	case "process":
		*b = ProcessMemory
	default:
		log.Error("unknown bank in yaml: %q", value.Value)
		return fmt.Errorf("unknown bank: %q", value.Value)
	}

	return nil
}

// type AddressRef string

// const (
// 	GameBase AddressRef = "GAMEBASE"
// )

// type Address struct {
// 	Ref   AddressRef
// 	Value uint64
// }

// func (a *Address) UnmarshalYAML(node *yaml.Node) error {
// 	s := strings.TrimSpace(node.Value)

// 	// switch strings.ToUpper(s) {
// 	// case "GAMEBASE":
// 	// 	a.Ref = GameBase
// 	// 	return nil
// 	// }

// 	v, err := strconv.ParseUint(
// 		strings.TrimPrefix(strings.ToLower(s), "0x"),
// 		16,
// 		64,
// 	)
// 	if err != nil {
// 		return err
// 	}

// 	a.Value = v
// 	return nil
// }

type HexInt int

func (h *HexInt) UnmarshalYAML(value *yaml.Node) error {
	if value.Kind != yaml.ScalarNode {
		return fmt.Errorf("expected scalar for hex int")
	}

	s := strings.TrimSpace(value.Value)
	s = strings.TrimPrefix(strings.ToLower(s), "0x")

	v, err := strconv.ParseInt(s, 16, 0)
	if err != nil {
		log.Error("invalid hex value: %q (%v)", value.Value, err)
		return err
	}

	*h = HexInt(v)
	return nil
}

type Signal string

const (
	Rising  Signal = "rising"
	Falling Signal = "falling"
	Delta   Signal = "delta"
	Edge    Signal = "edge"
)

// MonoList reads one managed string reference per inline List<T> element.
type MonoList struct {
	Stride HexInt `yaml:"stride"`
	Field  HexInt `yaml:"field"`
}

// MonoTree describes the classes and offsets of a tree whose leaves hold
// List<T> references. Each matching object has an ID and a managed state string.
type MonoTree struct {
	ClassName HexInt `yaml:"className"`
	Branch    string `yaml:"branch"`
	Children  HexInt `yaml:"children"`
	Leaf      string `yaml:"leaf"`
	Items     HexInt `yaml:"items"`
	Object    string `yaml:"object"`
	Producer  HexInt `yaml:"producer"`
	Name      HexInt `yaml:"name"`
	ID        HexInt `yaml:"id"`
	State     HexInt `yaml:"state"`
}

type ReadSpec struct {
	MonoList     *MonoList         `yaml:"monoList,omitempty"`
	MonoTree     *MonoTree         `yaml:"monoTree,omitempty"`
	ObjectNames  []string          `yaml:"objectNames,omitempty"`
	Module       string            `yaml:"module,omitempty"`
	When         map[string]string `yaml:"when,omitempty"`
	Name         string            `yaml:"name"`
	Address      HexInt            `yaml:"address"`
	Offsets      []HexInt          `yaml:"offsets,omitempty"`
	Type         ValueType         `yaml:"type"`
	Bank         Bank              `yaml:"bank,omitempty"`
	SizeOverride int               `yaml:"size,omitempty"`
	StringLength int               `yaml:"stringLength,omitempty"`
	Mask         HexInt            `yaml:"mask,omitempty"`
}

func (r ReadSpec) Size() int {
	if r.SizeOverride > 0 {
		return r.SizeOverride
	}

	switch r.Type {
	case I8, U8, Bool:
		return 1
	case I16, U16:
		return 2
	case F32, I32, U32:
		return 4
	case F64, I64, U64:
		return 8
	default:
		return 0
	}
}

type Signature struct {
	Pattern      string `yaml:"pattern,omitempty"`
	ScanOffset   int    `yaml:"offset,omitempty"`
	Deref        bool   `yaml:"deref,omitempty"`
	ResultOffset int    `yaml:"resultOffset,omitempty"`
}

type ReadPlan struct {
	PointerSize      int        `yaml:"PointerSize,omitempty"`
	Name             string     `yaml:"Name"`
	ProcessName      string     `yaml:"ProcessName,omitempty"`
	ProcessSignature Signature  `yaml:",inline"`
	ReadInterval     int64      `yaml:"ReadInterval,omitempty"`
	FPS              float64    `yaml:"FPS,omitempty"`
	HiROM            bool       `yaml:"HiROM"`
	Watches          []ReadSpec `yaml:"Watches"`
	Platform         string     `yaml:"Platform"`
}

// PollInterval returns the period between reads, keeping fractional frame
// times to nanosecond precision. Invalid timing settings return zero.
func (rp *ReadPlan) PollInterval() time.Duration {
	if rp.FPS != 0 {
		if rp.ReadInterval != 0 || !(rp.FPS > 0 && rp.FPS <= float64(time.Second)) {
			return 0
		}
		ns := math.Round(float64(time.Second) / rp.FPS)
		if ns >= float64(math.MaxInt64) {
			return 0
		}
		return time.Duration(ns)
	}
	if rp.ReadInterval <= 0 || rp.ReadInterval > math.MaxInt64/int64(time.Millisecond) {
		return 0
	}
	return time.Duration(rp.ReadInterval) * time.Millisecond
}

func NewReadPlan(reader io.Reader) (*ReadPlan, error) {
	rp := ReadPlan{}
	rawYaml, err := io.ReadAll(reader)
	if err != nil {
		log.Error("failed to read readplan input: %v", err)
		return nil, err
	}

	err = yaml.Unmarshal(rawYaml, &rp)
	if err != nil {
		log.Error("failed to parse readplan yaml: %v", err)
		return nil, err
	}

	if rp.FPS != 0 && rp.ReadInterval != 0 {
		return nil, fmt.Errorf("choose either FPS or ReadInterval, not both")
	}
	period := rp.PollInterval()
	if period == 0 {
		return nil, fmt.Errorf("set a positive FPS or ReadInterval (milliseconds) within timer range")
	}
	log.Info("loaded readplan: %s (%d watches, interval=%s)", rp.Name, len(rp.Watches), period)

	if rp.PointerSize != 0 && rp.PointerSize != 4 && rp.PointerSize != 8 {
		return nil, fmt.Errorf("PointerSize must be 4 or 8")
	}

	seen := make(map[string]ValueType)
	for i := range rp.Watches {
		w := &rp.Watches[i]
		if rp.ProcessName != "" {
			if w.Bank == "" {
				w.Bank = ProcessMemory
			}
			if w.Bank != ProcessMemory {
				return nil, fmt.Errorf("watch %q must use bank process", w.Name)
			}
			if w.Name == "" || seen[w.Name] != "" {
				return nil, fmt.Errorf("missing or duplicate process watch name %q", w.Name)
			}
			for name := range w.When {
				if seen[name] != String {
					return nil, fmt.Errorf("watch %q condition requires an earlier String watch %q", w.Name, name)
				}
			}
			if w.MonoList != nil || w.MonoTree != nil || len(w.ObjectNames) > 0 {
				if rp.PointerSize != 4 || w.Type != String || w.StringLength != 0 {
					return nil, fmt.Errorf("watch %q requires String and PointerSize 4 for Mono collections", w.Name)
				}
				if l := w.MonoList; l != nil {
					if w.MonoTree != nil || len(w.ObjectNames) > 0 || l.Stride < 4 || l.Stride > 4096 || l.Field < 0 || l.Field > l.Stride-4 {
						return nil, fmt.Errorf("invalid monoList for %q", w.Name)
					}
				} else if t := w.MonoTree; t == nil || t.Branch == "" || t.Leaf == "" || t.Object == "" || len(w.ObjectNames) == 0 {
					return nil, fmt.Errorf("incomplete monoTree for %q", w.Name)
				}
			}
			seen[w.Name] = w.Type
		}
		if rp.ProcessName == "" {
			switch w.Size() {
			case 1, 2, 4, 8:
			default:
				return nil, fmt.Errorf("invalid size or type for watch %q (%s)", w.Name, w.Type)
			}
			if w.SizeOverride < 0 || w.Address < 0 || w.Bank == ProcessMemory {
				return nil, fmt.Errorf("invalid emulator watch %q", w.Name)
			}
		}
		if rp.Watches[i].Bank == "" {
			log.Debug("defaulting bank for watch %s (platform=%s)",
				rp.Watches[i].Name,
				rp.Platform,
			)
			switch rp.Platform {
			case "SNES":
				rp.Watches[i].Bank = WRAM
			case "GB":
				rp.Watches[i].Bank = WRAM
			case "GBC":
				rp.Watches[i].Bank = WRAM
			case "PSX":
				rp.Watches[i].Bank = RAM
			case "NES":
				rp.Watches[i].Bank = RAM
			case "Genesis":
				rp.Watches[i].Bank = RAM
			case "GBA":
				rp.Watches[i].Bank = IWRAM
			case "3DS":
				rp.Watches[i].Bank = FCRAM
			case "DS":
				rp.Watches[i].Bank = PSRAM
			case "N64":
				rp.Watches[i].Bank = RDRAM
			}
		}
	}

	log.Debug("readplan summary: platform=%s hirom=%v watches=%d",
		rp.Platform,
		rp.HiROM,
		len(rp.Watches),
	)
	return &rp, nil
}
