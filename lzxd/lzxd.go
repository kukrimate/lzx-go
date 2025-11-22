/* SPDX-License-Identifier: GPL-2.0-only */

package lzxd

const (
	BlockTypeVerbatim     = 1
	BlockTypeAligned      = 2
	BlockTypeUncompressed = 3
)

var ExtraBits = [...]int{
	0, 0, 0, 0, 1, 1, 2, 2,
	3, 3, 4, 4, 5, 5, 6, 6,
	7, 7, 8, 8, 9, 9, 10, 10,
	11, 11, 12, 12, 13, 13, 14, 14,
	15, 15, 16, 16, 17, 17, 17, 17,
	17, 17, 17, 17, 17, 17, 17, 17,
	17, 17, 17,
}

var BasePosition = [...]int{
	0, 1, 2, 3, 4, 6, 8, 12,
	16, 24, 32, 48, 64, 96, 128, 192,
	256, 384, 512, 768, 1024, 1536, 2048, 3072,
	4096, 6144, 8192, 12288, 16384, 24576, 32768, 49152,
	65536, 98304, 131072, 196608, 262144, 393216, 524288, 655360,
	786432, 917504, 1048576, 1179648, 1310720, 1441792, 1572864, 1703936,
	1835008, 1966080, 2097152,
}

type Lzxd struct {
	// Compression window
	windowSize int
	windowPos  int
	window     []byte

	// Number of position slots needed for this window size
	numPositionSlots int

	// Repeated offsets (R0, R1, R2 values)
	repOff [3]int

	// Did we have the first Dec() call? (to track if we need to read intelFileSize)
	hadFirstDecCall bool
	// File size for E8 translation (0 means intel translation disabled)
	intelFileSize int32
	// File offset for E8 translation
	intelOffset int32

	// Current LZX block
	blockType    int
	blockSize    int
	blockRemSize int

	// Huffman bit lengths
	alignedLens [8]uint8
	mainLens    [256 + 290*8]uint8
	secLens     [249]uint8

	// Huffman decode tables
	alignedTable [1 << 16]uint8
	mainTable    [1 << 16]uint16
	secTable     [1 << 16]uint16
}

func NewDecompressor(windowSize int) (d Lzxd) {
	d.windowSize = windowSize
	d.windowPos = 0
	d.window = make([]byte, windowSize)
	for pos := 0; pos < d.windowSize; pos += 1 << ExtraBits[d.numPositionSlots] {
		d.numPositionSlots++
	}
	for i := range d.repOff {
		d.repOff[i] = 1
	}
	return
}

