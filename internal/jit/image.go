package jit

import (
	"bufio"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"runtime"
)

// Image format v1. The native reader lives in runner/image.h. All counts and
// byte lengths are little-endian uint32. The checksum covers the entire payload.
const magic = "LLGOIR01"

// ImageKind determines whether runtime initialization also invokes main.main.
// Values are part of the v1 on-disk format and must match runner/image.h.
type ImageKind uint32

const (
	Executable ImageKind = 0
	Library    ImageKind = 1
)

type imageWriter struct {
	w   io.Writer
	err error
}

func (i *imageWriter) count(n int64) {
	if i.err != nil {
		return
	}
	if n < 0 || n > math.MaxUint32 {
		i.err = errors.New("llgo: JIT image field too large")
		return
	}
	i.err = binary.Write(i.w, binary.LittleEndian, uint32(n))
}

func (i *imageWriter) bytes(data []byte) {
	i.count(int64(len(data)))
	if i.err == nil {
		_, i.err = i.w.Write(data)
	}
}

func (i *imageWriter) archive(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	i.count(info.Size())
	if i.err != nil {
		return i.err
	}
	_, err = io.CopyN(i.w, f, info.Size())
	return err
}

// WriteImage captures the native inputs before their owning build returns.
// A failed rebuild must leave an existing release intact.
func (p Program) WriteImage(path string, kind ImageKind) error {
	return WriteImageFile(path, func(w io.Writer) error { return p.WriteImageTo(w, kind) })
}

// CopyImage saves a previously built image without changing a running mapping.
func CopyImage(dst, src string) error {
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	return WriteImageFile(dst, func(w io.Writer) error {
		_, err := io.Copy(w, f)
		return err
	})
}

// WriteImageFile atomically replaces path only after the image is complete.
func WriteImageFile(path string, write func(io.Writer) error) error {
	if path == "" {
		return errors.New("llgo: missing image path")
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".llgo-ir-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	buf := bufio.NewWriter(f)
	err = write(buf)
	if err == nil {
		err = buf.Flush()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// WriteImageTo encodes the image, including the contents of its archives.
func (p Program) WriteImageTo(w io.Writer, kind ImageKind) error {
	hash := sha256.New()
	i := imageWriter{w: io.MultiWriter(w, hash)}
	if _, err := io.WriteString(i.w, magic); err != nil {
		return err
	}
	i.bytes([]byte(runtime.GOOS + "/" + runtime.GOARCH))
	i.count(23)
	if kind != Executable && kind != Library {
		return errors.New("invalid JIT image kind")
	}
	if kind == Library && p.GCInit == "" {
		return errors.New("library image requires a GC initializer")
	}
	i.count(int64(kind))
	i.bytes([]byte(p.GCInit))
	i.bytes(p.Entry)
	i.bytes(p.Main)
	i.count(int64(len(p.Archives)))
	for _, path := range p.Archives {
		if err := i.archive(path); err != nil {
			return fmt.Errorf("pack %s: %w", path, err)
		}
	}
	i.count(int64(len(p.Libraries)))
	for _, lib := range p.Libraries {
		if filepath.Ext(lib) == ".dylib" {
			lib = filepath.Base(lib)
		}
		i.bytes([]byte(lib))
	}
	if i.err != nil {
		return i.err
	}
	_, err := w.Write(hash.Sum(nil))
	return err
}
