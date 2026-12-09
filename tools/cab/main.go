// SPDX-License-Identifier: GPL-2.0-only
package main

import (
	"flag"
	"fmt"
	"io"
	iofs "io/fs"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/kukrimate/lzx-go/cab"
)

func usage() {
	fmt.Fprintf(os.Stderr, `usage:
  cab l file.cab                list files
  cab n [-m LZX:<15-21>|NONE] [-p] [-r] file.cab files...
                                create a cabinet
  cab x [-d dir] file.cab       extract files
  cab t file.cab                test that files decompress
`)
	os.Exit(2)
}

func main() {
	log.SetFlags(0)
	if len(os.Args) < 2 {
		usage()
	}
	fs := flag.NewFlagSet(os.Args[1], flag.ExitOnError)
	fs.Usage = usage
	var err error
	switch os.Args[1] {
	case "l":
		fs.Parse(os.Args[2:])
		err = list(fs)
	case "n":
		method := fs.String("m", "LZX:21", "")
		paths := fs.Bool("p", false, "")
		recurse := fs.Bool("r", false, "")
		fs.Parse(os.Args[2:])
		err = create(fs, *method, *paths, *recurse)
	case "x":
		dir := fs.String("d", ".", "")
		fs.Parse(os.Args[2:])
		err = extract(fs, *dir)
	case "t":
		fs.Parse(os.Args[2:])
		err = extract(fs, "")
	default:
		usage()
	}
	if err != nil {
		log.Fatal(err)
	}
}

func open(fs *flag.FlagSet) (*cab.Reader, func() error, error) {
	if fs.NArg() != 1 {
		usage()
	}
	r, err := os.Open(fs.Arg(0))
	if err != nil {
		return nil, nil, err
	}
	cr, err := cab.NewReader(r)
	if err != nil {
		r.Close()
		return nil, nil, fmt.Errorf("%s: %w", fs.Arg(0), err)
	}
	return cr, r.Close, nil
}

func list(fs *flag.FlagSet) error {
	cr, done, err := open(fs)
	if err != nil {
		return err
	}
	defer done()
	for _, f := range cr.Files {
		fmt.Printf("%10d  %s  %s\n", f.CbFile, f.ModTime().Format("2006-01-02 15:04:05"), f.Name)
	}
	return nil
}

// Extract the files into dir, or only decompress them if dir is empty
func extract(fs *flag.FlagSet, dir string) error {
	cr, done, err := open(fs)
	if err != nil {
		return err
	}
	defer done()
	return cr.Extract(func(f *cab.File, r io.Reader) error {
		if dir == "" {
			_, err := io.Copy(io.Discard, r)
			return err
		}
		name := filepath.FromSlash(strings.ReplaceAll(f.Name, "\\", "/"))
		if !filepath.IsLocal(name) {
			return fmt.Errorf("%s: unsafe file name", f.Name)
		}
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		mode := os.FileMode(0o644)
		if f.Attribs&cab.AttribRdOnly != 0 {
			mode = 0o444
		}
		// Later files replace earlier ones with the same name, even if read-only
		os.Remove(path)
		w, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
		if err != nil {
			return err
		}
		if _, err := io.Copy(w, r); err != nil {
			w.Close()
			return err
		}
		if err := w.Close(); err != nil {
			return err
		}
		return os.Chtimes(path, f.ModTime(), f.ModTime())
	})
}

func create(fs *flag.FlagSet, method string, paths, recurse bool) error {
	if fs.NArg() < 2 {
		usage()
	}
	typeCompress := cab.CompressNone
	if !strings.EqualFold(method, "NONE") {
		bits, ok := strings.CutPrefix(strings.ToUpper(method), "LZX:")
		n, err := strconv.Atoi(bits)
		if !ok || err != nil || n < 15 || n > 21 {
			return fmt.Errorf("invalid compression method: %s", method)
		}
		typeCompress = cab.TypeLZX(n)
	}

	var files []cab.File
	var sources []string
	for _, arg := range fs.Args()[1:] {
		err := filepath.WalkDir(arg, func(path string, de iofs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if de.IsDir() {
				if !recurse {
					return fmt.Errorf("%s is a directory, use -r", path)
				}
				return nil
			}
			f, err := newFile(path, paths)
			if err != nil {
				return err
			}
			files = append(files, f)
			sources = append(sources, path)
			return nil
		})
		if err != nil {
			return err
		}
	}
	return write(fs.Arg(0), files, sources, typeCompress)
}

func newFile(path string, preservePath bool) (cab.File, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return cab.File{}, err
	}
	if !fi.Mode().IsRegular() {
		return cab.File{}, fmt.Errorf("%s is not a regular file", path)
	}
	if fi.Size() > 0xffffffff {
		return cab.File{}, fmt.Errorf("%s is too large", path)
	}
	name := filepath.Base(path)
	if preservePath {
		if !filepath.IsLocal(path) {
			return cab.File{}, fmt.Errorf("%s: only relative paths can be preserved", path)
		}
		name = filepath.ToSlash(filepath.Clean(path))
	}
	f := cab.File{Name: strings.ReplaceAll(name, "/", "\\")}
	f.CbFile = uint32(fi.Size())
	f.Attribs = cab.AttribArch
	if fi.Mode().Perm()&0o200 == 0 {
		f.Attribs |= cab.AttribRdOnly
	}
	f.SetModTime(fi.ModTime())
	return f, nil
}

func write(name string, files []cab.File, sources []string, typeCompress uint16) error {
	out, err := os.Create(name)
	if err != nil {
		return err
	}
	defer out.Close()
	w, err := cab.NewWriter(out, files, typeCompress)
	if err != nil {
		return err
	}
	for i, path := range sources {
		r, err := os.Open(path)
		if err != nil {
			return err
		}
		n, err := io.Copy(w, r)
		r.Close()
		if err != nil {
			return err
		}
		if n != int64(files[i].CbFile) {
			return fmt.Errorf("%s changed while reading", path)
		}
	}
	if err := w.Close(); err != nil {
		return err
	}
	return out.Close()
}
