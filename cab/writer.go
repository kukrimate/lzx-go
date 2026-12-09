// SPDX-License-Identifier: GPL-2.0-only
package cab

import (
	"encoding/binary"
	"errors"
	"io"

	"github.com/kukrimate/lzx-go/lzxc"
)

var ErrSize = errors.New("cab: written data does not match the file sizes")

// Writer creates a cabinet with a single folder, in the same layout as
// cabinet.dll
type Writer struct {
	w            io.WriteSeeker
	typeCompress uint16
	files        []File
	lzx          *lzxc.Lzxc

	dataStart int64
	cabSize   int64
	numData   int
	remaining int64
	buf       []byte
	err       error
}

// NewWriter writes the headers of a cabinet containing files, compressed with
// typeCompress which is either CompressNone or TypeLZX. The contents of the
// files must then be written in order, followed by Close.
func NewWriter(w io.WriteSeeker, files []File, typeCompress uint16) (*Writer, error) {
	cw := &Writer{w: w, typeCompress: typeCompress, buf: make([]byte, 0, lzxc.ChunkSize)}
	switch typeCompress & CompressMask {
	case CompressNone:
	case CompressLZX:
		windowBits := int(typeCompress >> 8 & 0x1f)
		if windowBits < 15 || windowBits > 21 {
			return nil, errors.New("cab: invalid LZX window size")
		}
		cw.lzx = lzxc.NewCompressor(1<<windowBits, lzxc.DefaultE8FileSize)
	default:
		return nil, errors.New("cab: unsupported compression type")
	}
	if len(files) > 0xffff {
		return nil, errors.New("cab: too many files")
	}

	var table []byte
	for _, f := range files {
		f.UOffFolderStart = uint32(cw.remaining)
		f.IFolder = 0
		for _, r := range f.Name {
			if r >= 0x80 {
				f.Attribs |= AttribNameIsUtf
				break
			}
		}
		cw.remaining += int64(f.CbFile)
		if cw.remaining > 0xffff*lzxc.ChunkSize {
			return nil, errors.New("cab: files are too large for a single folder")
		}
		table, _ = binary.Append(table, binary.LittleEndian, f.CfFile)
		table = append(append(table, f.Name...), 0)
		cw.files = append(cw.files, f)
	}
	cw.dataStart = headerSize + folderSize + int64(len(table))
	cw.cabSize = cw.dataStart
	if _, err := w.Write(make([]byte, headerSize+folderSize)); err != nil {
		return nil, err
	}
	if _, err := w.Write(table); err != nil {
		return nil, err
	}
	return cw, nil
}

const (
	headerSize = 36
	folderSize = 8
	dataSize   = 8
)

func (cw *Writer) Write(p []byte) (int, error) {
	if cw.err != nil {
		return 0, cw.err
	}
	if int64(len(p)) > cw.remaining {
		cw.err = ErrSize
		return 0, cw.err
	}
	cw.remaining -= int64(len(p))
	n := len(p)
	for len(p) > 0 {
		m := copy(cw.buf[len(cw.buf):cap(cw.buf)], p)
		cw.buf = cw.buf[:len(cw.buf)+m]
		p = p[m:]
		if len(cw.buf) == cap(cw.buf) {
			if cw.err = cw.writeChunk(); cw.err != nil {
				return 0, cw.err
			}
		}
	}
	return n, nil
}

func (cw *Writer) writeChunk() error {
	var chunks []lzxc.Chunk
	if cw.lzx == nil {
		chunks = []lzxc.Chunk{{Comp: cw.buf, DecSize: len(cw.buf)}}
	} else {
		chunks = cw.lzx.CompressChunk(cw.buf)
	}
	cw.buf = cw.buf[:0]
	return cw.writeData(chunks)
}

func (cw *Writer) writeData(chunks []lzxc.Chunk) error {
	for _, ch := range chunks {
		block := make([]byte, dataSize, dataSize+len(ch.Comp))
		binary.LittleEndian.PutUint16(block[4:], uint16(len(ch.Comp)))
		binary.LittleEndian.PutUint16(block[6:], uint16(ch.DecSize))
		binary.LittleEndian.PutUint32(block, checksum(block[4:], checksum(ch.Comp, 0)))
		if _, err := cw.w.Write(append(block, ch.Comp...)); err != nil {
			return err
		}
		cw.numData++
		cw.cabSize += int64(len(block) + len(ch.Comp))
	}
	return nil
}

// Close finishes the cabinet, leaving w positioned at its end
func (cw *Writer) Close() error {
	if cw.err != nil {
		return cw.err
	}
	if cw.remaining != 0 {
		return ErrSize
	}
	if len(cw.buf) > 0 {
		if err := cw.writeChunk(); err != nil {
			return err
		}
	}
	if cw.lzx != nil {
		if err := cw.writeData(cw.lzx.Flush()); err != nil {
			return err
		}
	}
	if cw.numData > 0xffff || cw.cabSize >= 1<<32 {
		return errors.New("cab: files are too large for a single cabinet")
	}

	hdr, _ := binary.Append(nil, binary.LittleEndian, CfHeader{
		Signature:    Signature,
		CbCabinet:    uint32(cw.cabSize),
		CoffFiles:    headerSize + folderSize,
		VersionMinor: 3,
		VersionMajor: 1,
		CFolders:     1,
		CFiles:       uint16(len(cw.files)),
	})
	hdr, _ = binary.Append(hdr, binary.LittleEndian, CfFolder{
		CoffCabStart: uint32(cw.dataStart),
		CCfData:      uint16(cw.numData),
		TypeCompress: cw.typeCompress,
	})
	if _, err := cw.w.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if _, err := cw.w.Write(hdr); err != nil {
		return err
	}
	_, err := cw.w.Seek(0, io.SeekEnd)
	return err
}
