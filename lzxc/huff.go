// SPDX-License-Identifier: GPL-2.0-only
package lzxc

import (
	"cmp"
	"slices"

	"github.com/kukrimate/lzx-go/internal/lzx"
)

// Huffman code length builder, keeping its scratch space between trees
type treeBuilder struct {
	order []int
	a     []int
}

// Build code lengths of at most maxLen bits for the symbols used in freq.
// The code is complete unless no symbol is used.
func (tb *treeBuilder) build(freq []uint32, lens []uint8, maxLen int) {
	clear(lens)
	order := tb.order[:0]
	for i, f := range freq {
		if f != 0 {
			order = append(order, i)
		}
	}
	tb.order = order
	switch len(order) {
	case 0:
		return
	case 1:
		// A complete code needs two symbols
		lens[order[0]] = 1
		lens[min(order[0], 1)^1] = 1
		return
	}
	slices.SortFunc(order, func(x, y int) int {
		return cmp.Or(cmp.Compare(freq[x], freq[y]), x-y)
	})

	// Code lengths for the ascending weights in a, computed in place with the
	// algorithm of Moffat and Katajainen. While the longest code is too long,
	// retry with the weights closer together.
	n := len(order)
	a := tb.a[:0]
	for shift := 0; shift == 0 || a[0] > maxLen; shift++ {
		a = a[:0]
		for _, s := range order {
			a = append(a, max(int(freq[s])>>shift, 1))
		}
		a[0] += a[1]
		root, leaf := 0, 2
		for next := 1; next < n-1; next++ {
			if leaf >= n || a[root] < a[leaf] {
				a[next] = a[root]
				a[root] = next
				root++
			} else {
				a[next] = a[leaf]
				leaf++
			}
			if leaf >= n || root < next && a[root] < a[leaf] {
				a[next] += a[root]
				a[root] = next
				root++
			} else {
				a[next] += a[leaf]
				leaf++
			}
		}
		a[n-2] = 0
		for next := n - 3; next >= 0; next-- {
			a[next] = a[a[next]] + 1
		}
		avail, used, depth := 1, 0, 0
		root, next := n-2, n-1
		for avail > 0 {
			for root >= 0 && a[root] == depth {
				used++
				root--
			}
			for avail > used {
				a[next] = depth
				next--
				avail--
			}
			avail, used, depth = 2*used, 0, depth+1
		}
	}
	tb.a = a
	for k, s := range order {
		lens[s] = uint8(a[k])
	}
}

// Assign canonical codes for the lengths
func makeCodes(lens []uint8, codes []uint16) {
	var count, next [17]uint16
	for _, l := range lens {
		count[l]++
	}
	count[0] = 0
	for l := 1; l <= 16; l++ {
		next[l] = (next[l-1] + count[l-1]) << 1
	}
	for i, l := range lens {
		if l != 0 {
			codes[i] = next[l]
			next[l]++
		}
	}
}

type freqs struct {
	main    [lzx.MaxMainElements]uint32
	sec     [lzx.NumSecondaryLengths]uint32
	aligned [8]uint32
}

func (f *freqs) add(items []item) {
	for _, it := range items {
		if !it.match {
			f.main[it.v]++
			continue
		}
		slot := positionSlot(it.pos)
		f.main[lzx.NumChars+slot<<3+int(min(it.v, lzx.NumPrimaryLengths))]++
		if it.v >= lzx.NumPrimaryLengths {
			f.sec[it.v-lzx.NumPrimaryLengths]++
		}
		if lzx.ExtraBits(slot) >= 3 {
			f.aligned[it.pos&7]++
		}
	}
}

func (f *freqs) merge(g *freqs) {
	for i := range f.main {
		f.main[i] += g.main[i]
	}
	for i := range f.sec {
		f.sec[i] += g.sec[i]
	}
	for i := range f.aligned {
		f.aligned[i] += g.aligned[i]
	}
}

// Huffman code lengths of a block
type trees struct {
	mainLen [lzx.MaxMainElements]uint8
	secLen  [lzx.NumSecondaryLengths]uint8
}

// Build the main and length trees for f, returning the bits needed for the
// symbols
func (c *Lzxc) buildTrees(f *freqs, t *trees) int {
	n := lzx.NumChars + c.numPositionSlots*8
	c.tb.build(f.main[:n], t.mainLen[:n], 16)
	c.tb.build(f.sec[:], t.secLen[:], 16)
	bits := 0
	for i := range n {
		bits += int(f.main[i]) * int(t.mainLen[i])
	}
	for i := range f.sec {
		bits += int(f.sec[i]) * int(t.secLen[i])
	}
	return bits
}

// Write the main and length trees of t, relative to the previous lengths
func (c *Lzxc) writeTrees(bw *bitWriter, t *trees, mainPrev, secPrev []uint8) {
	n := lzx.NumChars + c.numPositionSlots*8
	writeBitLengths(bw, t.mainLen[:lzx.NumChars], mainPrev[:lzx.NumChars], &c.tb)
	writeBitLengths(bw, t.mainLen[lzx.NumChars:n], mainPrev[lzx.NumChars:n], &c.tb)
	writeBitLengths(bw, t.secLen[:], secPrev, &c.tb)
}

func (c *Lzxc) treeBits(t *trees, mainPrev, secPrev []uint8) int {
	c.scratch.reset()
	c.writeTrees(&c.scratch, t, mainPrev, secPrev)
	return c.scratch.bits()
}

// Choose the pretree symbol for lens[i], returning it with the number of
// lengths it encodes and the difference of lens[i] from its previous value.
// Symbols 0-16 encode that difference for a single length, 17 encodes 4-19
// zeros, 18 encodes 20-51 zeros and 19 encodes 4-5 equal lengths, followed by
// the difference.
func preTreeSymbol(lens, prevLens []uint8, i int) (sym, n, delta int) {
	delta = (int(prevLens[i]) - int(lens[i]) + 17) % 17
	same := 1
	for j := i + 1; j < len(lens) && lens[j] == lens[i]; j++ {
		same++
	}
	switch {
	case same < 4:
		return delta, 1, delta
	case lens[i] != 0:
		return 19, min(same, 5), delta
	case same < 20:
		return 17, same, delta
	default:
		return 18, min(same, 51), delta
	}
}

// Write the lengths of a tree relative to its previous lengths: first a
// pretree, then the lengths coded with it.
func writeBitLengths(bw *bitWriter, lens, prevLens []uint8, tb *treeBuilder) {
	var preFreq [20]uint32
	var preLen [20]uint8
	var preCode [20]uint16
	for i := 0; i < len(lens); {
		sym, n, delta := preTreeSymbol(lens, prevLens, i)
		preFreq[sym]++
		if sym == 19 {
			preFreq[delta]++
		}
		i += n
	}

	tb.build(preFreq[:], preLen[:], 15)
	makeCodes(preLen[:], preCode[:])
	for _, l := range preLen {
		bw.putBits(4, uint32(l))
	}
	for i := 0; i < len(lens); {
		sym, n, delta := preTreeSymbol(lens, prevLens, i)
		bw.putBits(int(preLen[sym]), uint32(preCode[sym]))
		switch sym {
		case 17:
			bw.putBits(4, uint32(n-4))
		case 18:
			bw.putBits(5, uint32(n-20))
		case 19:
			bw.putBits(1, uint32(n-4))
			bw.putBits(int(preLen[delta]), uint32(preCode[delta]))
		}
		i += n
	}
}
