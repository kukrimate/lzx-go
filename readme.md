# lzx-go

Go implementation of the LZX compression algorithm.

## lzxd

The lzxd package contains a high-performance LZX decompressor implemented in pure Go.

The output matches the Microsoft decompressor, including its E8 translation
behaviour, and corrupt input is reported as `lzxd.ErrCorrupt`.

```go
d := lzxd.NewDecompressor(1 << 21)
for _, in := range input { // CFDATA payloads, in order
	out := make([]byte, in.DecSize) // ChunkSize bytes, except for the last
	if err := d.DecompressChunk(in.Comp, out); err != nil {
		// ...
	}
}
```
