package main

//go:noinline
//go:nosplit
func advance(x uint32) uint32 {
	x ^= x << 13
	x ^= x >> 17
	return x ^ (x << 5)
}

//go:noinline
//go:nosplit
func Step(seed int32) int32 {
	x := uint32(seed)
	for i := uint32(0); i < 256; i++ {
		x = advance(x) + i
	}
	return int32(x)
}

func main() {}
