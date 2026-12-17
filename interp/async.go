package interp

import (
	"fmt"
	"reflect"
)

type callMode string

const (
	asyncEvent callMode = "async"
	awaitCall  callMode = "await"
)

type specialFunc struct {
	fn   any
	mode callMode
}

// Async wraps an event registration in HostPackage.Funcs or HostObject.Methods.
// Each delivery of a callback with no results starts a guest goroutine that
// can suspend without holding the JavaScript stack. Predicates and other
// result-bearing callbacks still run synchronously. The registration must
// return a single unsubscribe function as described by RegisterPackage.
func Async(register any) any { return specialFunc{register, asyncEvent} }

// Await wraps a one-shot host registration for js/wasm. The last argument
// must be a completion callback. The registration returns a cleanup function.
// For example, Await(func(resume func(float64)) func() { ... }) exposes
// func() float64 to the script. Only the first completion is observed.
// Call from main or a guest goroutine, including an Async event handler.
func Await(register any) any { return specialFunc{register, awaitCall} }

func checkModeSignature(t reflect.Type, mode callMode) error {
	if !subscription(t) {
		return fmt.Errorf("%s requires a callback and a single func() cleanup result", mode)
	}
	var callbacks, handlers int
	for i := 0; i < t.NumIn(); i++ {
		if p := t.In(i); p.Kind() == reflect.Func {
			callbacks++
			if p.NumOut() == 0 {
				handlers++
			}
		}
	}
	if handlers == 0 {
		return fmt.Errorf("%s requires a callback without results", mode)
	}
	if mode == awaitCall && (callbacks != 1 || t.In(t.NumIn()-1).Kind() != reflect.Func) {
		return fmt.Errorf("await requires exactly one callback in the last position")
	}
	return nil
}
