// SPDX-License-Identifier: GPL-2.0-only
package lzxd

import (
	"bytes"
	"encoding/binary"
	"sync"
	"testing"

	"github.com/kukrimate/lzx-go/internal/lzx"
	"github.com/kukrimate/lzx-go/internal/testgen"
	"github.com/kukrimate/lzx-go/lzxc"
)

type compressedCase struct {
	testgen.Case
	data []byte
	comp []byte
}

var (
	casesOnce       sync.Once
	compressedCases []compressedCase
)

// The test cases compressed with lzxc, plus uncompressed blocks covering the
// edge cases of chunk boundaries
func loadCases(t testing.TB) []compressedCase {
	casesOnce.Do(func() {
		compressedCases = append(compressedCases, uncompressedBlocks())

		for _, c := range testgen.Cases() {
			v := compressedCase{Case: c, data: c.Data()}
			comp := lzxc.NewCompressor(1<<c.WindowBits, c.E8FileSize)
			var chunks []lzxc.Chunk
			for off := 0; off < len(v.data); off += lzxc.ChunkSize {
				chunks = append(chunks, comp.CompressChunk(v.data[off:min(off+lzxc.ChunkSize, len(v.data))])...)
			}
			for _, ch := range append(chunks, comp.Flush()...) {
				v.comp = testgen.AppendChunk(v.comp, ch.Comp, ch.DecSize)
			}
			compressedCases = append(compressedCases, v)
		}
	})
	return compressedCases
}

// Reports whether a and b only differ in the operands of E8 instructions in b
func onlyE8Differs(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	operand := 0
	for i := range b {
		if a[i] != b[i] && operand == 0 {
			return false
		}
		if operand > 0 {
			operand--
		} else if b[i] == 0xe8 {
			operand = 4
		}
	}
	return true
}

func TestRoundtrip(t *testing.T) {
	for _, v := range loadCases(t) {
		t.Run(v.Name, func(t *testing.T) {
			d := NewDecompressor(1 << v.WindowBits)
			out, err := testgen.DecodeStream(v.comp, d.DecompressChunk)
			if err != nil {
				t.Fatal(err)
			}
			if v.Roundtrip(len(v.data)) && !bytes.Equal(out, v.data) || !onlyE8Differs(out, v.data) {
				t.Fatalf("output does not match the input")
			}
		})
	}
}

func TestTruncated(t *testing.T) {
	for _, v := range loadCases(t) {
		if len(v.comp) < 8 {
			continue
		}
		// Chopping off the end of the first chunk must not go unnoticed
		cs := int(binary.LittleEndian.Uint16(v.comp))
		ds := int(binary.LittleEndian.Uint16(v.comp[2:]))
		d := NewDecompressor(1 << v.WindowBits)
		if err := d.DecompressChunk(v.comp[4:4+cs/2], make([]byte, ds)); err == nil && cs > 16 {
			t.Errorf("%s: truncated chunk decompressed without error", v.Name)
		}
	}
}

// Uncompressed block holding data, followed by a pad byte if it is odd. The
// first block of a stream starts with a bit saying there is no E8
// translation.
func uncompressedBlock(first bool, data []byte) []byte {
	// Block type and size, then padding to 32 bits
	hdr := uint32(lzx.BlockTypeUncompressed)<<29 | uint32(len(data))<<5
	if first {
		hdr >>= 1
	}
	b := binary.LittleEndian.AppendUint16(nil, uint16(hdr>>16))
	b = binary.LittleEndian.AppendUint16(b, uint16(hdr))
	b = binary.LittleEndian.AppendUint32(b, 1)
	b = binary.LittleEndian.AppendUint32(b, 1)
	b = binary.LittleEndian.AppendUint32(b, 1)
	b = append(b, data...)
	if len(data)%2 != 0 {
		b = append(b, 0)
	}
	return b
}

// A 1 byte uncompressed block, then a block from there to the end of the
// chunk, so its pad byte starts the next chunk, then a 2 byte block
func uncompressedBlocks() compressedCase {
	data := testgen.Noise(testgen.NewRand(1), ChunkSize+2, 256)
	a := uncompressedBlock(true, data[:1])
	b := uncompressedBlock(false, data[1:ChunkSize])
	c := uncompressedBlock(false, data[ChunkSize:])
	first := append(a, b[:len(b)-1]...)
	second := append(b[len(b)-1:], c...)
	comp := testgen.AppendChunk(nil, first, ChunkSize)
	comp = testgen.AppendChunk(comp, second, 2)
	return compressedCase{testgen.Case{Name: "uncompressed-blocks", WindowBits: 15}, data, comp}
}

