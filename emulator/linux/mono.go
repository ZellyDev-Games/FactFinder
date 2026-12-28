package linuxmem

import (
	"FactFinder/emulator"
	"encoding/binary"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Wine Mono x86 has a two-word object header. List<T> stores _items at
// +8 and _size at +16 (after _syncRoot). Arrays store length at +12.
func (p *process) monoArray(addr uint64, count, stride, limit int) ([]byte, error) {
	if addr == 0 {
		return nil, nil
	}
	length, err := p.readPtr(addr + 12)
	if err != nil {
		return nil, err
	}
	if count < 0 {
		count = int(length)
	}
	if count > limit || uint64(count) > length || stride < 4 || stride > 4096 {
		return nil, fmt.Errorf("invalid Mono array length %d, count %d, stride %d", length, count, stride)
	}
	buf := make([]byte, count*stride)
	_, err = p.mem.ReadAt(buf, int64(addr+16))
	return buf, err
}

func (p *process) monoItems(addr uint64, stride, limit int) ([]byte, error) {
	if addr == 0 {
		return nil, nil
	}
	items, err := p.readPtr(addr + 8)
	if err != nil {
		return nil, err
	}
	size, err := p.readPtr(addr + 16)
	if err != nil {
		return nil, err
	}
	return p.monoArray(items, int(size), stride, limit)
}

func ptr32(b []byte) uint64 { return uint64(binary.LittleEndian.Uint32(b)) }

func (p *process) readMonoList(addr uint64, l emulator.MonoList) (string, error) {
	items, err := p.monoItems(addr, int(l.Stride), 256)
	if err != nil {
		return "", err
	}
	var names []string
	for i := 0; i < len(items); i += int(l.Stride) {
		ptr := ptr32(items[i+int(l.Field):])
		if ptr == 0 {
			continue
		}
		s, err := p.readString(ptr, 0)
		if err != nil {
			return "", err
		}
		names = append(names, s)
	}
	return strings.Join(names, ", "), nil
}

type treeObject struct {
	addr, id, vtable uint64
}

type treeIndex struct {
	root    uint64
	layout  emulator.MonoTree
	expires time.Time
	objects map[string][]treeObject
}

// Rebuild on level changes and periodically for newly spawned or moved objects.
// Only the selected objects' states need reading at the polling frequency.
func (p *process) readMonoTree(root uint64, t emulator.MonoTree, names []string) (string, error) {
	index := &p.tree
	if index.root != root || index.layout != t || time.Now().After(index.expires) {
		next := treeIndex{root: root, layout: t, objects: make(map[string][]treeObject)}
		if err := p.indexTree(&next); err != nil {
			return "", err
		}
		next.expires = time.Now().Add(time.Second)
		*index = next
	}
	var states []string
	for _, name := range names {
		for _, obj := range index.objects[name] {
			vt, err := p.readPtr(obj.addr)
			if err != nil {
				return "", err
			}
			id, err := p.readPtr(obj.addr + uint64(t.ID))
			if err != nil {
				return "", err
			}
			if vt != obj.vtable || id != obj.id {
				// A managed collection moved or recycled this object.
				index.expires = time.Time{}
				continue
			}
			ptr, err := p.readPtr(obj.addr + uint64(t.State))
			if err != nil {
				return "", err
			}
			if ptr == 0 {
				continue
			}
			state, err := p.readString(ptr, 0)
			if err != nil {
				return "", err
			}
			states = append(states, strconv.FormatUint(id, 10)+"="+state)
		}
	}
	slices.Sort(states)
	return strings.Join(states, ", "), nil
}

func (p *process) indexTree(idx *treeIndex) error {
	t := idx.layout
	classes := make(map[uint64]string)
	className := func(vt uint64) (string, error) {
		if s, ok := classes[vt]; ok {
			return s, nil
		}
		klass, err := p.readPtr(vt)
		if err != nil || klass == 0 {
			return "", err
		}
		ptr, err := p.readPtr(klass + uint64(t.ClassName))
		if err != nil || ptr == 0 {
			return "", err
		}
		s, err := p.readString(ptr, 96)
		classes[vt] = s
		return s, err
	}
	stack := []uint64{idx.root}
	seen := make(map[uint64]bool)
	remaining := 65536
	for len(stack) > 0 {
		node := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if node == 0 || seen[node] {
			continue
		}
		seen[node] = true
		if len(seen) > 65536 {
			return fmt.Errorf("mono tree node limit exceeded")
		}
		vt, err := p.readPtr(node)
		if err != nil {
			return err
		}
		if vt == 0 {
			continue
		}
		class, err := className(vt)
		if err != nil {
			return err
		}
		var children []byte
		switch class {
		case t.Branch:
			ptr, err := p.readPtr(node + uint64(t.Children))
			if err != nil {
				return err
			}
			children, err = p.monoArray(ptr, -1, 4, min(64, remaining))
			if err != nil {
				return err
			}
		case t.Leaf:
			ptr, err := p.readPtr(node + uint64(t.Items))
			if err != nil {
				return err
			}
			children, err = p.monoItems(ptr, 4, remaining)
			if err != nil {
				return err
			}
		case t.Object:
			producer, err := p.readPtr(node + uint64(t.Producer))
			if err != nil {
				return err
			}
			if producer == 0 {
				continue
			}
			namePtr, err := p.readPtr(producer + uint64(t.Name))
			if err != nil {
				return err
			}
			if namePtr == 0 {
				continue
			}
			name, err := p.readString(namePtr, 0)
			if err != nil {
				return err
			}
			id, err := p.readPtr(node + uint64(t.ID))
			if err != nil {
				return err
			}
			idx.objects[name] = append(idx.objects[name], treeObject{node, id, vt})
		}
		remaining -= len(children) / 4
		for i := 0; i < len(children); i += 4 {
			stack = append(stack, ptr32(children[i:]))
		}
	}
	return nil
}
