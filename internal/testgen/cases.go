// SPDX-License-Identifier: GPL-2.0-only
package testgen

import "fmt"

// Case is a test input along with the parameters to compress it with
type Case struct {
	Name       string
	WindowBits int
	E8FileSize uint32
	Generator  string
	Seed       uint64
	Size       int
}

func (c Case) Data() []byte {
	data, err := Generate(c.Generator, c.Seed, c.Size)
	if err != nil {
		panic(err)
	}
	return data
}

func newCase(name string, bits int, e8 uint32, generator string, seed uint64, size int) Case {
	return Case{name, bits, e8, generator, seed, size}
}

func Cases() []Case {
	var cases []Case
	for _, n := range []int{0, 1, 2, 6, 7, 8, 9, 10, 11, 12, 100, 32767, 32768, 32769, 65536, 65537} {
		cases = append(cases, newCase(fmt.Sprintf("size-%d", n), 15, 12000000, "mixed", uint64(n), n))
	}
	for bits := 15; bits <= 21; bits++ {
		n := 3 << 17
		if bits >= 19 {
			n = 2 << bits
		}
		cases = append(cases, newCase(fmt.Sprintf("window-%d", bits), bits, 12000000, "mixed", uint64(100+bits), n))
	}
	for i, e8 := range []uint32{0, 1, 4096, 100000, 0x7fffffff, 0x80000000, 0xffffffff} {
		cases = append(cases, newCase(fmt.Sprintf("e8-%#x", e8), 16, e8, "mixed", uint64(200+i), 200000))
	}
	cases = append(cases, newCase("aligned", 15, 0, "aligned", 300, 32768))
	for i := range 24 {
		c := newCase(fmt.Sprintf("random-%d", i), 15+i%3, 12000000, "random", uint64(1000+i), 300000)
		if i%4 == 3 {
			c.E8FileSize = 0
		}
		cases = append(cases, c)
	}
	return cases
}

// Roundtrip reports whether data of the given size compressed with this case
// is guaranteed to decompress to itself. With large E8 file sizes the
// translation wraps around and some E8 operands come back changed.
func (c Case) Roundtrip(size int) bool {
	return c.E8FileSize <= 1<<31 && uint64(c.E8FileSize)+uint64(size) < 1<<32
}
