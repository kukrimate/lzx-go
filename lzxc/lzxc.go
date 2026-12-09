// SPDX-License-Identifier: GPL-2.0-only

// Package lzxc implements an LZX compressor. Each chunk is encoded with an
// optimal parse, and blocks and block types are chosen by their size.
package lzxc

import (
	"encoding/binary"
	"math/bits"
	"slices"

	"github.com/kukrimate/lzx-go/internal/lzx"
)

const maxMatch = 257

// Compression effort
const (
	maxDepth       = 48 // tree nodes visited per search
	niceLength     = 48 // matches this long are taken without trying others
	maxBlockChunks = 32
)

// Uncompressed size of a full LZX chunk. Only the final chunk may be smaller.
const ChunkSize = lzx.ChunkSize

// E8 translation file size used by cabinet.dll
const DefaultE8FileSize = 12000000

func positionSlot(matchPos uint32) int {
	if matchPos < 4 {
		return int(matchPos)
	}
	if matchPos >= 1<<19 {
		return 34 + int(matchPos>>17)
	}
	n := bits.Len32(matchPos) - 1
	return 2*n + int(matchPos>>(n-1)&1)
}

// Repeated offsets after a match with encoded position matchPos
func nextRepOff(r [3]uint32, matchPos uint32) [3]uint32 {
	switch {
	case matchPos >= 3:
		return [3]uint32{matchPos - 2, r[0], r[1]}
	case matchPos > 0:
		r[0], r[matchPos] = r[matchPos], r[0]
	}
	return r
}

// Translate the operands of E8 (call) instructions in a chunk starting at
// pos to absolute addresses. Instructions starting in the last 10 bytes of
// the chunk are not translated.
func translateE8(in []byte, pos, fileSize uint32) {
	for i := 0; i < len(in)-10; i++ {
		if in[i] != 0xe8 {
			continue
		}
		cur := int32(pos) + int32(i)
		offset := int32(binary.LittleEndian.Uint32(in[i+1:]))
		absolute := cur + offset
		if absolute >= 0 && uint32(absolute) < fileSize+uint32(cur) {
			if uint32(absolute) >= fileSize {
				absolute = offset - int32(fileSize)
			}
			binary.LittleEndian.PutUint32(in[i+1:], uint32(absolute))
		}
		i += 4
	}
}

// A literal, or a match with its encoded position
type item struct {
	pos   uint32
	v     uint8 // literal or match length - 2
	match bool
}

// Optimal parser state for a position: the cheapest known way to reach it
type node struct {
	cost     uint32 // in bits
	length   uint16 // 1 for a literal
	matchPos uint32 // encoded position of the match
	rep      [3]uint32
}

// Chunk is a compressed chunk along with its decompressed size.
type Chunk struct {
	Comp    []byte
	DecSize int
}

type Lzxc struct {
	windowSize       int
	numPositionSlots int
	e8FileSize       uint32
	instrPos         uint32
	numChunks        int
	finished         bool

	// Parser
	mf       matchFinder
	matches  []match
	nodes    []node
	rep      [3]uint32
	mainCost [lzx.MaxMainElements]uint32
	secCost  [lzx.NumSecondaryLengths]uint32
	tb       treeBuilder

	// The chunk just parsed
	chunkItems []item

	// The block being collected, made of whole chunks
	items      []item
	raw        []byte
	blockFreq  freqs
	blockTrees trees
	blockBits  int
	blockRep   [3]uint32 // repeated offsets at its end

	// Output
	mainPrevLen [lzx.MaxMainElements]uint8
	secPrevLen  [lzx.NumSecondaryLengths]uint8
	bw          bitWriter
	scratch     bitWriter
}

// NewCompressor creates a new LZX compressor.
//
// The window size must be a power of two between 32 KiB and 2 MiB.
// e8FileSize is the file size used for E8 translation (0 disables it), and
// cabinet.dll uses DefaultE8FileSize.
func NewCompressor(windowSize int, e8FileSize uint32) *Lzxc {
	if windowSize < 0x8000 || windowSize > 0x200000 || windowSize&(windowSize-1) != 0 {
		panic("invalid window size")
	}
	c := &Lzxc{windowSize: windowSize, e8FileSize: e8FileSize}
	c.numPositionSlots = lzx.NumPositionSlots(windowSize)
	c.mf = newMatchFinder(windowSize)
	c.nodes = make([]node, ChunkSize+1)
	c.Reset()
	return c
}

