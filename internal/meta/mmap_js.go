package meta

import "os"

func mapFile(f *os.File, size int) ([]byte, error) {
	b := make([]byte, size)
	_, err := f.ReadAt(b, 0)
	return b, err
}
func unmapFile([]byte) error { return nil }
