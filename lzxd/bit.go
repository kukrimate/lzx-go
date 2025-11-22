/* SPDX-License-Identifier: GPL-2.0-only */

package lzxd

type bitReader struct {
	comp       []byte
	compOffset int

	bitBuf   uint32
	bitAvail int
}

func newBitReader(comp []byte) *bitReader {
	return &bitReader{comp, 0, 0, 0}
}

func (br *bitReader) peekBits(n int) uint32 {
	if n > br.bitAvail && br.compOffset+1 < len(br.comp) {
		// Get some bytes
		b := br.comp[br.compOffset : br.compOffset+2]
		br.compOffset += 2

		// Fill bit buffer
		br.bitBuf |= (uint32(b[1])<<8 | uint32(b[0])) << (16 - br.bitAvail)
		br.bitAvail += 16
	}
	return br.bitBuf >> (32 - n)
}

func (br *bitReader) eatBits(n int) {
	if n > br.bitAvail {
		panic("cannot eat more bits than available")
	}
	br.bitBuf <<= n
	br.bitAvail -= n
}

func (br *bitReader) getBits(n int) uint32 {
	tmp := br.peekBits(n)
	br.eatBits(n)
	return tmp
}
