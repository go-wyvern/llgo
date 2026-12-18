// Package jsimage bundles an LLGo WebAssembly module with its JavaScript
// factory. The checksum detects corruption. Only load images from trusted sources.
package jsimage

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"math"
)

// V1 stores magic, two little-endian uint32 lengths, wasm, factory, and a
// SHA-256 digest covering all preceding bytes.
const (
	magic      = "LLGOWM01"
	headerSize = len(magic) + 8
)

func validate(wasm, factory []byte) error {
	if !bytes.HasPrefix(wasm, []byte("\x00asm\x01\x00\x00\x00")) {
		return errors.New("llgo: invalid WebAssembly module header")
	}
	if len(bytes.TrimSpace(factory)) == 0 {
		return errors.New("llgo: missing JavaScript factory")
	}
	return nil
}

// HasHeader reports whether the image targets the current browser format.
// Decode performs full validation before any code is run.
func HasHeader(image []byte) bool { return bytes.HasPrefix(image, []byte(magic)) }

// HasNativeHeader identifies a native LLGo JIT image for dispatch. Only the
// native loader can validate its metadata and checksum.
func HasNativeHeader(image []byte) bool { return bytes.HasPrefix(image, []byte("LLGOIR01")) }

// Encode copies the module and its matching factory into a single image.
func Encode(wasm, factory []byte) ([]byte, error) {
	if uint64(len(wasm)) > math.MaxUint32 || uint64(len(factory)) > math.MaxUint32 ||
		len(wasm) > math.MaxInt-headerSize-sha256.Size-len(factory) {
		return nil, errors.New("llgo: js/wasm image too large")
	}
	if err := validate(wasm, factory); err != nil {
		return nil, err
	}
	image := make([]byte, 0, headerSize+len(wasm)+len(factory)+sha256.Size)
	image = append(image, magic...)
	image = binary.LittleEndian.AppendUint32(image, uint32(len(wasm)))
	image = binary.LittleEndian.AppendUint32(image, uint32(len(factory)))
	image = append(image, wasm...)
	image = append(image, factory...)
	sum := sha256.Sum256(image)
	return append(image, sum[:]...), nil
}

// Decode verifies the image and returns slices backed by image.
func Decode(image []byte) (wasm, factory []byte, err error) {
	if HasNativeHeader(image) {
		return nil, nil, errors.New("llgo: native JIT image (LLGOIR01) cannot run on js/wasm")
	}
	if len(image) < headerSize+sha256.Size || !HasHeader(image) {
		return nil, nil, errors.New("llgo: invalid js/wasm image header")
	}
	end := len(image) - sha256.Size
	// Check both lengths before narrowing to int, even on 32-bit hosts.
	n := binary.LittleEndian.Uint32(image[8:])
	m := binary.LittleEndian.Uint32(image[12:])
	if uint64(n)+uint64(m) != uint64(end-headerSize) {
		return nil, nil, errors.New("llgo: invalid js/wasm image lengths")
	}
	sum := sha256.Sum256(image[:end])
	if !bytes.Equal(sum[:], image[end:]) {
		return nil, nil, errors.New("llgo: js/wasm image checksum mismatch")
	}
	split := headerSize + int(n)
	wasm, factory = image[headerSize:split:split], image[split:end:end]
	if err := validate(wasm, factory); err != nil {
		return nil, nil, err
	}
	return wasm, factory, nil
}
