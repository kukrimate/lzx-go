// SPDX-License-Identifier: GPL-2.0-only

// Package cab reads and writes Microsoft cabinet files.
package cab

import (
	"encoding/binary"
	"time"
)

// Cabinet header
type CfHeader struct {
	Signature    [4]byte // "MSCF"
	Reserved1    uint32  // must be zero
	CbCabinet    uint32  // size of this cabinet in bytes
	Reserved2    uint32  // must be zero
	CoffFiles    uint32  // offset of the first CFFILE entry
	Reserved3    uint32  // must be zero
	VersionMinor uint8   // minor format version number (must be 3)
	VersionMajor uint8   // major format version number (must be 1)
	CFolders     uint16  // number of CFFOLDER entries
	CFiles       uint16  // number of CFFILE entries
	Flags        uint16  // specifies the presence of optional fields
	SetID        uint16  // random number identifying this cabinet set
	ICabinet     uint16  // index of this cabinet in the cabinet set (first is 0)
}

// Optional fields indicating the sizes of reserved areas
type CfHeaderReserve struct {
	CbCfHeader uint16 // size of per-cabinet reserved area
	CbCfFolder uint8  // size of per-folder reserved area
	CbCfData   uint8  // size of per-datablock reserved area
}

var Signature = [4]byte{'M', 'S', 'C', 'F'}

const (
	FlagsPrevCabinet    uint16 = 1 << iota // presence of previous cabinet/disk names
	FlagsNextCabinet                       // presence of next cabinet/disk names
	FlagsReservePresent                    // presence of CfHeaderReserve structure
)

// Cabinet folder entry
type CfFolder struct {
	CoffCabStart uint32 // offset of first CFFDATA block
	CCfData      uint16 // number of CFFDATA blocks in this folder (that are in this cabinet)
	TypeCompress uint16 // compression type used for this folder
}

const (
	CompressMask    uint16 = 0x000F
	CompressNone    uint16 = 0x0000
	CompressMSZip   uint16 = 0x0001 // Deflate
	CompressQuantum uint16 = 0x0002 // LZ77 variant with arithmetic coding
	CompressLZX     uint16 = 0x0003
)

// Cabinet file entry
type CfFile struct {
	CbFile          uint32 // uncompressed size of this file
	UOffFolderStart uint32 // uncompressed offset of this file in the folder
	IFolder         uint16 // index of the folder this file is stored in (or IFolderContinued* constants)
	Date            uint16 // last-modified date in local time ((year–1980) << 9)+(month << 5)+(day)
	Time            uint16 // last-modified time in local time (hour << 11)+(minute << 5)+(seconds/2)
	Attribs         uint16 // file attributes (Attrib* constants)
}

const (
	IFolderContinuedFromPrev    uint16 = 0xFFFD // continued from previous cabinet
	IFolderContinuedToNext      uint16 = 0xFFFE // continued to next cabinet
	IFolderContinuedPrevAndNext uint16 = 0xFFFF // continued from previous and to next cabinet

	AttribRdOnly    uint16 = 0x01 // file is read-only
	AttribHidden    uint16 = 0x02 // file is hidden
	AttribSystem    uint16 = 0x04 // file is a system file
	AttribArch      uint16 = 0x20 // file has been modified since last backup
	AttribExec      uint16 = 0x40 // file will be executed after extraction
	AttribNameIsUtf uint16 = 0x80 // file name is UTF encoded
)

// Cabinet data block entry
type CfData struct {
	CSum     uint32 // checksum of this data block (or 0 if no checksum)
	CbData   uint16 // compressed size of this data block
	CbUncomp uint16 // uncompressed size of this data block
}

// Checksum of a data block, or part of one starting with sum
func checksum(data []byte, sum uint32) uint32 {
	for len(data) >= 4 {
		sum ^= binary.LittleEndian.Uint32(data)
		data = data[4:]
	}
	var ul uint32
	for _, b := range data {
		ul = ul<<8 | uint32(b)
	}
	return sum ^ ul
}

// ModTime returns the modification time of the file in the local time zone
func (f *CfFile) ModTime() time.Time {
	return time.Date(int(f.Date>>9)+1980, time.Month(f.Date>>5&15), int(f.Date&31),
		int(f.Time>>11), int(f.Time>>5&63), int(f.Time&31)*2, 0, time.Local)
}

// SetModTime sets the modification time of the file, in the local time zone
func (f *CfFile) SetModTime(t time.Time) {
	t = t.Local()
	if t.Year() < 1980 {
		t = time.Date(1980, 1, 1, 0, 0, 0, 0, time.Local)
	}
	f.Date = uint16((t.Year()-1980)<<9 | int(t.Month())<<5 | t.Day())
	f.Time = uint16(t.Hour()<<11 | t.Minute()<<5 | t.Second()/2)
}

// TypeLZX returns the compression type of LZX with a window of 1<<windowBits
func TypeLZX(windowBits int) uint16 {
	return CompressLZX | uint16(windowBits)<<8
}
