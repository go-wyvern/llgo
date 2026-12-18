#include <stdint.h>
#include <stdlib.h>
#include <unistd.h>

// LLVM's WASI Process support expects this libc entry point.
uint32_t arc4random(void) {
    uint32_t result;
    if (getentropy(&result, sizeof result) != 0)
        abort();
    return result;
}
