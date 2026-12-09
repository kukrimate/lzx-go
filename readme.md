# lzx-go

A complete Go implementation of Microsoft's LZX format.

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

## lzxc

The lzxc package contains an LZX compressor. Each chunk is encoded with an
optimal parse over the matches of a binary tree match finder, and blocks and
block types are chosen by their compressed size. Its output is slightly
smaller than that of the Microsoft compressor used by `cabinet.dll`, at a
similar speed.

Like the Microsoft compressor, with an E8 file size above 2^31 the
translation wraps around and its output does not always decompress to the
input.

```go
c := lzxc.NewCompressor(1<<21, lzxc.DefaultE8FileSize)
for _, in := range input { // ChunkSize bytes each, except the last
	for _, out := range c.CompressChunk(in) {
		// out.Comp is a CFDATA payload decompressing to out.DecSize bytes
	}
}
for _, out := range c.Flush() {
	// ...
}
```

## Testing

`go test ./...` tests the library against itself: lzxd must roundtrip the
output of lzxc for a fixed set of generated test cases. `FuzzRoundtrip` in lzxc
and `FuzzDecompress` in lzxd run with `go test -fuzz`.
