#include <stdint.h>
#include <stdlib.h>
#include <unistd.h>

// The WASI LLVM archives reference a global errno. The interpreter does no IO.
int errno;

// LLGo's single-worker linear collector supplies malloc/free, not these
// private musl aliases. Do not link a second allocator into its heap.
void *__libc_malloc(size_t n) { return malloc(n); }
void __libc_free(void *p) { free(p); }
void *sbrk(intptr_t increment) {
    if (increment) return (void *)-1;
    return (void *)(__builtin_wasm_memory_size(0) * 65536u);
}
