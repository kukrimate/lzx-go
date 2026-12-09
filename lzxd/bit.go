// SPDX-License-Identifier: GPL-2.0-only
package lzxd

type bitReader struct {
	comp       []byte
	compOffset int

	bitBuf   uint32
	bitAvail int

	// Number of zero bits appended past the end of the input
	padBits int
}

func newBitReader(comp []byte) bitReader {
	return bitReader{comp: comp}
}

// We set the upper access limit such that it is independent of the current
// bit buffer state:
//   - If there is 0 bits in the bit buffer, we can allow two iterations of
//     the loop below, reading 16 bits both times, filling up the 32-bit bit
//     buffer completely.
//   - If there is >0 and <17 bits in the bit buffer, we can only allow one
//     iteration of the loop below, because we read 16 bits at a time and thus
//     need 16 bits of room for a read.
//     In the worst case, when we have 1 existing bit in the bit buffer, this
//     means we end up with 17 bits without the ability to read more.
//   - If there are >=17 bits in the bit buffer, we are not able to read in
//     more bits, but the presence of at least 17 bits is already satisified.
const maxBitAccess = 17

func (br *bitReader) peekBits(n int) int {
	if n > maxBitAccess {
		panic("cannot guarantee access to more than 17 bits in one operation")
	}
	for n > br.bitAvail {
		if br.compOffset+1 < len(br.comp) {
			b := br.comp[br.compOffset : br.compOffset+2]
			br.compOffset += 2
			br.bitBuf |= (uint32(b[1])<<8 | uint32(b[0])) << (16 - br.bitAvail)
		} else {
			// Past the end of the input, read zeros
			br.padBits += 16
		}
		br.bitAvail += 16
	}
	return int(br.bitBuf >> (32 - n))
}

func (br *bitReader) eatBits(n int) {
	if n > maxBitAccess {
		panic("cannot guarantee access to more than 17 bits in one operation")
	}
	if n > br.bitAvail {
		panic("cannot eat more bits than available")
	}
	br.bitBuf <<= n
	br.bitAvail -= n
}

func (br *bitReader) getBits(n int) int {
	tmp := br.peekBits(n)
	br.eatBits(n)
	return tmp
}

// Have we consumed bits past the end of the input?
func (br *bitReader) overrun() bool {
	return br.padBits > br.bitAvail
}