func TestShortChunk(t *testing.T) {
	comp := uncompressedBlock(true, make([]byte, 3*ChunkSize))
	d := NewDecompressor(1 << 15)
	if err := d.DecompressChunk(comp[:16+100], make([]byte, 100)); err != nil {
		t.Fatal(err)
	}
	// Smaller chunks that fit in the window are fine
	if err := d.DecompressChunk(comp[16+100:16+200], make([]byte, 100)); err != nil {
		t.Fatal(err)
	}
	if err := d.DecompressChunk(comp[16+200:16+200+ChunkSize], make([]byte, ChunkSize)); err != ErrCorrupt {
		t.Fatalf("chunk running past the end of the window: %v", err)
	}
}

func TestCorrupt(t *testing.T) {
	pack := func(bits ...struct{ n, v int }) []byte {
		var out []byte
		var buf uint32
		avail := 32
		for _, b := range bits {
			for i := b.n - 1; i >= 0; i-- {
				buf |= uint32(b.v>>i&1) << (avail - 1)
				avail--
				if avail == 16 {
					out = append(out, byte(buf>>16), byte(buf>>24))
					buf <<= 16
					avail = 32
				}
			}
		}
		if avail < 32 {
			out = append(out, byte(buf>>16), byte(buf>>24))
		}
		return out
	}

	cases := []struct {
		name string
		comp []byte
	}{
		// Invalid block types 0 and 7
		{"block-type-0", pack(struct{ n, v int }{1, 0}, struct{ n, v int }{3, 0}, struct{ n, v int }{24, 1})},
		{"block-type-7", pack(struct{ n, v int }{1, 0}, struct{ n, v int }{3, 7}, struct{ n, v int }{24, 1})},
		// Aligned block with incomplete aligned tree (only one length=1)
		{"bad-aligned-tree", pack(
			struct{ n, v int }{1, 0}, struct{ n, v int }{3, lzx.BlockTypeAligned}, struct{ n, v int }{24, 1},
			struct{ n, v int }{3, 1}, struct{ n, v int }{21, 0},
		)},
		// Uncompressed block truncated before 12-byte rep offsets
		{"short-uncompressed-hdr", pack(
			struct{ n, v int }{1, 0}, struct{ n, v int }{3, lzx.BlockTypeUncompressed}, struct{ n, v int }{24, 1},
		)},
		// Verbatim block truncated inside header
		{"short-verbatim-hdr", pack(
			struct{ n, v int }{1, 0}, struct{ n, v int }{3, lzx.BlockTypeVerbatim}, struct{ n, v int }{24, 1},
		)},
		// Verbatim block whose pretree emits symbol 19 followed by symbol 19 (> 16)
		// Pretree: sym 19 has len 1 (code 0), sym 0 has len 1 (code 1), rest 0.
		// Then 0 (sym 19), 0 (count=4), 0 (sym 19 > 16 -> invalid).
		{"bad-pretree-sym19", func() []byte {
			var bs []struct{ n, v int }
			bs = append(bs, struct{ n, v int }{1, 0}, struct{ n, v int }{3, lzx.BlockTypeVerbatim}, struct{ n, v int }{24, 1})
			for i := range 20 {
				l := 0
				if i == 0 || i == 19 {
					l = 1
				}
				bs = append(bs, struct{ n, v int }{4, l})
			}
			bs = append(bs, struct{ n, v int }{1, 0}, struct{ n, v int }{1, 0}, struct{ n, v int }{1, 0})
			return pack(bs...)
		}()},
	}

	for _, tc := range cases {
		d := NewDecompressor(1 << 15)
		if err := d.DecompressChunk(tc.comp, make([]byte, 1)); err != ErrCorrupt {
			t.Errorf("%s: got %v, expected ErrCorrupt", tc.name, err)
		}
	}

	// Invalid API arguments
	assertPanic := func(name string, fn func()) {
		t.Helper()
		defer func() {
			if recover() == nil {
				t.Errorf("%s did not panic", name)
			}
		}()
		fn()
	}
	for _, ws := range []int{0, 1 << 14, 1 << 22, (1 << 15) + 1} {
		assertPanic("invalid windowSize", func() { NewDecompressor(ws) })
	}
	assertPanic("oversized dec", func() {
		d := NewDecompressor(1 << 15)
		_ = d.DecompressChunk(nil, make([]byte, ChunkSize+1))
	})
}

func FuzzDecompress(f *testing.F) {
	for _, v := range loadCases(f) {
		if len(v.comp) < 4096 {
			f.Add(uint8(v.WindowBits), v.comp)
		}
	}
	f.Fuzz(func(t *testing.T, windowBits uint8, stream []byte) {
		d := NewDecompressor(1 << (15 + windowBits%7))
		testgen.DecodeStream(stream, d.DecompressChunk)
	})
}

func BenchmarkDecompress(b *testing.B) {
	for _, v := range loadCases(b) {
		if len(v.data) < 1<<20 {
			continue
		}
		b.Run(v.Name, func(b *testing.B) {
			b.SetBytes(int64(len(v.data)))
			for b.Loop() {
				d := NewDecompressor(1 << v.WindowBits)
				if _, err := testgen.DecodeStream(v.comp, d.DecompressChunk); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
