package jsimage

import "testing"

func TestModuleLayout(t *testing.T) {
	image := []byte("\x00asm\x01\x00\x00\x00\x00\x10\x08dylink.0\x01\x05\x80\x02\x04\x08\x02")
	got, err := Layout(image)
	if err != nil || got != (ModuleLayout{256, 16, 8, 4}) {
		t.Fatalf("layout: %+v, %v", got, err)
	}
	for n := 0; n < len(image); n++ {
		if _, err := Layout(image[:n]); err == nil {
			t.Fatalf("accepted truncated section at %d", n)
		}
	}
	for _, i := range []int{0, 9, 11, 19, 20, 23, 25} {
		data := append([]byte(nil), image...)
		data[i] = 0xff
		if _, err := Layout(data); err == nil {
			t.Errorf("accepted corrupt layout at %d", i)
		}
	}
}
