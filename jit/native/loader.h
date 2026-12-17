// Native entry points for trusted LLGo code. Build loader.cpp with LLVM 23.
#pragma once

#include "llvm/ExecutionEngine/Orc/LLJIT.h"
#include "llvm/Support/MemoryBuffer.h"

namespace llgo {

// Check the guest's C exports before the runtime or any guest code runs.
// Hosts must check signatures before calling a symbol through a function
// pointer.
using ValidateEntry = llvm::Error (*)(llvm::Module &);

// Load one library per process. The returned JIT, callback addresses and GC
// roots stay valid until process exit. Pass the process's original argv.
llvm::Expected<llvm::orc::LLJIT *> loadLibrary(llvm::StringRef Path, int Argc,
                                               char **Argv,
                                               ValidateEntry Validate);

// One-shot execution for standalone programs.
llvm::Expected<int> runImage(llvm::StringRef Path, int Argc, char **Argv);
llvm::Expected<int> runProgram(llvm::MemoryBufferRef Input,
                               llvm::ArrayRef<char *> Inputs, int Argc,
                               char **Argv);
} // namespace llgo
