// SPDX-License-Identifier: GPL-2.0-only
package lzxc

import (
	"encoding/binary"
	"math/bits"

	"github.com/kukrimate/lzx-go/internal/lzx"
)

// Match finder over the input. Previous positions are kept in a binary search
// tree for each leading byte pair, ordered by the strings at them and with
// newer positions closer to the root. A position is only inserted once
// maxMatch bytes follow it, so that every comparison sees its final data.
// Positions are absolute, the first byte of input is at windowSize.
type matchFinder struct {
	windowSize int
	buf        []byte
	base       int // position of buf[0]
	end        int // position after the last byte
	inserted   int // positions before this are in the trees
	scratch    []match
	root       []uint32
	nodes      []uint32 // greater and lesser child, indexed by position modulo half its length
}

// A match of every length up to length at offset
type match struct {
	length uint16
	offset uint32
}

func newMatchFinder(windowSize int) matchFinder {
	return matchFinder{
		windowSize: windowSize,
		buf:        make([]byte, 2*windowSize+ChunkSize+16),
		root:       make([]uint32, 1<<16),
		nodes:      make([]uint32, 2*windowSize),
	}
}

func (mf *matchFinder) reset() {
	clear(mf.root)
	mf.base = mf.windowSize
	mf.end = mf.windowSize
	mf.inserted = mf.windowSize
}

// Append data, returning its index in buf. Only the last windowSize bytes
// before it are kept.
func (mf *matchFinder) add(data []byte) int {
	if mf.end-mf.base+len(data)+16 > len(mf.buf) {
		cut := mf.end - mf.base - (mf.windowSize + 1024)
		copy(mf.buf, mf.buf[cut:mf.end-mf.base])
		mf.base += cut
	}
	i := mf.end - mf.base
	copy(mf.buf[i:], data)
	mf.end += len(data)
	return i
}

// Find the matches at pos, inserting it and the positions before it into
// their trees where possible. Comparing only niceLength bytes during skipped
// inserts changes the trees the same way as a full search.
func (mf *matchFinder) find(pos int, out []match) []match {
	for ; mf.inserted < pos && mf.inserted+maxMatch <= mf.end; mf.inserted++ {
		mf.scratch = mf.walk(mf.inserted, true, niceLength, mf.scratch[:0])
	}
	if mf.inserted == pos && pos+maxMatch <= mf.end {
		mf.inserted++
		return mf.walk(pos, true, maxMatch, out)
	}
	return mf.walk(pos, false, min(maxMatch, mf.end-pos), out)
}

// Walk the tree of pos, appending the closest match each time the match
// length grows, up to limit. When inserting, pos becomes the root and the
// tree is split around it. The walk stops at maxDepth nodes or once a match
// reaches niceLength, which then replaces that node.
func (mf *matchFinder) walk(pos int, insert bool, limit int, out []match) []match {
	if limit < lzx.MinMatch {
		return out
	}
	buf, s := mf.buf, mf.base
	nodes, mask := mf.nodes, mf.windowSize-1
	bp := pos - s
	tree := int(buf[bp]) | int(buf[bp+1])<<8
	p := int(mf.root[tree])
	if insert {
		mf.root[tree] = uint32(pos)
	}
	end := pos - (mf.windowSize - 3) - 1
	if p > end {
		out = append(out, match{lzx.MinMatch, uint32(pos - p)})
	}
	if limit == lzx.MinMatch {
		return out
	}

	// Longest common prefix with a greater and a lesser string so far. All
	// strings left in the subtree share the first clen = min(lens) bytes
	// with the new one, and the longest match is max(lens).
	clen, lens := 2, [2]int{2, 2}
	// Links to fill in with the next lesser and greater string, starting
	// with the children of the new node
	less, greater := 2*(pos&mask)+1, 2*(pos&mask)
	for depth := 0; p > end && depth < maxDepth; depth++ {
		pp := p - s
		x, y := buf[pp+clen], buf[bp+clen]
		// Only a string sharing more than clen bytes can change the lengths
		if x == y {
			same := clen + 1 + commonPrefix(buf, pp+clen+1, bp+clen+1, limit-clen-1)
			if same > max(lens[0], lens[1]) {
				out = append(out, match{uint16(same), uint32(pos - p)})
				if same >= niceLength || same >= limit {
					if insert {
						nodes[greater] = nodes[2*(p&mask)]
						nodes[less] = nodes[2*(p&mask)+1]
					}
					return out
				}
			}
			x, y = buf[pp+same], buf[bp+same]
			if x < y {
				lens[1] = max(lens[1], same)
			} else {
				lens[0] = max(lens[0], same)
			}
			clen = min(lens[0], lens[1])
		}
		if x < y {
			if insert {
				nodes[less] = uint32(p)
			}
			less = 2 * (p & mask)
			p = int(nodes[less])
		} else {
			if insert {
				nodes[greater] = uint32(p)
			}
			greater = 2*(p&mask) + 1
			p = int(nodes[greater])
		}
	}
	if insert {
		nodes[less] = 0
		nodes[greater] = 0
	}
	return out
}

func commonPrefix(buf []byte, a, b, limit int) int {
	if limit <= 0 || buf[a] != buf[b] {
		return 0
	}
	n := 0
	for n < limit {
		x := binary.LittleEndian.Uint64(buf[a+n:]) ^ binary.LittleEndian.Uint64(buf[b+n:])
		if x != 0 {
			return min(n+bits.TrailingZeros64(x)>>3, limit)
		}
		n += 8
	}
	return limit
}
