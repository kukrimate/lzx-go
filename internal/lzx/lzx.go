// SPDX-License-Identifier: GPL-2.0-only

// Package lzx holds the parts of the LZX format shared by the compressor and
// the decompressor.
package lzx

const (
	BlockTypeVerbatim     = 1
	BlockTypeAligned      = 2
	BlockTypeUncompressed = 3
)

const (
	MinMatch            = 2
	NumChars            = 256
	NumPrimaryLengths   = 7
	NumSecondaryLengths = 249
	MaxPositionSlots    = 51
	MaxMainElements     = NumChars + MaxPositionSlots*8
)

// Uncompressed size of a full LZX chunk; only the final chunk may be smaller
const ChunkSize = 0x8000

// E8 translation is only performed on this many chunks
const E8ChunkThreshold = 32768

var extraBits = [MaxPositionSlots]uint8{
	0, 0, 0, 0, 1, 1, 2, 2,
	3, 3, 4, 4, 5, 5, 6, 6,
	7, 7, 8, 8, 9, 9, 10, 10,
	11, 11, 12, 12, 13, 13, 14, 14,
	15, 15, 16, 16, 17, 17, 17, 17,
	17, 17, 17, 17, 17, 17, 17, 17,
	17, 17, 17,
}

func ExtraBits(slot int) int {
	return int(extraBits[slot])
}

func NumPositionSlots(windowSize int) int {
	n := 0
	for pos := 0; pos < windowSize; pos += 1 << ExtraBits(n) {
		n++
	}
	return n
}
