// SPDX-License-Identifier: GPL-2.0-only
package cab

import (
	"bufio"
	"cmp"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"slices"

	"github.com/kukrimate/lzx-go/lzxd"
)

var (
	ErrFormat   = errors.New("cab: not a valid cabinet")
	ErrChecksum = errors.New("cab: checksum error")
)

type Folder struct {
	CfFolder
	AbReserve []byte
}

type File struct {
	CfFile
	Name string
}

type Reader struct {
	r io.ReaderAt

	Header        CfHeader
	Reserve       CfHeaderReserve
	AbReserve     []byte
	SzCabinetPrev string
	SzDiskPrev    string
	SzCabinetNext string
	SzDiskNext    string
	Folders       []Folder
	Files         []File
}

// NewReader reads the headers of a cabinet
func NewReader(r io.ReaderAt) (*Reader, error) {
	cr := &Reader{r: r}
	br := bufio.NewReader(io.NewSectionReader(r, 0, 1<<62))
	if err := binary.Read(br, binary.LittleEndian, &cr.Header); err != nil {
		return nil, err
	}
	if cr.Header.Signature != Signature {
		return nil, ErrFormat
	}
	if cr.Header.Flags&FlagsReservePresent != 0 {
		if err := binary.Read(br, binary.LittleEndian, &cr.Reserve); err != nil {
			return nil, err
		}
		cr.AbReserve = make([]byte, cr.Reserve.CbCfHeader)
		if _, err := io.ReadFull(br, cr.AbReserve); err != nil {
			return nil, err
		}
	}
	var names []*string
	if cr.Header.Flags&FlagsPrevCabinet != 0 {
		names = append(names, &cr.SzCabinetPrev, &cr.SzDiskPrev)
	}
	if cr.Header.Flags&FlagsNextCabinet != 0 {
		names = append(names, &cr.SzCabinetNext, &cr.SzDiskNext)
	}
	for _, name := range names {
		var err error
		if *name, err = readString(br); err != nil {
			return nil, err
		}
	}

	// List of folders are immediately after header
	cr.Folders = make([]Folder, cr.Header.CFolders)
	for i := range cr.Folders {
		f := &cr.Folders[i]
		if err := binary.Read(br, binary.LittleEndian, &f.CfFolder); err != nil {
			return nil, err
		}
		f.AbReserve = make([]byte, cr.Reserve.CbCfFolder)
		if _, err := io.ReadFull(br, f.AbReserve); err != nil {
			return nil, err
		}
	}

	br = bufio.NewReader(io.NewSectionReader(r, int64(cr.Header.CoffFiles), 1<<62))
	cr.Files = make([]File, cr.Header.CFiles)
	for i := range cr.Files {
		f := &cr.Files[i]
		if err := binary.Read(br, binary.LittleEndian, &f.CfFile); err != nil {
			return nil, err
		}
		var err error
		if f.Name, err = readString(br); err != nil {
			return nil, err
		}
	}
	return cr, nil
}

func readString(br *bufio.Reader) (string, error) {
	s, err := br.ReadString(0)
	if err != nil {
		return "", err
	}
	return s[:len(s)-1], nil
}

// OpenFolder returns the decompressed contents of a folder
func (cr *Reader) OpenFolder(i int) (io.Reader, error) {
	f := cr.Folders[i]
	fr := &folderReader{
		r:       bufio.NewReader(io.NewSectionReader(cr.r, int64(f.CoffCabStart), 1<<62)),
		resv:    int(cr.Reserve.CbCfData),
		numData: int(f.CCfData),
	}
	switch f.TypeCompress & CompressMask {
	case CompressNone:
	case CompressLZX:
		windowBits := int(f.TypeCompress >> 8 & 0x1f)
		if windowBits < 15 || windowBits > 21 {
			return nil, fmt.Errorf("cab: invalid LZX window size: %d", windowBits)
		}
		d := lzxd.NewDecompressor(1 << windowBits)
		fr.lzx = &d
	default:
		return nil, fmt.Errorf("cab: unsupported compression type: %#x", f.TypeCompress)
	}
	return fr, nil
}

type folderReader struct {
	r       *bufio.Reader
	lzx     *lzxd.Lzxd
	resv    int
	numData int
	comp    [0xffff]byte
	dec     [lzxd.ChunkSize]byte
	buf     []byte
	err     error
}

func (fr *folderReader) Read(p []byte) (int, error) {
	for len(fr.buf) == 0 {
		if fr.err != nil {
			return 0, fr.err
		}
		if fr.numData == 0 {
			return 0, io.EOF
		}
		fr.err = fr.readData()
		fr.numData--
	}
	n := copy(p, fr.buf)
	fr.buf = fr.buf[n:]
	return n, nil
}

func (fr *folderReader) readData() error {
	var hdr [8]byte
	if _, err := io.ReadFull(fr.r, hdr[:]); err != nil {
		return noEOF(err)
	}
	data := CfData{binary.LittleEndian.Uint32(hdr[:]), binary.LittleEndian.Uint16(hdr[4:]), binary.LittleEndian.Uint16(hdr[6:])}
	if _, err := fr.r.Discard(fr.resv); err != nil {
		return noEOF(err)
	}
	comp := fr.comp[:data.CbData]
	if _, err := io.ReadFull(fr.r, comp); err != nil {
		return noEOF(err)
	}
	if data.CSum != 0 && checksum(hdr[4:], checksum(comp, 0)) != data.CSum {
		return ErrChecksum
	}
	if int(data.CbUncomp) > lzxd.ChunkSize {
		return ErrFormat
	}
	dec := fr.dec[:data.CbUncomp]
	if fr.lzx == nil {
		if len(comp) != len(dec) {
			return ErrFormat
		}
		copy(dec, comp)
	} else if err := fr.lzx.DecompressChunk(comp, dec); err != nil {
		return err
	}
	fr.buf = dec
	return nil
}

func noEOF(err error) error {
	if err == io.EOF {
		return io.ErrUnexpectedEOF
	}
	return err
}

// Extract calls fn with the contents of every file, in the order they are
// stored in
func (cr *Reader) Extract(fn func(f *File, r io.Reader) error) error {
	for _, f := range cr.Files {
		if int(f.IFolder) >= len(cr.Folders) {
			return fmt.Errorf("cab: %s: files spanning cabinets are not supported", f.Name)
		}
	}
	for i := range cr.Folders {
		var files []*File
		for j := range cr.Files {
			if f := &cr.Files[j]; int(f.IFolder) == i {
				files = append(files, f)
			}
		}
		slices.SortStableFunc(files, func(a, b *File) int {
			return cmp.Compare(a.UOffFolderStart, b.UOffFolderStart)
		})
		var r io.Reader
		var pos int64
		for _, f := range files {
			start := int64(f.UOffFolderStart)
			if r == nil || start < pos {
				var err error
				if r, err = cr.OpenFolder(i); err != nil {
					return err
				}
				pos = 0
			}
			if _, err := io.CopyN(io.Discard, r, start-pos); err != nil {
				return noEOF(err)
			}
			lr := &io.LimitedReader{R: r, N: int64(f.CbFile)}
			if err := fn(f, lr); err != nil {
				return err
			}
			if _, err := io.Copy(io.Discard, lr); err != nil {
				return err
			}
			if lr.N > 0 {
				return io.ErrUnexpectedEOF
			}
			pos = start + int64(f.CbFile)
		}
	}
	return nil
}
