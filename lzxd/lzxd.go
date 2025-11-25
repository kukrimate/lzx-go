// SPDX-License-Identifier: GPL-2.0-only
package lzxd

import (
	"bytes"
)

const (
	blockTypeVerbatim     = 1
	blockTypeAligned      = 2
	blockTypeUncompressed = 3
)

const maxPositionSlots = 51

var extraBits = [maxPositionSlots]int{
	0, 0, 0, 0, 1, 1, 2, 2,
	3, 3, 4, 4, 5, 5, 6, 6,
	7, 7, 8, 8, 9, 9, 10, 10,
	11, 11, 12, 12, 13, 13, 14, 14,
	15, 15, 16, 16, 17, 17, 17, 17,
	17, 17, 17, 17, 17, 17, 17, 17,
	17, 17, 17,
}

var basePosition = [maxPositionSlots]int{
	0, 1, 2, 3, 4, 6, 8, 12,
	16, 24, 32, 48, 64, 96, 128, 192,
	256, 384, 512, 768, 1024, 1536, 2048, 3072,
	4096, 6144, 8192, 12288, 16384, 24576, 32768, 49152,
	65536, 98304, 131072, 196608, 262144, 393216, 524288, 655360,
	786432, 917504, 1048576, 1179648, 1310720, 1441792, 1572864, 1703936,
	1835008, 1966080, 2097152,
}

// LZX decompressor
type Lzxd struct {
	// Compression window
	windowSize int
	windowPos  int
	window     []byte

	// Number of position slots needed for this window size
	numPositionSlots int

	// Repeated offsets (R0, R1, R2 values)
	repOff [3]int

	// Did we have the first DecompressChunk() call? (to track if we need to read intelFileSize)
	hadFirstDecCall bool
	// File size for E8 translation (0 means intel translation disabled)
	intelFileSize int
	// File offset for E8 translation
	intelOffset int

	// Current LZX block
	blockType         int
	blockSize         int
	blockRemSize      int
	blockCanContainE8 bool

	// Huffman bit lengths
	alignedLens [8]uint8
	preLens     [20]uint8
	mainLens    [256 + maxPositionSlots*8]uint8
	secLens     [249]uint8

	// Huffman decode tables
	alignedTable [1 << 16]uint8
	preTable     [1 << 16]uint8
	mainTable    [1 << 16]uint16
	secTable     [1 << 16]uint16
}

// NewDecompressor creates a new LZX decompressor with the given window size.
func NewDecompressor(windowSize int) (d Lzxd) {
	if windowSize < 0x8000 || windowSize > 0x200000 || windowSize&(windowSize-1) != 0 {
		panic("invalid window size")
	}
	d.windowSize = windowSize
	d.windowPos = 0
	d.window = make([]byte, windowSize)
	for pos := 0; pos < d.windowSize; pos += 1 << extraBits[d.numPositionSlots] {
		d.numPositionSlots++
	}
	for i := range d.repOff {
		d.repOff[i] = 1
	}
	return
}

// Maximum size of a single decompressed LZX chunk.
const ChunkSize = 0x8000

// DecompressChunk decompresses a single chunk of LZX compressed data into the provided buffer.
// The length of dec must be exactly ChunkSize, except for the final chunk which may be smaller.
func (d *Lzxd) DecompressChunk(comp []byte, dec []byte) error {
	if len(dec) > ChunkSize {
		panic("decompressed chunk size is invalid")
	}

	br := newBitReader(comp)
	decOffset := 0

	// Read file size on first call if need to do E8 translation
	if !d.hadFirstDecCall {
		d.hadFirstDecCall = true
		if br.getBits(1) > 0 {
			tmp := br.getBits(16)
			d.intelFileSize = tmp<<16 | br.getBits(16)
		}
	}

	for br.compOffset < len(comp) || decOffset < len(dec) {
		// End of the current block?
		if d.blockRemSize == 0 {
			// If the previous block was an odd length uncompressed block,
			// we need to align the input
			if d.blockType == blockTypeUncompressed && d.blockSize%2 > 0 {
				if br.compOffset >= len(comp) {
					panic("input overrun")
				}
				br.compOffset++
			}

			// Can we read a new block header now?
			if br.compOffset < len(comp) {
				d.readBlockHeader(&br)
			}
		}

		// Decompress bytes from the current block
		decOffset += d.readDecompressedBytes(&br, dec[decOffset:])
	}

	if br.compOffset < len(comp) {
		panic("didnt consume all of a chunk")
	}
	if br.bitBuf != 0 {
		panic("more than padding bits left over")
	}
	if decOffset < len(dec) {
		panic("didnt write the exact amount of bytes")
	}

	if d.intelFileSize > 0 {
		d.postProcessIntel(dec)
	}

	// Finishing a chunk can wrap the window position
	d.windowPos &= d.windowSize - 1

	return nil
}

