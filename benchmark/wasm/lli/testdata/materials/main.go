// A second workload keeps method-like boundaries and general material tests
// even in a scene that only contains water, sand, air, and a wall.
package main

const (
	air, smoke, vapor = 1, 2, 3
	water, oil, acid  = 4, 5, 6
	sand, coal, ice   = 7, 8, 9
	rock, fire, wall  = 10, 11, 12
	gases             = air | smoke<<8 | vapor<<16
	powders           = sand | coal<<8
	liquids           = water | oil<<8 | acid<<16
	row               = 64
	mask              = 2047
)

var cells [mask + 1]byte

//go:nosplit
func read(i int32) int32 {
	return int32(cells[i&mask])
}

// has scans a packed list of material IDs, one byte at a time.
//
//go:nosplit
func has(list, v int32) bool {
	for ; list != 0; list >>= 8 {
		if list&255 == v {
			return true
		}
	}
	return false
}

// Check all eight neighbors, even when a reaction is unlikely.
//
//go:nosplit
func near(i, kind int32) bool {
	for j := i - row; j <= i+row; j += row {
		if read(j-1) == kind || j != i && read(j) == kind || read(j+1) == kind {
			return true
		}
	}
	return false
}

//go:nosplit
func Step(seed int32) int32 {
	for y := int32(0); y < 30; y++ {
		for x := int32(0); x < 50; x++ {
			v := byte(wall)
			if x > 0 && x < 49 && y > 0 && y < 29 {
				seed = seed*1664525 + 1013904223
				v = air
				switch (seed >> 16) & 3 {
				case 1:
					v = water
				case 2:
					v = sand
				}
			}
			cells[(y*row+x)&mask] = v
		}
	}
	for y := int32(1); y <= 28; y++ {
		for x := int32(1); x <= 48; x++ {
			i := (y*row + x) & mask
			// Disperse water, then let powder spill over a pile.
			liquid := has(liquids, read(i)) && !has(gases, read(i-row))
			powder := has(powders, read(i)) && !has(gases, read(i-row)) && !has(liquids, read(i-row))
			if liquid || powder {
				j := i
				if powder {
					j -= row
				}
				seed = seed*1664525 + 1013904223
				dir := int32(1) | (seed >> 31)
				for tries := 0; tries < 2; tries++ {
					dst := (j + dir) & mask
					if has(gases, read(dst)) || powder && has(liquids, read(dst)) {
						cells[i], cells[dst] = cells[dst], cells[i]
						break
					}
					dir = -dir
				}
			}
			// Diffuse gas between neighboring cells.
			if has(gases, read(i)) {
				seed = seed*1664525 + 1013904223
				if seed < 0 {
					j := (i + 1) & mask
					if has(gases, read(j)) {
						cells[i], cells[j] = cells[j], cells[i]
					}
				}
			}
			up := (i + row) & mask
			if has(liquids, read(up)) && has(gases, read(i)) ||
				has(powders, read(up)) && (has(gases, read(i)) || has(liquids, read(i))) ||
				read(up) == water && read(i) == oil {
				cells[i], cells[up] = cells[up], cells[i]
			}
			if near(i, fire) && read(i) == ice {
				cells[i] = water
			}
			if near(i, vapor) && read(i) == rock {
				cells[i] = air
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
