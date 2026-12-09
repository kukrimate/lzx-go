// SPDX-License-Identifier: GPL-2.0-only
package testgen

import (
	"encoding/binary"
	"errors"

	"github.com/kukrimate/lzx-go/internal/lzx"
)

// Streams of compressed chunks used by the tests are a sequence of
// [u16le compressed size][u16le decompressed size][data]

func AppendChunk(stream, comp []byte, decSize int) []byte {
	stream = binary.LittleEndian.AppendUint16(stream, uint16(len(comp)))
	stream = binary.LittleEndian.AppendUint16(stream, uint16(decSize))
	return append(stream, comp...)
}

var errStream = errors.New("invalid chunk sizes in stream")

func DecodeStream(stream []byte, decompress func(comp, dec []byte) error) ([]byte, error) {
	var out []byte
	for len(stream) >= 4 {
		cs := int(binary.LittleEndian.Uint16(stream))
		ds := int(binary.LittleEndian.Uint16(stream[2:]))
		stream = stream[4:]
		if cs > len(stream) || ds > lzx.ChunkSize {
			return out, errStream
		}
		dec := make([]byte, ds)
		if err := decompress(stream[:cs], dec); err != nil {
			return out, err
		}
		out = append(out, dec...)
		stream = stream[cs:]
	}
	return out, nil
}