// Reset prepares the compressor for a new independent stream.
func (c *Lzxc) Reset() {
	*c = Lzxc{
		windowSize:       c.windowSize,
		numPositionSlots: c.numPositionSlots,
		e8FileSize:       c.e8FileSize,
		mf:               c.mf,
		matches:          c.matches[:0],
		nodes:            c.nodes,
		chunkItems:       c.chunkItems[:0],
		items:            c.items[:0],
		raw:              c.raw[:0],
		bw:               c.bw,
		scratch:          c.scratch,
	}
	c.mf.reset()
	c.rep = [3]uint32{1, 1, 1}

	// Initial costs
	for i := range c.mainCost {
		c.mainCost[i] = 8
		if i >= lzx.NumChars {
			c.mainCost[i] = 9
		}
	}
	for i := range c.secCost {
		c.secCost[i] = 6
	}

	// Stream header with the E8 translation file size
	c.bw.reset()
	c.bw.putBits(1, min(c.e8FileSize, 1))
	if c.e8FileSize != 0 {
		c.bw.putBits(16, c.e8FileSize>>16)
		c.bw.putBits(16, c.e8FileSize&0xffff)
	}
}

// Compress compresses data using DefaultE8FileSize.
func Compress(windowSize int, data []byte) []Chunk {
	c := NewCompressor(windowSize, DefaultE8FileSize)
	var chunks []Chunk
	for off := 0; off < len(data); off += ChunkSize {
		chunks = append(chunks, c.CompressChunk(data[off:min(off+ChunkSize, len(data))])...)
	}
	return append(chunks, c.Flush()...)
}

// CompressChunk compresses a chunk of input data and returns the compressed
// chunks completed so far. The length of dec must be exactly ChunkSize,
// except for the final chunk which may be smaller.
func (c *Lzxc) CompressChunk(dec []byte) []Chunk {
	if len(dec) > ChunkSize || c.finished {
		panic("decompressed chunk size is invalid")
	}
	c.finished = len(dec) < ChunkSize

	start := c.mf.add(dec)
	in := c.mf.buf[start : start+len(dec)]
	if c.e8FileSize != 0 && c.numChunks < lzx.E8ChunkThreshold {
		translateE8(in, c.instrPos, c.e8FileSize)
		c.instrPos += uint32(len(in))
	}
	c.numChunks++
	if len(in) == 0 {
		return nil
	}
	c.parse(start, len(in))

	var chunkFreq freqs
	var chunkTrees trees
	chunkFreq.add(c.chunkItems)
	chunkBits := c.buildTrees(&chunkFreq, &chunkTrees)

	// The chunk joins the current block unless it is full or smaller with
	// trees of its own, counting the bits to write them
	var chunks []Chunk
	if len(c.raw) == maxBlockChunks*ChunkSize {
		chunks = c.writeBlock()
	}
	if len(c.raw) == 0 {
		c.blockFreq, c.blockTrees, c.blockBits = chunkFreq, chunkTrees, chunkBits
	} else {
		mergedFreq := c.blockFreq
		mergedFreq.merge(&chunkFreq)
		var mergedTrees trees
		joined := c.buildTrees(&mergedFreq, &mergedTrees)
		separate := c.blockBits + chunkBits +
			c.treeBits(&chunkTrees, c.blockTrees.mainLen[:], c.blockTrees.secLen[:])
		if joined > separate {
			chunks = c.writeBlock()
			c.blockFreq, c.blockTrees, c.blockBits = chunkFreq, chunkTrees, chunkBits
		} else {
			c.blockFreq, c.blockTrees, c.blockBits = mergedFreq, mergedTrees, joined
		}
	}
	c.items = append(c.items, c.chunkItems...)
	c.raw = append(c.raw, in...)
	c.blockRep = c.rep

	// The next chunk is parsed with the code lengths of the block so far as
	// its costs. Unused symbols get a guess so that they can still be chosen.
	for i, l := range c.blockTrees.mainLen {
		if l == 0 {
			l = 11
			if i >= lzx.NumChars {
				l = 12
			}
		}
		c.mainCost[i] = uint32(l)
	}
	for i, l := range c.blockTrees.secLen {
		if l == 0 {
			l = 8
		}
		c.secCost[i] = uint32(l)
	}
	return chunks
}

