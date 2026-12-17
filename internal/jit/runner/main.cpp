// A one-shot native executor. Keep the compiler's Go runtime out of the
// process that will host the LLGo runtime.
#include "gc_roots.h"
#include "llvm/ExecutionEngine/Orc/ExecutionUtils.h"
#include "llvm/ExecutionEngine/Orc/LLJIT.h"
#include "llvm/IR/Module.h"
#include "llvm/IR/Verifier.h"
#include "llvm/IRReader/IRReader.h"
#include "llvm/Support/MemoryBuffer.h"
#include "llvm/Support/SourceMgr.h"
#include "llvm/Support/TargetSelect.h"

using namespace llvm;
using namespace llvm::orc;

static Expected<ThreadSafeModule> readModule(MemoryBufferRef Input,
                                             const Triple &Host, bool IsEntry) {
  auto Context = std::make_unique<LLVMContext>();
  SMDiagnostic Diagnostic;
  auto M = parseIR(Input, Diagnostic, *Context);
  if (!M) {
    std::string Message;
    raw_string_ostream OS(Message);
    Diagnostic.print(nullptr, OS);
    return createStringError("%s", Message.c_str());
  }

  // LLGo emits apple-macosx, whereas LLJIT can report apple-darwin.
  Triple Target = M->getTargetTriple();
  if (Target.isMacOSX() && Host.isMacOSX())
    Target.setOSName(Host.getOSName());
  if (!Target.empty() && !Target.isCompatibleWith(Host))
    return createStringError("module target %s is incompatible with host %s",
                             M->getTargetTriple().str().c_str(),
                             Host.str().c_str());

  if (verifyModule(*M, &errs()))
    return createStringError("invalid LLVM module");

  if (!IsEntry)
    return ThreadSafeModule(std::move(M), std::move(Context));

  // Never fall through to a host-process definition of main. Check the ABI
  // before casting the lookup result to a function pointer.
  auto *Main = M->getFunction("main");
  auto *Int = Type::getInt32Ty(*Context);
  auto *Ptr = PointerType::getUnqual(*Context);
  if (!Main || Main->isDeclaration() || !Main->hasExternalLinkage() ||
      Main->getCallingConv() != CallingConv::C ||
      Main->getFunctionType() != FunctionType::get(Int, {Int, Ptr}, false))
    return createStringError(
        "expected a C entry definition i32 @main(i32, ptr)");

  return ThreadSafeModule(std::move(M), std::move(Context));
}

