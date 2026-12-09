// SPDX-License-Identifier: GPL-2.0-only
package lzxd

import (
	"bytes"
	"encoding/binary"
	"errors"

	"github.com/kukrimate/lzx-go/internal/lzx"
)

var basePosition = [lzx.MaxPositionSlots]int{
	0, 1, 2, 3, 4, 6, 8, 12,
	16, 24, 32, 48, 64, 96, 128, 192,
	256, 384, 512, 768, 1024, 1536, 2048, 3072,
	4096, 6144, 8192, 12288, 16384, 24576, 32768, 49152,
	65536, 98304, 131072, 196608, 262144, 393216, 524288, 655360,
	786432, 917504, 1048576, 1179648, 1310720, 1441792, 1572864, 1703936,
	1835008, 1966080, 2097152,
}

// ErrCorrupt is returned when the compressed data is invalid.
// The decompressor state is undefined afterwards.
var ErrCorrupt = errors.New("lzxd: corrupt input")

// Called on notable decoder events, used to check test coverage
var traceHook func(event string)

func trace(event string) {
	if traceHook != nil {
		traceHook(event)
	}
}

type Lzxd struct {
	windowSize int
	windowPos  int
	window     []byte

	numPositionSlots int
	repOff           [3]int

	// Did we have the first DecompressChunk() call? (to track if we need to read intelFileSize)
	hadFirstDecCall bool
	// File size for E8 translation (0 means intel translation disabled)
	intelFileSize uint32
	// Position of the current chunk for E8 translation
	intelPos uint32
	// Could any E8 bytes have been output yet?
	intelStarted bool
	// Number of chunks decompressed so far
	numChunks int

	blockType    int
	blockSize    int
	blockRemSize int

	alignedLens [8]uint8
	preLens     [20]uint8
	mainLens    [lzx.MaxMainElements]uint8
	secLens     [lzx.NumSecondaryLengths]uint8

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
	d.numPositionSlots = lzx.NumPositionSlots(windowSize)
	for i := range d.repOff {
		d.repOff[i] = 1
	}
	return
}

// Uncompressed size of a full LZX chunk. Only the final chunk may be smaller.
const ChunkSize = lzx.ChunkSize

// DecompressChunk decompresses a single chunk of LZX compressed data into the provided buffer.
// The length of dec must be exactly ChunkSize, except for the final chunk which may be smaller.
// A chunk running past the end of the window after a smaller one is reported as ErrCorrupt.
func (d *Lzxd) DecompressChunk(comp []byte, dec []byte) error {
	if len(dec) > ChunkSize {
		panic("decompressed chunk size is invalid")
	}
	if d.windowPos+len(dec) > d.windowSize {
		return ErrCorrupt
	}

	br := newBitReader(comp)
	decOffset := 0

	// Read file size on first call if need to do E8 translation
	if !d.hadFirstDecCall {
		d.hadFirstDecCall = true
		if br.getBits(1) > 0 {
			tmp := br.getBits(16)
			d.intelFileSize = uint32(tmp<<16 | br.getBits(16))
		}
	}

	for decOffset < len(dec) {
		// End of the current block?
		if d.blockRemSize == 0 {
			// If the previous block was an odd length uncompressed block,
			// we need to align the input
			if d.blockType == lzx.BlockTypeUncompressed && d.blockSize%2 > 0 {
				if br.compOffset == 0 {
					trace("pad at chunk start")
				}
				br.compOffset++
			}
			if err := d.readBlockHeader(&br); err != nil {
				return err
			}
			if decOffset > 0 {
				trace("block starts mid chunk")
			}
			continue
		}

		// Decompress bytes from the current block
		n, err := d.readDecompressedBytes(&br, dec[decOffset:])
		if err != nil {
			return err
		}
		decOffset += n
	}

	if br.overrun() {
		return ErrCorrupt
	}

	d.postProcessIntel(dec)
	d.numChunks++

	// Finishing a chunk can wrap the window position
	d.windowPos &= d.windowSize - 1

	return nil
}

