// SPDX-License-Identifier: GPL-2.0-only
package cab

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"testing"
	"time"

	"github.com/kukrimate/lzx-go/internal/testgen"
)

type writeSeeker struct {
	buf []byte
	pos int
}

func (ws *writeSeeker) Write(p []byte) (int, error) {
	if n := ws.pos + len(p); n > len(ws.buf) {
		ws.buf = append(ws.buf, make([]byte, n-len(ws.buf))...)
	}
	ws.pos += copy(ws.buf[ws.pos:], p)
	return len(p), nil
}

func (ws *writeSeeker) Seek(offset int64, whence int) (int64, error) {
	switch whence {
	case io.SeekStart:
		ws.pos = int(offset)
	case io.SeekCurrent:
		ws.pos += int(offset)
	case io.SeekEnd:
		ws.pos = len(ws.buf) + int(offset)
	}
	return int64(ws.pos), nil
}

type testFile struct {
	name string
	data []byte
}

func testFiles() []testFile {
	r := testgen.NewRand(1)
	return []testFile{
		{"empty", nil},
		{"one", []byte{0xe8}},
		{"dir\\text", testgen.Text(r, 100000)},
		{"dir\\ünï", testgen.Code(r, 40000)},
		{"noise", testgen.Noise(r, 70000, 256)},
		{"empty2", nil},
	}
}

func create(t testing.TB, files []testFile, typeCompress uint16) []byte {
	var hdrs []File
	mtime := time.Date(2013, 9, 5, 17, 21, 20, 0, time.Local)
	for _, f := range files {
		h := File{Name: f.name}
		h.CbFile = uint32(len(f.data))
		h.Attribs = AttribArch
		h.SetModTime(mtime)
		hdrs = append(hdrs, h)
	}
	ws := &writeSeeker{}
	w, err := NewWriter(ws, hdrs, typeCompress)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if _, err := w.Write(f.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return ws.buf
}

func extract(cr *Reader) (map[string][]byte, error) {
	out := map[string][]byte{}
	err := cr.Extract(func(f *File, r io.Reader) error {
		data, err := io.ReadAll(r)
		out[f.Name] = data
		return err
	})
	return out, err
}

func TestRoundtrip(t *testing.T) {
	files := testFiles()
	for _, typeCompress := range []uint16{CompressNone, TypeLZX(15), TypeLZX(21)} {
		t.Run(fmt.Sprintf("%#x", typeCompress), func(t *testing.T) {
			b := create(t, files, typeCompress)
			cr, err := NewReader(bytes.NewReader(b))
			if err != nil {
				t.Fatal(err)
			}
			if int(cr.Header.CbCabinet) != len(b) || len(cr.Files) != len(files) {
				t.Fatal("invalid header")
			}
			for i, f := range cr.Files {
				if f.Name != files[i].name || int(f.CbFile) != len(files[i].data) {
					t.Fatalf("invalid file entry %d", i)
				}
				if !f.ModTime().Equal(time.Date(2013, 9, 5, 17, 21, 20, 0, time.Local)) {
					t.Fatalf("invalid modification time %v", f.ModTime())
				}
				if utf := f.Attribs&AttribNameIsUtf != 0; utf != (f.Name == "dir\\ünï") {
					t.Fatalf("invalid attributes %#x", f.Attribs)
				}
			}
			out, err := extract(cr)
			if err != nil {
				t.Fatal(err)
			}
			for _, f := range files {
				if !bytes.Equal(out[f.name], f.data) {
					t.Fatalf("%s differs", f.name)
				}
			}
		})
	}
}

// Files out of order and overlapping each other
func TestExtractOverlap(t *testing.T) {
	files := testFiles()
	cr, err := NewReader(bytes.NewReader(create(t, files, TypeLZX(16))))
	if err != nil {
		t.Fatal(err)
	}
	all := append([]byte{}, files[2].data...)
	all = append(all, files[3].data...)
	cr.Files = append(cr.Files, File{CfFile: cr.Files[3].CfFile, Name: "late"}, File{CfFile: cr.Files[2].CfFile, Name: "both"})
	cr.Files[len(cr.Files)-1].CbFile = uint32(len(all))
	out, err := extract(cr)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out["late"], files[3].data) || !bytes.Equal(out["both"], all) {
		t.Fatal("output differs")
	}
}

func TestCorrupt(t *testing.T) {
	b := create(t, testFiles(), TypeLZX(16))
	cr, _ := NewReader(bytes.NewReader(b))
	data := int(cr.Folders[0].CoffCabStart)

	bad := bytes.Clone(b)
	bad[data+100] ^= 1
	cr, _ = NewReader(bytes.NewReader(bad))
	if _, err := extract(cr); err != ErrChecksum {
		t.Fatalf("expected checksum error: %v", err)
	}

	cr, _ = NewReader(bytes.NewReader(b[:len(b)-1]))
	if _, err := extract(cr); err != io.ErrUnexpectedEOF {
		t.Fatalf("expected unexpected EOF: %v", err)
	}

	cr, _ = NewReader(bytes.NewReader(b))
	cr.Files[4].CbFile++
	if _, err := extract(cr); err != io.ErrUnexpectedEOF {
		t.Fatalf("expected unexpected EOF: %v", err)
	}
}

