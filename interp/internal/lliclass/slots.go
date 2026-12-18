//go:build js && wasm && llgo

package lliclass

import (
	"reflect"
	"unsafe"

	"github.com/xgo-dev/llgo/runtime/abi"
)

// A native method carries just a receiver and a function pointer. A distinct
// instantiation identifies each script method even on reflect.New and copies.
type thunk[N any] struct{ unused byte }

func (x *thunk[N]) Invoke() {
	s := current.Load()
	if s == nil {
		return
	}
	i := int(unsafe.Sizeof(*new(N))) - s.start
	if i < 0 || i >= len(s.entries) {
		return
	}
	r := s.entries[i]
	s.dispatch(reflect.NewAt(r.typ, unsafe.Pointer(x)), r.name)
}
func method[N any]() abi.Method { return *abi.TypeFor[*thunk[N]]().Uncommon().Method(0) }

// Slots are never recycled across sessions because a stale object may outlive
// its original group. New instances and clones use the existing method table.
var thunks = [...]func() abi.Method{
	method[[0]byte], method[[1]byte], method[[2]byte], method[[3]byte],
	method[[4]byte], method[[5]byte], method[[6]byte], method[[7]byte],
	method[[8]byte], method[[9]byte], method[[10]byte], method[[11]byte],
	method[[12]byte], method[[13]byte], method[[14]byte], method[[15]byte],
	method[[16]byte], method[[17]byte], method[[18]byte], method[[19]byte],
	method[[20]byte], method[[21]byte], method[[22]byte], method[[23]byte],
	method[[24]byte], method[[25]byte], method[[26]byte], method[[27]byte],
	method[[28]byte], method[[29]byte], method[[30]byte], method[[31]byte],
	method[[32]byte], method[[33]byte], method[[34]byte], method[[35]byte],
	method[[36]byte], method[[37]byte], method[[38]byte], method[[39]byte],
	method[[40]byte], method[[41]byte], method[[42]byte], method[[43]byte],
	method[[44]byte], method[[45]byte], method[[46]byte], method[[47]byte],
	method[[48]byte], method[[49]byte], method[[50]byte], method[[51]byte],
	method[[52]byte], method[[53]byte], method[[54]byte], method[[55]byte],
	method[[56]byte], method[[57]byte], method[[58]byte], method[[59]byte],
	method[[60]byte], method[[61]byte], method[[62]byte], method[[63]byte],
	method[[64]byte], method[[65]byte], method[[66]byte], method[[67]byte],
	method[[68]byte], method[[69]byte], method[[70]byte], method[[71]byte],
	method[[72]byte], method[[73]byte], method[[74]byte], method[[75]byte],
	method[[76]byte], method[[77]byte], method[[78]byte], method[[79]byte],
	method[[80]byte], method[[81]byte], method[[82]byte], method[[83]byte],
	method[[84]byte], method[[85]byte], method[[86]byte], method[[87]byte],
	method[[88]byte], method[[89]byte], method[[90]byte], method[[91]byte],
	method[[92]byte], method[[93]byte], method[[94]byte], method[[95]byte],
	method[[96]byte], method[[97]byte], method[[98]byte], method[[99]byte],
	method[[100]byte], method[[101]byte], method[[102]byte], method[[103]byte],
	method[[104]byte], method[[105]byte], method[[106]byte], method[[107]byte],
	method[[108]byte], method[[109]byte], method[[110]byte], method[[111]byte],
	method[[112]byte], method[[113]byte], method[[114]byte], method[[115]byte],
	method[[116]byte], method[[117]byte], method[[118]byte], method[[119]byte],
	method[[120]byte], method[[121]byte], method[[122]byte], method[[123]byte],
	method[[124]byte], method[[125]byte], method[[126]byte], method[[127]byte],
}
