// SPDX-License-Identifier: GPL-2.0-only

// Package testgen deterministically generates the synthetic data that the
// test cases are made of. The output only depends on the arguments.
package testgen

import (
	"encoding/binary"
	"fmt"
)

// Rand is a splitmix64 generator
type Rand struct {
	state uint64
}

func NewRand(seed uint64) *Rand {
	return &Rand{seed}
}

func (r *Rand) Uint64() uint64 {
	r.state += 0x9e3779b97f4a7c15
	z := r.state
	z = (z ^ z>>30) * 0xbf58476d1ce4e5b9
	z = (z ^ z>>27) * 0x94d049bb133111eb
	return z ^ z>>31
}

func (r *Rand) Uint32() uint32 {
	return uint32(r.Uint64() >> 32)
}

func (r *Rand) IntN(n int) int {
	return int(r.Uint64() % uint64(n))
}

// Geo returns a geometrically distributed number with the given mean
func (r *Rand) Geo(mean int) int {
	k := 0
	for r.IntN(mean+1) != 0 {
		k++
	}
	return k
}

var words = []string{"the", "of", "and", "compression", "window", "match", "literal", "offset",
	"block", "tree", "huffman", "length", "data", "stream", "chunk", "a", "in", "is", "to", "LZX",
	"cabinet", "encoder", "decoder", "position", "slot", "aligned", "verbatim"}

// English-like text
func Text(r *Rand, n int) []byte {
	b := make([]byte, 0, n+16)
	for len(b) < n {
		b = append(b, words[r.Geo(5)%len(words)]...)
		switch r.IntN(12) {
		case 0:
			b = append(b, ".\n"...)
		case 1:
			b = append(b, ", "...)
		default:
			b = append(b, ' ')
		}
	}
	return b[:n]
}

// x86-like code with lots of E8 call instructions
func Code(r *Rand, n int) []byte {
	b := make([]byte, 0, n+16)
	targets := make([]int32, 1+r.IntN(64))
	for i := range targets {
		targets[i] = int32(r.IntN(1 << 20))
	}
	ops := [][]byte{{0x55}, {0x8b, 0xec}, {0x83, 0xec, 0x10}, {0x5d, 0xc3}, {0x89, 0x45, 0xfc}, {0x6a, 0x00}, {0x33, 0xc0}}
	for len(b) < n {
		if r.IntN(4) != 0 {
			b = append(b, ops[r.IntN(len(ops))]...)
			continue
		}
		var off int32
		switch r.IntN(4) {
		case 0:
			off = int32(r.Uint32())
		case 1:
			off = -int32(r.IntN(len(b) + 1))
		default:
			off = targets[r.IntN(len(targets))] - int32(len(b))
		}
		b = append(b, 0xe8)
		b = binary.LittleEndian.AppendUint32(b, uint32(off))
	}
	return b[:n]
}

// Uniformly random bytes from an alphabet of the given size
func Noise(r *Rand, n int, alphabet int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(r.IntN(alphabet))
	}
	return b
}

func Runs(r *Rand, n int) []byte {
	b := make([]byte, 0, n)
	for len(b) < n {
		c := byte(r.IntN(4))
		if r.IntN(3) == 0 {
			c = byte(r.Uint32())
		}
		for k := 1 + r.Geo(1+r.IntN(400)); k > 0 && len(b) < n; k-- {
			b = append(b, c)
		}
	}
	return b
}

// Repeats of earlier data at assorted distances, including far ones
func Repeats(r *Rand, n int) []byte {
	b := Noise(r, min(n, 1+r.IntN(4096)), 256)
	for len(b) < n {
		if r.IntN(3) == 0 {
			b = append(b, byte(r.Uint32()))
			continue
		}
		var dist int
		switch r.IntN(4) {
		case 0:
			dist = 1 + r.IntN(8)
		case 1:
			dist = 1 + r.IntN(len(b))
		case 2:
			dist = len(b) - r.IntN(min(len(b), 64))
		default:
			dist = []int{32768, 65536, 1 << 17, 1 << 18, 1 << 19, 1 << 20, 1 << 21}[r.IntN(7)] - 8 + r.IntN(16)
		}
		if dist > len(b) || dist <= 0 {
			dist = 1 + r.IntN(len(b))
		}
		for k := 2 + r.Geo(1+r.IntN(80)); k > 0 && len(b) < n; k-- {
			b = append(b, b[len(b)-dist])
		}
	}
	return b[:n]
}

// Zeros followed by random bytes with a few short repeats
func Sparse(r *Rand, n int) []byte {
	b := make([]byte, min(r.IntN(1<<16), n), n+8)
	for len(b) < n {
		if r.IntN(2000) == 0 && len(b) > 100 {
			off := len(b) - 1 - r.IntN(len(b)-1)
			b = append(b, b[off:off+3+r.IntN(4)]...)
		} else {
			b = append(b, byte(r.Uint32()))
		}
	}
	return b[:n]
}

func segment(r *Rand, n int) []byte {
	switch r.IntN(8) {
	case 0:
		return Text(r, n)
	case 1:
		return Code(r, n)
	case 2:
		return Noise(r, n, 256)
	case 3:
		return Noise(r, n, 1+r.IntN(16))
	case 4:
		return Runs(r, n)
	case 5:
		return make([]byte, n)
	default:
		return Repeats(r, n)
	}
}

// Mixed returns n bytes made of segments of different kinds of data
func Mixed(r *Rand, n int) []byte {
	b := make([]byte, 0, n)
	for len(b) < n {
		b = append(b, segment(r, min(n-len(b), 1+r.IntN(1<<17)))...)
	}
	return b
}

var edgeSizes = []int{0, 1, 2, 3, 5, 6, 7, 8, 9, 10, 11, 12, 16, 100, 4095, 32767, 32768, 32769,
	65535, 65536, 65537, 98304, 131072, 32768*3 + 1, 32768*4 - 1}

// Random returns data of a random kind and size of at most maxSize
func Random(r *Rand, maxSize int) []byte {
	var n int
	switch r.IntN(4) {
	case 0:
		n = edgeSizes[r.IntN(len(edgeSizes))]
	case 1:
		n = r.IntN(min(maxSize, 70000) + 1)
	default:
		n = r.IntN(maxSize + 1)
	}
	if r.IntN(2) == 0 {
		return segment(r, n)
	}
	return Mixed(r, n)
}

// 8-byte aligned copies of earlier records, exercising aligned offset blocks
func Aligned(r *Rand, n int) []byte {
	b := Noise(r, min(n, 512), 256)
	for len(b) < n {
		off := (2 + r.IntN(len(b)/8-2)) * 8
		l := min(8*(1+r.IntN(3)), n-len(b))
		b = append(b, b[len(b)-off:len(b)-off+l]...)
	}
	return b
}

func Generate(kind string, seed uint64, size int) ([]byte, error) {
	r := NewRand(seed)
	switch kind {
	case "mixed":
		return Mixed(r, size), nil
	case "sparse":
		return Sparse(r, size), nil
	case "random":
		return Random(r, size), nil
	case "aligned":
		return Aligned(r, size), nil
	}
	return nil, fmt.Errorf("unknown generator %q", kind)
}