// Flush compresses all buffered data and returns the remaining compressed chunks.
func (c *Lzxc) Flush() []Chunk {
	if len(c.raw) == 0 {
		return nil
	}
	return c.writeBlock()
}

// Find the cheapest encoding of the n bytes at buf[start:] with the current
// costs into chunkItems
func (c *Lzxc) parse(start, n int) {
	buf := c.mf.buf
	nodes := c.nodes[:n+1]
	for i := range nodes {
		nodes[i].cost = ^uint32(0)
	}
	nodes[0] = node{rep: c.rep}
	// Repeated offsets may not reach before the first byte of input
	first := c.windowSize - c.mf.base
	// Offer the matches of lengths lo to hi at position i with encoded
	// position matchPos. Of the lengths beyond niceLength only the longest
	// is tried.
	relax := func(i, lo, hi int, matchPos uint32) {
		slot := positionSlot(matchPos)
		base := nodes[i].cost + uint32(lzx.ExtraBits(slot))
		sym := lzx.NumChars + slot<<3
		for l := lo; l <= hi; l++ {
			if l > niceLength {
				l = hi
			}
			cost := base + c.mainCost[sym+min(l-2, lzx.NumPrimaryLengths)]
			if l-2 >= lzx.NumPrimaryLengths {
				cost += c.secCost[l-2-lzx.NumPrimaryLengths]
			}
			if nd := &nodes[i+l]; cost < nd.cost {
				nd.cost, nd.length, nd.matchPos = cost, uint16(l), matchPos
			}
		}
	}
	for i := 0; i <= n; i++ {
		nd := &nodes[i]
		if i > 0 {
			nd.rep = nodes[i-int(nd.length)].rep
			if nd.length > 1 {
				nd.rep = nextRepOff(nd.rep, nd.matchPos)
			}
		}
		if i == n {
			break
		}

		if cost := nd.cost + c.mainCost[buf[start+i]]; cost < nodes[i+1].cost {
			nodes[i+1].cost, nodes[i+1].length = cost, 1
		}
		limit, longest := min(maxMatch, n-i), 0
		for r, off := range nd.rep {
			// The first of equal offsets is the cheapest
			if r > 0 && off == nd.rep[0] || r == 2 && off == nd.rep[1] {
				continue
			}
			if start+i-int(off) >= first {
				l := commonPrefix(buf, start+i-int(off), start+i, limit)
				relax(i, lzx.MinMatch, l, uint32(r))
				longest = max(longest, l)
			}
		}
		lo := lzx.MinMatch
		c.matches = c.mf.find(c.mf.base+start+i, c.matches[:0])
		for _, m := range c.matches {
			hi := min(int(m.length), limit)
			relax(i, lo, hi, m.offset+2)
			longest = max(longest, hi)
			lo = hi + 1
		}
		// Skip positions inside a long match
		if longest >= niceLength {
			i += longest - 1
		}
	}

	out := c.chunkItems[:0]
	for i := n; i > 0; {
		nd := &nodes[i]
		i -= int(nd.length)
		if nd.length == 1 {
			out = append(out, item{v: buf[start+i]})
		} else {
			out = append(out, item{pos: nd.matchPos, v: uint8(nd.length - 2), match: true})
		}
	}
	slices.Reverse(out)
	c.chunkItems, c.rep = out, nodes[n].rep
}

