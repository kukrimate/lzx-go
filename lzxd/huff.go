// SPDX-License-Identifier: GPL-2.0-only
package lzxd

func huffRead[T uint8 | uint16](br *bitReader, lengths []uint8, table []T) int {
	sym := table[br.peekBits(16)]
	br.eatBits(int(lengths[sym]))
	return int(sym)
}

// Create a decoding table from the bit lengths of a canonical huffman tree.
// Returns false if the bit lengths do not describe a complete tree. An empty
// tree decodes to symbol 0 without consuming any bits.
func makeTable[T uint8 | uint16](lengths []uint8, table []T) bool {
	var count [17]int
	var pos [18]int

	for _, length := range lengths {
		count[length] += 1
	}

	for i := 1; i <= 16; i++ {
		pos[i+1] = pos[i] + count[i]<<(16-i)
	}
	if pos[17] == 0 {
		clear(table)
		return true
	}
	if pos[17] != len(table) {
		return false
	}

	for sym, length := range lengths {
		if length == 0 {
			continue
		}
		newpos := pos[length] + 1<<(16-length)
		for i := pos[length]; i < newpos; i++ {
			table[i] = T(sym)
		}
		pos[length] = newpos
	}
	return true
}

func (d *Lzxd) readBitLengths(br *bitReader, lengths []uint8) bool {
	for i := range d.preLens {
		d.preLens[i] = uint8(br.getBits(4))
	}
	if !makeTable(d.preLens[:], d.preTable[:]) {
		return false
	}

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
			sym = huffRead(br, d.preLens[:], d.preTable[:])
			if sym > 16 {
				return false
			}
			sym = (int(lengths[i]) - sym + 17) % 17
			for ; cnt > 0; cnt-- {
				lengths[i] = uint8(sym)
				i++
			}
		default:
			lengths[i] = uint8((int(lengths[i]) - sym + 17) % 17)
			i++
		}
	}
	return !br.overrun()
}
