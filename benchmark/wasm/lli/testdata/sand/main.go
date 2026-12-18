// A dense sand and water update on a 50 by 30 board, with a one-cell wall.
package main

var cells [2048]byte

// Step uses the same deterministic board for a given seed on all engines.
// A 64-byte stride and masked indices keep the IR independent of panic helpers.
//
//go:noinline
//go:nosplit
func Step(seed int32) int32 {
	const (
		air   = 0
		water = 1
		sand  = 2
		wall  = 3
		row   = 64
		mask  = 2047
	)
	for y := int32(0); y < 30; y++ {
		for x := int32(0); x < 50; x++ {
			v := byte(wall)
			if x > 0 && x < 49 && y > 0 && y < 29 {
				seed = seed*1664525 + 1013904223
				v = byte(seed>>16) & 3
				if v == wall {
					v = air
				}
			}
			cells[(y*row+x)&mask] = v
		}
	}
	for y := int32(1); y <= 28; y++ {
		for x := int32(1); x <= 48; x++ {
			i := (y*row + x) & mask
			v, below := cells[i], cells[(i-row)&mask]
			// Try a lateral water move or a diagonal sand slide.
			if v == water && below != air || v == sand && below >= sand {
				j := i
				if v == sand {
					j -= row
				}
				seed = seed*1664525 + 1013904223
				dir := int32(1) | (seed >> 31)
				dst := (j + dir) & mask
				if cells[dst] >= v {
					dst = (j - dir) & mask
				}
				if cells[dst] < v {
					cells[i], cells[dst] = cells[dst], v
				}
			}
			// Denser particles above displace lighter ones, bottom to top.
			up := (i + row) & mask
			if cells[up] != wall && cells[up] > cells[i] {
				cells[i], cells[up] = cells[up], cells[i]
			}
		}
	}
	var hash int32
	for i := int32(0); i < 30*row; i++ {
		hash = hash*31 + int32(cells[i&mask])
	}
	return hash
}

func main() {}
