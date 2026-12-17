// Additional list operations for the temporary SPX 4.0.4 Web module.
package scratch

// EqualIntAt avoids boxing the result of At on the common integer path.
// Small targets cannot round within two ULPs of a different integer.
func (p *List) EqualIntAt(index, target int) bool {
	v := p.At(index)
	if n, ok := v.Raw().(int); ok && target == int(int32(target)) {
		return n == target
	}
	return Equal(v, target)
}

// ContainsAt evaluates At exactly once, including random and invalid indices.
// Equal handles mixed types and any nested Value wrappers as in IndexOf.
func (p *List) ContainsAt(src *List, index int) bool {
	v := src.At(index)
	n, ok := v.Raw().(int)
	if !ok || n != int(int32(n)) {
		return p.Contains(v)
	}
	for _, item := range p.data {
		switch x := item.(type) {
		case int:
			if x == n {
				return true
			}
			continue
		case string:
			// An empty string never compares equal to a number in SPX.
			if x == "" {
				continue
			}
		}
		if Equal(item, v) {
			return true
		}
	}
	return false
}
