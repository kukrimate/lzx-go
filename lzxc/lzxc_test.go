// SPDX-License-Identifier: GPL-2.0-only
package lzxc

import (
	"bytes"
	"math/rand/v2"
	"testing"

	"github.com/kukrimate/lzx-go/internal/testgen"
	"github.com/kukrimate/lzx-go/lzxd"
)

func compressWith(c *Lzxc, data []byte) []byte {
	var stream []byte
	add := func(chunks []Chunk) {
		for _, ch := range chunks {
			stream = testgen.AppendChunk(stream, ch.Comp, ch.DecSize)
		}
	}
	for off := 0; off < len(data); off += ChunkSize {
		add(c.CompressChunk(data[off:min(off+ChunkSize, len(data))]))
	}
	add(c.Flush())
	return stream
}

func compress(windowSize int, e8FileSize uint32, data []byte) []byte {
	return compressWith(NewCompressor(windowSize, e8FileSize), data)
}

func decompress(t testing.TB, windowSize int, stream []byte) []byte {
	d := lzxd.NewDecompressor(windowSize)
	out, err := testgen.DecodeStream(stream, d.DecompressChunk)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestRoundtrip(t *testing.T) {
	for _, c := range testgen.Cases() {
		data := c.Data()
		got := decompress(t, 1<<c.WindowBits, compress(1<<c.WindowBits, c.E8FileSize, data))
		if c.Roundtrip(len(data)) && !bytes.Equal(got, data) {
			t.Errorf("%s: roundtrip mismatch", c.Name)
		}
	}
}

func TestReset(t *testing.T) {
	data := make([]byte, 100000)
	r := rand.New(rand.NewPCG(1, 2))
	for i := range data {
		data[i] = byte(r.IntN(16))
	}
	c := NewCompressor(1<<16, DefaultE8FileSize)
	first := compressWith(c, data)
	c.Reset()
	if !bytes.Equal(first, compressWith(c, data)) {
		t.Fatal("output differs after Reset")
	}
}

func TestCompress(t *testing.T) {
	// One-shot Compress API, including empty input
	for _, data := range [][]byte{
		nil,
		[]byte("hello world"),
		bytes.Repeat([]byte("0123456789abcdef"), 1<<14),
	} {
		var stream []byte
		for _, ch := range Compress(1<<15, data) {
			stream = testgen.AppendChunk(stream, ch.Comp, ch.DecSize)
		}
		if got := decompress(t, 1<<15, stream); !bytes.Equal(got, data) {
			t.Fatalf("Compress roundtrip mismatch for %d bytes", len(data))
		}
	}

	// Empty CompressChunk
	c := NewCompressor(1<<15, 0)
	if chunks := c.CompressChunk(nil); len(chunks) != 0 {
		t.Fatalf("empty CompressChunk returned %d chunks", len(chunks))
	}
	if chunks := c.Flush(); len(chunks) != 0 {
		t.Fatalf("Flush after empty chunk returned %d chunks", len(chunks))
	}

	// Exceeding maxBlockChunks forces a block flush before Flush()
	c = NewCompressor(1<<15, 0)
	chunk := bytes.Repeat([]byte("abcd"), ChunkSize/4)
	emitted := 0
	var stream []byte
	for range maxBlockChunks + 1 {
		for _, ch := range c.CompressChunk(chunk) {
			emitted++
			stream = testgen.AppendChunk(stream, ch.Comp, ch.DecSize)
		}
	}
	if emitted == 0 {
		t.Fatal("expected block flush after maxBlockChunks")
	}
	for _, ch := range c.Flush() {
		stream = testgen.AppendChunk(stream, ch.Comp, ch.DecSize)
	}
	got := decompress(t, 1<<15, stream)
	want := bytes.Repeat(chunk, maxBlockChunks+1)
	if !bytes.Equal(got, want) {
		t.Fatal("maxBlockChunks roundtrip mismatch")
	}
}

func TestInvalidArgs(t *testing.T) {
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
		assertPanic("invalid windowSize", func() { NewCompressor(ws, 0) })
	}
	assertPanic("oversized chunk", func() {
		NewCompressor(1<<15, 0).CompressChunk(make([]byte, ChunkSize+1))
	})
	assertPanic("chunk after final", func() {
		c := NewCompressor(1<<15, 0)
		c.CompressChunk([]byte{1})
		c.CompressChunk([]byte{2})
	})
}

func TestMakeCodes(t *testing.T) {
	for _, c := range []struct {
		lens  []uint8
		codes []uint16
	}{
		{[]uint8{1, 1}, []uint16{0b0, 0b1}},
		{
			[]uint8{1, 2, 3, 4, 5, 6, 7, 8, 8},
			[]uint16{0b0, 0b10, 0b110, 0b1110, 0b11110, 0b111110, 0b1111110, 0b11111110, 0b11111111},
		},
		{
			[]uint8{2, 5, 2, 5, 8, 5, 2, 10, 5, 8, 10, 5, 5, 5},
			[]uint16{
				0b00, 0b11000, 0b01, 0b11001, 0b11111000, 0b11010, 0b10, 0b1111101000,
				0b11011, 0b11111001, 0b1111101001, 0b11100, 0b11101, 0b11110,
			},
		},
	} {
		codes := make([]uint16, len(c.lens))
		makeCodes(c.lens, codes)
		for i := range codes {
			if codes[i] != c.codes[i] {
				t.Errorf("lengths %v, symbol %d: got code %b, expected %b", c.lens, i, codes[i], c.codes[i])
			}
		}
	}
}

func FuzzRoundtrip(f *testing.F) {
	f.Add(uint8(0), uint32(DefaultE8FileSize), []byte("hello hello hello world"))
	f.Add(uint8(1), uint32(0), bytes.Repeat([]byte{0xe8, 1, 2, 3, 4, 5}, 20000))
	f.Fuzz(func(t *testing.T, windowBits uint8, e8FileSize uint32, data []byte) {
		if e8FileSize > 1<<30 {
			// Large E8 file sizes do not roundtrip
			e8FileSize = 0
		}
		windowSize := 1 << (15 + windowBits%7)
		got := decompress(t, windowSize, compress(windowSize, e8FileSize, data))
		if !bytes.Equal(got, data) {
			t.Fatal("roundtrip mismatch")
		}
	})
}