static Expected<int> run(MemoryBufferRef Input, ArrayRef<char *> Inputs,
                         int Argc, char **Argv) {
  LLJITBuilder Builder;
#ifdef LLGO_ORC_RUNTIME
  // Use the same Mach-O thread-local ABI for IR and native archives.
  // The default JIT target would call __emutls_get_address from the IR.
  auto Target = JITTargetMachineBuilder::detectHost();
  if (!Target)
    return Target.takeError();
  Target->getOptions().EmulatedTLS = false;
  Builder.setJITTargetMachineBuilder(std::move(*Target));
  Builder.setPlatformSetUp(ExecutorNativePlatform(LLGO_ORC_RUNTIME));
#endif
  auto JIT = Builder.create();
  if (!JIT)
    return JIT.takeError();
  auto &J = **JIT;
  // ORC reports the unresolved symbol here. The lookup failure alone may
  // only name the function that could not be materialized.
  J.getExecutionSession().setErrorReporter([](Error Err) {
    logAllUnhandledErrors(std::move(Err), errs(), "llgo-jit: ");
  });

  auto &JD = J.getMainJITDylib();
  size_t EntrySize = 0;
  StringRef GCInit;
  for (const auto *Arg : Inputs) {
    StringRef Path(Arg);
    if (Path.consume_front("--entry-size=")) {
      if (EntrySize || Path.getAsInteger(10, EntrySize) || !EntrySize ||
          EntrySize >= Input.getBufferSize())
        return createStringError("invalid entry module size");
    } else if (Path.consume_front("--gc-init=")) {
      if (!GCInit.empty() || Path.empty())
        return createStringError("invalid GC initializer");
      GCInit = Path;
    } else if (Path.consume_front("--dylib=")) {
      auto Generator = DynamicLibrarySearchGenerator::Load(
          Path.str().c_str(), J.getDataLayout().getGlobalPrefix());
      if (!Generator)
        return Generator.takeError();
      JD.addGenerator(std::move(*Generator));
    } else {
      auto Generator =
          StaticLibraryDefinitionGenerator::Load(J.getObjLinkingLayer(), Arg);
      if (!Generator)
        return Generator.takeError();
      JD.addGenerator(std::move(*Generator));
    }
  }

  std::shared_ptr<llgo::GCRoots> Roots;
  if (!GCInit.empty()) {
    auto *Layer = dyn_cast<ObjectLinkingLayer>(&J.getObjLinkingLayer());
    if (!Layer)
      return createStringError("GC registration requires JITLink");
    Roots = std::make_shared<llgo::GCRoots>(JD);
    Layer->addPlugin(Roots);
  }

  auto AddModule = [&](MemoryBufferRef Buffer, bool IsEntry) -> Error {
    auto Module = readModule(Buffer, J.getTargetTriple(), IsEntry);
    if (!Module)
      return Module.takeError();
    return J.addIRModule(std::move(*Module));
  };
  if (EntrySize) {
    // The IR parser requires a NUL terminator after each buffer.
    auto Entry = MemoryBuffer::getMemBufferCopy(
        Input.getBuffer().take_front(EntrySize), "entry");
    if (auto Err = AddModule(Entry->getMemBufferRef(), true))
      return std::move(Err);
    Input = MemoryBufferRef(Input.getBuffer().drop_front(EntrySize), "main");
  }
  if (auto Err = AddModule(Input, !EntrySize))
    return std::move(Err);
  auto Entry = J.lookup("main");
  if (!Entry)
    return Entry.takeError();
  if (Roots) {
    auto Configure = J.lookup(GCInit);
    if (!Configure)
      return Configure.takeError();
    auto AddRoots = J.lookup("GC_add_roots");
    if (!AddRoots)
      return AddRoots.takeError();

    // GC_add_roots can initialize BDWGC. Run LLGo's allocation-free
    // marker configuration first on the main thread.
    Configure->toPtr<void()>()();
    // BDWGC may merge root ranges. Keep the code and data mapped until
    // process exit, including while other goroutines and exit handlers run.
    JIT->release();
    Roots->activate(AddRoots->toPtr<void(void *, void *)>());
  }
  if (auto Err = J.initialize(JD))
    return std::move(Err);
  int Status = Entry->toPtr<int(int, char **)>()(Argc, Argv);
  if (auto Err = J.deinitialize(JD))
    return std::move(Err);
  return Status;
}

int main(int argc, char **argv) {
  int Sep = 1;
  while (Sep < argc && StringRef(argv[Sep]) != "--")
    ++Sep;
  if (Sep + 1 >= argc) {
    errs() << "usage: llgo-jit [--entry-size=N] [--gc-init=symbol] "
              "[archive ...] [--dylib=path ...] -- program [args ...]\n";
    return 1;
  }

  if (InitializeNativeTarget() || InitializeNativeTargetAsmPrinter() ||
      InitializeNativeTargetAsmParser()) {
    errs() << "llgo-jit: cannot initialize native target\n";
    return 1;
  }
  auto Input = MemoryBuffer::getSTDIN();
  if (!Input) {
    errs() << "llgo-jit: read module: " << Input.getError().message() << '\n';
    return 1;
  }

  // Pass the tail of the actual startup vector so argv[argc] and the Darwin
  // environment and Apple vectors that follow it stay intact.
  auto Result = run((*Input)->getMemBufferRef(), ArrayRef(argv + 1, Sep - 1),
                    argc - Sep - 1, argv + Sep + 1);
  if (!Result) {
    logAllUnhandledErrors(Result.takeError(), errs(), "llgo-jit: ");
    return 1;
  }
  return *Result;
}