// Read a block header
func (d *Lzxd) readBlockHeader(br *bitReader) {
	// Read type and size
	d.blockType = br.getBits(3)
	blockSizeHigh := br.getBits(16)
	d.blockSize = blockSizeHigh<<8 | br.getBits(8)
	d.blockRemSize = d.blockSize

	// fmt.Printf("Block type %d block size %d\n", d.blockType, d.blockSize)

	// Read trees
	switch d.blockType {
	case blockTypeAligned:
		// Read aligned offset tree
		for i := range d.alignedLens[:] {
			d.alignedLens[i] = uint8(br.getBits(3))
		}
		// Make aligned offset decode table
		makeTable(d.alignedLens[:], d.alignedTable[:])
		// Read main and lengths trees the same way as verbatim block
		fallthrough
	case blockTypeVerbatim:
		// Read main tree
		d.readBitLengths(br, d.mainLens[:256])
		d.readBitLengths(br, d.mainLens[256:256+d.numPositionSlots*8])
		// Make main decode table
		makeTable(d.mainLens[:256+d.numPositionSlots*8], d.mainTable[:])

		// Read lengths tree
		d.readBitLengths(br, d.secLens[:])
		// Make lengths decode table
		makeTable(d.secLens[:], d.secTable[:])

		// Main tree tells us if block can contain any E8 bytes
		d.blockCanContainE8 = d.mainLens[0xe8] != 0
	case blockTypeUncompressed:
		// There is 1-16 bits padding to align on a word boundary
		if br.bitAvail == 0 {
			br.peekBits(16)
		}
		br.bitAvail = 0
		br.bitBuf = 0

		// Then we have a new set of R0,R1,R2 values
		var tmp [12]byte
		for i := range tmp {
			tmp[i] = br.comp[br.compOffset]
			br.compOffset++
		}
		d.repOff[0] = int(tmp[0]) | int(tmp[1])<<8 | int(tmp[2])<<16 | int(tmp[3])<<24
		d.repOff[1] = int(tmp[4]) | int(tmp[5])<<8 | int(tmp[6])<<16 | int(tmp[7])<<24
		d.repOff[2] = int(tmp[8]) | int(tmp[9])<<8 | int(tmp[10])<<16 | int(tmp[11])<<24

		// Uncompressed blocks can always contain E8 bytes
		d.blockCanContainE8 = true
	default:
		panic("invalid block type")
	}
}

