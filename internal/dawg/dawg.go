package dawg

import (
	"encoding/binary"
	"io"
)

const (
	isLeafBit    uint32 = 1 << 31
	hasLeafBit   uint32 = 1 << 8
	extensionBit uint32 = 1 << 9
)

func hasLeaf(base uint32) bool { return base&hasLeafBit != 0 }
func unitValue(base uint32) uint32 { return base &^ isLeafBit }
func unitLabel(base uint32) uint32 { return base & (isLeafBit | 0xFF) }
func unitOffset(base uint32) uint32 {
	return (base >> 10) << ((base & extensionBit) >> 6)
}

// Dictionary is a read-only double-array trie, binary-compatible with the
// dawgdic C++ library / the Python `dawg` and `dawg_python` packages.
type Dictionary struct {
	units []uint32
}

// Read loads the dictionary body: a little-endian uint32 unit count,
// followed by that many little-endian uint32 units.
func (d *Dictionary) Read(r io.Reader) error {
	var count uint32
	if err := binary.Read(r, binary.LittleEndian, &count); err != nil {
		return err
	}
	d.units = make([]uint32, count)
	if err := binary.Read(r, binary.LittleEndian, d.units); err != nil {
		return err
	}
	return nil
}

func (d *Dictionary) HasValue(index uint32) bool {
	return hasLeaf(d.units[index])
}

func (d *Dictionary) Value(index uint32) uint32 {
	off := unitOffset(d.units[index])
	valueIndex := index ^ off
	return unitValue(d.units[valueIndex])
}

// FollowChar follows one transition labelled by a raw byte value (0-255).
func (d *Dictionary) FollowChar(label byte, index uint32) (uint32, bool) {
	off := unitOffset(d.units[index])
	next := index ^ off ^ uint32(label)
	if unitLabel(d.units[next]) != uint32(label) {
		return 0, false
	}
	return next, true
}

func (d *Dictionary) FollowBytes(s []byte, index uint32) (uint32, bool) {
	for _, ch := range s {
		idx, ok := d.FollowChar(ch, index)
		if !ok {
			return 0, false
		}
		index = idx
	}
	return index, true
}

const Root uint32 = 0

// Guide stores, for each trie index, the label of its first child and the
// label of its next sibling — used to enumerate all keys under a node.
type Guide struct {
	units []byte
}

func (g *Guide) Read(r io.Reader) error {
	var count uint32
	if err := binary.Read(r, binary.LittleEndian, &count); err != nil {
		return err
	}
	g.units = make([]byte, count*2)
	if count == 0 {
		return nil
	}
	if _, err := io.ReadFull(r, g.units); err != nil {
		return err
	}
	return nil
}

func (g *Guide) Size() int { return len(g.units) }

func (g *Guide) Child(index uint32) byte   { return g.units[index*2] }
func (g *Guide) Sibling(index uint32) byte { return g.units[index*2+1] }

// Completer enumerates every key reachable from a starting trie index, in
// the same order as dawg_python's wrapper.Completer.
type Completer struct {
	dict *Dictionary
	guide *Guide

	Key        []byte
	indexStack []uint32
	lastIndex  uint32
}

func NewCompleter(dict *Dictionary, guide *Guide) *Completer {
	return &Completer{dict: dict, guide: guide}
}

func (c *Completer) Start(index uint32, prefix []byte) {
	c.Key = append([]byte(nil), prefix...)
	if c.guide.Size() > 0 {
		c.indexStack = []uint32{index}
		c.lastIndex = Root
	} else {
		c.indexStack = nil
	}
}

func (c *Completer) follow(label byte, index uint32) (uint32, bool) {
	next, ok := c.dict.FollowChar(label, index)
	if !ok {
		return 0, false
	}
	c.Key = append(c.Key, label)
	c.indexStack = append(c.indexStack, next)
	return next, true
}

func (c *Completer) findTerminal(index uint32) bool {
	for !c.dict.HasValue(index) {
		label := c.guide.Child(index)
		next, ok := c.dict.FollowChar(label, index)
		if !ok {
			return false
		}
		c.Key = append(c.Key, label)
		c.indexStack = append(c.indexStack, next)
		index = next
	}
	c.lastIndex = index
	return true
}

func (c *Completer) Next() bool {
	if len(c.indexStack) == 0 {
		return false
	}
	index := c.indexStack[len(c.indexStack)-1]

	if c.lastIndex != Root {
		childLabel := c.guide.Child(index)
		if childLabel != 0 {
			next, ok := c.follow(childLabel, index)
			if !ok {
				return false
			}
			index = next
		} else {
			for {
				siblingLabel := c.guide.Sibling(index)
				if len(c.Key) > 0 {
					c.Key = c.Key[:len(c.Key)-1]
				}
				c.indexStack = c.indexStack[:len(c.indexStack)-1]
				if len(c.indexStack) == 0 {
					return false
				}
				index = c.indexStack[len(c.indexStack)-1]
				if siblingLabel != 0 {
					next, ok := c.follow(siblingLabel, index)
					if !ok {
						return false
					}
					index = next
					break
				}
			}
		}
	}

	return c.findTerminal(index)
}