// Write the block collected so far, with the type that makes it smallest
func (c *Lzxc) writeBlock() []Chunk {
	t, f := &c.blockTrees, &c.blockFreq
	size := len(c.raw)
	bits := c.blockBits
	for slot := range c.numPositionSlots {
		for j := range 8 {
			bits += int(f.main[lzx.NumChars+slot<<3+j]) * lzx.ExtraBits(slot)
		}
	}

	// An aligned offset block codes the low 3 bits of long offsets with
	// another tree
	blockType := lzx.BlockTypeVerbatim
	var alignedLen [8]uint8
	c.tb.build(f.aligned[:], alignedLen[:], 7)
	saving := -8 * 3
	for k, n := range f.aligned {
		saving += int(n) * (3 - int(alignedLen[k]))
	}
	if saving > 0 {
		blockType = lzx.BlockTypeAligned
		bits -= saving
	}
	bits += c.treeBits(t, c.mainPrevLen[:], c.secPrevLen[:])
	if 16+12*8+8*size <= bits {
		blockType = lzx.BlockTypeUncompressed
	}

	bw := &c.bw
	var chunks []Chunk
	chunkSize := 0
	// Count n input bytes towards the chunk being written, ending it once
	// full
	addInput := func(n int) {
		if chunkSize += n; chunkSize == ChunkSize {
			chunks = append(chunks, Chunk{bw.take(), ChunkSize})
			chunkSize = 0
		}
	}
	bw.putBits(3, uint32(blockType))
	bw.putBits(8, uint32(size>>16)&0xff)
	bw.putBits(8, uint32(size>>8)&0xff)
	bw.putBits(8, uint32(size)&0xff)

	switch blockType {
	case lzx.BlockTypeAligned, lzx.BlockTypeVerbatim:
		var alignedCode [8]uint16
		if blockType == lzx.BlockTypeAligned {
			makeCodes(alignedLen[:], alignedCode[:])
			for _, l := range alignedLen {
				bw.putBits(3, uint32(l))
			}
		}
		c.writeTrees(bw, t, c.mainPrevLen[:], c.secPrevLen[:])
		c.mainPrevLen, c.secPrevLen = t.mainLen, t.secLen
		var mainCode [lzx.MaxMainElements]uint16
		var secCode [lzx.NumSecondaryLengths]uint16
		makeCodes(t.mainLen[:], mainCode[:])
		makeCodes(t.secLen[:], secCode[:])

		aligned := blockType == lzx.BlockTypeAligned
		for _, it := range c.items {
			if !it.match {
				bw.putBits(int(t.mainLen[it.v]), uint32(mainCode[it.v]))
				addInput(1)
				continue
			}
			slot := positionSlot(it.pos)
			sym := lzx.NumChars + slot<<3 + int(min(it.v, lzx.NumPrimaryLengths))
			bw.putBits(int(t.mainLen[sym]), uint32(mainCode[sym]))
			if it.v >= lzx.NumPrimaryLengths {
				sec := it.v - lzx.NumPrimaryLengths
				bw.putBits(int(t.secLen[sec]), uint32(secCode[sec]))
			}
			eb := lzx.ExtraBits(slot)
			if aligned && eb >= 3 {
				bw.putBits(eb-3, (it.pos>>3)&(1<<(eb-3)-1))
				bw.putBits(int(alignedLen[it.pos&7]), uint32(alignedCode[it.pos&7]))
			} else {
				bw.putBits(eb, it.pos&(1<<eb-1))
			}
			addInput(int(it.v) + lzx.MinMatch)
		}
	case lzx.BlockTypeUncompressed:
		// Only the last block can have an odd size, so no pad byte follows
		bw.pad()
		for _, r := range c.blockRep {
			bw.putBytes(byte(r), byte(r>>8), byte(r>>16), byte(r>>24))
		}
		for raw := c.raw; len(raw) > 0; {
			s := min(len(raw), ChunkSize)
			bw.putBytes(raw[:s]...)
			raw = raw[s:]
			addInput(s)
		}
	}
	if chunkSize > 0 {
		chunks = append(chunks, Chunk{bw.take(), chunkSize})
	}

	c.items, c.raw = c.items[:0], c.raw[:0]
	c.blockFreq = freqs{}
	return chunks
}
