package llitext

import (
	"go/constant"
	"go/token"
	"go/types"

	"golang.org/x/tools/go/ssa"
)

// Large ...any argument lists can turn a single call into thousands of
// identical box calls. Keep the loop in a separate function so the caller's
// basic block labels (including phi predecessors) stay unchanged.
const fillWords = `
define internal void @llgo.fill.words(ptr %base, i32 %count, i64 %word) {
entry:
  br label %loop
loop:
  %i = phi i32 [ 0, %entry ], [ %next, %loop ]
  %p = getelementptr i64, ptr %base, i32 %i
  store i64 %word, ptr %p
  %next = add i32 %i, 1
  %more = icmp ult i32 %next, %count
  br i1 %more, label %loop, label %done
done:
  ret void
}
`

// fillRun consumes only adjacent triples in this block. The first box is
// retained in place. Boxed integer constants are immutable, so every element
// of the run can share its handle. Stop at any other observable operation.
func (c *compiler) fillRun(code []ssa.Instruction) int {
	var first *ssa.IndexAddr
	var firstBox *ssa.MakeInterface
	var value *ssa.Const
	var start, limit int64
	n := 0
	for len(code) >= 3 {
		addr, ok := code[0].(*ssa.IndexAddr)
		box, boxed := code[1].(*ssa.MakeInterface)
		store, stored := code[2].(*ssa.Store)
		if !ok || !boxed || !stored || store.Addr != addr || store.Val != box ||
			len(*addr.Referrers()) != 1 || len(*box.Referrers()) != 1 {
			break
		}
		index, ok := addr.Index.(*ssa.Const)
		v, literal := box.X.(*ssa.Const)
		if !ok || !literal || v.Value == nil || v.Value.Kind() != constant.Int {
			break
		}
		i, ok := constant.Int64Val(index.Value)
		if !ok || i < 0 {
			break
		}
		if n == 0 {
			ptr, ok := addr.X.Type().Underlying().(*types.Pointer)
			if !ok {
				break
			}
			array, ok := ptr.Elem().Underlying().(*types.Array)
			if !ok || i >= array.Len() {
				break
			}
			first, firstBox, value = addr, box, v
			start, limit = i, array.Len()
		} else if addr.X != first.X || i >= limit || i != start+int64(n) ||
			!types.Identical(v.Type(), value.Type()) || !constant.Compare(v.Value, token.EQL, value.Value) {
			break
		}
		n++
		code = code[3:]
	}
	if n < 4 {
		return 0
	}
	c.pos = first.Pos()
	c.indexAddr(first)
	c.box(firstBox)
	c.line("call void @llgo.fill.words(ptr %s, i32 %d, i64 %s)", c.address(first), n, c.value(firstBox))
	c.usesFill = true
	return 3 * n
}