func TestWriterSize(t *testing.T) {
	w, err := NewWriter(&writeSeeker{}, []File{{CfFile: CfFile{CbFile: 2}, Name: "a"}}, CompressNone)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte{1, 2, 3}); !errors.Is(err, ErrSize) {
		t.Fatalf("expected size error: %v", err)
	}
	w, _ = NewWriter(&writeSeeker{}, []File{{CfFile: CfFile{CbFile: 2}, Name: "a"}}, CompressNone)
	w.Write([]byte{1})
	if err := w.Close(); !errors.Is(err, ErrSize) {
		t.Fatalf("expected size error: %v", err)
	}
}

func TestReaderOptions(t *testing.T) {
	// Build a cabinet with reserve areas and prev/next cabinet names
	payload := []byte("hello cabinet")
	cabResv := []byte{0xaa, 0xbb, 0xcc}
	fldResv := []byte{0x11, 0x22}
	datResv := []byte{0x99}

	var b []byte
	var hdr CfHeader
	hdr.Signature = Signature
	hdr.VersionMinor = 3
	hdr.VersionMajor = 1
	hdr.CFolders = 1
	hdr.CFiles = 1
	hdr.Flags = FlagsReservePresent | FlagsPrevCabinet | FlagsNextCabinet
	b, _ = binary.Append(b, binary.LittleEndian, hdr)
	b, _ = binary.Append(b, binary.LittleEndian, CfHeaderReserve{
		CbCfHeader: uint16(len(cabResv)),
		CbCfFolder: uint8(len(fldResv)),
		CbCfData:   uint8(len(datResv)),
	})
	b = append(b, cabResv...)
	for _, s := range []string{"prev.cab", "Disk 1", "next.cab", "Disk 3"} {
		b = append(append(b, s...), 0)
	}
	folderOff := len(b)
	b, _ = binary.Append(b, binary.LittleEndian, CfFolder{CCfData: 1, TypeCompress: CompressNone})
	b = append(b, fldResv...)
	filesOff := len(b)
	b, _ = binary.Append(b, binary.LittleEndian, CfFile{CbFile: uint32(len(payload))})
	b = append(append(b, "a.txt"...), 0)
	dataOff := len(b)
	var dataHdr [8]byte
	binary.LittleEndian.PutUint16(dataHdr[4:], uint16(len(payload)))
	binary.LittleEndian.PutUint16(dataHdr[6:], uint16(len(payload)))
	binary.LittleEndian.PutUint32(dataHdr[:], checksum(dataHdr[4:], checksum(payload, 0)))
	b = append(b, dataHdr[:]...)
	b = append(b, datResv...)
	b = append(b, payload...)

	// Patch offsets and cabinet size
	binary.LittleEndian.PutUint32(b[8:], uint32(len(b)))
	binary.LittleEndian.PutUint32(b[16:], uint32(filesOff))
	binary.LittleEndian.PutUint32(b[folderOff:], uint32(dataOff))

	cr, err := NewReader(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(cr.AbReserve, cabResv) || !bytes.Equal(cr.Folders[0].AbReserve, fldResv) {
		t.Fatal("reserve areas mismatch")
	}
	if cr.SzCabinetPrev != "prev.cab" || cr.SzDiskPrev != "Disk 1" ||
		cr.SzCabinetNext != "next.cab" || cr.SzDiskNext != "Disk 3" {
		t.Fatal("prev/next cabinet names mismatch")
	}
	out, err := extract(cr)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out["a.txt"], payload) {
		t.Fatalf("got %q, expected %q", out["a.txt"], payload)
	}
}

func TestErrors(t *testing.T) {
	if _, err := NewReader(bytes.NewReader(make([]byte, 64))); !errors.Is(err, ErrFormat) {
		t.Fatalf("bad signature: got %v, expected ErrFormat", err)
	}
	if _, err := NewWriter(&writeSeeker{}, nil, CompressMSZip); err == nil {
		t.Fatal("expected error for unsupported writer compression")
	}
	if _, err := NewWriter(&writeSeeker{}, nil, TypeLZX(14)); err == nil {
		t.Fatal("expected error for invalid writer LZX window")
	}

	b := create(t, testFiles()[:2], CompressNone)
	cr, _ := NewReader(bytes.NewReader(b))
	cr.Folders[0].TypeCompress = CompressMSZip
	if _, err := cr.OpenFolder(0); err == nil {
		t.Fatal("expected error for unsupported reader compression")
	}
	cr.Folders[0].TypeCompress = TypeLZX(22)
	if _, err := cr.OpenFolder(0); err == nil {
		t.Fatal("expected error for invalid reader LZX window")
	}
	cr.Files[0].IFolder = IFolderContinuedFromPrev
	if err := cr.Extract(func(*File, io.Reader) error { return nil }); err == nil {
		t.Fatal("expected error for spanning file")
	}

	var f CfFile
	f.SetModTime(time.Date(1970, 1, 1, 0, 0, 0, 0, time.Local))
	if f.ModTime().Year() != 1980 {
		t.Fatalf("pre-1980 clamp: got %v", f.ModTime())
	}
}

func FuzzReader(f *testing.F) {
	f.Add(create(f, testFiles()[:4], TypeLZX(15)))
	f.Add(create(f, testFiles()[:2], CompressNone))
	f.Fuzz(func(t *testing.T, b []byte) {
		cr, err := NewReader(bytes.NewReader(b))
		if err != nil {
			return
		}
		cr.Extract(func(f *File, r io.Reader) error {
			_, err := io.Copy(io.Discard, r)
			return err
		})
	})
}