func (d *Lzxd) readBlockHeader(br *bitReader) error {
	d.blockType = br.getBits(3)
	blockSizeHigh := br.getBits(16)
	d.blockSize = blockSizeHigh<<8 | br.getBits(8)
	d.blockRemSize = d.blockSize

	switch d.blockType {
	case lzx.BlockTypeAligned:
		for i := range d.alignedLens[:] {
			d.alignedLens[i] = uint8(br.getBits(3))
		}
		if !makeTable(d.alignedLens[:], d.alignedTable[:]) {
			return ErrCorrupt
		}
		fallthrough
	case lzx.BlockTypeVerbatim:
		if !d.readBitLengths(br, d.mainLens[:lzx.NumChars]) ||
			!d.readBitLengths(br, d.mainLens[lzx.NumChars:lzx.NumChars+d.numPositionSlots*8]) ||
			!makeTable(d.mainLens[:lzx.NumChars+d.numPositionSlots*8], d.mainTable[:]) {
			return ErrCorrupt
		}

		if !d.readBitLengths(br, d.secLens[:]) || !makeTable(d.secLens[:], d.secTable[:]) {
			return ErrCorrupt
		}
		if traceHook != nil && bytes.Count(d.secLens[:], []byte{0}) == len(d.secLens) {
			trace("empty length tree")
		}
		trace([]string{lzx.BlockTypeVerbatim: "verbatim block", lzx.BlockTypeAligned: "aligned block"}[d.blockType])

		// E8 bytes cannot appear in the output before the first E8 literal
		if d.mainLens[0xe8] != 0 {
			d.intelStarted = true
		}
	case lzx.BlockTypeUncompressed:
		// There is 1-16 bits padding to align on a word boundary
		if br.bitAvail == 0 {
			br.peekBits(16)
		}
		if br.overrun() || br.compOffset+12 > len(br.comp) {
			return ErrCorrupt
		}
		br.bitAvail = 0
		br.bitBuf = 0

		// Then we have a new set of R0,R1,R2 values
		for i := range d.repOff {
			d.repOff[i] = int(binary.LittleEndian.Uint32(br.comp[br.compOffset:]))
			br.compOffset += 4
		}

		d.intelStarted = true
		trace("uncompressed block")
		if d.blockSize%2 > 0 {
			trace("odd uncompressed block")
		}
	default:
		return ErrCorrupt
	}

	if br.overrun() {
		return ErrCorrupt
	}
	return nil
}

// Read decompressed bytes from the current block into dec, returning the number of bytes written.
func (d *Lzxd) readDecompressedBytes(br *bitReader, dec []byte) (runLength int, err error) {
	// How many bytes can we decompress in this call?
	// Chunks never wrap around the end of the window
	runLength = min(len(dec), d.blockRemSize)

	// Where the run will be written in the window
	runStart := d.windowPos
	runEnd := runStart + runLength

	switch d.blockType {
	case lzx.BlockTypeVerbatim, lzx.BlockTypeAligned:
		mainLens := d.mainLens[:lzx.NumChars+d.numPositionSlots*8]
		for d.windowPos < runEnd {
			sym := huffRead(br, mainLens, d.mainTable[:])
			if sym < lzx.NumChars { // Literal
				d.window[d.windowPos] = byte(sym)
				d.windowPos++
				continue
			}
			sym -= lzx.NumChars

			matchLength := sym & 7
			if matchLength == lzx.NumPrimaryLengths {
				matchLength += huffRead(br, d.secLens[:], d.secTable[:])
			}
			matchLength += lzx.MinMatch

			slot := sym >> 3
			var matchOffset int
			if slot < 3 {
				matchOffset = d.repOff[slot]
				d.repOff[slot] = d.repOff[0]
				d.repOff[0] = matchOffset
			} else {
				extraBits := lzx.ExtraBits(slot)
				var verbatimBits, alignedBits int
				if d.blockType == lzx.BlockTypeVerbatim || extraBits < 3 {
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

			// Matches never cross a chunk or block boundary
			if matchLength > runEnd-d.windowPos {
				return 0, ErrCorrupt
			}

			src := (d.windowPos - matchOffset) & (d.windowSize - 1)
			if wrapLength := d.windowSize - src; wrapLength < matchLength {
				// Source region wraps around the end of the window
				d.copyMatchInterval(d.windowPos, src, wrapLength)
				d.copyMatchInterval(d.windowPos+wrapLength, 0, matchLength-wrapLength)
			} else {
				d.copyMatchInterval(d.windowPos, src, matchLength)
			}
			d.windowPos += matchLength
		}
	case lzx.BlockTypeUncompressed:
		if br.compOffset+runLength > len(br.comp) {
			return 0, ErrCorrupt
		}
		copy(d.window[d.windowPos:runEnd], br.comp[br.compOffset:])
		d.windowPos += runLength
		br.compOffset += runLength
	}

	copy(dec, d.window[runStart:runEnd])
	d.blockRemSize -= runLength

	return
}

// Copy a match interval from src to dest of length l, handling overlap correctly
func (d *Lzxd) copyMatchInterval(dest int, src int, l int) {
	if src >= dest+l || dest >= src+l {
		copy(d.window[dest:dest+l], d.window[src:src+l])
	} else {
		w := d.window[:max(dest, src)+l]
		for i := range l {
			w[dest+i] = w[src+i]
		}
	}
}

func (d *Lzxd) postProcessIntel(dec []byte) {
	if d.intelFileSize == 0 || d.numChunks >= lzx.E8ChunkThreshold {
		return
	}
	pos := d.intelPos
	d.intelPos += uint32(len(dec))
	if !d.intelStarted || len(dec) <= 10 {
		return
	}
	for i := 0; i < len(dec)-10; {
		// Doing it this way because bytes.IndexByte is a built-in
		// and much faster than searching in Go code.
		distance := bytes.IndexByte(dec[i:len(dec)-10], 0xe8)
		if distance < 0 {
			break
		}
		i += distance

		abs := binary.LittleEndian.Uint32(dec[i+1:])
		cur := pos + uint32(i)
		if abs < d.intelFileSize {
			binary.LittleEndian.PutUint32(dec[i+1:], abs-cur)
			trace("e8 positive")
		} else if -abs <= cur {
			binary.LittleEndian.PutUint32(dec[i+1:], abs+d.intelFileSize)
			trace("e8 negative")
		}
		i += 5
	}
}
