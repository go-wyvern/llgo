//go:build darwin && !baremetal && llgo.jit

package runtime

import (
	"unsafe"

	c "github.com/xgo-dev/llgo/runtime/internal/clite"
	cliteos "github.com/xgo-dev/llgo/runtime/internal/clite/os"
)

// Capture the opt-in before guest init functions can change the environment.
// Descriptor 3 is the first extra file inherited from the native runner.
var jitReportExit = func() bool {
	key := c.AllocaCStr("LLGO_JIT_EXIT_FD")
	fd := cliteos.Getenv(key)
	if fd == nil || *fd != '3' || *c.Advance(fd, 1) != 0 {
		return false
	}
	cliteos.Unsetenv(key)
	return setCloseOnExec(3)
}()

// Neither a panic nor a loader failure invokes the os.Exit hook.
func reportJITExit(code int) {
	if jitReportExit {
		value := int64(code)
		cliteos.Write(3, unsafe.Pointer(&value), 8)
	}
}
