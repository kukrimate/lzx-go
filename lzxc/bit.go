// SPDX-License-Identifier: GPL-2.0-only
package lzxc

// Writer of LZX bits: 16-bit little-endian words, each filled from its most
// significant bit
type bitWriter struct {
	out      []byte
	bitBuf   uint32
	bitCount int
}

func (bw *bitWriter) reset() {
	bw.out = bw.out[:0]
	bw.bitBuf = 0
	bw.bitCount = 32
}

func (bw *bitWriter) putBits(n int, x uint32) {
	bw.bitBuf |= x << (bw.bitCount - n)
	bw.bitCount -= n
	for bw.bitCount <= 16 {
		bw.out = append(bw.out, byte(bw.bitBuf>>16), byte(bw.bitBuf>>24))
		bw.bitBuf <<= 16
		bw.bitCount += 16
	}
}

// Pad to the next 16-bit boundary, with 16 bits if already at one
func (bw *bitWriter) pad() {
	bw.putBits(bw.bitCount-16, 0)
}

// Write bytes directly, the writer must be at a 16-bit boundary
func (bw *bitWriter) putBytes(b ...byte) {
	bw.out = append(bw.out, b...)
}

func (bw *bitWriter) bits() int {
	return 8*len(bw.out) + 32 - bw.bitCount
}

// Return a copy of the output padded to a 16-bit boundary, and start over
func (bw *bitWriter) take() []byte {
	if bw.bitCount < 32 {
		bw.pad()
	}
	out := append([]byte(nil), bw.out...)
	bw.reset()
	return out
}
