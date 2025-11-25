// SPDX-License-Identifier: GPL-2.0-only
package lzxd

// Decode a symbol using a decoding table
func huffRead[T uint8 | uint16](br *bitReader, lengths []uint8, table []T) int {
	sym := table[br.peekBits(16)]
	br.eatBits(int(lengths[sym]))
	return int(sym)
}

// Create a decoding table from the bit lengths of a canonical huffman tree
func makeTable[T uint8 | uint16](lengths []uint8, table []T) {
	var count [17]int
	var pos [18]int

	// Count number of codes with each bit length
	for _, length := range lengths {
		count[length] += 1
	}

	// Figure out start position of each bit length
	for i := 1; i <= 16; i++ {
		pos[i+1] = pos[i] + count[i]<<(16-i)
	}

	// Write code book
	for sym, length := range lengths {
		if length == 0 {
			continue
		}
		// Calculate next position
		newpos := pos[length] + 1<<(16-length)
		// Fill entries for code
		for i := pos[length]; i < newpos; i++ {
			table[i] = T(sym)
		}
		// Move position
		pos[length] = newpos
	}
}

// Read bit lengths stored in LZX format
func (d *Lzxd) readBitLengths(br *bitReader, lengths []uint8) {
	// Read pre-tree bit lengths
	for i := range d.preLens {
		d.preLens[i] = uint8(br.getBits(4))
	}
	// Make table for pre tree
	makeTable(d.preLens[:], d.preTable[:])

	// Read bit lengths
	for i := 0; i < len(lengths); {
		sym := huffRead(br, d.preLens[:], d.preTable[:])
		switch sym {
		case 17: // getBits(4)+4 times zero
			for cnt := min(br.getBits(4)+4, len(lengths)-i); cnt > 0; cnt-- {
				lengths[i] = 0
				i++
			}
		case 18: // getBits(5)+20 times zero
			for cnt := min(br.getBits(5)+20, len(lengths)-i); cnt > 0; cnt-- {
				lengths[i] = 0
				i++
			}
		case 19: // getBits(1)+4 times symbol
			cnt := min(br.getBits(1)+4, len(lengths)-i)
			sym = (int(lengths[i]) - huffRead(br, d.preLens[:], d.preTable[:]) + 17) % 17
			for ; cnt > 0; cnt-- {
				lengths[i] = uint8(sym)
				i++
			}
		default: // symbol
			lengths[i] = uint8((int(lengths[i]) - sym + 17) % 17)
			i++
		}
	}
}
