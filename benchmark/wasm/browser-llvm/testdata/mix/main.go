package main

//go:noinline
//go:nosplit
func Mix(n, x uint32) uint32 {
	for i := uint32(0); i < n; i++ {
		x ^= x << 13
		x ^= x >> 17
		x ^= x << 5
		x += i
	}
	return x
}
func main() { println(Mix(10000, 42)) }
