package emulator

import (
	"cmp"
	"fmt"
	"slices"
)

const (
	MaxGap      = 16
	MaxReadSize = 4096
)

type tempWatch struct {
	Spec ReadSpec
	Addr int
	Size int
}

func CompileReadPlan(
	plan *ReadPlan,
	resolve func(*ReadPlan, ReadSpec) int,
	mapper AddressMapper,
) *CompiledReadPlan {
	tmp := make([]tempWatch, 0, len(plan.Watches))
	out := &CompiledReadPlan{}

	for _, spec := range plan.Watches {
		if spec.Bank == ProcessMemory {
			out.PointerWatches =
				append(out.PointerWatches, spec)
			continue
		}
		addr := resolve(plan, spec)

		if mapper != nil {
			addr = mapper(plan, spec, addr)
		}

		size := spec.Size()

		tmp = append(tmp, tempWatch{
			Spec: spec,
			Addr: addr,
			Size: size,
		})
	}

	slices.SortFunc(tmp, func(a, b tempWatch) int {
		if a.Spec.Bank != b.Spec.Bank {
			return cmp.Compare(a.Spec.Bank, b.Spec.Bank)
		}
		return cmp.Compare(a.Addr, b.Addr)
	})

	for _, w := range tmp {
		if len(out.Regions) == 0 {
			out.Regions = append(out.Regions, MergedRegion{
				Bank:  w.Spec.Bank,
				Start: w.Addr,
				Size:  w.Size,
			})
		}

		cur := &out.Regions[len(out.Regions)-1]

		curEnd := cur.Start + cur.Size
		wEnd := w.Addr + w.Size

		canMerge :=
			cur.Bank == w.Spec.Bank &&
				w.Addr <= curEnd+MaxGap &&
				(wEnd-cur.Start) <= MaxReadSize

		if !canMerge {
			out.Regions = append(out.Regions, MergedRegion{
				Bank:  w.Spec.Bank,
				Start: w.Addr,
				Size:  w.Size,
			})

			cur = &out.Regions[len(out.Regions)-1]
		} else if wEnd > curEnd {
			cur.Size = wEnd - cur.Start
		}

		cur.Watches = append(cur.Watches, ResolvedWatch{
			Spec:   w.Spec,
			Addr:   w.Addr,
			Size:   w.Size,
			Offset: w.Addr - cur.Start,
		})
	}

	// A batched reader can fill the entire buffer in one go. Other readers
	// write directly into the corresponding region slices.
	total := 0
	for _, region := range out.Regions {
		total += region.Size
	}
	out.Buffer = make([]byte, total)
	out.watchCount = len(tmp)
	buf := out.Buffer
	for i := range out.Regions {
		r := &out.Regions[i]
		r.Buffer, buf = buf[:r.Size:r.Size], buf[r.Size:]
	}

	return out
}

// DecodeValues returns an independent snapshot after all regions have been read.
func (p *CompiledReadPlan) DecodeValues() ([]Value, error) {
	values := make([]Value, 0, p.watchCount)
	for _, r := range p.Regions {
		for i := range r.Watches {
			w := &r.Watches[i]
			v, ok := decodeValue(w.Spec, r.Buffer[w.Offset:w.Offset+w.Size])
			if !ok {
				return nil, fmt.Errorf("unsupported watch %q (%s, %d bytes)", w.Spec.Name, w.Spec.Type, w.Size)
			}
			values = append(values, v)
		}
	}
	return values, nil
}
