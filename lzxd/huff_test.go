// SPDX-License-Identifier: GPL-2.0-only
package lzxd

import (
	"math/rand/v2"
	"testing"
)

// Assign canonical codes for the lengths
func makeCodes(lens []uint8) []uint16 {
	var count, next [17]uint16
	for _, l := range lens {
		count[l]++
	}
	count[0] = 0
	for l := 1; l <= 16; l++ {
		next[l] = (next[l-1] + count[l-1]) << 1
	}
	codes := make([]uint16, len(lens))
	for i, l := range lens {
		if l != 0 {
			codes[i] = next[l]
			next[l]++
		}
	}
	return codes
}

// Generate the bit lengths of a random complete tree with n leaves
func randomLengths(r *rand.Rand, n int) []uint8 {
	lengths := []uint8{0}
	for len(lengths) < n {
		i := r.IntN(len(lengths))
		if lengths[i] == 16 {
			continue
		}
		lengths[i]++
		lengths = append(lengths, lengths[i])
	}
	r.Shuffle(len(lengths), func(i, j int) { lengths[i], lengths[j] = lengths[j], lengths[i] })
	return lengths
}

// Verify that every code maps to its symbol in the decoding table
func assertTable(t *testing.T, lengths []uint8) {
	var table [1 << 16]uint16
	if !makeTable(lengths, table[:]) {
		t.Fatalf("lengths %v rejected", lengths)
	}
	codes := makeCodes(lengths)
	for sym, length := range lengths {
		if length == 0 {
			continue
		}
		start := int(codes[sym]) << (16 - length)
		for i := start; i < start+1<<(16-length); i++ {
			if table[i] != uint16(sym) {
				t.Fatalf("lengths %v: entry %#x is %d, expected %d", lengths, i, table[i], sym)
			}
		}
	}
}

func TestMakeTable(t *testing.T) {
	assertTable(t, []uint8{1, 1})
	assertTable(t, []uint8{1, 2, 3, 4, 5, 6, 7, 8, 8})
	assertTable(t, []uint8{2, 0, 2, 0, 2, 3, 3})
	assertTable(t, []uint8{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 16})

	r := rand.New(rand.NewPCG(1, 2))
	for range 200 {
		lengths := randomLengths(r, 2+r.IntN(300))
		// Unused symbols in between
		for range r.IntN(20) {
			i := r.IntN(len(lengths) + 1)
			lengths = append(lengths[:i], append([]uint8{0}, lengths[i:]...)...)
		}
		assertTable(t, lengths)
	}
}

func TestMakeTableInvalid(t *testing.T) {
	var table [1 << 16]uint16
	for _, lengths := range [][]uint8{
		{1},                // single code, incomplete
		{1, 2, 4, 4, 4, 5}, // incomplete
		{1, 1, 1},          // oversubscribed
		{1, 2, 2, 3},       // oversubscribed
	} {
		if makeTable(lengths, table[:]) {
			t.Errorf("lengths %v accepted", lengths)
		}
	}
}

func TestMakeTableEmpty(t *testing.T) {
	var table [1 << 16]uint16
	for i := range table {
		table[i] = 0xffff
	}
	if !makeTable(make([]uint8, 20), table[:]) {
		t.Fatal("empty tree rejected")
	}
	for i, sym := range table {
		if sym != 0 {
			t.Fatalf("entry %#x is %d, expected 0", i, sym)
		}
	}
}

// Encode symbols using canonical codes in the LZX bit order
func encodeSymbols(lens []uint8, syms []int) []byte {
	codes := makeCodes(lens)
	var out []byte
	var buf uint32
	avail := 32
	for _, sym := range syms {
		n := int(lens[sym])
		buf |= uint32(codes[sym]) << (avail - n)
		avail -= n
		if avail <= 16 {
			out = append(out, byte(buf>>16), byte(buf>>24))
			buf <<= 16
			avail += 16
		}
	}
	if avail < 32 {
		out = append(out, byte(buf>>16), byte(buf>>24))
	}
	return out
}

func TestHuffRead(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4))
	for range 50 {
		lengths := randomLengths(r, 2+r.IntN(256))
		var table [1 << 16]uint16
		if !makeTable(lengths, table[:]) {
			t.Fatalf("lengths %v rejected", lengths)
		}
		syms := make([]int, 1000)
		for i := range syms {
			syms[i] = r.IntN(len(lengths))
		}
		br := newBitReader(encodeSymbols(lengths, syms))
		for i, want := range syms {
			if got := huffRead(&br, lengths, table[:]); got != want {
				t.Fatalf("symbol %d: got %d, expected %d", i, got, want)
			}
		}
		if br.overrun() {
			t.Fatal("read past the end of the input")
		}
	}
}
