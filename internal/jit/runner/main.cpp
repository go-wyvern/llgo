// A one-shot native executor. Keep the compiler's Go runtime out of the
// process that will host the LLGo runtime.
#include "jit/native/loader.h"

using namespace llvm;

int main(int argc, char **argv) {
  int Sep = 1;
  while (Sep < argc && StringRef(argv[Sep]) != "--")
    ++Sep;
  if (Sep + 1 >= argc) {
    errs() << "usage: llgo-jit --image file -- program [args ...]\n"
              "       llgo-jit [--entry-size=N] [--gc-init=symbol] "
              "[archive ...] [--dylib=path ...] -- program [args ...]\n";
    return 1;
  }

  if (StringRef(argv[1]) == "--image") {
    if (Sep != 3) {
      errs() << "llgo-jit: expected --image file -- program [args ...]\n";
      return 1;
    }
    auto Result = llgo::runImage(argv[2], argc - Sep - 1, argv + Sep + 1);
    if (!Result) {
      logAllUnhandledErrors(Result.takeError(), errs(), "llgo-jit: ");
      return 1;
    }
    return *Result;
  }
  auto Input = MemoryBuffer::getSTDIN();
  if (!Input) {
    errs() << "llgo-jit: read module: " << Input.getError().message() << '\n';
    return 1;
  }

  // Pass the tail of the actual startup vector so argv[argc] and the Darwin
  // environment and Apple vectors that follow it stay intact.
  auto Result =
      llgo::runProgram((*Input)->getMemBufferRef(), ArrayRef(argv + 1, Sep - 1),
                       argc - Sep - 1, argv + Sep + 1);
  if (!Result) {
    logAllUnhandledErrors(Result.takeError(), errs(), "llgo-jit: ");
    return 1;
  }
  return *Result;
}