// Read decompressed bytes from the current block into dec, returning the number of bytes written.
func (d *Lzxd) readDecompressedBytes(br *bitReader, dec []byte) (runLength int) {
	// How many bytes can we decompress in this call?
	// This cannot possibly wrap the window because the window size is a multiple of the chunk size
	runLength = min(len(dec), d.blockRemSize)

	// Where the run will be written in the window
	runStart := d.windowPos
	runEnd := runStart + runLength

	switch d.blockType {
	case blockTypeVerbatim, blockTypeAligned:
		for d.windowPos < runEnd {
			sym := huffRead(br, d.mainLens[:256+d.numPositionSlots*8], d.mainTable[:])
			if sym < 256 { // Literal
				// Write to window
				d.window[d.windowPos] = byte(sym)
				d.windowPos++
			} else { // Match
				sym -= 256

				// Figure out match length
				matchLength := sym & 7
				if matchLength == 7 { // Need length footer
					matchLength += huffRead(br, d.secLens[:], d.secTable[:])
				}
				matchLength += 2

				// Figure out match offset
				slot := sym >> 3
				var matchOffset int
				if slot < 3 {
					matchOffset = d.repOff[slot]
					d.repOff[slot] = d.repOff[0]
					d.repOff[0] = matchOffset
				} else {
					extraBits := extraBits[slot]
					var verbatimBits, alignedBits int
					if d.blockType == blockTypeVerbatim || extraBits < 3 {
						verbatimBits = br.getBits(extraBits)
					} else {
						verbatimBits = br.getBits(extraBits-3) * 8
						alignedBits = huffRead(br, d.alignedLens[:], d.alignedTable[:])
					}
					matchOffset = basePosition[slot] - 2 + verbatimBits + alignedBits
					d.repOff[2] = d.repOff[1]
					d.repOff[1] = d.repOff[0]
					d.repOff[0] = matchOffset
				}

				if matchOffset > d.windowPos {
					if wrappedPos := matchOffset - d.windowPos; wrappedPos < matchLength {
						// First part of source region is wrapped
						d.copyMatchInterval(d.windowPos, d.windowSize-wrappedPos, wrappedPos)
						// Second part is the start of the window
						d.copyMatchInterval(d.windowPos+wrappedPos, 0, matchLength-wrappedPos)
					} else {
						// The entire source region is wrapped
						d.copyMatchInterval(d.windowPos, d.windowSize-wrappedPos, matchLength)
					}
				} else {
					// Source region is not wrapped
					d.copyMatchInterval(d.windowPos, d.windowPos-matchOffset, matchLength)
				}

				d.windowPos += matchLength
			}
		}
	case blockTypeUncompressed:
		// Write to window
		copy(d.window[d.windowPos:d.windowPos+runLength], br.comp[br.compOffset:])
		d.windowPos += runLength
		br.compOffset += runLength
	default:
		panic("invalid block type")
	}

	// Copy to output
	copy(dec, d.window[runStart:runEnd])

	// We have decreased the remaining size of the current block by runLength
	d.blockRemSize -= runLength

	return
}

// Copy a match interval from src to dest of length l, handling overlap correctly
func (d *Lzxd) copyMatchInterval(dest int, src int, l int) {
	if src > dest+l || dest > src+l {
		// No overlap, can use copy
		copy(d.window[dest:dest+l], d.window[src:src+l])
	} else {
		// Overlap, need to copy byte-by-byte
		for ; l > 0; l-- {
			d.window[dest] = d.window[src]
			dest++
			src++
		}
	}
}

// Post-process a decompressed chunk for Intel E8 translation
func (d *Lzxd) postProcessIntel(dec []byte) {
	if d.intelOffset < 0x40000000 && len(dec) > 10 {
		if d.blockCanContainE8 {
			for i := 0; i < len(dec)-10; {
				// Doing it this way because bytes.IndexByte is a built-in
				// and much faster than searching in Go code.
				distance := bytes.IndexByte(dec[i:len(dec)-10], 0xe8)
				if distance < 0 { // No more E8
					break
				}
				i += distance // Jump to E8

				abs := int(dec[i+1]) | int(dec[i+2])<<8 |
					int(dec[i+3])<<16 | int(dec[i+4])<<24
				if abs >= -(d.intelOffset+i) && abs < d.intelFileSize {
					var rel int
					if abs >= 0 {
						rel = abs - (d.intelOffset + i)
					} else {
						rel = abs + d.intelFileSize
					}
					dec[i+1] = byte(rel)
					dec[i+2] = byte(rel >> 8)
					dec[i+3] = byte(rel >> 16)
					dec[i+4] = byte(rel >> 24)
				}
				i += 5
			}
		}
		d.intelOffset += len(dec)
	}
}