func (d *Lzxd) DecompressChunk(comp []byte, dec []byte) error {
	br := newBitReader(comp)
	decOffset := 0

	// Read file size on first call if need to do E8 translation
	if d.hadFirstDecCall == false {
		d.hadFirstDecCall = true
		if br.getBits(1) > 0 {
			tmp := br.getBits(16)
			d.intelFileSize = int32(tmp)<<16 | int32(br.getBits(16))
		}
	}

	for decOffset < len(dec) {
		// Need to read new block header?
		if d.blockRemSize == 0 {
			// If the previous block was a odd length uncompressed block,
			// we need to align the input
			if d.blockType == BlockTypeUncompressed && d.blockSize%2 > 0 {
				br.compOffset++
			}

			// Read type and size
			d.blockType = int(br.getBits(3))
			blockSizeHigh := br.getBits(16)
			d.blockSize = int(blockSizeHigh)<<8 | int(br.getBits(8))
			d.blockRemSize = d.blockSize

			// Read trees
			switch d.blockType {
			case BlockTypeAligned:
				// Read aligned offset tree
				for i := range d.alignedLens {
					d.alignedLens[i] = uint8(br.getBits(3))
				}
				// Make aligned offset decode table
				makeTable(d.alignedLens[:], d.alignedTable[:])

				// Read main and lengths trees the same way as verbatim block
				fallthrough
			case BlockTypeVerbatim:
				// Read main tree
				readBitLengths(br, d.mainLens[:256])
				readBitLengths(br, d.mainLens[256:256+d.numPositionSlots*8])
				// Make main decode table
				makeTable(d.mainLens[:256+d.numPositionSlots*8], d.mainTable[:])

				// Read lengths tree
				readBitLengths(br, d.secLens[:])
				// Make lengths decode table
				makeTable(d.secLens[:], d.secTable[:])
			case BlockTypeUncompressed:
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
			default:
				panic("invalid block type")
			}
		}

		// Decompress bytes from the current block
		switch d.blockType {
		case BlockTypeVerbatim, BlockTypeAligned:
			sym := huffRead(br, d.mainLens[:], d.mainTable[:])
			switch {
			case sym < 256: // Literal
				d.window[d.windowPos] = byte(sym)
				dec[decOffset] = byte(sym)
				d.windowPos++
				if d.windowPos == d.windowSize {
					d.windowPos = 0
				}
				decOffset++

				d.blockRemSize--
			default: // Match
				sym -= 256

				// Figure out match length
				matchLength := sym & 7
				if matchLength == 7 { // Need length footer
					matchLength += huffRead(br, d.secLens[:], d.secTable[:])
				}
				matchLength += 2

				// Figure out match offset
				matchOffset := int(sym >> 3)
				switch matchOffset {
				case 0, 1, 2:
					i := matchOffset
					matchOffset = d.repOff[i]
					d.repOff[i] = d.repOff[0]
					d.repOff[0] = int(matchOffset)
				default:
					if d.blockType == BlockTypeVerbatim {
						if matchOffset == 3 {
							matchOffset = 1
						} else {
							extraBits := ExtraBits[matchOffset]
							matchOffset = BasePosition[matchOffset] - 2 + int(br.getBits(extraBits))
						}
					} else {
						extraBits := ExtraBits[matchOffset]
						matchOffset = BasePosition[matchOffset] - 2
						switch {
						case extraBits > 3: // Verbatim and aligned bits
							matchOffset += int(br.getBits(extraBits-3)) << 3
							matchOffset += int(huffRead(br, d.alignedLens[:], d.alignedTable[:]))
						case extraBits == 3: // Aligned bits only
							matchOffset += int(huffRead(br, d.alignedLens[:], d.alignedTable[:]))
						case extraBits == 1 || extraBits == 2: // Verbatim bits only
							matchOffset += int(br.getBits(extraBits))
						case extraBits == 0: // default
							matchOffset = 1
						}
					}
					d.repOff[2] = d.repOff[1]
					d.repOff[1] = d.repOff[0]
					d.repOff[0] = matchOffset
				}

				var matchPos int
				if matchOffset > d.windowPos {
					matchPos = d.windowSize - (matchOffset - d.windowPos)
				} else {
					matchPos = d.windowPos - matchOffset
				}

				for i := 0; i < int(matchLength); i++ {
					d.window[d.windowPos] = d.window[matchPos]
					dec[decOffset] = d.window[matchPos]
					d.windowPos++
					if d.windowPos == d.windowSize {
						d.windowPos = 0
					}
					matchPos++
					if matchPos == d.windowSize {
						matchPos = 0
					}
					decOffset++
				}

				d.blockRemSize -= int(matchLength)
			}
		case BlockTypeUncompressed:
			for d.blockRemSize > 0 && decOffset < len(dec) {
				d.window[d.windowPos] = br.comp[br.compOffset]
				dec[decOffset] = br.comp[br.compOffset]
				d.windowPos++
				if d.windowPos == d.windowSize {
					d.windowPos = 0
				}
				br.compOffset++
				decOffset++
				d.blockRemSize--
			}
		default:
			panic("invalid block type")
		}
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
		if len(dec) > 10 {
			intelOffset := d.intelOffset
			for i := 0; i < len(dec)-10; i++ {
				if dec[i] != 0xe8 {
					intelOffset++
					continue
				}
				abs := int32(dec[i+1]) | int32(dec[i+2])<<8 |
					int32(dec[i+3])<<16 | int32(dec[i+4])<<24
				if abs >= -intelOffset && abs < d.intelFileSize {
					var rel int32
					if abs >= 0 {
						rel = abs - intelOffset
					} else {
						rel = abs + d.intelFileSize
					}
					dec[i+1] = byte(rel)
					dec[i+2] = byte(rel >> 8)
					dec[i+3] = byte(rel >> 16)
					dec[i+4] = byte(rel >> 24)
				}
				i += 4
				intelOffset += 5
			}
		}
		d.intelOffset += int32(len(dec))
	}

	return nil
}
